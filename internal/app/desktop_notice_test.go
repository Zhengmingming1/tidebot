package app

import (
	"context"
	"strings"
	"testing"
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
