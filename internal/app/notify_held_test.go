package app

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/i18n"
)

// TestNotifyDigestHourShown: before the owner picks a digest hour the settings report
// the hour the digest really goes out (20), not "" (the page showed "Off" while the
// digest still went out at 20:00 and "Off" could not be saved).
func TestNotifyDigestHourShown(t *testing.T) {
	a := newTestApp(t)
	ctx := context.Background()
	call := func(m string, p any) map[string]any {
		raw, _ := json.Marshal(p)
		out, err := a.CallExt(ctx, m, raw)
		if err != nil {
			t.Fatal(m, err)
		}
		b, _ := json.Marshal(out)
		var v map[string]any
		_ = json.Unmarshal(b, &v)
		return v
	}
	if h := call("notify.overview", nil)["digest_hour"]; h != "20" {
		t.Fatalf("overview digest_hour unset = %v, want 20", h)
	}
	if h := call("notify.settings", map[string]any{"quiet": "22:00-08:00"})["digest_hour"]; h != "20" {
		t.Fatalf("settings digest_hour unset = %v, want 20", h)
	}
	if h := call("notify.settings", map[string]any{"digest_hour": 0})["digest_hour"]; h != "0" {
		t.Fatalf("digest_hour 0 = %v", h)
	}
	if h := call("notify.overview", nil)["digest_hour"]; h != "0" || a.digestHour(ctx) != 0 {
		t.Fatalf("overview digest_hour = %v", h)
	}
}

// TestNotifyHeldFlushedAfterQuiet: what quiet hours held back reaches the channel on the
// notifier's first check after the window, titled in the configured language.
func TestNotifyHeldFlushedAfterQuiet(t *testing.T) {
	a := newTestApp(t)
	ctx := context.Background()
	defer i18n.SetLang("en")
	var mu sync.Mutex
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		got = append(got, string(b))
		mu.Unlock()
	}))
	defer srv.Close()
	ch, err := a.Notify.AddChannel(ctx, "webhook", "wh", map[string]string{"url": srv.URL}, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Notify.AddRule(ctx, "*", "", ch.ID); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 8, 23, 0, 0, 0, time.UTC)
	a.Notify.Now = func() time.Time { return now }
	a.Notify.Loc = time.UTC
	_ = a.Auth.SetSetting(ctx, "language", `"zh-CN"`)
	_ = a.Auth.SetSetting(ctx, "notify.quiet", `"22:00-08:00"`)

	m, _ := a.EventToMessage(Event{Kind: EventRunFailed, TaskName: "日报", Detail: "exit status 1"})
	if st, _ := a.Notify.Dispatch(ctx, m, "22:00-08:00"); st != "held" {
		t.Fatalf("status %s, want held", st)
	}
	a.flushHeld(ctx) // 23:00, inside the window
	if len(got) != 0 {
		t.Fatalf("sent inside quiet hours: %v", got)
	}
	now = time.Date(2026, 12, 9, 8, 1, 0, 0, time.UTC)
	a.flushHeld(ctx)
	if len(got) != 1 || !strings.Contains(got[0], i18n.T("notify.held_title", 1)) || !strings.Contains(got[0], "日报") {
		t.Fatalf("after quiet hours: %v", got)
	}
	if !strings.Contains(i18n.T("notify.held_title", 1), "免打扰") {
		t.Fatal("title not in the configured language")
	}
	var st string
	_ = a.DB.QueryRow(`SELECT status FROM notifications ORDER BY created_at DESC LIMIT 1`).Scan(&st)
	if st != "digested" {
		t.Fatalf("row status %s", st)
	}
}
