package app

import (
	"context"
	"errors"
	"testing"

	"github.com/Zhengmingming1/tidebot/internal/tasksvc"
	"github.com/Zhengmingming1/tidebot/internal/webui"
	"github.com/Zhengmingming1/tidebot/internal/workflow"
)

// A workflow whose node uses a skill that is gone (removed with its extension) is refused
// before a workflow run row exists, so the run lists stay empty. A scheduled workflow task
// used to fail silently like that (RecordOutcome as "skill_missing", a breaker strike per
// firing) until the breaker paused it as "failed repeatedly"; by hand the task answered a
// 500 with English text and the workflow page a 400. Now it is the same as a skill task:
// the first scheduled firing pauses it as "skill", and by hand both answer ErrUnknownSkill
// (404 skill_missing). Nothing runs.
func TestWorkflowMissingSkillPausesTask(t *testing.T) {
	t.Setenv("TIDEBOT_MOCK_STEPS", "1")
	t.Setenv("TIDEBOT_MOCK_STEP_SLEEP", "0")
	a := newTestApp(t)
	a.retryScale = 0.0001
	ctx := context.Background()
	removed := importPinSkill(t, a, "removed")
	w, err := a.Workflows.Save(ctx, "", 0, workflow.Definition{Name: "Flow", RunMode: "read", Nodes: twoNodes(removed)})
	if err != nil {
		t.Fatal(err)
	}
	tv, err := a.Tasks.Create(ctx, tasksvc.CreateInput{Name: "Nightly", Prompt: "go", WorkflowID: w.ID, Actor: "user"})
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{`DELETE FROM pointers WHERE entity_type='skill' AND entity_id=?`, `DELETE FROM skills WHERE id=?`} {
		if _, err := a.DB.Exec(q, removed); err != nil {
			t.Fatal(err)
		}
	}
	count := func(table string) int {
		var n int
		_ = a.DB.QueryRow(`SELECT COUNT(1) FROM ` + table).Scan(&n)
		return n
	}

	// by hand: the workflow page and the task's "Run now"
	if _, err := a.Workflows.Start(ctx, w.ID, "go", "kimi-coding"); !errors.Is(err, webui.ErrUnknownSkill) {
		t.Fatalf("workflow start: %v, want ErrUnknownSkill", err)
	}
	if _, err := a.startTaskAsync(tv.Task.ID, "production"); !errors.Is(err, webui.ErrUnknownSkill) {
		t.Fatalf("task run: %v, want ErrUnknownSkill", err)
	}

	// scheduled: paused on the first firing, nothing retried
	ch := a.Events.Subscribe(64)
	task, _ := a.Store.GetTask(ctx, tv.Task.ID)
	a.runWithPolicy(ctx, *task, "cron", "production", 0)
	tk, _ := a.Store.GetTask(ctx, task.ID)
	if tk.Status != "paused" || tk.PauseKind != tasksvc.PauseSkill {
		t.Fatalf("after one firing: %s %q %q", tk.Status, tk.PauseKind, tk.PauseDetail)
	}
	var ev *Event
	for len(ch) > 0 {
		if e := <-ch; e.Kind == EventBreakerTripped {
			ev = &e
		}
	}
	if ev == nil || ev.Detail != SkillMissingDetail || ev.TaskID != task.ID {
		t.Fatalf("event %+v", ev)
	}
	if n, m := count("runs"), count("workflow_runs"); n != 0 || m != 0 {
		t.Fatalf("%d runs, %d workflow runs", n, m)
	}
}

// Other reasons a workflow cannot start are not "skill missing".
func TestWorkflowStartOtherErrorsNotSkillMissing(t *testing.T) {
	a := newTestApp(t)
	if _, err := a.Workflows.Start(context.Background(), "wf_nope", "go", "kimi-coding"); err == nil || errors.Is(err, webui.ErrUnknownSkill) {
		t.Fatalf("unknown workflow: %v", err)
	}
}
