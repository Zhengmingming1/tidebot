package app

import (
	"context"
	"testing"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/cost"
	"github.com/Zhengmingming1/tidebot/internal/runner"
	"github.com/Zhengmingming1/tidebot/internal/workflow"
)

// A workflow task deleted while its run is going starts no further node: the node
// already running finishes, the next is canceled as "task deleted before this node
// started", and the run ends canceled with workflow.ErrTaskDeleted. Before, node b
// started after the deletion and ran (and spent) in full. Not the task's failure: no
// notice, no breaker strike, no retry.
func TestDeletedWorkflowTaskStartsNoFurtherNode(t *testing.T) {
	t.Setenv("TIDEBOT_MOCK_STEPS", "20")
	t.Setenv("TIDEBOT_MOCK_STEP_SLEEP", "0.1")
	a := newTestApp(t)
	fakeHome(t)
	a.retryScale = 0.0001
	ctx := context.Background()
	tv := workflowTask(t, a, "Gone mid-run")
	ch := a.Events.Subscribe(64)
	done := make(chan struct{})
	go func() {
		defer close(done)
		a.runWithPolicy(ctx, tv.Task, "cron", "production", 0)
	}()
	var rid string
	waitFor(t, 20*time.Second, func() bool {
		// child_run_id is linked before the node run gets its slot and passes the
		// start checks; wait until it has really started (started_at)
		_ = a.DB.QueryRow(`SELECT n.workflow_run_id FROM workflow_run_nodes n JOIN workflow_runs r ON r.id=n.workflow_run_id
			JOIN runs c ON c.id=n.child_run_id
			WHERE r.task_id=? AND n.node_id='a' AND n.status='running' AND c.started_at IS NOT NULL`, tv.Task.ID).Scan(&rid)
		return rid != ""
	})
	if err := a.Tasks.SetStatus(ctx, tv.Task.ID, "archived", "deleted in WebUI"); err != nil {
		t.Fatal(err)
	}
	waitClosed(t, done)

	r, err := a.Workflows.GetRun(ctx, rid)
	if err != nil {
		t.Fatal(err)
	}
	if r.Status != "canceled" || r.Error != workflow.ErrTaskDeleted.Error() {
		t.Fatalf("run: %s %q, want canceled %q", r.Status, r.Error, workflow.ErrTaskDeleted)
	}
	got := map[string]workflow.NodeRun{}
	for _, n := range r.Nodes {
		got[n.NodeID] = n
	}
	if got["a"].Status != "succeeded" {
		t.Fatalf("node a (running when deleted) should finish: %+v", got["a"])
	}
	if b := got["b"]; b.Status != "canceled" || b.Error != "task deleted before this node started" || b.ChildRunID != "" {
		t.Fatalf("node b started after the task was deleted: %+v", b)
	}
	var runs, wfRuns, failures int
	_ = a.DB.QueryRow(`SELECT COUNT(*) FROM runs WHERE task_id=?`, tv.Task.ID).Scan(&runs)
	_ = a.DB.QueryRow(`SELECT COUNT(*) FROM workflow_runs WHERE task_id=?`, tv.Task.ID).Scan(&wfRuns)
	_ = a.DB.QueryRow(`SELECT COALESCE((SELECT consecutive_failures FROM task_policies WHERE task_id=?),0)`, tv.Task.ID).Scan(&failures)
	if runs != 1 || wfRuns != 1 || failures != 0 {
		t.Fatalf("%d node runs (want 1), %d workflow runs (want 1, no retry), %d breaker strikes", runs, wfRuns, failures)
	}
	for _, e := range drainRunEvents(ch, 300*time.Millisecond) {
		t.Fatalf("deleted task notified: %+v", e)
	}
}

// A node run of a deleted workflow task that waited for a run slot is skipped at
// its slot ("skipped: task deleted"), not retried, and the run ends canceled, not
// failed. Before, workflow node runs were exempt from the check and started.
func TestDeletedWorkflowTaskQueuedNodeSkipped(t *testing.T) {
	t.Setenv("TIDEBOT_MOCK_STEPS", "40")
	t.Setenv("TIDEBOT_MOCK_STEP_SLEEP", "0.25")
	a := newTestApp(t)
	fakeHome(t)
	a.retryScale = 0.0001
	a.Runner = runner.New(a.Store, a.Log, 1)
	ctx := context.Background()
	long, err := a.EnsureTask(ctx, "long", "take your time", "", "", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	blockerDone := make(chan struct{})
	go func() {
		defer close(blockerDone)
		a.runWithPolicy(ctx, long, "cron", cost.BucketProduction, 0)
	}()
	var running string
	waitFor(t, 10*time.Second, func() bool {
		runs, _ := a.Store.ListRuns(ctx, long.ID, 1)
		if len(runs) == 1 && runs[0].Status == "running" {
			running = runs[0].ID
		}
		return running != ""
	})
	tv := workflowTask(t, a, "Queued node")
	ch := a.Events.Subscribe(64)
	done := make(chan struct{})
	go func() {
		defer close(done)
		err = a.runTaskTriggerOn(ctx, tv.Task, "manual", "", nil)
	}()
	var child string
	waitFor(t, 20*time.Second, func() bool {
		_ = a.DB.QueryRow(`SELECT id FROM runs WHERE task_id=? AND trigger_kind='workflow' AND status='queued'`, tv.Task.ID).Scan(&child)
		return child != ""
	})
	if e := a.Tasks.SetStatus(ctx, tv.Task.ID, "archived", "deleted in WebUI"); e != nil {
		t.Fatal(e)
	}
	if _, e := a.StopRun(ctx, running); e != nil {
		t.Fatal(e)
	}
	waitClosed(t, blockerDone)
	waitClosed(t, done)
	if err == nil {
		t.Fatal("deleted workflow task run reported success")
	}
	st, msg, started := runRow(a, child)
	if st != "skipped" || msg != "skipped: task deleted" || started {
		t.Fatalf("queued node run: %s %q started=%v", st, msg, started)
	}
	var runs int
	_ = a.DB.QueryRow(`SELECT COUNT(*) FROM runs WHERE task_id=?`, tv.Task.ID).Scan(&runs)
	if runs != 1 {
		t.Fatalf("%d node runs, want 1 (a node retry started?)", runs)
	}
	var status, werr string
	_ = a.DB.QueryRow(`SELECT status,error FROM workflow_runs WHERE task_id=?`, tv.Task.ID).Scan(&status, &werr)
	if status != "canceled" || werr != workflow.ErrTaskDeleted.Error() {
		t.Fatalf("workflow run: %s %q", status, werr)
	}
	for _, e := range drainRunEvents(ch, 300*time.Millisecond) {
		if e.TaskID == tv.Task.ID {
			t.Fatalf("deleted task notified: %+v", e)
		}
	}
}
