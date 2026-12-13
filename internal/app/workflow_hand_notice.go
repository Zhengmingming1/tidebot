package app

import (
	"context"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/workflow"
)

// notifyHandWorkflow sends the outcome of a workflow run started by hand on the
// workflow page (no task), as a long session turn's is: the owner clicked "Run" and
// is usually watching the execution page, so a quick success needs no notice; one
// that took longer than chatNotifyAfter (they may have left) and one that failed do.
// Before, such a run sent nothing at all, however long it took, while a run of the
// same workflow through a task notified. A run the owner stopped, or that tidebot's
// quit interrupted, sends nothing (the execution page says so).
func (a *App) notifyHandWorkflow(rid string) {
	ctx, done := context.WithTimeout(context.Background(), 3*time.Second)
	defer done()
	r, err := a.Workflows.GetRun(ctx, rid)
	if err != nil {
		a.Log.Warn("workflow notice", "run", rid, "error", err)
		return
	}
	if !handWorkflowNoticeWanted(r, a.handWorkflowAfter()) {
		return
	}
	ev := Event{Kind: EventRunFinished, TaskName: r.Snapshot.Name, RunID: r.ID,
		CostUSD: a.workflowRunCostUSD(ctx, r), Trigger: "manual"}
	if r.Status == "succeeded" {
		// the desktop shows the answer's opening line, as for a single run
		ev.Answer, ev.AnswerCut = workflow.Answer(r)
	} else {
		ev.Kind, ev.Detail = EventRunFailed, r.Error
		if ev.Detail == "" {
			ev.Detail = "workflow run " + r.Status
		}
	}
	a.Events.Emit(ev)
}

// handWorkflowNoticeWanted: failed (or budget-stopped) runs always, succeeded ones
// that ran at least `after` from the click, stopped / interrupted ones never.
func handWorkflowNoticeWanted(r workflow.Run, after time.Duration) bool {
	switch r.Status {
	case "succeeded":
		return runSpan(r.CreatedAt, r.FinishedAt) >= after
	case "canceled", "interrupted", "queued", "running":
		return false
	}
	return true
}

// runSpan is from the click (created) to the end; 0 when either is unreadable.
func runSpan(created, finished string) time.Duration {
	c, err1 := time.Parse(time.RFC3339Nano, created)
	f, err2 := time.Parse(time.RFC3339Nano, finished)
	if err1 != nil || err2 != nil || f.Before(c) {
		return 0
	}
	return f.Sub(c)
}

func (a *App) handWorkflowAfter() time.Duration {
	if a.handNotifyAfter != 0 {
		return a.handNotifyAfter
	}
	return chatNotifyAfter
}
