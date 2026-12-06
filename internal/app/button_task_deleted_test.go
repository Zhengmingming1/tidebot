package app

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/tasksvc"
)

// A button bound to a task deleted since must not run that task (before: the capability
// button path read the task without checking it was archived and started a run of the
// deleted task, with its folder, permissions and cost). Unknown task ids answer not found.
// A live task still runs.
func TestCapabilityButtonDeletedTask(t *testing.T) {
	t.Setenv("TIDEBOT_MOCK_STEPS", "1")
	t.Setenv("TIDEBOT_MOCK_STEP_SLEEP", "0")
	a := newTestApp(t)
	ctx := context.Background()
	mk := func(name string) string {
		tv, err := a.Tasks.Create(ctx, tasksvc.CreateInput{Name: name, Prompt: "say hi", Actor: "user"})
		if err != nil {
			t.Fatal(err)
		}
		return tv.Task.ID
	}
	gone, live := mk("gone"), mk("live")
	if err := a.Tasks.SetStatus(ctx, gone, "archived", "deleted in WebUI"); err != nil {
		t.Fatal(err)
	}
	runs := func(id string) int {
		var n int
		_ = a.DB.QueryRowContext(ctx, `SELECT COUNT(1) FROM runs WHERE task_id=?`, id).Scan(&n)
		return n
	}
	if _, err := a.startCapabilityButton("btn_gone", gone, "", "", "", ""); !errors.Is(err, tasksvc.ErrTaskArchived) {
		t.Fatalf("deleted task: %v, want ErrTaskArchived", err)
	}
	if _, err := a.startCapabilityButton("btn_nope", "task_nope", "", "", "", ""); !errors.Is(err, tasksvc.ErrTaskNotFound) {
		t.Fatalf("unknown task: %v, want ErrTaskNotFound", err)
	}
	if n := runs(gone); n != 0 {
		t.Fatalf("deleted task ran %d times", n)
	}
	if tk, _ := a.Store.GetTask(ctx, gone); tk.Status != "archived" {
		t.Fatalf("deleted task now %q", tk.Status)
	}
	rid, err := a.startCapabilityButton("btn_live", live, "", "", "", "")
	if err != nil || rid == "" {
		t.Fatalf("live task: %q %v", rid, err)
	}
	if n := runs(live); n != 1 {
		t.Fatalf("live task runs=%d", n)
	}
	waitFor(t, 15*time.Second, func() bool { n, _ := a.Store.CountActiveRuns(ctx); return n == 0 })
}
