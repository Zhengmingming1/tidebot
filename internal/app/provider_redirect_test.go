package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Zhengmingming1/tidebot/internal/provider"
)

func TestProviderRedirectStaysOnConfiguredOrigin(t *testing.T) {
	const key = "test-provider-redirect-key"
	for _, auth := range []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN"} {
		for _, code := range []int{301, 302, 303, 307, 308} {
			t.Run(fmt.Sprintf("%s/%d", auth, code), func(t *testing.T) {
				var otherHits, localHits atomic.Int32
				other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					otherHits.Add(1)
					w.WriteHeader(http.StatusInternalServerError)
				}))
				defer other.Close()

				var external atomic.Bool
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if !strings.HasPrefix(r.URL.Path, "/moved/") {
						target := "/moved" + r.URL.Path
						if external.Load() {
							target = other.URL + r.URL.Path
						}
						http.Redirect(w, r, target, code)
						return
					}
					localHits.Add(1)
					authenticated := r.Header.Get("Authorization") == "Bearer "+key
					if auth == "ANTHROPIC_API_KEY" {
						authenticated = r.Header.Get("X-Api-Key") == key
					}
					if !authenticated {
						t.Error("same-origin redirect lost provider authentication")
					}
					if r.URL.Path == "/moved/v1/models" {
						_, _ = w.Write([]byte(`{"data":[{"id":"test-model"}]}`))
						return
					}
					r.URL.Path = strings.TrimPrefix(r.URL.Path, "/moved")
					writeProviderProbeReply(t, w, r)
				}))
				defer srv.Close()

				ctx := context.Background()
				pa := providerAdmin{a: newTestApp(t)}
				p := provider.Profile{BaseURL: srv.URL, AuthEnv: auth}

				models := pa.fetchModels(ctx, p, key)
				if models["ok"] != true {
					t.Fatalf("same-origin model list redirect failed: %#v", models)
				}
				// 307 and 308 preserve the POST request. Other codes change it to GET.
				if code == 307 || code == 308 {
					out, err := probeProvider(ctx, p, key, "test-model")
					if err != nil || out["ok"] != true {
						t.Fatalf("same-origin probe redirect failed: %#v, %v", out, err)
					}
					if localHits.Load() != 4 {
						t.Fatalf("local redirected requests = %d, want 4", localHits.Load())
					}
				}

				external.Store(true)
				out, err := probeProvider(ctx, p, key, "test-model")
				if err != nil {
					t.Fatal(err)
				}
				models = pa.fetchModels(ctx, p, key)
				for name, result := range map[string]map[string]any{"probe": out, "models": models} {
					msg, _ := result["error"].(string)
					if result["ok"] != false || !strings.Contains(msg, "provider redirect to another origin refused") {
						t.Errorf("%s: unexpected result %#v", name, result)
					}
					b, _ := json.Marshal(result)
					if strings.Contains(string(b), key) {
						t.Errorf("%s result contains the API key", name)
					}
				}
				if n := otherHits.Load(); n != 0 {
					t.Errorf("other origin received %d requests", n)
				}
			})
		}
	}
}

func TestProviderRedirectPolicy(t *testing.T) {
	request := func(raw string) *http.Request {
		t.Helper()
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		return &http.Request{URL: u}
	}
	initial := request("https://provider.example/v1/models")
	for _, tc := range []struct {
		to   string
		want bool
	}{
		{"https://provider.example/v1/models/", true},
		{"https://PROVIDER.example:443/other", true},
		{"http://provider.example/v1/models", false},
		{"https://provider.example:8443/v1/models", false},
		{"https://sub.provider.example/v1/models", false},
		{"https://other.example/v1/models", false},
		{"https://user@provider.example/v1/models", false},
	} {
		err := providerTestClient.CheckRedirect(request(tc.to), []*http.Request{initial})
		if (err == nil) != tc.want {
			t.Errorf("redirect to %s: err = %v, want allowed %v", tc.to, err, tc.want)
		}
	}
	if err := providerCheckRedirect(request("http://[::1]:80/next"), []*http.Request{request("http://[::1]/start")}); err != nil {
		t.Errorf("equivalent IPv6 origin refused: %v", err)
	}

	var hits atomic.Int32
	loop := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.Redirect(w, r, "/again", http.StatusTemporaryRedirect)
	}))
	defer loop.Close()
	models := providerAdmin{}.fetchModels(context.Background(), provider.Profile{BaseURL: loop.URL}, "test-key")
	if msg, _ := models["error"].(string); !strings.Contains(msg, "stopped after 10 redirects") {
		t.Errorf("redirect loop result: %#v", models)
	}
	if hits.Load() != 10 {
		t.Errorf("loop requests = %d, want 10", hits.Load())
	}
}
