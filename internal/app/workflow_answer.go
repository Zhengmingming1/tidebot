package app

import (
	"context"
	"strings"

	"github.com/Zhengmingming1/tidebot/internal/db"
	"github.com/Zhengmingming1/tidebot/internal/workflow"
)

// workflowAnswer is a workflow run's final answer: the outputs of its ends (skill steps
// no other step needs) that succeeded, in the definition's order. A branch not taken
// ends in skipped steps, so only the branch that ran answers. Several ends each get a
// "## step" heading. Capped and line endings normalised as a run's stored answer is.
// Idea: n8n packages/cli/src/webhooks/webhook-helpers.ts answers a run with the data of
// its last executed node; ends are used here instead so parallel steps finishing in a
// different order still give the same answer.
func workflowAnswer(r workflow.Run) (string, bool) {
	needed := map[string]bool{}
	for _, n := range r.Snapshot.Nodes {
		for _, d := range n.Needs {
			needed[d.NodeID] = true
		}
	}
	states := map[string]workflow.NodeRun{}
	for _, s := range r.Nodes {
		states[s.NodeID] = s
	}
	type part struct{ name, text string }
	var parts []part
	for _, n := range r.Snapshot.Nodes {
		s := states[n.ID]
		if n.Kind != "skill" || needed[n.ID] || s.Status != "succeeded" || strings.TrimSpace(s.Output) == "" {
			continue
		}
		name := n.Name
		if name == "" {
			name = n.ID
		}
		parts = append(parts, part{name, strings.TrimSpace(s.Output)})
	}
	if len(parts) == 1 {
		return db.CapRunResult(parts[0].text)
	}
	var b strings.Builder
	for i, p := range parts {
		if i > 0 {
			b.WriteString("\n\n")
		}
		b.WriteString("## " + p.name + "\n\n" + p.text)
	}
	return db.CapRunResult(b.String())
}

// prevWorkflowAnswer is the answer a workflow task run is compared with: the task's
// previous succeeded workflow run that has one (as db.PrevAnswer is for a skill task).
func (a *App) prevWorkflowAnswer(ctx context.Context, taskID, rid, created string) (string, string, error) {
	rows, err := a.DB.QueryContext(ctx, `SELECT id FROM workflow_runs WHERE task_id=? AND id<>? AND status='succeeded' AND created_at<=?
ORDER BY created_at DESC, id DESC LIMIT 20`, taskID, rid, created)
	if err != nil {
		return "", "", err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return "", "", err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return "", "", err
	}
	for _, id := range ids {
		r, err := a.Workflows.GetRun(ctx, id)
		if err != nil {
			return "", "", err
		}
		if text, _ := workflowAnswer(r); db.AnswerKey(text) != "" {
			return id, text, nil
		}
	}
	return "", "", nil
}

// markWorkflowAnswer gives a workflow task's success notice what a skill task's has: the
// task's "only when the answer changed" and "include the answer" settings now apply.
// Before, the workflow run had no answer, so both did nothing: a daily workflow digest
// notified every day though nothing changed, and its notices never carried the result.
func (a *App) markWorkflowAnswer(ctx context.Context, ev *Event, r workflow.Run) {
	if ev.TaskID == "" {
		return
	}
	text, cut := workflowAnswer(r)
	same := ""
	if key := db.AnswerKey(text); key != "" {
		prevID, prevText, err := a.prevWorkflowAnswer(ctx, ev.TaskID, r.ID, r.CreatedAt)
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
