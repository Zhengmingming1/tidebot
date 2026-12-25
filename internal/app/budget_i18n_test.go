package app

import (
	"context"
	"strings"
	"testing"

	"github.com/Zhengmingming1/tidebot/internal/i18n"
)

func TestBudgetNotificationsLocalized(t *testing.T) {
	a := newTestApp(t)
	ctx := context.Background()
	defer i18n.SetLang("en")

	cases := []struct {
		name   string
		ev     Event
		wantZH string
		wantEN string
	}{
		{
			name:   "global money warning",
			ev:     Event{Kind: EventBudgetWarning, Detail: "global spend at 85% of daily USD cap"},
			wantZH: "全局：已达每日上限的 85%（USD）",
			wantEN: "global: at 85% of daily USD spend cap",
		},
		{
			name:   "task money warning with colon in name",
			ev:     Event{Kind: EventBudgetWarning, TaskID: "tsk_1", TaskName: "日报: 汇总", Detail: "日报: 汇总: task spend at 90% of daily CNY cap"},
			wantZH: "日报: 汇总：已达每日上限的 90%（CNY）",
			wantEN: "日报: 汇总: at 90% of daily CNY spend cap",
		},
		{
			name:   "task token warning",
			ev:     Event{Kind: EventBudgetWarning, TaskID: "tsk_1", TaskName: "日报", Detail: "日报: task token spend at 85% of daily token cap"},
			wantZH: "日报：已达每日 token 上限的 85%",
			wantEN: "日报: at 85% of daily token cap",
		},
		{
			name:   "task warning without prefix uses TaskName",
			ev:     Event{Kind: EventBudgetWarning, TaskID: "tsk_1", TaskName: "日报", Detail: "task spend at 80% of daily USD cap"},
			wantZH: "日报：已达每日上限的 80%（USD）",
			wantEN: "日报: at 80% of daily USD spend cap",
		},
		{
			name:   "global usd cap reached with numbers",
			ev:     Event{Kind: EventBudgetBreached, TaskID: "tsk_1", TaskName: "日报", Detail: "global/ daily USD cap reached (5.1000/5.0000)"},
			wantZH: "全局：已达每日花费上限（$5.1000 / $5.0000）",
			wantEN: "global: daily spend cap reached ($5.1000 of $5.0000)",
		},
		{
			name:   "task cny cap reached with numbers",
			ev:     Event{Kind: EventBudgetBreached, TaskID: "tsk_1", TaskName: "日报", Detail: "task/tsk_1 daily CNY cap reached (35.0000/30.0000)"},
			wantZH: "日报：已达每日花费上限（¥35.0000 / ¥30.0000）",
			wantEN: "日报: daily spend cap reached (¥35.0000 of ¥30.0000)",
		},
		{
			name:   "legacy plain usd cap reached",
			ev:     Event{Kind: EventBudgetBreached, TaskID: "tsk_1", TaskName: "日报", Detail: "global/ daily USD cap reached"},
			wantZH: "全局：已达每日花费上限",
			wantEN: "global: daily spend cap reached",
		},
		{
			name:   "task token cap reached with numbers",
			ev:     Event{Kind: EventBudgetBreached, TaskID: "tsk_1", TaskName: "日报", Detail: "task/tsk_1 daily token cap reached (12000/10000)"},
			wantZH: "日报：已达每日 token 上限（12000 / 10000）",
			wantEN: "日报: daily token cap reached (12000 of 10000)",
		},
		{
			name:   "legacy plain token cap reached",
			ev:     Event{Kind: EventBudgetBreached, TaskID: "tsk_1", TaskName: "日报", Detail: "task/tsk_1 daily token cap reached"},
			wantZH: "日报：已达每日 token 上限",
			wantEN: "日报: daily token cap reached",
		},
		{
			name:   "usd cap held",
			ev:     Event{Kind: EventBudgetBreached, TaskID: "tsk_1", TaskName: "日报", Detail: "global/ daily USD cap held by 2 running (0.2000+0.8000/1.0000)"},
			wantZH: "全局：剩余预算已被 2 个进行中的运行预留（已用 $0.2000，预留 $0.8000，上限 $1.0000）",
			wantEN: "global: what's left is held by 2 running run(s) ($0.2000 spent, $0.8000 held, cap $1.0000)",
		},
		{
			name:   "token budget held",
			ev:     Event{Kind: EventBudgetBreached, TaskID: "tsk_1", TaskName: "日报", Detail: "task/tsk_1 token budget held by running tasks"},
			wantZH: "日报：剩余 token 预算已被进行中的运行预留",
			wantEN: "日报: remaining token budget is held by running tasks",
		},
		{
			name:   "remaining daily budget zero",
			ev:     Event{Kind: EventBudgetBreached, TaskID: "tsk_1", TaskName: "日报", Detail: "global/ remaining daily budget is zero"},
			wantZH: "全局：今日预算已用完",
			wantEN: "global: no daily budget left",
		},
		{
			name:   "unrecognized fallback replaces task id",
			ev:     Event{Kind: EventBudgetBreached, TaskID: "tsk_9", TaskName: "备份", Detail: "task/tsk_9 custom budget error"},
			wantZH: "备份 custom budget error",
			wantEN: "备份 custom budget error",
		},
	}

	for _, lang := range []string{"zh-CN", "en"} {
		_ = a.Auth.SetSetting(ctx, "language", `"`+lang+`"`)
		for _, tc := range cases {
			m, ok := a.EventToMessage(tc.ev)
			if !ok {
				t.Fatalf("%s/%s: expected ok=true", lang, tc.name)
			}
			want := tc.wantEN
			if lang == "zh-CN" {
				want = tc.wantZH
			}
			if m.Body != want {
				t.Errorf("%s/%s: body = %q, want %q", lang, tc.name, m.Body, want)
			}
			// Raw detail stays in Params so the WebUI can localize in the viewer's language.
			if m.Params["detail"] != tc.ev.Detail {
				t.Errorf("%s/%s: params.detail = %q, want %q", lang, tc.name, m.Params["detail"], tc.ev.Detail)
			}
		}
	}

	// DesktopNotice also localizes canonical budget_breached details.
	_ = a.Auth.SetSetting(ctx, "language", `"zh-CN"`)
	title, body, ok := a.DesktopNotice(Event{
		Kind:     EventBudgetBreached,
		TaskID:   "tsk_1",
		TaskName: "备份",
		Detail:   "task/tsk_1 daily USD cap reached (5.1000/5.0000)",
	})
	if !ok || title != "超出预算：备份" || body != "备份：已达每日花费上限（$5.1000 / $5.0000）" || strings.Contains(body, "tsk_1") {
		t.Fatalf("desktop zh-CN: ok=%v title=%q body=%q", ok, title, body)
	}
	_ = a.Auth.SetSetting(ctx, "language", `"en"`)
	title, body, ok = a.DesktopNotice(Event{
		Kind:     EventBudgetBreached,
		TaskID:   "tsk_1",
		TaskName: "Backup",
		Detail:   "task/tsk_1 daily token cap reached (12000/10000)",
	})
	if !ok || title != "Budget breached: Backup" || body != "Backup: daily token cap reached (12000 of 10000)" {
		t.Fatalf("desktop en: ok=%v title=%q body=%q", ok, title, body)
	}
}
