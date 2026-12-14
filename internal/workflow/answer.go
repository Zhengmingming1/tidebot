package workflow

import (
	"context"
	"strings"

	"github.com/Zhengmingming1/tidebot/internal/db"
)

// Answer is a workflow run's final answer: the outputs of its ends (skill steps
// no other step needs) that succeeded, in the definition's order. A branch not taken
// ends in skipped steps, so only the branch that ran answers. Several ends each get a
// "## step" heading. Capped and line endings normalised as a run's stored answer is.
// Idea: n8n packages/cli/src/webhooks/webhook-helpers.ts answers a run with the data of
// its last executed node; ends are used here instead so parallel steps finishing in a
// different order still give the same answer.
func Answer(r Run) (string, bool) {
	needed := map[string]bool{}
	for _, n := range r.Snapshot.Nodes {
		for _, d := range n.Needs {
			needed[d.NodeID] = true
		}
	}
	states := map[string]NodeRun{}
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

// PrevAnswer is the answer a workflow task run is compared with: the task's
// previous succeeded workflow run that has one (as db.PrevAnswer is for a skill task).
func (s *Service) PrevAnswer(ctx context.Context, taskID, rid, created string) (string, string, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT id FROM workflow_runs WHERE task_id=? AND status='succeeded' AND (created_at<? OR (created_at=? AND id<?))
ORDER BY created_at DESC, id DESC LIMIT 20`, taskID, created, created, rid)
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
		r, err := s.GetRun(ctx, id)
		if err != nil {
			return "", "", err
		}
		if text, _ := Answer(r); db.AnswerKey(text) != "" {
			return id, text, nil
		}
	}
	return "", "", nil
}
