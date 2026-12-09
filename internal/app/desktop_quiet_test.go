package app

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/i18n"
)

// TestDesktopQuietHeld: with quiet hours 22:00-08:00 the desktop holds non-urgent
// notices of scheduled runs (before: shown at once, the setting only applied to chat
// channels and email), still shows urgent ones and runs started by hand, and shows one
// summary once the window is over.
func TestDesktopQuietHeld(t *testing.T) {
	a := newTestApp(t)
	ctx := context.Background()
	defer i18n.SetLang("en")
	_ = a.Auth.SetSetting(ctx, "language", `"zh-CN"`)
	_ = a.Auth.SetSetting(ctx, "notify.quiet", `"22:00-08:00"`)
	loc := a.Loc()
	now := time.Date(2026, 12, 8, 23, 0, 0, 0, loc)
	a.Notify.Now = func() time.Time { return now }

	held := []Event{
		{Kind: EventRunFailed, TaskID: "t1", TaskName: "备份", Trigger: "cron", Detail: "exit status 1"},
		{Kind: EventRunFailed, TaskID: "t2", TaskName: "日报", Trigger: "retry", Detail: "exit status 2"},
		{Kind: EventApprovalNeeded, TaskID: "t3", TaskName: "清理", Count: 1},
		{Kind: EventRunFailed, TaskID: "t4", TaskName: "同步", Trigger: "webhook", Detail: "boom"},
		{Kind: EventChannelDown, TaskName: "飞书", Count: 3, Detail: "timeout"},
	}
	for _, e := range held {
		if _, _, ok := a.DesktopNotice(e); !ok {
			t.Fatalf("%v: DesktopNotice should render it", e)
		}
		if title, _, ok := a.DesktopDeliver(e); ok {
			t.Fatalf("%v shown during quiet hours: %q", e, title)
		}
	}
	shown := []Event{
		{Kind: EventBreakerTripped, TaskID: "t1", TaskName: "备份", Detail: "rate_limit"},
		{Kind: EventBudgetBreached, TaskID: "t1", TaskName: "备份", Detail: "over"},
		{Kind: EventRunFailed, TaskID: "t1", TaskName: "备份", Trigger: "manual", Detail: "exit status 1"},
		{Kind: EventRunFinished, TaskID: "t1", TaskName: "备份", Trigger: "button"},
		{Kind: EventRunFinished, TaskName: "快速", Trigger: "quick"},
	}
	for _, e := range shown {
		if _, _, ok := a.DesktopDeliver(e); !ok {
			t.Fatalf("%v held, should show at once", e)
		}
	}
	now = time.Date(2026, 12, 9, 7, 59, 0, 0, loc)
	if _, _, ok := a.DesktopHeldDue(); ok {
		t.Fatal("summary before the window ends")
	}
	now = time.Date(2026, 12, 9, 8, 0, 0, 0, loc)
	title, body, ok := a.DesktopHeldDue()
	if !ok || title != "Tidebot 免打扰时段攒下的 5 条通知" {
		t.Fatalf("summary: %v %q", ok, title)
	}
	lines := strings.Split(body, "\n")
	if len(lines) != 4 || lines[0] != "运行失败：备份" || lines[1] != "运行失败：日报" || lines[3] != "另有 2 条，在通知铃铛里查看" {
		t.Fatalf("summary body %q", body)
	}
	if _, _, ok := a.DesktopHeldDue(); ok {
		t.Fatal("summary shown twice")
	}
	// outside the window nothing is held
	if _, _, ok := a.DesktopDeliver(held[0]); !ok {
		t.Fatal("held outside quiet hours")
	}

	// cleared mid-window: the next check sends what was held (English, 1 notice, no "more")
	_ = a.Auth.SetSetting(ctx, "language", `"en"`)
	now = time.Date(2026, 12, 9, 23, 30, 0, 0, loc)
	if _, _, ok := a.DesktopDeliver(held[0]); ok {
		t.Fatal("not held")
	}
	_ = a.Auth.SetSetting(ctx, "notify.quiet", `""`)
	title, body, ok = a.DesktopHeldDue()
	if !ok || title != "Tidebot: 1 notices held during quiet hours" || body != "Run failed: 备份" {
		t.Fatalf("after clearing: %v %q / %q", ok, title, body)
	}
}

// TestDesktopQuietOff: without quiet hours every notice is shown as before and there is
// never a summary.
func TestDesktopQuietOff(t *testing.T) {
	a := newTestApp(t)
	now := time.Date(2026, 12, 8, 23, 0, 0, 0, a.Loc())
	a.Notify.Now = func() time.Time { return now }
	e := Event{Kind: EventRunFailed, TaskID: "t1", TaskName: "x", Trigger: "cron", Detail: "exit status 1"}
	if _, _, ok := a.DesktopDeliver(e); !ok {
		t.Fatal("held without quiet hours")
	}
	if _, _, ok := a.DesktopHeldDue(); ok {
		t.Fatal("summary without anything held")
	}
}

// TestWatchDesktop drives the loop the desktop shell runs: events during the window are
// held, the tick after it ends shows the summary.
func TestWatchDesktop(t *testing.T) {
	a := newTestApp(t)
	ctx := context.Background()
	defer i18n.SetLang("en")
	_ = a.Auth.SetSetting(ctx, "language", `"en"`)
	_ = a.Auth.SetSetting(ctx, "notify.quiet", `"22:00-08:00"`)
	var mu sync.Mutex
	now := time.Date(2026, 12, 8, 23, 0, 0, 0, a.Loc())
	a.Notify.Now = func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	var got []string
	gotCh := make(chan string, 8)
	ch := make(chan Event)
	done := make(chan struct{})
	go func() {
		a.WatchDesktop(ctx, ch, 5*time.Millisecond, func(id, title, _ string) { gotCh <- id + ":" + title })
		close(done)
	}()
	ch <- Event{Kind: EventRunFailed, TaskID: "t1", TaskName: "x", Trigger: "cron", Detail: "e"}
	ch <- Event{Kind: EventBudgetBreached, TaskID: "t1", TaskName: "x", Detail: "over"}
	got = append(got, <-gotCh)
	time.Sleep(30 * time.Millisecond) // a few ticks inside the window: nothing
	mu.Lock()
	now = time.Date(2026, 12, 9, 8, 1, 0, 0, a.Loc())
	mu.Unlock()
	select {
	case s := <-gotCh:
		got = append(got, s)
	case <-time.After(5 * time.Second):
		t.Fatalf("no summary; got %v", got)
	}
	close(ch)
	<-done
	if len(got) != 2 || !strings.HasPrefix(got[0], EventBudgetBreached+":") || got[1] != "held:Tidebot: 1 notices held during quiet hours" {
		t.Fatalf("shown %v", got)
	}
	select {
	case s := <-gotCh:
		t.Fatalf("extra notice %q", s)
	default:
	}
}
