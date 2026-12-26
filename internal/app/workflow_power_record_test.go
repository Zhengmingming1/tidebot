package app

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/power"
	"github.com/Zhengmingming1/tidebot/internal/workflow"
)

// A scheduled workflow task run held back to save battery before the workflow
// started leaves the same canceled workflow run as a hold found later, when the
// entry node got its slot: the task's history shows why the slot did not run.
// Before, nothing was recorded. Nothing starts, no node run, no notice.
func TestPowerHeldWorkflowBeforeStartIsRecorded(t *testing.T) {
	a := newTestApp(t)
	fakeHome(t)
	ctx := context.Background()
	var mu sync.Mutex
	st := power.State{Known: true, HasBattery: true, OnBattery: true, Percent: 15}
	fakePower(a, &st, &mu)
	tv := workflowTask(t, a, "wf recorded")
	ch := a.Events.Subscribe(64)

	a.runWithPolicy(ctx, tv.Task, "cron", "production", 0)

	var rid, startedAt string
	if err := a.DB.QueryRow(`SELECT id, started_at FROM workflow_runs WHERE task_id=?`, tv.Task.ID).Scan(&rid, &startedAt); err != nil {
		t.Fatalf("held workflow run not recorded: %v", err)
	}
	if startedAt != "" {
		t.Fatalf("held record has started_at %q", startedAt)
	}
	r, err := a.Workflows.GetRun(ctx, rid)
	if err != nil {
		t.Fatal(err)
	}
	if r.Status != "canceled" || r.Error != workflow.ErrPowerSaving.Error() || r.FinishedAt == "" {
		t.Fatalf("held record: %s %q finished %q", r.Status, r.Error, r.FinishedAt)
	}
	if r.TaskID != tv.Task.ID || len(r.Nodes) == 0 {
		t.Fatalf("held record task %q nodes %d", r.TaskID, len(r.Nodes))
	}
	for _, n := range r.Nodes {
		if n.Status != "canceled" || n.Error != "held back to save battery before this node started" || n.ChildRunID != "" {
			t.Fatalf("node %s: %+v", n.NodeID, n)
		}
	}
	var runs int
	_ = a.DB.QueryRow(`SELECT COUNT(*) FROM runs WHERE task_id=?`, tv.Task.ID).Scan(&runs)
	if runs != 0 {
		t.Fatalf("node runs of the held workflow: %d", runs)
	}
	if a.PowerWaiting() != 1 {
		t.Fatalf("waiting %d, want 1", a.PowerWaiting())
	}
	for _, e := range drainRunEvents(ch, 300*time.Millisecond) {
		if e.TaskID == tv.Task.ID {
			t.Fatalf("held workflow task notified: %+v", e)
		}
	}

	// Power back: caught up once, the held record stays as history.
	mu.Lock()
	st.OnBattery = false
	mu.Unlock()
	if left := a.powerTick(ctx, time.Now()); left != 0 {
		t.Fatalf("plugged left %d", left)
	}
	waitWorkflowRuns(t, a, tv.Task.ID, 1, 2)
}
