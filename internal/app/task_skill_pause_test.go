package app

import (
	"context"
	"testing"

	"github.com/Zhengmingming1/tidebot/internal/tasksvc"
)

// A scheduled task whose bound skill is gone can never succeed and leaves no run row
// (it is refused before one is made), so the failed-runs list stays empty. It used to
// fail silently three times, then pause as "breaker / unknown" ("Other error"). Now the
// first scheduled firing pauses it as "skill": nothing retried, nothing run, and the
// notice says the skill is gone. Resuming and firing again pauses it again; a task whose
// skill is present is untouched.
func TestScheduledTaskMissingSkillPauses(t *testing.T) {
	t.Setenv("TIDEBOT_MOCK_STEPS", "1")
	t.Setenv("TIDEBOT_MOCK_STEP_SLEEP", "0")
	a := newTestApp(t)
	a.retryScale = 0.0001
	ctx := context.Background()
	removed := importPinSkill(t, a, "removed")
	tv, err := a.Tasks.Create(ctx, tasksvc.CreateInput{Name: "gone", Prompt: "go", Actor: "user",
		Spec: &tasksvc.Spec{RunMode: "edit", SkillBindings: []tasksvc.SkillBinding{{SkillID: removed, Mode: "follow"}}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{`DELETE FROM pointers WHERE entity_type='skill' AND entity_id=?`, `DELETE FROM skills WHERE id=?`} {
		if _, err := a.DB.Exec(q, removed); err != nil {
			t.Fatal(err)
		}
	}
	ch := a.Events.Subscribe(64)
	task, _ := a.Store.GetTask(ctx, tv.Task.ID)
	a.runWithPolicy(ctx, *task, "cron", "production", 0)
	tk, _ := a.Store.GetTask(ctx, task.ID)
	if tk.Status != "paused" || tk.PauseKind != tasksvc.PauseSkill || !tk.PausedAt.Valid {
		t.Fatalf("after one firing: %s %q %q", tk.Status, tk.PauseKind, tk.PauseDetail)
	}
	var runs int
	_ = a.DB.QueryRow(`SELECT COUNT(1) FROM runs`).Scan(&runs)
	if runs != 0 {
		t.Fatalf("%d runs", runs)
	}
	var ev *Event
	for len(ch) > 0 {
		if e := <-ch; e.Kind == EventBreakerTripped {
			ev = &e
		}
	}
	if ev == nil || ev.Detail != "skill_missing" || ev.TaskID != task.ID {
		t.Fatalf("event %+v", ev)
	}
	m, ok := a.EventToMessage(*ev)
	if !ok || m.Key != "skill_paused" || m.Event != EventBreakerTripped || m.Body == "skill_missing" || m.Body == "" {
		t.Fatalf("message %+v", m)
	}
	// Resume (say, after reinstalling the extension elsewhere failed): the next firing pauses it again.
	if err := a.Tasks.SetStatus(ctx, task.ID, "active", "user"); err != nil {
		t.Fatal(err)
	}
	a.runWithPolicy(ctx, *task, "cron", "production", 0)
	if tk, _ = a.Store.GetTask(ctx, task.ID); tk.Status != "paused" || tk.PauseKind != tasksvc.PauseSkill {
		t.Fatalf("after resume + firing: %s %q", tk.Status, tk.PauseKind)
	}
}
