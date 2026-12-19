package app

import (
	"context"
	"testing"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/cost"
)

const ledgerPendingMsg = "cost ledger persistence failed for run_x: database is locked"

func nodeRunCounts(a *App, taskID string) map[string]int {
	out := map[string]int{}
	rows, _ := a.DB.Query("SELECT status FROM runs WHERE task_id=?", taskID)
	defer rows.Close()
	for rows.Next() {
		var s string
		_ = rows.Scan(&s)
		out[s]++
	}
	return out
}

func logEvents(t *testing.T, ch <-chan Event) {
	t.Helper()
	for len(ch) > 0 {
		e := <-ch
		t.Logf("event %s %s", e.Kind, e.Detail)
	}
}

// While a finished run's cost waits to be written to the ledger, new runs are
// refused ("accounting unavailable"). A scheduled single-skill task waits it out
// and runs then (TestScheduledTaskWaitsForPendingLedger). A scheduled workflow
// task whose entry node meets it must do the same: not fail, not notify, not
// count toward the breaker, and run once the ledger is written. Before, the
// entry node failed with "accounting unavailable", the workflow ended failed,
// run_failed went out and the breaker counted a strike.
func TestAccountingPendingWorkflowTaskWaits(t *testing.T) {
	a := newTestApp(t)
	fakeHome(t)
	a.retryScale = 0.0001
	shortPolicyPoll(t)
	ctx := context.Background()
	tv := workflowTask(t, a, "daily wf ledger")
	ch := a.Events.Subscribe(64)
	msg := ledgerPendingMsg
	a.accountingFailure.Store(&msg)

	done := make(chan struct{})
	go func() { a.runWithPolicy(ctx, tv.Task, "cron", cost.BucketProduction, 0); close(done) }()
	waitFor(t, 10*time.Second, func() bool { return len(workflowStatuses(t, a, tv.Task.ID)) == 1 })
	time.Sleep(200 * time.Millisecond)
	got := workflowStatuses(t, a, tv.Task.ID)
	if len(got) != 1 || got[0][0] != "canceled" || got[0][1] != "workflow stopped: accounting pending" {
		t.Errorf("while pending: workflow runs = %+v, want one canceled / workflow stopped: accounting pending", got)
	}
	if fails := a.Policy.Get(ctx, tv.Task.ID).ConsecutiveFailures; fails != 0 {
		t.Errorf("while pending: breaker strikes = %d", fails)
	}
	select {
	case <-done:
		t.Errorf("scheduled workflow task ended while accounting was pending instead of waiting")
	default:
	}

	a.accountingFailure.Store(nil)
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("workflow task never went after the ledger was written")
	}
	var ok, bad int
	_ = a.DB.QueryRow("SELECT COUNT(*) FROM workflow_runs WHERE task_id=? AND status='succeeded'", tv.Task.ID).Scan(&ok)
	_ = a.DB.QueryRow("SELECT COUNT(*) FROM workflow_runs WHERE task_id=? AND status='failed'", tv.Task.ID).Scan(&bad)
	tk, _ := a.Store.GetTask(ctx, tv.Task.ID)
	if ok != 1 || bad != 0 || tk.Status != "active" || a.Policy.Get(ctx, tv.Task.ID).ConsecutiveFailures != 0 {
		t.Errorf("after: succeeded=%d failed=%d status=%s fails=%d; workflows=%+v nodes=%v", ok, bad, tk.Status, a.Policy.Get(ctx, tv.Task.ID).ConsecutiveFailures, workflowStatuses(t, a, tv.Task.ID), nodeRunCounts(a, tv.Task.ID))
	}
	if failed, tripped := countEvents(ch); failed != 0 || tripped != 0 {
		t.Errorf("events: run_failed=%d breaker=%d", failed, tripped)
	}
}

// Later firings while the scheduled workflow task waits for the ledger are
// absorbed, as for a single-skill task: one wait ends in one run.
func TestAccountingPendingWorkflowAbsorbsFirings(t *testing.T) {
	a := newTestApp(t)
	fakeHome(t)
	a.retryScale = 0.0001
	shortPolicyPoll(t)
	ctx := context.Background()
	tv := workflowTask(t, a, "skip wf ledger")
	msg := ledgerPendingMsg
	a.accountingFailure.Store(&msg)

	// Firing 1 starts; firing 2 arrives right away (may race before markPolicyWaiting).
	first := make(chan struct{})
	go func() { a.runWithPolicy(ctx, tv.Task, "cron", cost.BucketProduction, 0); close(first) }()
	second := make(chan struct{})
	go func() { a.runWithPolicy(ctx, tv.Task, "cron", cost.BucketProduction, 0); close(second) }()

	// Wait until the waiting run has actually entered PolicyWaitAccountingPending,
	// then send 3 more firings while accounting is still pending (dropped immediately).
	waitFor(t, 10*time.Second, func() bool { return a.PolicyWait(tv.Task.ID) == PolicyWaitAccountingPending })
	extra := make(chan struct{}, 3)
	for i := 0; i < 3; i++ {
		go func() { a.runWithPolicy(ctx, tv.Task, "cron", cost.BucketProduction, 0); extra <- struct{}{} }()
	}
	for i := 0; i < 3; i++ {
		select {
		case <-extra:
		case <-time.After(10 * time.Second):
			t.Fatal("extra firing blocked while task was already waiting")
		}
	}

	a.accountingFailure.Store(nil)
	waitClosed(t, first)
	waitClosed(t, second)
	var ok int
	_ = a.DB.QueryRow("SELECT COUNT(*) FROM workflow_runs WHERE task_id=? AND status='succeeded'", tv.Task.ID).Scan(&ok)
	if ok != 1 {
		t.Errorf("5 firings while accounting was pending: succeeded=%d, want 1; workflows=%+v", ok, workflowStatuses(t, a, tv.Task.ID))
	}
}

// If accounting becomes pending between step A and step B, step A keeps its
// result, step B does not start, and the workflow ends canceled: no failure, no
// run_failed, no breaker strike, and step A is not run again.
func TestAccountingPendingStopsWorkflowMidRun(t *testing.T) {
	t.Setenv("TIDEBOT_MOCK_STEPS", "15")
	t.Setenv("TIDEBOT_MOCK_STEP_SLEEP", "0.2")
	a := newTestApp(t)
	fakeHome(t)
	a.retryScale = 0.0001
	shortPolicyPoll(t)
	ctx := context.Background()
	tv := workflowTask(t, a, "mid wf ledger")
	ch := a.Events.Subscribe(64)
	msg := ledgerPendingMsg

	done := make(chan struct{})
	go func() { a.runWithPolicy(ctx, tv.Task, "cron", cost.BucketProduction, 0); close(done) }()
	waitFor(t, 10*time.Second, func() bool {
		var n int
		_ = a.DB.QueryRow("SELECT COUNT(*) FROM runs WHERE task_id=? AND status='running'", tv.Task.ID).Scan(&n)
		return n == 1
	})
	a.accountingFailure.Store(&msg)
	waitFor(t, 15*time.Second, func() bool {
		var n int
		_ = a.DB.QueryRow("SELECT COUNT(*) FROM workflow_runs WHERE task_id=? AND status NOT IN ('queued','running')", tv.Task.ID).Scan(&n)
		return n >= 1
	})
	a.accountingFailure.Store(nil)
	waitClosed(t, done)
	time.Sleep(500 * time.Millisecond)

	got := workflowStatuses(t, a, tv.Task.ID)
	if len(got) != 1 || got[0][0] != "canceled" || got[0][1] != "workflow stopped: accounting pending" {
		t.Errorf("workflow runs = %+v", got)
	}
	nodes := nodeRunCounts(a, tv.Task.ID)
	if nodes["succeeded"] != 1 || len(nodes) != 1 {
		t.Errorf("node runs = %v, want one succeeded", nodes)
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
	if failed, tripped := countEvents(ch); failed != 0 || tripped != 0 {
		t.Errorf("events: run_failed=%d breaker=%d", failed, tripped)
	}
}
