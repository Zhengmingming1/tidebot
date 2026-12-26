package workflow

import (
	"context"
	"testing"
)

// A workflow run keeps what started it (the task's trigger, or "manual" for a
// run started by hand on the workflow page), on the run and in the lists.
func TestWorkflowRunKeepsTrigger(t *testing.T) {
	s := service(t, func(ctx context.Context, n Node, prompt, provider string, _ func(string)) (string, error) {
		return prompt, nil
	})
	w := save(t, s, skill("a"))
	ctx := context.Background()
	cron, err := s.StartWith(ctx, StartOptions{WorkflowID: w.ID, Input: "x", Provider: "mock", TaskID: "tsk_1", Trigger: "cron"})
	if err != nil {
		t.Fatal(err)
	}
	hook, err := s.StartWith(ctx, StartOptions{WorkflowID: w.ID, Input: "x", Provider: "mock", TaskID: "tsk_1", Trigger: " webhook "})
	if err != nil {
		t.Fatal(err)
	}
	hand := start(t, s, w)
	held, err := s.RecordHeld(ctx, StartOptions{WorkflowID: w.ID, Input: "x", Provider: "mock", TaskID: "tsk_1", Trigger: "retry"}, "held", "held")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{cron: "cron", hook: "webhook", hand: "manual", held: "retry"}
	for rid, trig := range want {
		r := finished(t, s, rid)
		if r.Trigger != trig {
			t.Errorf("run %s trigger %q, want %q", rid, r.Trigger, trig)
		}
	}
	list, err := s.ListRuns(ctx, w.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != len(want) {
		t.Fatalf("list %d runs", len(list))
	}
	for _, r := range list {
		if r.Trigger != want[r.ID] {
			t.Errorf("list run %s trigger %q, want %q", r.ID, r.Trigger, want[r.ID])
		}
	}
	byTask, err := s.ListRunsByTask(ctx, "tsk_1", 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range byTask {
		if r.Trigger != want[r.ID] {
			t.Errorf("task list run %s trigger %q, want %q", r.ID, r.Trigger, want[r.ID])
		}
	}
}
