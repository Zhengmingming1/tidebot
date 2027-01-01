package notify

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Zhengmingming1/tidebot/internal/db"
	"github.com/Zhengmingming1/tidebot/internal/secrets"
)

const wantInvalidNotificationRequest = "invalid notification address or Telegram bot token"

func TestNotifyInvalidRequestHidesSecrets(t *testing.T) {
	sqlDB, err := db.Open(filepath.Join(t.TempDir(), "n.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = io.WriteString(w, "{\"errcode\":0,\"ok\":true}")
	}))
	defer srv.Close()
	ctx := context.Background()
	s := New(sqlDB, secrets.NewMemory())
	s.HTTP = srv.Client()
	health := make(chan string, 100)
	s.OnHealth = func(h Health) { health <- h.Err }

	host := strings.TrimPrefix(srv.URL, "http://")
	cases := []struct {
		name, address, token string
	}{
		{"escape", srv.URL + "/hook/demo-secret%ZZ", "demo-secret%ZZ"},
		{"spaces", srv.URL + "/hook/demo-secret extra-secret%ZZ", "demo-secret extra-secret%ZZ"},
		{"quote", srv.URL + "/hook/'extra-secret%ZZ", "demo-secret'extra-secret%ZZ"},
		{"userinfo", "http://demo-user:demo-secret@" + host + "/hook/%ZZ", "demo-secret\x00extra-secret"},
		{"ipv6 host", "http://[demo-secret]/hook", "demo-secret\nextra-secret"},
		{"port", "http://" + host + ":demo-secret/hook", "demo-secret%"},
	}
	check := func(t *testing.T, where, got string) {
		t.Helper()
		if strings.Contains(got, "demo-secret") || strings.Contains(got, "extra-secret") || strings.Contains(got, "demo-user") {
			t.Errorf("%s exposes notification secret: %q", where, got)
		}
		if got != wantInvalidNotificationRequest {
			t.Errorf("%s = %q, want %q", where, got, wantInvalidNotificationRequest)
		}
	}
	for _, kind := range []string{"webhook", "feishu", "dingtalk", "wecom", "telegram"} {
		for _, tc := range cases {
			t.Run(kind+"/"+tc.name, func(t *testing.T) {
				cfg := map[string]string{"url": tc.address}
				secret := ""
				if kind == "telegram" {
					cfg = map[string]string{"chat_id": "42", "api_base": srv.URL}
					secret = tc.token
				}
				ch, err := s.AddChannel(ctx, kind, "demo", nil, secret)
				if err != nil {
					t.Fatal(err)
				}
				for k, v := range cfg {
					if ch.Config == nil {
						ch.Config = map[string]string{}
					}
					ch.Config[k] = v
				}
				b, _ := json.Marshal(ch.Config)
				if _, err := sqlDB.Exec("UPDATE notify_channels SET config_json=? WHERE id=?", string(b), ch.ID); err != nil {
					t.Fatal(err)
				}
				for _, send := range []struct {
					name string
					fn   func(context.Context, Channel, Message) error
				}{
					{"send", s.Send}, {"test", s.SendTest}, {"send again", s.Send},
				} {
					name := send.name
					err := send.fn(ctx, ch, Message{Title: "demo"})
					if err == nil {
						t.Fatalf("%s succeeded with an invalid address", name)
					}
					check(t, name, err.Error())
				}
				var stored string
				if err := sqlDB.QueryRow("SELECT last_error FROM notify_channels WHERE id=?", ch.ID).Scan(&stored); err != nil {
					t.Fatal(err)
				}
				check(t, "stored delivery", stored)
				if kind == "telegram" {
					err := s.Test(ctx, "", Input{Kind: kind, Name: "demo", Secret: secret, Config: cfg}, Message{Title: "demo"})
					if err == nil {
						t.Fatal("form test succeeded with an invalid token")
					}
					check(t, "form test", err.Error())
				}
			})
		}
	}
	if len(health) != 30 {
		t.Errorf("channel down notifications = %d, want 30", len(health))
	}
	for len(health) > 0 {
		check(t, "channel down", <-health)
	}
	if n := hits.Load(); n != 0 {
		t.Errorf("invalid requests sent = %d, want 0", n)
	}

	// Addresses that were valid before still work, including encoded characters.
	var received atomic.Value
	ok := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		received.Store(r.URL.RequestURI())
		_, _ = io.WriteString(w, "{\"errcode\":0,\"ok\":true}")
	}))
	defer ok.Close()
	s.HTTP = ok.Client()
	if err := s.postJSON(ctx, ok.URL+"/hook/a%20b?key=demo", map[string]string{"title": "demo"}, "", ""); err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprint(received.Load()); got != "/hook/a%20b?key=demo" {
		t.Errorf("received = %q", got)
	}
	if err := s.deliver(ctx, Channel{Kind: "telegram", Config: map[string]string{"chat_id": "42", "api_base": ok.URL}}, Message{Title: "demo"}, "", "123:demo"); err != nil {
		t.Fatal(err)
	}
	if err := s.postJSON(ctx, "", nil, "", ""); err == nil || err.Error() != "missing url" {
		t.Errorf("empty address error = %v", err)
	}
}
