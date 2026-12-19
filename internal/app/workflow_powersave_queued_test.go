package app

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/cost"
	"github.com/Zhengmingming1/tidebot/internal/power"
	"github.com/Zhengmingming1/tidebot/internal/runner"
	"github.com/Zhengmingming1/tidebot/internal/workflow"
)

// blockOneSlot starts a long manual run that holds the only slot and returns its
// run id and a channel closed when it ends.
func blockOneSlot(t *testing.T, a *App) (string, chan struct{}) {
	t.Helper()
	ctx := context.Background()
	long, err := a.EnsureTask(ctx, "long", "take your time", "", "", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		a.runWithPolicy(ctx, long, "manual", cost.BucketProduction, 0)
	}()
	var running string
	waitFor(t, 10*time.Second, func() bool {
		runs, _ := a.Store.ListRuns(ctx, long.ID, 1)
		if len(runs) == 1 && runs[0].Status == "running" {
			running = runs[0].ID
		}
		return running != ""
	})
	return running, done
}

func waitQueuedNode(t *testing.T, a *App, taskID string) string {
	t.Helper()
	var id string
	waitFor(t, 20*time.Second, func() bool {
		_ = a.DB.QueryRow(`SELECT id FROM runs WHERE task_id=? AND trigger_kind='workflow' AND status='queued'`, taskID).Scan(&id)
		return id != ""
	})
	return id
}

func workflowStatuses(t *testing.T, a *App, taskID string) [][2]string {
	t.Helper()
	rows, err := a.DB.Query(`SELECT status, COALESCE(error,'') FROM workflow_runs WHERE task_id=? ORDER BY created_at`, taskID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out [][2]string
	for rows.Next() {
		var s, e string
		if err := rows.Scan(&s, &e); err != nil {
			t.Fatal(err)
		}
		out = append(out, [2]string{s, e})
	}
	return out
}

// A scheduled workflow task whose entry node queued for a slot on mains power,
// unplugged while it waited: when its turn comes on low battery it is held back
// like a queued skill task's run. Before, the node run (trigger "workflow")
// passed the runner's power check, both nodes ran and spent on battery, and the
// task was never remembered for the catch-up.
func TestPowerSavingHoldsQueuedScheduledWorkflow(t *testing.T) {
	t.Setenv("TIDEBOT_MOCK_STEPS", "40")
	t.Setenv("TIDEBOT_MOCK_STEP_SLEEP", "0.6")
	a := newTestApp(t)
	fakeHome(t)
	a.retryScale = 0.0001
	a.Runner = runner.New(a.Store, a.Log, 1)
	ctx := context.Background()
	var mu sync.Mutex
	st := power.State{Known: true, HasBattery: true, OnBattery: false, Percent: 80}
	fakePower(a, &st, &mu)

	running, blockerDone := blockOneSlot(t, a)
	tv := workflowTask(t, a, "queued wf power")
	ch := a.Events.Subscribe(64)
	cronDone := make(chan struct{})
	go func() {
		defer close(cronDone)
		a.runWithPolicy(ctx, tv.Task, "cron", cost.BucketProduction, 0)
	}()
	entry := waitQueuedNode(t, a, tv.Task.ID)

	mu.Lock()
	st.OnBattery, st.Percent = true, 15
	mu.Unlock()
	time.Sleep(16 * time.Second) // past the 15 s power reading cache
	if _, err := a.StopRun(ctx, running); err != nil {
		t.Fatal(err)
	}
	waitClosed(t, blockerDone)
	waitClosed(t, cronDone)

	if st, msg, started := runRow(a, entry); st != "skipped" || started || msg != "skipped: power saving: low 15" {
		t.Fatalf("queued entry node: %s %q started=%v, want skipped, not started", st, msg, started)
	}
	var started int
	_ = a.DB.QueryRow(`SELECT COUNT(*) FROM runs WHERE task_id=? AND started_at IS NOT NULL`, tv.Task.ID).Scan(&started)
	if started != 0 {
		t.Fatalf("node runs started on battery: %d, want 0", started)
	}
	wfs := workflowStatuses(t, a, tv.Task.ID)
	if len(wfs) != 1 || wfs[0][0] != "canceled" || wfs[0][1] != workflow.ErrPowerSaving.Error() {
		t.Fatalf("workflow runs %v, want one canceled %q", wfs, workflow.ErrPowerSaving)
	}
	var rid string
	_ = a.DB.QueryRow(`SELECT id FROM workflow_runs WHERE task_id=?`, tv.Task.ID).Scan(&rid)
	r, err := a.Workflows.GetRun(ctx, rid)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range r.Nodes {
		if n.NodeID == "b" && (n.Status != "canceled" || n.Error != "held back to save battery before this node started" || n.ChildRunID != "") {
			t.Fatalf("node b: %+v", n)
		}
	}
	if a.PowerWaiting() != 1 {
		t.Fatalf("waiting %d, want 1", a.PowerWaiting())
	}
	if tk, _ := a.Store.GetTask(ctx, tv.Task.ID); tk.Status != "active" || a.Policy.Get(ctx, tv.Task.ID).ConsecutiveFailures != 0 {
		t.Fatalf("held workflow struck: %s %d", tk.Status, a.Policy.Get(ctx, tv.Task.ID).ConsecutiveFailures)
	}
	for _, e := range drainRunEvents(ch, 300*time.Millisecond) {
		if e.TaskID == tv.Task.ID {
			t.Fatalf("held workflow task notified: %+v", e)
		}
	}

	// Plugged in again: caught up exactly once.
	t.Setenv("TIDEBOT_MOCK_STEPS", "1")
	t.Setenv("TIDEBOT_MOCK_STEP_SLEEP", "0.01")
	mu.Lock()
	st.OnBattery = false
	mu.Unlock()
	if left := a.powerTick(ctx, time.Now()); left != 0 {
		t.Fatalf("plugged left %d", left)
	}
	waitFor(t, 20*time.Second, func() bool {
		w := workflowStatuses(t, a, tv.Task.ID)
		return len(w) >= 2 && w[len(w)-1][0] != "running"
	})
	time.Sleep(300 * time.Millisecond)
	if n := countWorkflowRuns(t, a, tv.Task.ID); n != 2 {
		t.Fatalf("workflow runs after catch-up %d, want 2 (held + caught up)", n)
	}
}

// Still on mains power when its turn comes: the queued scheduled workflow runs.
// A manual workflow run queued while the laptop is unplugged runs too.
func TestQueuedWorkflowRunsOnMainsOrByHand(t *testing.T) {
	t.Setenv("TIDEBOT_MOCK_STEPS", "20")
	t.Setenv("TIDEBOT_MOCK_STEP_SLEEP", "0.1")
	a := newTestApp(t)
	fakeHome(t)
	a.retryScale = 0.0001
	a.Runner = runner.New(a.Store, a.Log, 1)
	ctx := context.Background()
	var mu sync.Mutex
	st := power.State{Known: true, HasBattery: true, OnBattery: false, Percent: 80}
	fakePower(a, &st, &mu)

	running, blockerDone := blockOneSlot(t, a)
	cron := workflowTask(t, a, "queued wf mains")
	d1 := make(chan struct{})
	go func() {
		defer close(d1)
		a.runWithPolicy(ctx, cron.Task, "cron", cost.BucketProduction, 0)
	}()
	waitQueuedNode(t, a, cron.Task.ID)
	t.Setenv("TIDEBOT_MOCK_STEPS", "1")
	t.Setenv("TIDEBOT_MOCK_STEP_SLEEP", "0.01")
	if _, err := a.StopRun(ctx, running); err != nil {
		t.Fatal(err)
	}
	waitClosed(t, blockerDone)
	waitClosed(t, d1)
	if wfs := workflowStatuses(t, a, cron.Task.ID); len(wfs) != 1 || wfs[0][0] != "succeeded" {
		t.Fatalf("queued cron workflow on mains: %v, want succeeded", wfs)
	}

	// By hand on low battery.
	t.Setenv("TIDEBOT_MOCK_STEPS", "20")
	t.Setenv("TIDEBOT_MOCK_STEP_SLEEP", "0.1")
	running, blockerDone = blockOneSlot(t, a)
	mu.Lock()
	st.OnBattery, st.Percent = true, 10
	mu.Unlock()
	man := workflowTask(t, a, "queued wf manual")
	var manErr error
	d2 := make(chan struct{})
	go func() {
		defer close(d2)
		manErr = a.runTaskTrigger(ctx, man.Task, "manual", cost.BucketProduction)
	}()
	waitQueuedNode(t, a, man.Task.ID)
	t.Setenv("TIDEBOT_MOCK_STEPS", "1")
	t.Setenv("TIDEBOT_MOCK_STEP_SLEEP", "0.01")
	if _, err := a.StopRun(ctx, running); err != nil {
		t.Fatal(err)
	}
	waitClosed(t, blockerDone)
	waitClosed(t, d2)
	if manErr != nil {
		t.Fatalf("manual workflow on battery: %v", manErr)
	}
	if wfs := workflowStatuses(t, a, man.Task.ID); len(wfs) != 1 || wfs[0][0] != "succeeded" {
		t.Fatalf("queued manual workflow on battery: %v, want succeeded", wfs)
	}
	if a.PowerWaiting() != 0 {
		t.Fatalf("waiting %d, want 0", a.PowerWaiting())
	}
}

// A scheduled workflow already running (node a started on mains) when the laptop
// is unplugged finishes its later nodes, as a skill run already going does.
func TestPowerSavingLetsStartedWorkflowFinish(t *testing.T) {
	t.Setenv("TIDEBOT_MOCK_STEPS", "15")
	t.Setenv("TIDEBOT_MOCK_STEP_SLEEP", "0.08")
	a := newTestApp(t)
	fakeHome(t)
	ctx := context.Background()
	var mu sync.Mutex
	st := power.State{Known: true, HasBattery: true, OnBattery: false, Percent: 80}
	fakePower(a, &st, &mu)

	tv := workflowTask(t, a, "wf unplugged mid-run")
	done := make(chan struct{})
	go func() {
		defer close(done)
		a.runWithPolicy(ctx, tv.Task, "cron", cost.BucketProduction, 0)
	}()
	var rid string
	// The node's child_run_id is linked when its run row is created, before the
	// run has its slot and passes the power check; only the child run's
	// started_at says node a really started. Waiting for the link alone
	// sometimes unplugged before that check, and the workflow was then held
	// back as not started yet ("workflow stopped: power saving").
	waitFor(t, 20*time.Second, func() bool {
		_ = a.DB.QueryRow(`SELECT n.workflow_run_id FROM workflow_run_nodes n JOIN workflow_runs r ON r.id=n.workflow_run_id
			JOIN runs c ON c.id=n.child_run_id
			WHERE r.task_id=? AND n.node_id='a' AND c.started_at IS NOT NULL`, tv.Task.ID).Scan(&rid)
		return rid != ""
	})
	mu.Lock()
	st.OnBattery, st.Percent = true, 10
	mu.Unlock()
	a.power.mu.Lock()
	a.power.at = time.Time{} // drop the cached mains reading
	a.power.mu.Unlock()
	waitClosed(t, done)
	r, err := a.Workflows.GetRun(ctx, rid)
	if err != nil {
		t.Fatal(err)
	}
	if r.Status != "succeeded" {
		t.Fatalf("workflow unplugged mid-run: %s %q, want succeeded", r.Status, r.Error)
	}
	for _, n := range r.Nodes {
		if n.Status != "succeeded" {
			t.Fatalf("node %s: %+v, want succeeded", n.NodeID, n)
		}
	}
	if a.PowerWaiting() != 0 {
		t.Fatalf("waiting %d, want 0", a.PowerWaiting())
	}
}
