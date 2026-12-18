package app

import (
	"context"
	"testing"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/cost"
	"github.com/Zhengmingming1/tidebot/internal/runner"
)

// A webhook / file-change / plugin trigger is refused while its task is paused.
// One accepted while the task was active and then queued behind busy slots used
// to start anyway when its turn came after the task was paused meanwhile: a full
// run, and its cost, of a task the owner had paused for outside events. Now it is
// skipped at its slot ("skipped: task paused"), like a scheduled run. Run now on
// the paused task still goes.
func TestQueuedExternalTriggerOfPausedTaskSkipped(t *testing.T) {
	t.Setenv("TIDEBOT_MOCK_STEPS", "4")
	t.Setenv("TIDEBOT_MOCK_STEP_SLEEP", "0.3")
	a := newTestApp(t)
	a.Runner = runner.New(a.Store, a.Log, 1)
	ctx := context.Background()
	running, task, cronDone := queueBehind(t, a)

	hookDone := make(chan struct{})
	go func() {
		_ = a.runTaskTrigger(ctx, task, "webhook", cost.BucketProduction)
		close(hookDone)
	}()
	waitFor(t, 5*time.Second, func() bool { runs, _ := a.Store.ListRuns(ctx, task.ID, 5); return len(runs) == 2 })

	if err := a.Tasks.SetStatus(ctx, task.ID, "paused", "paused in WebUI"); err != nil {
		t.Fatal(err)
	}
	manual, err := a.startTaskAsync(task.ID, cost.BucketProduction)
	if err != nil || manual == "" {
		t.Fatalf("manual on paused task: %q %v", manual, err)
	}
	if _, err := a.StopRun(ctx, running); err != nil {
		t.Fatal(err)
	}
	waitClosed(t, cronDone)
	waitClosed(t, hookDone)
	waitFor(t, 10*time.Second, func() bool { st, _, _ := runRow(a, manual); return st != "queued" && st != "running" })

	runs, _ := a.Store.ListRuns(ctx, task.ID, 10)
	seen := map[string]bool{}
	for _, r := range runs {
		st, msg, started := runRow(a, r.ID)
		seen[r.TriggerKind] = true
		switch r.TriggerKind {
		case "webhook", "cron":
			if st != "skipped" || msg != "skipped: task paused" || started {
				t.Errorf("queued %s run: %s %q started=%v, want skipped: task paused, never started", r.TriggerKind, st, msg, started)
			}
		case "manual":
			if st != "succeeded" || !started {
				t.Errorf("Run now on the paused task: %s %q started=%v, want succeeded", st, msg, started)
			}
		}
	}
	if !seen["webhook"] || !seen["manual"] || !seen["cron"] {
		t.Fatalf("runs: %v", seen)
	}
	if p := a.Policy.Get(ctx, task.ID); p.ConsecutiveFailures != 0 {
		t.Fatalf("breaker counted the skip: %d", p.ConsecutiveFailures)
	}
}

// Paused while queued, resumed before its turn: the trigger still runs.
func TestQueuedExternalTriggerRunsWhenResumed(t *testing.T) {
	t.Setenv("TIDEBOT_MOCK_STEPS", "4")
	t.Setenv("TIDEBOT_MOCK_STEP_SLEEP", "0.3")
	a := newTestApp(t)
	a.Runner = runner.New(a.Store, a.Log, 1)
	ctx := context.Background()
	running, task, cronDone := queueBehind(t, a)
	hookDone := make(chan struct{})
	go func() {
		_ = a.runTaskTrigger(ctx, task, "file_change", cost.BucketProduction)
		close(hookDone)
	}()
	waitFor(t, 5*time.Second, func() bool { runs, _ := a.Store.ListRuns(ctx, task.ID, 5); return len(runs) == 2 })
	if err := a.Tasks.SetStatus(ctx, task.ID, "paused", "paused"); err != nil {
		t.Fatal(err)
	}
	if err := a.Tasks.SetStatus(ctx, task.ID, "active", "resumed"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.StopRun(ctx, running); err != nil {
		t.Fatal(err)
	}
	waitClosed(t, cronDone)
	waitClosed(t, hookDone)
	runs, _ := a.Store.ListRuns(ctx, task.ID, 10)
	for _, r := range runs {
		if r.TriggerKind == "file_change" {
			if st, msg, _ := runRow(a, r.ID); st != "succeeded" {
				t.Fatalf("file_change trigger after resume: %s %q", st, msg)
			}
			return
		}
	}
	t.Fatal("no file_change run")
}
