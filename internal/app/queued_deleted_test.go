package app

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/cost"
	"github.com/Zhengmingming1/tidebot/internal/runner"
)

// Runs of a task that queued behind busy slots and whose task was deleted
// meanwhile are skipped at their slot, whatever started them: before, only the
// scheduled run was (as "task paused"), and the Run now / webhook runs queued
// behind it ran in full for the deleted task. Not a failure: no notice, no
// breaker strike, no retry. A run of another task in the same line still goes.
func TestQueuedRunsOfDeletedTaskSkipped(t *testing.T) {
	t.Setenv("TIDEBOT_MOCK_STEPS", "40")
	t.Setenv("TIDEBOT_MOCK_STEP_SLEEP", "0.5")
	a := newTestApp(t)
	a.Runner = runner.New(a.Store, a.Log, 1)
	ctx := context.Background()
	running, gone, done := queueBehind(t, a)
	other, err := a.EnsureTask(ctx, "other", "still here", "", "", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	manual, err := a.startTaskAsync(gone.ID, cost.BucketProduction)
	if err != nil || manual == "" {
		t.Fatalf("manual: %q %v", manual, err)
	}
	hookDone := make(chan struct{})
	go func() { // a webhook / file-change trigger that queued too
		_ = a.runTaskTrigger(ctx, gone, "webhook", cost.BucketProduction)
		close(hookDone)
	}()
	waitFor(t, 5*time.Second, func() bool {
		runs, _ := a.Store.ListRuns(ctx, gone.ID, 5)
		return len(runs) == 3
	})
	keeps, err := a.startTaskAsync(other.ID, cost.BucketProduction)
	if err != nil || keeps == "" {
		t.Fatalf("other: %q %v", keeps, err)
	}

	if err := a.Tasks.SetStatus(ctx, gone.ID, "archived", "deleted in WebUI"); err != nil {
		t.Fatal(err)
	}
	events := a.Events.Subscribe(32)
	if _, err := a.StopRun(ctx, running); err != nil {
		t.Fatal(err)
	}
	waitClosed(t, done)
	waitClosed(t, hookDone)
	waitFor(t, 10*time.Second, func() bool { st, _, _ := runRow(a, manual); return st == "skipped" })

	runs, _ := a.Store.ListRuns(ctx, gone.ID, 10)
	if len(runs) != 3 {
		t.Fatalf("deleted task has %d runs, want 3 (a retry started?)", len(runs))
	}
	for _, r := range runs {
		st, msg, started := runRow(a, r.ID)
		if st != "skipped" || msg != "skipped: task deleted" || started {
			t.Fatalf("run %s (%s): %s %q started=%v", r.ID, r.TriggerKind, st, msg, started)
		}
	}
	if p := a.Policy.Get(ctx, gone.ID); p.ConsecutiveFailures != 0 {
		t.Fatalf("breaker counted the skip: %d", p.ConsecutiveFailures)
	}
	waitFor(t, 10*time.Second, func() bool { st, _, _ := runRow(a, keeps); return st == "running" })
	if _, err := a.StopRun(ctx, keeps); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	for {
		select {
		case e := <-events:
			if e.TaskID == gone.ID && (e.Kind == EventRunFailed || e.Kind == EventRunFinished) {
				t.Fatalf("notice for the deleted task's skip: %+v", e)
			}
		default:
			return
		}
	}
}

func TestTaskStartRefusal(t *testing.T) {
	a := newTestApp(t)
	ctx := context.Background()
	active, _ := a.EnsureTask(ctx, "active", "p", "", "", t.TempDir())
	paused, _ := a.EnsureTask(ctx, "paused", "p", "", "", t.TempDir())
	gone, _ := a.EnsureTask(ctx, "gone", "p", "", "", t.TempDir())
	if err := a.Tasks.SetStatus(ctx, paused.ID, "paused", "user"); err != nil {
		t.Fatal(err)
	}
	if err := a.Tasks.SetStatus(ctx, gone.ID, "archived", "x"); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		task, trigger string
		want          error
	}{
		{"", "cron", nil},
		{active.ID, "cron", nil},
		{active.ID, "manual", nil},
		{paused.ID, "cron", errTaskInactive},
		{paused.ID, "retry", errTaskInactive},
		{paused.ID, "manual", nil},              // Run now works on a paused task
		{paused.ID, "webhook", errTaskInactive}, // external triggers are refused on a paused task when they arrive
		{paused.ID, "file_change", errTaskInactive},
		{paused.ID, "plugin", errTaskInactive},
		{paused.ID, "button", nil}, // pressed by the owner, like Run now
		{active.ID, "webhook", nil},
		{paused.ID, "dry_run", nil},
		{gone.ID, "cron", errTaskDeleted},
		{gone.ID, "manual", errTaskDeleted},
		{gone.ID, "webhook", errTaskDeleted},
		{gone.ID, "button", errTaskDeleted},
		{gone.ID, "dry_run", errTaskDeleted},
		{gone.ID, "optimization", errTaskDeleted},
		{gone.ID, "workflow", errTaskDeleted}, // the workflow run then ends canceled
		{paused.ID, "workflow", nil},          // a paused task's workflow run goes on
		{active.ID, "workflow", nil},
		{"task_never_existed", "manual", errTaskDeleted},
	}
	for _, c := range cases {
		if got := a.taskStartRefusal(ctx, c.task, c.trigger); got != c.want {
			t.Errorf("%s/%s: %v, want %v", c.task, c.trigger, got, c.want)
		}
	}
	// deleted is handled as inactive everywhere (no retry, no breaker strike)
	if !errors.Is(errTaskDeleted, errTaskInactive) || errors.Is(errTaskInactive, errTaskDeleted) {
		t.Fatal("errTaskDeleted must be an errTaskInactive, not the reverse")
	}
	if retryableStartErr(errTaskDeleted) {
		t.Fatal("a deleted task's run must not be retried")
	}
	if a.taskStillRunnable(ctx, gone.ID, "manual") || !a.taskStillRunnable(ctx, paused.ID, "manual") {
		t.Fatal("taskStillRunnable disagrees with taskStartRefusal")
	}
}
