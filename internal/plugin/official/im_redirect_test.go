package official

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestIMRedirectStaysOnConfiguredOrigin(t *testing.T) {
	oldWeCom, oldDingTalk, oldClient := WeComHost, DingTalkHost, httpClient
	defer func() { WeComHost, DingTalkHost, httpClient = oldWeCom, oldDingTalk, oldClient }()
	httpClient = &http.Client{Timeout: 5 * time.Second}
	for _, kind := range []string{"wecom", "dingtalk", "wecom-app-token", "wecom-app-send"} {
		t.Run(kind, func(t *testing.T) {
			var external atomic.Bool
			var otherHits atomic.Int32
			other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				otherHits.Add(1)
				_, _ = io.WriteString(w, "{\"errcode\":0,\"access_token\":\"test-access\"}")
			}))
			defer other.Close()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				redirect := false
				switch kind {
				case "wecom":
					redirect = r.URL.Path == "/cgi-bin/webhook/send"
				case "dingtalk":
					redirect = r.URL.Path == "/robot/send"
				case "wecom-app-token":
					redirect = r.URL.Path == "/cgi-bin/gettoken"
				case "wecom-app-send":
					redirect = r.URL.Path == "/cgi-bin/message/send"
				}
				if redirect {
					location := "/final"
					if external.Load() {
						location = other.URL + "/capture"
					}
					w.Header().Set("Location", location)
					w.WriteHeader(http.StatusTemporaryRedirect)
					return
				}
				_, _ = io.WriteString(w, "{\"errcode\":0,\"access_token\":\"test-access\"}")
			}))
			defer srv.Close()
			WeComHost, DingTalkHost = srv.URL, srv.URL
			send := func() error {
				ctx := context.Background()
				switch kind {
				case "wecom":
					return WeComSend(ctx, map[string]any{"webhook_url": srv.URL + "/cgi-bin/webhook/send?key=test-secret"}, "text", "test")
				case "dingtalk":
					return DingTalkSend(ctx, map[string]any{"webhook_url": srv.URL + "/robot/send?access_token=test-secret"}, "text", "", "test")
				default:
					return WeComAppSend(ctx, map[string]any{"corp_id": "test-corp", "agent_id": "1", "app_secret": "test-secret"}, "user", "test")
				}
			}
			if err := send(); err != nil {
				t.Fatalf("same-origin redirect: %v", err)
			}
			external.Store(true)
			if err := send(); err == nil {
				t.Error("cross-origin redirect succeeded")
			}
			if n := otherHits.Load(); n != 0 {
				t.Errorf("other origin received %d requests", n)
			}
			if httpClient.CheckRedirect != nil {
				t.Error("shared plugin client was modified")
			}
		})
	}
}
