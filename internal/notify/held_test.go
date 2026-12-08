package notify

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/db"
	"github.com/Zhengmingming1/tidebot/internal/secrets"
)

// TestQuietHeldSentWhenWindowEnds: a notice held by quiet hours goes out as soon as the
// window is over, not at the daily digest hour, and the digest no longer carries it.
// Before, quiet-held notices were "queued" with the digest: a failure at 23:00 in a
// 22:00-08:00 window was sent at 20:00 the next day (21 h later).
func TestQuietHeldSentWhenWindowEnds(t *testing.T) {
	sqlDB, err := db.Open(filepath.Join(t.TempDir(), "h.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	var mu sync.Mutex
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		got = append(got, string(b))
		mu.Unlock()
	}))
	defer srv.Close()
	s := New(sqlDB, secrets.NewMemory())
	now := time.Date(2026, 12, 8, 23, 0, 0, 0, time.UTC)
	s.Now = func() time.Time { return now }
	s.Loc = time.UTC
	ctx := context.Background()
	ch, err := s.AddChannel(ctx, "webhook", "wh", map[string]string{"url": srv.URL}, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddRule(ctx, "*", "", ch.ID); err != nil {
		t.Fatal(err)
	}
	const quiet = "22:00-08:00"
	title := func(n int) string { return "held " + string(rune('0'+n)) }

	for _, m := range []Message{{Event: "run_failed", Title: "Run failed: a"}, {Event: "approval_needed", Title: "Approve b"}} {
		if st, _ := s.Dispatch(ctx, m, quiet); st != "held" {
			t.Fatalf("%s in quiet hours: %s, want held", m.Event, st)
		}
	}
	if st, _ := s.Dispatch(ctx, Message{Event: "breaker_tripped", Title: "Paused: c", Urgent: true}, quiet); st != "delivered" {
		t.Fatalf("urgent in quiet hours: %s", st)
	}
	// success notice: digest as before, even inside the window
	if st, _ := s.Dispatch(ctx, Message{Event: "run_finished", Title: "Done: d"}, quiet); st != "queued" {
		t.Fatalf("low priority: %s", st)
	}
	got = nil

	// still inside the window (07:59): nothing goes out
	now = time.Date(2026, 12, 9, 7, 59, 0, 0, time.UTC)
	if n, err := s.FlushHeld(ctx, quiet, title); err != nil || n != 0 || len(got) != 0 {
		t.Fatalf("inside window: n=%d err=%v got=%v", n, err, got)
	}
	// window over (08:00): one message with both held notices
	now = time.Date(2026, 12, 9, 8, 0, 0, 0, time.UTC)
	n, err := s.FlushHeld(ctx, quiet, title)
	if err != nil || n != 2 || len(got) != 1 {
		t.Fatalf("after window: n=%d err=%v got=%v", n, err, got)
	}
	if !strings.Contains(got[0], "held 2") || !strings.Contains(got[0], "Run failed: a") || !strings.Contains(got[0], "Approve b") || strings.Contains(got[0], "Done: d") {
		t.Fatalf("held message: %s", got[0])
	}
	// sent once
	got = nil
	if n, _ := s.FlushHeld(ctx, quiet, title); n != 0 || len(got) != 0 {
		t.Fatalf("second flush: n=%d got=%v", n, got)
	}
	// the digest has only the success notice
	if n, _ := s.FlushDigest(ctx); n != 1 || len(got) != 1 || !strings.Contains(got[0], "Done: d") || strings.Contains(got[0], "Run failed") {
		t.Fatalf("digest: n=%d got=%v", n, got)
	}
	var left int
	_ = sqlDB.QueryRow(`SELECT COUNT(1) FROM notifications WHERE status IN ('held','queued')`).Scan(&left)
	if left != 0 {
		t.Fatalf("%d rows still waiting", left)
	}

	// quiet hours turned off while notices were held: they go out on the next check
	now = time.Date(2026, 12, 9, 23, 30, 0, 0, time.UTC)
	_, _ = s.Dispatch(ctx, Message{Event: "run_failed", Title: "Run failed: e"}, quiet)
	got = nil
	if n, _ := s.FlushHeld(ctx, "", title); n != 1 || len(got) != 1 || !strings.Contains(got[0], "Run failed: e") {
		t.Fatalf("quiet turned off: n=%d got=%v", n, got)
	}
}
