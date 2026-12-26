package app

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/power"
)

func countWorkflowRuns(t *testing.T, a *App, taskID string) int {
	t.Helper()
	var n int
	if err := a.DB.QueryRow(`SELECT COUNT(*) FROM workflow_runs WHERE task_id=?`, taskID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// waitWorkflowRuns waits until the task has done succeeded workflow runs and
// checks it has n workflow runs in all (held-back ones leave a canceled record).
func waitWorkflowRuns(t *testing.T, a *App, taskID string, done, n int) {
	t.Helper()
	waitFor(t, 20*time.Second, func() bool {
		var got int
		_ = a.DB.QueryRow(`SELECT COUNT(*) FROM workflow_runs WHERE task_id=? AND status='succeeded'`, taskID).Scan(&got)
		return got >= done
	})
	if got := countWorkflowRuns(t, a, taskID); got != n {
		t.Fatalf("task %s: %d workflow runs, want %d", taskID, got, n)
	}
}

// A scheduled run of a workflow task on battery is held back to save power like a
// skill task's, and runs once when power is back. Before, the workflow started at
// once: its node runs are triggered "workflow", which the runner's power check
// (cron, retry only) let through, so both nodes ran and spent on battery and the
// task was never remembered for the catch-up.
func TestPowerSavingHoldsScheduledWorkflowRuns(t *testing.T) {
	a := newTestApp(t)
	fakeHome(t)
	a.retryScale = 0.0001
	ctx := context.Background()
	var mu sync.Mutex
	st := power.State{Known: true, HasBattery: true, OnBattery: true, Percent: 15}
	fakePower(a, &st, &mu)
	normal := workflowTask(t, a, "wf normal")
	urgent := workflowTask(t, a, "wf urgent")
	setPrio(t, a, urgent.Task.ID, "urgent", "")
	ch := a.Events.Subscribe(64)

	for i := 0; i < 4; i++ { // more than the breaker's 3
		a.runWithPolicy(ctx, normal.Task, "cron", "production", 0)
	}
	a.runWithPolicy(ctx, normal.Task, "retry", "production", 1)
	time.Sleep(500 * time.Millisecond)
	// Each held firing leaves a canceled workflow run saying why, as a hold at
	// the entry node's slot does; none of them started.
	if n := countWorkflowRuns(t, a, normal.Task.ID); n != 5 {
		t.Fatalf("held scheduled workflow records on low battery: %d, want 5", n)
	}
	for _, st := range workflowStatuses(t, a, normal.Task.ID) {
		if st[0] != "canceled" || st[1] != "workflow stopped: power saving" {
			t.Fatalf("held scheduled workflow record %v", st)
		}
	}
	var nodes int
	_ = a.DB.QueryRow(`SELECT COUNT(*) FROM runs WHERE task_id=?`, normal.Task.ID).Scan(&nodes)
	if nodes != 0 {
		t.Fatalf("node runs of the held workflow: %d", nodes)
	}
	if a.PowerWaiting() != 1 {
		t.Fatalf("waiting %d, want 1", a.PowerWaiting())
	}
	if tk, _ := a.Store.GetTask(ctx, normal.Task.ID); tk.Status != "active" || a.Policy.Get(ctx, normal.Task.ID).ConsecutiveFailures != 0 {
		t.Fatalf("held workflow struck: %s %d", tk.Status, a.Policy.Get(ctx, normal.Task.ID).ConsecutiveFailures)
	}
	for len(ch) > 0 {
		if e := <-ch; e.Kind == EventRunFailed || e.Kind == EventBreakerTripped {
			t.Fatalf("event %s", e.Kind)
		}
	}

	// By hand: runs. Urgent: runs.
	if err := a.runTaskTrigger(ctx, normal.Task, "manual", "production"); err != nil {
		t.Fatal(err)
	}
	if n := countWorkflowRuns(t, a, normal.Task.ID); n != 6 {
		t.Fatalf("manual workflow run on battery: %d runs, want 6 (5 held + 1 manual)", n)
	}
	a.runWithPolicy(ctx, urgent.Task, "cron", "production", 0)
	if n := countWorkflowRuns(t, a, urgent.Task.ID); n != 1 {
		t.Fatalf("urgent scheduled workflow run on battery: %d, want 1", n)
	}
	// the manual success ended normal's wait
	if a.PowerWaiting() != 0 {
		t.Fatalf("waiting after the manual success %d, want 0", a.PowerWaiting())
	}

	// Held again, then plugged in: caught up once.
	a.runWithPolicy(ctx, normal.Task, "cron", "production", 0)
	if a.PowerWaiting() != 1 || countWorkflowRuns(t, a, normal.Task.ID) != 7 {
		t.Fatalf("held again: waiting %d, runs %d", a.PowerWaiting(), countWorkflowRuns(t, a, normal.Task.ID))
	}
	mu.Lock()
	st.OnBattery = false
	mu.Unlock()
	if left := a.powerTick(ctx, time.Now()); left != 0 {
		t.Fatalf("plugged left %d", left)
	}
	waitWorkflowRuns(t, a, normal.Task.ID, 2, 8)
	time.Sleep(300 * time.Millisecond)
	if n := countWorkflowRuns(t, a, normal.Task.ID); n != 8 {
		t.Fatalf("caught up more than once: %d runs, want 8 (7 held + 1 caught up)", n)
	}
}

// Power saving off: a scheduled workflow run starts on battery as before.
func TestPowerSavingOffRunsScheduledWorkflow(t *testing.T) {
	a := newTestApp(t)
	fakeHome(t)
	ctx := context.Background()
	var mu sync.Mutex
	st := power.State{Known: true, HasBattery: true, OnBattery: true, Percent: 10}
	fakePower(a, &st, &mu)
	if err := a.saveJSONSetting(ctx, setPowerMode, PowerModeOff); err != nil {
		t.Fatal(err)
	}
	tv := workflowTask(t, a, "wf off")
	a.runWithPolicy(ctx, tv.Task, "cron", "production", 0)
	if n := countWorkflowRuns(t, a, tv.Task.ID); n != 1 || a.PowerWaiting() != 0 {
		t.Fatalf("mode off: runs %d waiting %d", n, a.PowerWaiting())
	}
}
