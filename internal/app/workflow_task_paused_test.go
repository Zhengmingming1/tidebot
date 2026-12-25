package app

import (
	"context"
	"testing"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/cost"
	"github.com/Zhengmingming1/tidebot/internal/runner"
	"github.com/Zhengmingming1/tidebot/internal/workflow"
)

// A workflow task triggered by cron or an external trigger (webhook, file_change,
// plugin) whose entry node is still queued for a slot when the task is paused
// must not start when its turn comes: entry node is skipped ("skipped: task paused"),
// downstream nodes never start ("task paused before this node started"), the
// workflow run ends canceled with workflow.ErrTaskPaused, with 0 retries, 0
// breaker strikes and 0 notices. Manual ("Run now") on the paused workflow task
// still runs.
func TestPausedWorkflowTaskQueuedTriggerSkipped(t *testing.T) {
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

	tv := workflowTask(t, a, "Paused queued WF")
	ch := a.Events.Subscribe(64)

	cronDone := make(chan struct{})
	go func() {
		defer close(cronDone)
		a.runWithPolicy(ctx, tv.Task, "cron", cost.BucketProduction, 0)
	}()
	var hookErr error
	hookDone := make(chan struct{})
	go func() {
		defer close(hookDone)
		hookErr = a.runTaskTrigger(ctx, tv.Task, "webhook", cost.BucketProduction)
	}()

	// Wait until both entry nodes are queued behind the long run.
	var queuedIDs []string
	waitFor(t, 20*time.Second, func() bool {
		rows, qerr := a.DB.QueryContext(ctx, `SELECT id FROM runs WHERE task_id=? AND trigger_kind='workflow' AND status='queued' ORDER BY created_at`, tv.Task.ID)
		if qerr != nil {
			return false
		}
		defer rows.Close()
		var ids []string
		for rows.Next() {
			var id string
			if rows.Scan(&id) == nil {
				ids = append(ids, id)
			}
		}
		if len(ids) == 2 {
			queuedIDs = ids
			return true
		}
		return false
	})

	// Pause the workflow task before either entry node gets a slot.
	if err := a.Tasks.SetStatus(ctx, tv.Task.ID, "paused", "paused in WebUI"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.StopRun(ctx, running); err != nil {
		t.Fatal(err)
	}
	waitClosed(t, blockerDone)
	waitClosed(t, cronDone)
	waitClosed(t, hookDone)

	if hookErr == nil {
		t.Fatal("queued webhook workflow run of paused task reported success")
	}
	for _, cid := range queuedIDs {
		st, msg, started := runRow(a, cid)
		if st != "skipped" || msg != "skipped: task paused" || started {
			t.Fatalf("queued entry node %s: status=%s msg=%q started=%v, want skipped / 'skipped: task paused' / false", cid, st, msg, started)
		}
	}

	rows, err := a.DB.QueryContext(ctx, `SELECT id, status, error FROM workflow_runs WHERE task_id=?`, tv.Task.ID)
	if err != nil {
		t.Fatal(err)
	}
	type wfRow struct{ id, status, err string }
	var wfs []wfRow
	for rows.Next() {
		var row wfRow
		if err := rows.Scan(&row.id, &row.status, &row.err); err != nil {
			t.Fatal(err)
		}
		wfs = append(wfs, row)
	}
	rows.Close()
	if len(wfs) != 2 {
		t.Fatalf("workflow_runs count = %d, want 2", len(wfs))
	}
	for _, row := range wfs {
		if row.status != "canceled" || row.err != workflow.ErrTaskPaused.Error() {
			t.Fatalf("workflow run %s: %s %q, want canceled %q", row.id, row.status, row.err, workflow.ErrTaskPaused)
		}
		r, err := a.Workflows.GetRun(ctx, row.id)
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]workflow.NodeRun{}
		for _, n := range r.Nodes {
			got[n.NodeID] = n
		}
		if b := got["b"]; b.Status != "canceled" || b.Error != "task paused before this node started" || b.ChildRunID != "" {
			t.Fatalf("workflow %s node b: %+v", row.id, b)
		}
	}

	var totalRuns, failures int
	_ = a.DB.QueryRow(`SELECT COUNT(*) FROM runs WHERE task_id=?`, tv.Task.ID).Scan(&totalRuns)
	_ = a.DB.QueryRow(`SELECT COALESCE((SELECT consecutive_failures FROM task_policies WHERE task_id=?),0)`, tv.Task.ID).Scan(&failures)
	if totalRuns != 2 || failures != 0 {
		t.Fatalf("runs=%d (want 2), breaker strikes=%d (want 0)", totalRuns, failures)
	}
	for _, e := range drainRunEvents(ch, 300*time.Millisecond) {
		if e.TaskID == tv.Task.ID {
			t.Fatalf("paused workflow task notified: %+v", e)
		}
	}

	// Manual ("Run now") on the paused workflow task still runs and succeeds.
	t.Setenv("TIDEBOT_MOCK_STEPS", "1")
	t.Setenv("TIDEBOT_MOCK_STEP_SLEEP", "0.01")
	if err := a.runTaskTrigger(ctx, tv.Task, "manual", cost.BucketProduction); err != nil {
		t.Fatalf("manual run on paused workflow task failed: %v", err)
	}
}

// A workflow task paused while its externally triggered entry node is queued, then
// resumed before a slot frees, runs normally when its turn comes.
func TestPausedWorkflowTaskResumedWhileQueuedRuns(t *testing.T) {
	t.Setenv("TIDEBOT_MOCK_STEPS", "15")
	t.Setenv("TIDEBOT_MOCK_STEP_SLEEP", "0.1")
	a := newTestApp(t)
	fakeHome(t)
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

	tv := workflowTask(t, a, "Paused then resumed WF")
	var hookErr error
	hookDone := make(chan struct{})
	go func() {
		defer close(hookDone)
		hookErr = a.runTaskTrigger(ctx, tv.Task, "file_change", cost.BucketProduction)
	}()
	var child string
	waitFor(t, 20*time.Second, func() bool {
		_ = a.DB.QueryRow(`SELECT id FROM runs WHERE task_id=? AND trigger_kind='workflow' AND status='queued'`, tv.Task.ID).Scan(&child)
		return child != ""
	})

	if err := a.Tasks.SetStatus(ctx, tv.Task.ID, "paused", "brief pause"); err != nil {
		t.Fatal(err)
	}
	if err := a.Tasks.SetStatus(ctx, tv.Task.ID, "active", "resumed"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TIDEBOT_MOCK_STEPS", "1")
	t.Setenv("TIDEBOT_MOCK_STEP_SLEEP", "0.01")
	if _, err := a.StopRun(ctx, running); err != nil {
		t.Fatal(err)
	}
	waitClosed(t, blockerDone)
	waitClosed(t, hookDone)
	if hookErr != nil {
		t.Fatalf("resumed workflow task failed: %v", hookErr)
	}
}

// Pausing a workflow task AFTER it has already started (node a is running) lets
// the in-flight workflow finish all of its remaining steps.
func TestPausedWorkflowTaskMidRunFinishes(t *testing.T) {
	t.Setenv("TIDEBOT_MOCK_STEPS", "15")
	t.Setenv("TIDEBOT_MOCK_STEP_SLEEP", "0.08")
	a := newTestApp(t)
	fakeHome(t)
	ctx := context.Background()

	tv := workflowTask(t, a, "Paused mid-run WF")
	done := make(chan struct{})
	go func() {
		defer close(done)
		a.runWithPolicy(ctx, tv.Task, "cron", cost.BucketProduction, 0)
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
	if err := a.Tasks.SetStatus(ctx, tv.Task.ID, "paused", "paused mid-run"); err != nil {
		t.Fatal(err)
	}
	waitClosed(t, done)

	r, err := a.Workflows.GetRun(ctx, rid)
	if err != nil {
		t.Fatal(err)
	}
	if r.Status != "succeeded" {
		t.Fatalf("in-flight workflow run after pause: %s %q, want succeeded", r.Status, r.Error)
	}
	for _, n := range r.Nodes {
		if n.Status != "succeeded" {
			t.Fatalf("node %s: %+v, want succeeded", n.NodeID, n)
		}
	}
}
