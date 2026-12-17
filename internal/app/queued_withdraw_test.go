package app

import (
	"context"
	"testing"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/cost"
	"github.com/Zhengmingming1/tidebot/internal/runner"
)

// Deleting a task ends its runs still waiting for a slot right away, as
// "skipped: task deleted": before, they stayed "queued" on the run page (and
// ahead of other tasks' runs in the line) until the long run ahead finished,
// and were skipped only then. The run already going is left alone; the other
// task's run moves up at once; no notice, no retry, no breaker strike.
func TestDeleteTaskWithdrawsQueuedRuns(t *testing.T) {
	t.Setenv("TIDEBOT_MOCK_STEPS", "200")
	t.Setenv("TIDEBOT_MOCK_STEP_SLEEP", "0.5")
	a := newTestApp(t)
	a.Runner = runner.New(a.Store, a.Log, 1)
	ctx := context.Background()
	running, gone, done := queueBehind(t, a) // gone's cron run waits behind a ~100 s run
	manual, err := a.startTaskAsync(gone.ID, cost.BucketProduction)
	if err != nil || manual == "" {
		t.Fatalf("manual: %q %v", manual, err)
	}
	other, err := a.EnsureTask(ctx, "other", "still here", "", "", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	keeps, err := a.startTaskAsync(other.ID, cost.BucketProduction)
	if err != nil || keeps == "" {
		t.Fatalf("other: %q %v", keeps, err)
	}
	if p := a.Runner.QueuePos(keeps); p != 3 {
		t.Fatalf("other task's run is #%d in line, want 3", p)
	}
	events := a.Events.Subscribe(32)

	at := time.Now()
	if err := a.Tasks.SetStatus(ctx, gone.ID, "archived", "deleted in WebUI"); err != nil {
		t.Fatal(err)
	}
	waitClosed(t, done) // the cron run's runWithPolicy returns without a retry
	waitFor(t, 5*time.Second, func() bool { st, _, _ := runRow(a, manual); return st == "skipped" })
	took := time.Since(at)
	t.Logf("queued runs of the deleted task ended %v after the delete", took)
	if took > 3*time.Second {
		t.Fatalf("took %v: still waiting for the slot?", took)
	}
	runs, _ := a.Store.ListRuns(ctx, gone.ID, 10)
	if len(runs) != 2 {
		t.Fatalf("deleted task has %d runs, want 2", len(runs))
	}
	for _, r := range runs {
		st, msg, started := runRow(a, r.ID)
		if st != "skipped" || msg != "skipped: task deleted" || started {
			t.Fatalf("run %s (%s): %s %q started=%v", r.ID, r.TriggerKind, st, msg, started)
		}
	}
	if st, _, _ := runRow(a, running); st != "running" {
		t.Fatalf("the run already going is %s, want running", st)
	}
	if a.Runner.Withdraw(running, errTaskDeleted) {
		t.Fatal("Withdraw took a running run")
	}
	if a.Runner.Withdraw(manual, errTaskDeleted) || a.withdrawQueuedRuns(ctx, gone.ID) != 0 {
		t.Fatal("a second withdraw did something")
	}
	if p := a.Runner.QueuePos(keeps); p != 1 {
		t.Fatalf("other task's run is #%d in line, want 1", p)
	}
	if p := a.Policy.Get(ctx, gone.ID); p.ConsecutiveFailures != 0 {
		t.Fatalf("breaker counted the skip: %d", p.ConsecutiveFailures)
	}

	if _, err := a.StopRun(ctx, running); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 10*time.Second, func() bool { st, _, _ := runRow(a, keeps); return st == "running" })
	if _, err := a.StopRun(ctx, keeps); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 10*time.Second, func() bool { return a.Runner.Active() == 0 })
	for {
		select {
		case e := <-events:
			if e.TaskID == gone.ID && (e.Kind == EventRunFailed || e.Kind == EventRunFinished) {
				t.Fatalf("notice for the deleted task's skip: %+v", e)
			}
		default:
			if runs, _ := a.Store.ListRuns(ctx, gone.ID, 10); len(runs) != 2 {
				t.Fatalf("deleted task has %d runs afterwards (a retry started?)", len(runs))
			}
			return
		}
	}
}
