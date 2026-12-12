package app

import (
	"context"
	"strings"

	"github.com/Zhengmingming1/tidebot/internal/db"
	"github.com/Zhengmingming1/tidebot/internal/i18n"
	"github.com/Zhengmingming1/tidebot/internal/notify"
)

// DesktopNotice is the system notification the desktop app shows for a bus event, in
// the configured language; ok is false for events it stays quiet about. Kept here
// (not in cmd/tidebot-desktop) so the main module's tests cover it on every platform.
//
// A task paused by the breaker or for a missing skill is the one event that stops a
// schedule; before it was listed here the desktop said nothing and the task just
// stopped running until the owner opened the bell.
func (a *App) DesktopNotice(e Event) (title, body string, ok bool) {
	a.syncLang(context.Background())
	name := e.TaskName
	if name == "" {
		name = i18n.T("desktop.quick_task")
	}
	switch e.Kind {
	case EventRunFinished:
		if e.Unchanged { // same answer as last time, the task only wants news
			return "", "", false
		}
		if !a.desktopSuccessWanted(e) { // the task's own "notify on success too" is off
			return "", "", false
		}
		body = i18n.T("desktop.n.finished_body", e.CostUSD)
		if ex, _ := notify.AnswerExcerpt(e.Answer); ex != "" { // the answer's opening line(s)
			body += "\n" + truncateRunes(strings.Join(strings.Fields(ex), " "), 120)
		}
		return i18n.T("desktop.n.finished", name), body, true
	case EventRunFailed:
		if strings.HasPrefix(e.Detail, db.RunInterruptedMsg) {
			// tidebot quit mid-run: "didn't finish, rerun it", not the internal marker text
			return i18n.T("desktop.n.interrupted", name), i18n.T("desktop.n.interrupted_body"), true
		}
		if e.Retries > 0 {
			return i18n.T("desktop.n.failed", name), truncateRunes(i18n.T("notify.retried", e.Retries)+" "+e.Detail, 160), true
		}
		return i18n.T("desktop.n.failed", name), truncateRunes(e.Detail, 160), true
	case EventApprovalNeeded:
		return i18n.T("desktop.n.approval", name), i18n.T("desktop.n.approval_body", e.Count), true
	case EventBudgetBreached:
		detail := e.Detail
		if e.TaskID != "" {
			detail = strings.ReplaceAll(detail, "task/"+e.TaskID, name)
		}
		return i18n.T("desktop.n.budget", name), truncateRunes(detail, 160), true
	case EventBreakerTripped:
		// same words as the bell, chat channels and email: why it paused, how to resume
		if m, ok := a.EventToMessage(e); ok {
			return m.Title, m.Body, true // our own words, already bounded
		}
	case EventChannelDown:
		return i18n.T("notify.channel_down", e.TaskName, e.Count), truncateRunes(e.Detail, 160), true
	case EventChannelUp:
		return i18n.T("notify.channel_up", e.TaskName), i18n.T("notify.channel_up_body"), true
	}
	return "", "", false
}

// handTriggers are runs the owner started and is likely waiting on: Run now, a button,
// a quick run, the Run dialog's sandbox try, a long session turn (short ones never
// reach the bus). Their success is worth a desktop notice whatever the task says.
var handTriggers = map[string]bool{"": true, "manual": true, "button": true, "quick": true, "session": true, "dry_run": true}

// desktopSuccessWanted: a succeeded run gets a desktop notice when someone started it by
// hand or its task asked for success notices. Scheduled and triggered runs (cron, retry,
// catch-up, webhook, plugin triggers…) and background work (optimizer) follow the task's
// "Notify on success too", like the bell and channels. Before, the desktop showed a
// "Run finished" banner for every scheduled run while the task form says "by default
// you're only notified about failures, approvals and budget limits".
func (a *App) desktopSuccessWanted(e Event) bool {
	if e.TaskID == "" || handTriggers[e.Trigger] {
		return true
	}
	return a.Policy != nil && a.Policy.Get(context.Background(), e.TaskID).NotifySuccess
}
