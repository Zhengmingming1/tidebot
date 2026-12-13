package app

import (
	"context"

	"github.com/Zhengmingming1/tidebot/internal/db"
	"github.com/Zhengmingming1/tidebot/internal/workflow"
)

// markWorkflowAnswer gives a workflow task's success notice what a skill task's has: the
// task's "only when the answer changed" and "include the answer" settings now apply.
// Before, the workflow run had no answer, so both did nothing: a daily workflow digest
// notified every day though nothing changed, and its notices never carried the result.
func (a *App) markWorkflowAnswer(ctx context.Context, ev *Event, r workflow.Run) {
	if ev.TaskID == "" {
		return
	}
	text, cut := workflow.Answer(r)
	same := ""
	if key := db.AnswerKey(text); key != "" {
		prevID, prevText, err := a.Workflows.PrevAnswer(ctx, ev.TaskID, r.ID, r.CreatedAt)
		if err != nil {
			a.Log.Warn("workflow answer compare", "run", r.ID, "error", err)
		} else if prevID != "" && db.AnswerKey(prevText) == key {
			same = prevID
		}
	}
	// stored for the execution page ("same as last time"), as runs.answer_same_as is
	if same != "" {
		if _, err := a.DB.ExecContext(ctx, `UPDATE workflow_runs SET answer_same_as=? WHERE id=?`, same, r.ID); err != nil {
			a.Log.Warn("workflow answer same", "run", r.ID, "error", err)
		}
	}
	if a.Policy == nil {
		return
	}
	pol := a.Policy.Get(ctx, ev.TaskID)
	if same != "" {
		ev.AnswerSameAs = same
		ev.Unchanged = pol.NotifyChanged
	}
	if pol.NotifyAnswer {
		ev.Answer, ev.AnswerCut = text, cut
	}
}
