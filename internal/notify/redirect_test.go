package notify

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestNotifyRedirectStaysOnConfiguredOrigin(t *testing.T) {
	const secret = "test-notification-secret"
	for _, kind := range []string{"webhook", "feishu", "dingtalk", "wecom", "telegram"} {
		for _, code := range []int{301, 302, 303, 307, 308} {
			t.Run(fmt.Sprintf("%s/%d", kind, code), func(t *testing.T) {
				var targetOther, otherHits, localHits atomic.Int32
				other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					otherHits.Add(1)
					_, _ = io.WriteString(w, "{\"errcode\":0,\"ok\":true}")
				}))
				defer other.Close()
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					switch r.URL.Path {
					case "/moved/first":
						w.Header().Set("Location", other.URL+"/capture")
						w.WriteHeader(code)
					case "/moved":
						localHits.Add(1)
						body, _ := io.ReadAll(r.Body)
						if code == 307 || code == 308 {
							if r.Method != http.MethodPost || !strings.Contains(string(body), "private notification") {
								t.Errorf("same-origin redirect lost POST body: %s %s", r.Method, body)
							}
						}
						if kind == "webhook" && r.Header.Get("Authorization") != "Bearer "+secret {
							t.Error("same-origin redirect lost webhook authentication")
						}
						_, _ = io.WriteString(w, "{\"errcode\":0,\"ok\":true}")
					default:
						location := "/moved"
						switch targetOther.Load() {
						case 1:
							location = other.URL + "/capture"
						case 2:
							location = "/moved/first"
						}
						w.Header().Set("Location", location)
						w.WriteHeader(code)
					}
				}))
				defer srv.Close()
				client := &http.Client{Timeout: 5 * time.Second}
				s := &Service{HTTP: client, Now: time.Now}
				c := Channel{Kind: kind, Config: map[string]string{"chat_id": "42", "api_base": srv.URL}}
				send := func() error {
					return s.deliver(context.Background(), c, Message{Title: "private notification"}, srv.URL+"/hook/"+secret, secret)
				}
				if err := send(); err != nil {
					t.Fatalf("same-origin redirect failed: %v", err)
				}
				if localHits.Load() != 1 {
					t.Fatalf("same-origin hits = %d, want 1", localHits.Load())
				}
				for _, mode := range []int32{1, 2} {
					targetOther.Store(mode)
					err := send()
					if err == nil {
						t.Errorf("mode %d: cross-origin redirect succeeded", mode)
					} else if strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), "://") {
						t.Errorf("error contains notification URL or secret: %v", err)
					}
				}
				if n := otherHits.Load(); n != 0 {
					t.Errorf("other origin received %d requests", n)
				}
				if client.CheckRedirect != nil {
					t.Error("shared HTTP client was modified")
				}
			})
		}
	}
}

func TestNotifyRedirectHTTPS(t *testing.T) {
	for _, code := range []int{301, 302, 303, 307, 308} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			var otherHits atomic.Int32
			other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				otherHits.Add(1)
			}))
			defer other.Close()
			var location atomic.Value
			location.Store("/final")
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/final" {
					_, _ = io.WriteString(w, "{\"ok\":true}")
					return
				}
				w.Header().Set("Location", location.Load().(string))
				w.WriteHeader(code)
			}))
			defer srv.Close()
			s := &Service{HTTP: srv.Client(), Now: time.Now}
			c := Channel{Kind: "telegram", Config: map[string]string{"chat_id": "42", "api_base": srv.URL}}
			send := func() error {
				return s.deliver(context.Background(), c, Message{Title: "test"}, "", "test-token")
			}
			if err := send(); err != nil {
				t.Fatalf("same-origin HTTPS redirect: %v", err)
			}
			location.Store(other.URL + "/capture")
			if err := send(); err == nil {
				t.Error("HTTPS downgrade redirect succeeded")
			}
			if otherHits.Load() != 0 {
				t.Error("HTTPS downgrade sent a request")
			}
		})
	}
}

func TestNotifyRedirectLoopAndCustomClient(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Location", "/again")
		w.WriteHeader(http.StatusTemporaryRedirect)
	}))
	defer srv.Close()
	s := &Service{HTTP: &http.Client{Timeout: 5 * time.Second}}
	send := func() error {
		return s.postJSON(context.Background(), srv.URL, map[string]string{"text": "test"}, "", "")
	}
	if err := send(); err == nil {
		t.Error("redirect loop succeeded")
	}
	if n := hits.Load(); n != 10 {
		t.Errorf("loop requests = %d, want 10", n)
	}
	hits.Store(0)
	s.HTTP.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	if err := send(); err == nil || err.Error() != "http 307" {
		t.Errorf("existing client policy: %v", err)
	}
	if n := hits.Load(); n != 1 {
		t.Errorf("requests with custom policy = %d, want 1", n)
	}
	hits.Store(0)
	s.HTTP.CheckRedirect = func(*http.Request, []*http.Request) error { return errors.New("custom refusal") }
	if err := send(); err == nil || hits.Load() != 1 {
		t.Errorf("custom refusal: err=%v hits=%d", err, hits.Load())
	}
}

func TestNotifyRedirectOriginPolicy(t *testing.T) {
	request := func(raw string) *http.Request {
		t.Helper()
		r, err := http.NewRequest(http.MethodPost, raw, nil)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	for _, tc := range []struct {
		from, to string
		want     bool
	}{
		{"https://hooks.example/a", "https://hooks.example/b", true},
		{"https://hooks.example/a", "https://HOOKS.example:443/b", true},
		{"http://hooks.example/a", "http://hooks.example:80/b", true},
		{"http://[::1]/a", "http://[::1]:80/b", true},
		{"https://hooks.example/a", "http://hooks.example/b", false},
		{"http://hooks.example/a", "https://hooks.example/b", false},
		{"https://hooks.example/a", "https://hooks.example:8443/b", false},
		{"https://hooks.example/a", "https://sub.hooks.example/b", false},
		{"https://hooks.example/a", "https://other.example/b", false},
		{"https://hooks.example/a", "ftp://hooks.example/b", false},
		{"https://hooks.example/a", "https://user:pass@hooks.example/b", false},
		{"https://user:pass@hooks.example/a", "https://user:pass@hooks.example/b", true},
		{"https://user:pass@hooks.example/a", "https://hooks.example/b", true},
		{"https://user:pass@hooks.example/a", "https://user:other@hooks.example/b", false},
	} {
		err := notificationClient(&http.Client{}).CheckRedirect(request(tc.to), []*http.Request{request(tc.from)})
		if (err == nil) != tc.want {
			t.Errorf("%s -> %s: err=%v, want allowed %v", tc.from, tc.to, err, tc.want)
		}
	}
}

func TestNotifyRedirectPreservesConfiguredURLCredentials(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/start" {
			w.Header().Set("Location", "/final")
			w.WriteHeader(http.StatusTemporaryRedirect)
			return
		}
		hits.Add(1)
		user, pass, ok := r.BasicAuth()
		if !ok || user != "user" || pass != "pass" {
			t.Error("same-origin redirect lost configured URL credentials")
		}
	}))
	defer srv.Close()
	target := strings.Replace(srv.URL, "http://", "http://user:pass@", 1) + "/start"
	s := &Service{HTTP: &http.Client{Timeout: 5 * time.Second}}
	if err := s.postJSON(context.Background(), target, map[string]string{"text": "test"}, "", ""); err != nil {
		t.Fatal(err)
	}
	if hits.Load() != 1 {
		t.Errorf("final requests = %d, want 1", hits.Load())
	}
}
