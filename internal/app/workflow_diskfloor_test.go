package app

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/Zhengmingming1/tidebot/internal/cost"
	"github.com/Zhengmingming1/tidebot/internal/diskspace"
)

// Under the minimum free disk space a workflow task's run must not fail, retry,
// emit run_failed or trip the circuit breaker — matching single-skill tasks
// (TestDiskFloorSkipsRuns). Before, diskStartCheck skipped the entry node, the
// workflow ended "failed", emitted run_failed and tripped the breaker after 3
// runs, leaving the task paused even after space was freed.
func TestDiskFloorSkipsWorkflowTask(t *testing.T) {
	t.Setenv("TIDEBOT_MOCK_STEPS", "1")
	t.Setenv("TIDEBOT_MOCK_STEP_SLEEP", "0")
	a := newTestApp(t)
	fakeHome(t)
	a.retryScale = 0.0001
	ctx := context.Background()
	tv := workflowTask(t, a, "daily wf disk")

	free, total := uint64(300<<20), 64*gib // under the 500 MB default
	fakeDisk(a, &free, &total)
	ch := a.Events.Subscribe(64)

	for i := 0; i < 4; i++ { // more than the breaker's 3
		a.runWithPolicy(ctx, tv.Task, "cron", cost.BucketProduction, 0)
	}

	got := workflowStatuses(t, a, tv.Task.ID)
	if len(got) != 4 {
		t.Fatalf("workflow runs = %d, want 4: %+v", len(got), got)
	}
	for i, row := range got {
		if row[0] != "canceled" || row[1] != "workflow stopped: disk full" {
			t.Errorf("workflow run %d = %+v, want canceled / workflow stopped: disk full", i, row)
		}
	}

	var skipped int
	var msg string
	_ = a.DB.QueryRow("SELECT COUNT(*), COALESCE(MAX(error_message),'') FROM runs WHERE task_id=? AND status='skipped' AND started_at IS NULL", tv.Task.ID).Scan(&skipped, &msg)
	if skipped != 4 || msg != "skipped: disk full: 314572800/524288000" {
		t.Errorf("skipped node runs = %d %q", skipped, msg)
	}
	var other int
	_ = a.DB.QueryRow("SELECT COUNT(*) FROM runs WHERE task_id=? AND status<>'skipped'", tv.Task.ID).Scan(&other)
	tk, _ := a.Store.GetTask(ctx, tv.Task.ID)
	if other != 0 || tk.Status != "active" || a.Policy.Get(ctx, tv.Task.ID).ConsecutiveFailures != 0 {
		t.Errorf("retried or struck: other=%d status=%s fails=%d", other, tk.Status, a.Policy.Get(ctx, tv.Task.ID).ConsecutiveFailures)
	}
	low, failed, tripped := 0, 0, 0
	for len(ch) > 0 {
		switch e := <-ch; e.Kind {
		case EventDiskLow:
			low++
		case EventRunFailed:
			failed++
		case EventBreakerTripped:
			tripped++
		}
	}
	if low != 1 || failed != 0 || tripped != 0 {
		t.Errorf("events: disk_low=%d run_failed=%d breaker=%d", low, failed, tripped)
	}
	if d := a.lastDisk(); d == nil || d.Free != free {
		t.Errorf("cached disk not refreshed: %+v", d)
	}

	// Space freed: the next run starts and both workflow steps succeed.
	free = 2 * gib
	a.runWithPolicy(ctx, tv.Task, "cron", cost.BucketProduction, 0)
	var succeededWF int
	_ = a.DB.QueryRow("SELECT COUNT(*) FROM workflow_runs WHERE task_id=? AND status='succeeded'", tv.Task.ID).Scan(&succeededWF)
	var succeededNodes int
	_ = a.DB.QueryRow("SELECT COUNT(*) FROM runs WHERE task_id=? AND status='succeeded'", tv.Task.ID).Scan(&succeededNodes)
	if succeededWF != 1 || succeededNodes != 2 {
		t.Errorf("after freeing space: wf=%d nodes=%d", succeededWF, succeededNodes)
	}
}

// If the disk fills up between step A and step B of a workflow task, step A's
// completed result is kept, step B is skipped without launching, and the
// workflow ends canceled (no run_failed notice, no breaker strike).
func TestDiskFloorStopsWorkflowMidRun(t *testing.T) {
	t.Setenv("TIDEBOT_MOCK_STEPS", "1")
	t.Setenv("TIDEBOT_MOCK_STEP_SLEEP", "0")
	a := newTestApp(t)
	fakeHome(t)
	a.retryScale = 0.0001
	ctx := context.Background()
	tv := workflowTask(t, a, "mid wf disk")

	var calls atomic.Int32
	a.disk.measure = func(string) (diskspace.Info, error) {
		if calls.Add(1) == 1 {
			return diskspace.Info{Free: 2 * gib, Total: 64 * gib}, nil
		}
		return diskspace.Info{Free: 300 << 20, Total: 64 * gib}, nil
	}
	ch := a.Events.Subscribe(64)

	a.runWithPolicy(ctx, tv.Task, "cron", cost.BucketProduction, 0)

	got := workflowStatuses(t, a, tv.Task.ID)
	if len(got) != 1 || got[0][0] != "canceled" || got[0][1] != "workflow stopped: disk full" {
		t.Errorf("workflow runs = %+v", got)
	}
	var succeeded, skipped int
	_ = a.DB.QueryRow("SELECT COUNT(*) FROM runs WHERE task_id=? AND status='succeeded'", tv.Task.ID).Scan(&succeeded)
	_ = a.DB.QueryRow("SELECT COUNT(*) FROM runs WHERE task_id=? AND status='skipped' AND started_at IS NULL", tv.Task.ID).Scan(&skipped)
	if succeeded != 1 || skipped != 1 {
		t.Errorf("node runs: succeeded=%d skipped=%d, want 1/1", succeeded, skipped)
	}
	tk, _ := a.Store.GetTask(ctx, tv.Task.ID)
	if tk.Status != "active" || a.Policy.Get(ctx, tv.Task.ID).ConsecutiveFailures != 0 {
		t.Errorf("task paused or struck: status=%s fails=%d", tk.Status, a.Policy.Get(ctx, tv.Task.ID).ConsecutiveFailures)
	}
	var rid string
	_ = a.DB.QueryRow("SELECT id FROM workflow_runs WHERE task_id=?", tv.Task.ID).Scan(&rid)
	r, err := a.Workflows.GetRun(ctx, rid)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Nodes) != 2 || r.Nodes[0].Status != "succeeded" || r.Nodes[1].Status != "canceled" {
		t.Errorf("workflow nodes: %+v", r.Nodes)
	}
	low, failed, tripped := 0, 0, 0
	for len(ch) > 0 {
		switch e := <-ch; e.Kind {
		case EventDiskLow:
			low++
		case EventRunFailed:
			failed++
		case EventBreakerTripped:
			tripped++
		}
	}
	if low != 1 || failed != 0 || tripped != 0 {
		t.Errorf("events: disk_low=%d run_failed=%d breaker=%d", low, failed, tripped)
	}
}
