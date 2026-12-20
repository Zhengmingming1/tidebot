package app

import (
	"context"
	"testing"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/cost"
	"github.com/Zhengmingming1/tidebot/internal/runner"
	"github.com/Zhengmingming1/tidebot/internal/workflow"
)

func schedHeldCount(a *App) int {
	a.sgate.mu.Lock()
	defer a.sgate.mu.Unlock()
	return len(a.sgate.deferred)
}

func storedSchedHolds(t *testing.T, a *App) map[string]storedSchedHold {
	m := map[string]storedSchedHold{}
	a.loadJSONSetting(context.Background(), setSchedDeferred, &m)
	return m
}

func taskRuns(t *testing.T, a *App, taskID string) []string {
	runs, _ := a.Store.ListRuns(context.Background(), taskID, 20)
	var out []string
	for _, r := range runs {
		st, msg, started := runRow(a, r.ID)
		out = append(out, r.TriggerKind+" "+st+" "+msg+" started="+map[bool]string{true: "y", false: "n"}[started])
	}
	return out
}

func countTaskRuns(a *App, taskID, status string) int {
	runs, _ := a.Store.ListRuns(context.Background(), taskID, 50)
	n := 0
	for _, r := range runs {
		if r.Status == status {
			n++
		}
	}
	return n
}

// A scheduled run queued behind a busy slot, while "pause all" began meanwhile,
// is held at its slot instead of running, then runs once schedules resume.
func TestQueuedCronHeldBySchedulePauseRunsOnResume(t *testing.T) {
	t.Setenv("TIDEBOT_MOCK_STEPS", "4")
	t.Setenv("TIDEBOT_MOCK_STEP_SLEEP", "0.3")
	a := newTestApp(t)
	a.Runner = runner.New(a.Store, a.Log, 1)
	ctx := context.Background()
	running, task, done := queueBehind(t, a)
	if _, err := a.SetSchedPause(ctx, true, "manual"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.StopRun(ctx, running); err != nil {
		t.Fatal(err)
	}
	waitClosed(t, done)
	runs, _ := a.Store.ListRuns(ctx, task.ID, 5)
	if len(runs) != 1 {
		t.Fatalf("runs: %v", taskRuns(t, a, task.ID))
	}
	if st, msg, started := runRow(a, runs[0].ID); st != "skipped" || msg != "skipped: schedules held: schedules paused" || started {
		t.Fatalf("queued cron run during pause all: %s %q started=%v; runs %v", st, msg, started, taskRuns(t, a, task.ID))
	}
	if schedHeldCount(a) != 1 || len(storedSchedHolds(t, a)) != 1 {
		t.Fatalf("held=%d stored=%d, want 1/1", schedHeldCount(a), len(storedSchedHolds(t, a)))
	}
	if p := a.Policy.Get(ctx, task.ID); p.ConsecutiveFailures != 0 {
		t.Fatalf("breaker counted the hold: %d", p.ConsecutiveFailures)
	}
	time.Sleep(300 * time.Millisecond)
	if n := countTaskRuns(a, task.ID, "succeeded"); n != 0 {
		t.Fatalf("ran while paused: %d", n)
	}
	if _, err := a.SetSchedPause(ctx, false, ""); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 10*time.Second, func() bool { return countTaskRuns(a, task.ID, "succeeded") == 1 })
	time.Sleep(300 * time.Millisecond)
	if n := countTaskRuns(a, task.ID, "succeeded"); n != 1 || schedHeldCount(a) != 0 || len(storedSchedHolds(t, a)) != 0 {
		t.Fatalf("after resume: succeeded=%d held=%d stored=%d runs=%v", n, schedHeldCount(a), len(storedSchedHolds(t, a)), taskRuns(t, a, task.ID))
	}
}

// Same for quiet hours: held during the window, runs once it is turned off.
func TestQueuedCronHeldByQuietHoursRunsAfter(t *testing.T) {
	t.Setenv("TIDEBOT_MOCK_STEPS", "4")
	t.Setenv("TIDEBOT_MOCK_STEP_SLEEP", "0.3")
	a := newTestApp(t)
	a.Runner = runner.New(a.Store, a.Log, 1)
	ctx := context.Background()
	running, task, done := queueBehind(t, a)
	if _, err := a.SetQuiet(ctx, quietWindowCovering(time.Now(), a.Loc())); err != nil {
		t.Fatal(err)
	}
	if _, err := a.StopRun(ctx, running); err != nil {
		t.Fatal(err)
	}
	waitClosed(t, done)
	runs, _ := a.Store.ListRuns(ctx, task.ID, 5)
	if len(runs) != 1 {
		t.Fatalf("runs: %v", taskRuns(t, a, task.ID))
	}
	if st, msg, started := runRow(a, runs[0].ID); st != "skipped" || msg != "skipped: schedules held: quiet hours" || started {
		t.Fatalf("queued cron run during quiet hours: %s %q started=%v", st, msg, started)
	}
	q := quietWindowCovering(time.Now(), a.Loc())
	q.On = false
	if _, err := a.SetQuiet(ctx, q); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 10*time.Second, func() bool { return countTaskRuns(a, task.ID, "succeeded") == 1 })
	if schedHeldCount(a) != 0 {
		t.Fatalf("held after quiet hours: %d", schedHeldCount(a))
	}
}

// A manual run queued meanwhile is not held by "pause all".
func TestQueuedManualRunNotHeldBySchedulePause(t *testing.T) {
	t.Setenv("TIDEBOT_MOCK_STEPS", "4")
	t.Setenv("TIDEBOT_MOCK_STEP_SLEEP", "0.3")
	a := newTestApp(t)
	a.Runner = runner.New(a.Store, a.Log, 1)
	ctx := context.Background()
	running, task, done := queueBehind(t, a)
	manual, err := a.startTaskAsync(task.ID, "production")
	if err != nil || manual == "" {
		t.Fatalf("manual: %q %v", manual, err)
	}
	if _, err := a.SetSchedPause(ctx, true, "manual"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.StopRun(ctx, running); err != nil {
		t.Fatal(err)
	}
	waitClosed(t, done)
	waitFor(t, 10*time.Second, func() bool { st, _, _ := runRow(a, manual); return st != "queued" && st != "running" })
	if st, msg, _ := runRow(a, manual); st != "succeeded" {
		t.Fatalf("manual run during pause all: %s %q", st, msg)
	}
}

// Held, then the task succeeds by hand during the pause: no catch-up.
func TestSchedHoldDroppedByManualSuccess(t *testing.T) {
	t.Setenv("TIDEBOT_MOCK_STEPS", "4")
	t.Setenv("TIDEBOT_MOCK_STEP_SLEEP", "0.3")
	a := newTestApp(t)
	a.Runner = runner.New(a.Store, a.Log, 1)
	ctx := context.Background()
	running, task, done := queueBehind(t, a)
	if _, err := a.SetSchedPause(ctx, true, "manual"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.StopRun(ctx, running); err != nil {
		t.Fatal(err)
	}
	waitClosed(t, done)
	if schedHeldCount(a) != 1 {
		t.Fatalf("held=%d", schedHeldCount(a))
	}
	t.Setenv("TIDEBOT_MOCK_STEPS", "1")
	t.Setenv("TIDEBOT_MOCK_STEP_SLEEP", "0")
	manual, err := a.startTaskAsync(task.ID, "production")
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, 10*time.Second, func() bool { st, _, _ := runRow(a, manual); return st == "succeeded" })
	waitFor(t, 5*time.Second, func() bool { return schedHeldCount(a) == 0 })
	if _, err := a.SetSchedPause(ctx, false, ""); err != nil {
		t.Fatal(err)
	}
	time.Sleep(500 * time.Millisecond)
	if n := countTaskRuns(a, task.ID, "succeeded"); n != 1 {
		t.Fatalf("succeeded runs=%d, want 1 (the manual one); %v", n, taskRuns(t, a, task.ID))
	}
}

// Held runs survive a restart: restored, and caught up when the gate is over.
func TestSchedHoldRestoredAfterRestart(t *testing.T) {
	a := newTestApp(t)
	ctx := context.Background()
	task, err := a.EnsureTask(ctx, "held", "go", "", "", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.SetSchedPause(ctx, true, "manual"); err != nil {
		t.Fatal(err)
	}
	a.deferForSchedGate(ctx, task.ID, time.Now(), false)
	if len(storedSchedHolds(t, a)) != 1 {
		t.Fatal("not stored")
	}
	a.stopSchedHoldWatch()
	a.sgate.mu.Lock()
	a.sgate.deferred = nil
	a.sgate.closed = false
	a.sgate.mu.Unlock()
	a.restoreSchedDeferred(ctx)
	if schedHeldCount(a) != 1 {
		t.Fatalf("restored=%d", schedHeldCount(a))
	}
	time.Sleep(200 * time.Millisecond)
	if n := countTaskRuns(a, task.ID, "succeeded"); n != 0 {
		t.Fatalf("ran while paused after restore: %d", n)
	}
	if _, err := a.SetSchedPause(ctx, false, ""); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 10*time.Second, func() bool { return countTaskRuns(a, task.ID, "succeeded") == 1 })
}

// Missed-runs "skip": a held run is not caught up once the pause ends.
func TestSchedHoldSkipPolicyNotCaughtUp(t *testing.T) {
	a := newTestApp(t)
	ctx := context.Background()
	task, err := a.EnsureTask(ctx, "skip", "go", "", "", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p := a.Policy.Get(ctx, task.ID)
	p.Catchup = "skip"
	if err := a.Policy.Put(ctx, p); err != nil {
		t.Fatal(err)
	}
	if _, err := a.SetSchedPause(ctx, true, "manual"); err != nil {
		t.Fatal(err)
	}
	a.deferForSchedGate(ctx, task.ID, time.Now(), false)
	if _, err := a.SetSchedPause(ctx, false, ""); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 5*time.Second, func() bool { return schedHeldCount(a) == 0 })
	time.Sleep(300 * time.Millisecond)
	if runs, _ := a.Store.ListRuns(ctx, task.ID, 5); len(runs) != 0 {
		t.Fatalf("skip policy caught up: %v", taskRuns(t, a, task.ID))
	}
}

// A scheduled workflow task whose entry node queued for a slot, while "pause all"
// began meanwhile: held at its slot, the workflow ends canceled (not failed), and
// it runs once schedules resume.
func TestSchedPauseHoldsQueuedScheduledWorkflow(t *testing.T) {
	t.Setenv("TIDEBOT_MOCK_STEPS", "4")
	t.Setenv("TIDEBOT_MOCK_STEP_SLEEP", "0.3")
	a := newTestApp(t)
	fakeHome(t)
	a.retryScale = 0.0001
	a.Runner = runner.New(a.Store, a.Log, 1)
	ctx := context.Background()
	running, blockerDone := blockOneSlot(t, a)
	tv := workflowTask(t, a, "queued wf pause")
	ch := a.Events.Subscribe(64)
	cronDone := make(chan struct{})
	go func() {
		defer close(cronDone)
		a.runWithPolicy(ctx, tv.Task, "cron", cost.BucketProduction, 0)
	}()
	entry := waitQueuedNode(t, a, tv.Task.ID)
	if _, err := a.SetSchedPause(ctx, true, "manual"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.StopRun(ctx, running); err != nil {
		t.Fatal(err)
	}
	waitClosed(t, blockerDone)
	waitClosed(t, cronDone)
	if st, msg, started := runRow(a, entry); st != "skipped" || started || msg != "skipped: schedules held: schedules paused" {
		t.Fatalf("queued entry node: %s %q started=%v; wf %v", st, msg, started, workflowStatuses(t, a, tv.Task.ID))
	}
	wfs := workflowStatuses(t, a, tv.Task.ID)
	if len(wfs) != 1 || wfs[0][0] != "canceled" || wfs[0][1] != workflow.ErrSchedHeld.Error() {
		t.Fatalf("workflow runs %v, want one canceled %q", wfs, workflow.ErrSchedHeld)
	}
	if schedHeldCount(a) != 1 {
		t.Fatalf("held=%d, want 1", schedHeldCount(a))
	}
	if tk, _ := a.Store.GetTask(ctx, tv.Task.ID); tk.Status != "active" || a.Policy.Get(ctx, tv.Task.ID).ConsecutiveFailures != 0 {
		t.Fatalf("held workflow struck: %s %d", tk.Status, a.Policy.Get(ctx, tv.Task.ID).ConsecutiveFailures)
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
	t.Logf("workflow runs: %v", workflowStatuses(t, a, tv.Task.ID))
}
