package app

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/i18n"
)

// restartDesktop drops what the desktop loop keeps in memory, as quitting and
// reopening the desktop app does (the database stays).
func restartDesktop(a *App) { a.deskHeld = desktopHeld{} }

// TestDesktopQuietHeldSurvivesRestart: notices held during quiet hours are still summed
// up when the desktop app was quit or restarted inside the window. Before, the count
// lived only in memory: 4 held before a restart + 1 after gave "1 notice", and a
// restart with 4 held gave no summary at all (the bell still had each one).
func TestDesktopQuietHeldSurvivesRestart(t *testing.T) {
	a := newTestApp(t)
	ctx := context.Background()
	defer i18n.SetLang("en")
	_ = a.Auth.SetSetting(ctx, "language", `"zh-CN"`)
	_ = a.Auth.SetSetting(ctx, "notify.quiet", `"22:00-08:00"`)
	loc := a.Loc()
	now := time.Date(2026, 12, 8, 23, 0, 0, 0, loc)
	a.Notify.Now = func() time.Time { return now }

	for _, name := range []string{"备份", "日报", "同步", "清理"} {
		if _, _, ok := a.DesktopDeliver(Event{Kind: EventRunFailed, TaskID: "t", TaskName: name, Trigger: "cron", Detail: "exit status 1"}); ok {
			t.Fatal("not held")
		}
	}
	restartDesktop(a)
	now = time.Date(2026, 12, 9, 7, 0, 0, 0, loc)
	if _, _, ok := a.DesktopHeldDue(); ok {
		t.Fatal("summary inside the window after a restart")
	}
	if _, _, ok := a.DesktopDeliver(Event{Kind: EventRunFailed, TaskID: "t", TaskName: "周报", Trigger: "cron", Detail: "x"}); ok {
		t.Fatal("not held after restart")
	}
	now = time.Date(2026, 12, 9, 8, 0, 0, 0, loc)
	title, body, ok := a.DesktopHeldDue()
	if !ok || title != "Tidebot 免打扰时段攒下的 5 条通知" {
		t.Fatalf("summary after restart: %v %q", ok, title)
	}
	if body != "运行失败：备份\n运行失败：日报\n运行失败：同步\n另有 2 条，在通知铃铛里查看" {
		t.Fatalf("summary body %q", body)
	}
	// shown once: neither this process nor the next start shows it again
	if _, _, ok := a.DesktopHeldDue(); ok {
		t.Fatal("summary twice")
	}
	restartDesktop(a)
	if _, _, ok := a.DesktopHeldDue(); ok {
		t.Fatal("summary again after the next restart")
	}
}

// TestWatchDesktopOwedAtStart: the desktop app quit inside the window and is opened
// after it ended. The owed summary shows when the loop starts, not a tick later
// (before: never).
func TestWatchDesktopOwedAtStart(t *testing.T) {
	a := newTestApp(t)
	ctx := context.Background()
	defer i18n.SetLang("en")
	_ = a.Auth.SetSetting(ctx, "language", `"en"`)
	_ = a.Auth.SetSetting(ctx, "notify.quiet", `"22:00-08:00"`)
	now := time.Date(2026, 12, 8, 23, 0, 0, 0, a.Loc())
	a.Notify.Now = func() time.Time { return now }
	for i := 0; i < 2; i++ {
		a.DesktopDeliver(Event{Kind: EventApprovalNeeded, TaskID: "t", TaskName: "x", Count: 1})
	}
	restartDesktop(a)
	now = time.Date(2026, 12, 9, 9, 30, 0, 0, a.Loc())

	got := make(chan string, 4)
	ch := make(chan Event)
	done := make(chan struct{})
	go func() {
		a.WatchDesktop(ctx, ch, time.Hour, func(id, title, _ string) { got <- id + ":" + title })
		close(done)
	}()
	select {
	case s := <-got:
		if s != "held:Tidebot: 2 notices held during quiet hours" {
			t.Fatalf("shown %q", s)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("owed summary not shown at start")
	}
	close(ch)
	<-done
	if raw, _ := a.Auth.GetSetting(ctx, desktopHeldKey); raw != "null" {
		t.Fatalf("stored count not cleared: %q", raw)
	}
}

// TestDesktopHeldStoredBad: a damaged stored value is ignored, never shown.
func TestDesktopHeldStoredBad(t *testing.T) {
	a := newTestApp(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 9, 9, 0, 0, 0, a.Loc())
	a.Notify.Now = func() time.Time { return now }
	for _, v := range []string{`{`, `"x"`, `{"n":-3,"titles":["a"]}`, `null`} {
		restartDesktop(a)
		_ = a.Auth.SetSetting(ctx, desktopHeldKey, v)
		if title, _, ok := a.DesktopHeldDue(); ok {
			t.Fatalf("%s: summary %q", v, title)
		}
	}
	// more titles than the summary lists are cut to desktopHeldShown
	restartDesktop(a)
	_ = a.Auth.SetSetting(ctx, desktopHeldKey, `{"n":9,"titles":["a","b","c","d","e"]}`)
	_, body, ok := a.DesktopHeldDue()
	if !ok || !strings.HasPrefix(body, "a\nb\nc\n") || strings.Count(body, "\n") != 3 {
		t.Fatalf("body %q", body)
	}
}
