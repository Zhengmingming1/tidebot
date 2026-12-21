package app

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/cost"
	"github.com/Zhengmingming1/tidebot/internal/workflow"
)

// holdBeforeSlot blocks the next run of taskID (any trigger when trigger is "")
// after it was prepared and before it asks the runner for a slot, and returns a
// channel closed once it is held and a func that lets it go on.
func holdBeforeSlot(t *testing.T, taskID, trigger string) (held <-chan struct{}, release func()) {
	t.Helper()
	heldCh := make(chan struct{})
	rel := make(chan struct{})
	var once sync.Once
	beforeRunOnceHook = func(id, trig string) {
		if id != taskID || (trigger != "" && trig != trigger) {
			return
		}
		once.Do(func() {
			beforeRunOnceHook = nil
			close(heldCh)
			<-rel
		})
	}
	var relOnce sync.Once
	release = func() { relOnce.Do(func() { close(rel) }) }
	t.Cleanup(func() {
		beforeRunOnceHook = nil
		release()
	})
	return heldCh, release
}

func waitHeld(t *testing.T, held <-chan struct{}) {
	t.Helper()
	select {
	case <-held:
	case <-time.After(10 * time.Second):
		t.Fatal("run never reached the slot request")
	}
}

// A scheduled run dispatched while schedules ran, which finds a free slot at
// once (never queued), used to skip BeforeStart: if "pause all" began while it
// was being prepared, it ran (and spent) in full. Now it is held at its slot
// like a queued one and runs once schedules resume.
func TestUnqueuedCronHeldBySchedulePauseRunsOnResume(t *testing.T) {
	a := newTestApp(t)
	ctx := context.Background()
	task, err := a.EnsureTask(ctx, "unqueued", "go", "", "", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	held, release := holdBeforeSlot(t, task.ID, "cron")
	done := make(chan struct{})
	go func() {
		defer close(done)
		a.runWithPolicy(ctx, task, "cron", cost.BucketProduction, 0)
	}()
	waitHeld(t, held)
	if _, err := a.SetSchedPause(ctx, true, "manual"); err != nil {
		t.Fatal(err)
	}
	release()
	waitClosed(t, done)
	runs, _ := a.Store.ListRuns(ctx, task.ID, 5)
	if len(runs) != 1 {
		t.Fatalf("runs: %v", taskRuns(t, a, task.ID))
	}
	if st, msg, started := runRow(a, runs[0].ID); st != "skipped" || msg != "skipped: schedules held: schedules paused" || started {
		t.Fatalf("unqueued cron run during pause all: %s %q started=%v", st, msg, started)
	}
	if schedHeldCount(a) != 1 {
		t.Fatalf("held=%d, want 1", schedHeldCount(a))
	}
	if p := a.Policy.Get(ctx, task.ID); p.ConsecutiveFailures != 0 {
		t.Fatalf("breaker counted the hold: %d", p.ConsecutiveFailures)
	}
	if _, err := a.SetSchedPause(ctx, false, ""); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 10*time.Second, func() bool { return countTaskRuns(a, task.ID, "succeeded") == 1 })
	time.Sleep(300 * time.Millisecond)
	if n := countTaskRuns(a, task.ID, "succeeded"); n != 1 || schedHeldCount(a) != 0 {
		t.Fatalf("after resume: succeeded=%d held=%d runs=%v", n, schedHeldCount(a), taskRuns(t, a, task.ID))
	}
}

// Same for quiet hours.
func TestUnqueuedCronHeldByQuietHoursRunsAfter(t *testing.T) {
	a := newTestApp(t)
	ctx := context.Background()
	task, err := a.EnsureTask(ctx, "unqueued quiet", "go", "", "", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	held, release := holdBeforeSlot(t, task.ID, "cron")
	done := make(chan struct{})
	go func() {
		defer close(done)
		a.runWithPolicy(ctx, task, "cron", cost.BucketProduction, 0)
	}()
	waitHeld(t, held)
	if _, err := a.SetQuiet(ctx, quietWindowCovering(time.Now(), a.Loc())); err != nil {
		t.Fatal(err)
	}
	release()
	waitClosed(t, done)
	runs, _ := a.Store.ListRuns(ctx, task.ID, 5)
	if len(runs) != 1 {
		t.Fatalf("runs: %v", taskRuns(t, a, task.ID))
	}
	if st, msg, started := runRow(a, runs[0].ID); st != "skipped" || msg != "skipped: schedules held: quiet hours" || started {
		t.Fatalf("unqueued cron run during quiet hours: %s %q started=%v", st, msg, started)
	}
	if schedHeldCount(a) != 1 {
		t.Fatalf("held=%d, want 1", schedHeldCount(a))
	}
	q := quietWindowCovering(time.Now(), a.Loc())
	q.On = false
	if _, err := a.SetQuiet(ctx, q); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 10*time.Second, func() bool { return countTaskRuns(a, task.ID, "succeeded") == 1 })
}

// A run of a task deleted (or a scheduled / outside run of a task paused) while
// it was being prepared, with a free slot, used to start anyway.
func TestUnqueuedRunOfDeletedOrPausedTaskSkipped(t *testing.T) {
	for _, tc := range []struct {
		name, trigger, status, want string
	}{
		{"deleted cron", "cron", "archived", "skipped: task deleted"},
		{"deleted manual", "manual", "archived", "skipped: task deleted"},
		{"paused cron", "cron", "paused", "skipped: task paused"},
		{"paused webhook", "webhook", "paused", "skipped: task paused"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := newTestApp(t)
			ctx := context.Background()
			task, err := a.EnsureTask(ctx, "gone", "go", "", "", t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			held, release := holdBeforeSlot(t, task.ID, tc.trigger)
			done := make(chan struct{})
			go func() {
				defer close(done)
				if tc.trigger == "cron" {
					a.runWithPolicy(ctx, task, tc.trigger, cost.BucketProduction, 0)
				} else {
					_ = a.runTaskTrigger(ctx, task, tc.trigger, cost.BucketProduction)
				}
			}()
			waitHeld(t, held)
			if err := a.Tasks.SetStatus(ctx, task.ID, tc.status, "in WebUI"); err != nil {
				t.Fatal(err)
			}
			release()
			waitClosed(t, done)
			runs, _ := a.Store.ListRuns(ctx, task.ID, 5)
			if len(runs) != 1 {
				t.Fatalf("runs: %v", taskRuns(t, a, task.ID))
			}
			if st, msg, started := runRow(a, runs[0].ID); st != "skipped" || msg != tc.want || started {
				t.Fatalf("%s: %s %q started=%v", tc.name, st, msg, started)
			}
			if p := a.Policy.Get(ctx, task.ID); p.ConsecutiveFailures != 0 {
				t.Fatalf("breaker counted the skip: %d", p.ConsecutiveFailures)
			}
			time.Sleep(300 * time.Millisecond)
			if runs, _ := a.Store.ListRuns(ctx, task.ID, 5); len(runs) != 1 {
				t.Fatalf("a retry started: %v", taskRuns(t, a, task.ID))
			}
		})
	}
}

// Runs the owner starts by hand on a paused task still go, also when "pause all"
// is on; a manual run is not a scheduled one.
func TestUnqueuedManualRunNotHeldByPause(t *testing.T) {
	a := newTestApp(t)
	ctx := context.Background()
	task, err := a.EnsureTask(ctx, "manual", "go", "", "", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	held, release := holdBeforeSlot(t, task.ID, "manual")
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = a.runTaskTrigger(ctx, task, "manual", cost.BucketProduction)
	}()
	waitHeld(t, held)
	if err := a.Tasks.SetStatus(ctx, task.ID, "paused", "in WebUI"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.SetSchedPause(ctx, true, "manual"); err != nil {
		t.Fatal(err)
	}
	release()
	waitClosed(t, done)
	runs, _ := a.Store.ListRuns(ctx, task.ID, 5)
	if len(runs) != 1 {
		t.Fatalf("runs: %v", taskRuns(t, a, task.ID))
	}
	if st, msg, _ := runRow(a, runs[0].ID); st != "succeeded" {
		t.Fatalf("manual run: %s %q", st, msg)
	}
}

// A scheduled workflow task whose entry node found a free slot at once, while
// "pause all" began while it was prepared: held, the workflow ends canceled,
// and it runs once schedules resume.
func TestSchedPauseHoldsUnqueuedScheduledWorkflow(t *testing.T) {
	a := newTestApp(t)
	fakeHome(t)
	a.retryScale = 0.0001
	ctx := context.Background()
	tv := workflowTask(t, a, "unqueued wf pause")
	held, release := holdBeforeSlot(t, tv.Task.ID, "workflow")
	ch := a.Events.Subscribe(64)
	done := make(chan struct{})
	go func() {
		defer close(done)
		a.runWithPolicy(ctx, tv.Task, "cron", cost.BucketProduction, 0)
	}()
	waitHeld(t, held)
	if _, err := a.SetSchedPause(ctx, true, "manual"); err != nil {
		t.Fatal(err)
	}
	release()
	waitClosed(t, done)
	runs, _ := a.Store.ListRuns(ctx, tv.Task.ID, 5)
	if len(runs) != 1 {
		t.Fatalf("node runs: %v", taskRuns(t, a, tv.Task.ID))
	}
	if st, msg, started := runRow(a, runs[0].ID); st != "skipped" || started || msg != "skipped: schedules held: schedules paused" {
		t.Fatalf("unqueued entry node: %s %q started=%v; wf %v", st, msg, started, workflowStatuses(t, a, tv.Task.ID))
	}
	wfs := workflowStatuses(t, a, tv.Task.ID)
	if len(wfs) != 1 || wfs[0][0] != "canceled" || wfs[0][1] != workflow.ErrSchedHeld.Error() {
		t.Fatalf("workflow runs %v, want one canceled %q", wfs, workflow.ErrSchedHeld)
	}
	if schedHeldCount(a) != 1 {
		t.Fatalf("held=%d, want 1", schedHeldCount(a))
	}
	for _, e := range drainRunEvents(ch, 300*time.Millisecond) {
		if e.TaskID == tv.Task.ID {
			t.Fatalf("held workflow task notified: %+v", e)
		}
	}
	if _, err := a.SetSchedPause(ctx, false, ""); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 15*time.Second, func() bool {
		w := workflowStatuses(t, a, tv.Task.ID)
		return len(w) == 2 && w[1][0] == "succeeded"
	})
}
