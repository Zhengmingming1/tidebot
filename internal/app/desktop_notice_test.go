package app

import (
	"context"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/Zhengmingming1/tidebot/internal/db"
	"github.com/Zhengmingming1/tidebot/internal/i18n"
)

// TestDesktopNoticePaused: a task paused by the breaker or for a missing skill gets a
// system notification in the desktop app (before: none, the schedule stopped silently),
// with the same words as the bell / channels, never the class name.
func TestDesktopNoticePaused(t *testing.T) {
	a := newTestApp(t)
	ctx := context.Background()
	defer i18n.SetLang("en")
	for _, lang := range []string{"zh-CN", "en"} {
		_ = a.Auth.SetSetting(ctx, "language", `"`+lang+`"`)
		want := map[string][2]string{
			"zh-CN": {"连续失败已暂停：备份", "请求过于频繁"},
			"en":    {"Paused after repeated failures: 备份", "rate limited"},
		}[lang]
		title, body, ok := a.DesktopNotice(Event{Kind: EventBreakerTripped, TaskID: "task_1", TaskName: "备份", Detail: "rate_limit"})
		if !ok || title != want[0] || !strings.Contains(body, want[1]) || strings.Contains(body, "rate_limit") {
			t.Fatalf("%s breaker: ok=%v %q / %q", lang, ok, title, body)
		}
		title, body, ok = a.DesktopNotice(Event{Kind: EventBreakerTripped, TaskID: "task_1", TaskName: "备份", Detail: SkillMissingDetail})
		if !ok || title != i18n.T("notify.skill_paused", "备份") || body != i18n.T("notify.skill_paused_body") {
			t.Fatalf("%s skill paused: ok=%v %q / %q", lang, ok, title, body)
		}
		if strings.HasSuffix(body, "…") {
			t.Fatalf("%s skill paused body clipped: %q", lang, body)
		}
	}
}

// TestDesktopNoticeKinds keeps the notices the desktop already showed and checks the
// interrupted run reads as "didn't finish" rather than the internal marker.
func TestDesktopNoticeKinds(t *testing.T) {
	a := newTestApp(t)
	ctx := context.Background()
	defer i18n.SetLang("en")
	_ = a.Auth.SetSetting(ctx, "language", `"zh-CN"`)

	title, body, ok := a.DesktopNotice(Event{Kind: EventRunFinished, TaskName: "备份", CostUSD: 0.01, Answer: "第一行\n\n第二行"})
	if !ok || title != "运行完成：备份" || !strings.Contains(body, "第一行") {
		t.Fatalf("finished %v %q / %q", ok, title, body)
	}
	if _, _, ok := a.DesktopNotice(Event{Kind: EventRunFinished, TaskName: "备份", Unchanged: true}); ok {
		t.Fatal("unchanged answer should stay quiet")
	}
	title, body, ok = a.DesktopNotice(Event{Kind: EventRunFailed, Detail: "exit status 1"})
	if !ok || title != i18n.T("desktop.n.failed", i18n.T("desktop.quick_task")) || body != "exit status 1" {
		t.Fatalf("failed %v %q / %q", ok, title, body)
	}
	title, body, ok = a.DesktopNotice(Event{Kind: EventRunFailed, TaskName: "备份", Detail: db.RunInterruptedMsg})
	if !ok || title != "运行中断：备份" || body != i18n.T("desktop.n.interrupted_body") {
		t.Fatalf("interrupted %v %q / %q", ok, title, body)
	}
	long := strings.Repeat("错", 300)
	_, body, _ = a.DesktopNotice(Event{Kind: EventRunFailed, TaskName: "备份", Detail: long})
	if !utf8.ValidString(body) || utf8.RuneCountInString(body) != 161 || !strings.HasSuffix(body, "…") {
		t.Fatalf("long detail not clipped by runes: %d", utf8.RuneCountInString(body))
	}
	_, body, ok = a.DesktopNotice(Event{Kind: EventBudgetBreached, TaskID: "task_9", TaskName: "备份", Detail: "task/task_9 spent 3.00 of 2.00"})
	if !ok || body != "备份 spent 3.00 of 2.00" {
		t.Fatalf("budget %v %q", ok, body)
	}
	if _, _, ok := a.DesktopNotice(Event{Kind: EventApprovalNeeded, TaskName: "备份", Count: 3}); !ok {
		t.Fatal("approval")
	}
	for _, k := range []string{EventBudgetWarning, EventDiskLow, EventPluginNotify, "weird_event"} {
		if _, _, ok := a.DesktopNotice(Event{Kind: k, TaskName: "备份"}); ok {
			t.Fatalf("%s should stay quiet on the desktop", k)
		}
	}
}

// TestDesktopNoticeSuccessFollowsTask: a scheduled / triggered run's success pops a
// desktop notice only when its task has "Notify on success too" (before: every cron
// run did, against the task form's "only failures, approvals and budget limits").
// Runs started by hand still notify; failures always do.
func TestDesktopNoticeSuccessFollowsTask(t *testing.T) {
	a := newTestApp(t)
	ctx := context.Background()
	defer i18n.SetLang("en")
	task, err := a.EnsureTask(ctx, "备份", "p", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	ev := func(kind, trigger string) Event {
		return Event{Kind: kind, TaskID: task.ID, TaskName: "备份", Trigger: trigger, Detail: "exit status 1"}
	}
	auto := []string{"cron", "retry", "catchup", "webhook", "trigger", "dependency", "email", "optimization", "amend_structure"}
	for _, tr := range auto {
		if _, _, ok := a.DesktopNotice(ev(EventRunFinished, tr)); ok {
			t.Fatalf("%s success should be quiet by default", tr)
		}
		if _, _, ok := a.DesktopNotice(ev(EventRunFailed, tr)); !ok {
			t.Fatalf("%s failure must still notify", tr)
		}
	}
	for _, tr := range []string{"", "manual", "button", "quick", "session", "dry_run"} {
		if _, _, ok := a.DesktopNotice(ev(EventRunFinished, tr)); !ok {
			t.Fatalf("hand-started %q success should notify", tr)
		}
	}
	if _, _, ok := a.DesktopNotice(Event{Kind: EventRunFinished, Trigger: "cron"}); !ok {
		t.Fatal("a run without a task has no setting to follow: notify")
	}
	p := a.Policy.Get(ctx, task.ID)
	p.NotifySuccess = true
	if err := a.Policy.Put(ctx, p); err != nil {
		t.Fatal(err)
	}
	for _, tr := range auto {
		if _, _, ok := a.DesktopNotice(ev(EventRunFinished, tr)); !ok {
			t.Fatalf("%s success should notify once the task asks for it", tr)
		}
		// the bell / channels agree
		if _, ok := a.EventToMessage(ev(EventRunFinished, tr)); !ok {
			t.Fatalf("%s: channels disagree", tr)
		}
	}
}

// TestRunEventCarriesTrigger: a real scheduled run (mock claude) emits run_finished with
// its trigger, and the desktop stays quiet for it by default; Run now still notifies.
func TestRunEventCarriesTrigger(t *testing.T) {
	a := newTestApp(t)
	ctx := context.Background()
	task, err := a.EnsureTask(ctx, "daily", "do it", "", "", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ch := a.Events.Subscribe(16)
	next := func() Event {
		t.Helper()
		for {
			select {
			case e := <-ch:
				if e.Kind == EventRunFinished || e.Kind == EventRunFailed {
					return e
				}
			case <-time.After(10 * time.Second):
				t.Fatal("no run event")
			}
		}
	}
	a.runWithPolicy(ctx, task, "cron", "production", 0)
	e := next()
	if e.Kind != EventRunFinished || e.Trigger != "cron" {
		t.Fatalf("event %s trigger %q", e.Kind, e.Trigger)
	}
	if _, _, ok := a.DesktopNotice(e); ok {
		t.Fatal("scheduled success popped a desktop notice by default")
	}
	if err := a.runTaskTrigger(ctx, task, "manual", "production"); err != nil {
		t.Fatal(err)
	}
	e = next()
	if e.Trigger != "manual" {
		t.Fatalf("run now trigger %q", e.Trigger)
	}
	if _, _, ok := a.DesktopNotice(e); !ok {
		t.Fatal("run now success should notify")
	}
}
