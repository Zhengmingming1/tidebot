package app

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/cost"
	"github.com/Zhengmingming1/tidebot/internal/pricing"
	"github.com/Zhengmingming1/tidebot/internal/runner"
	"github.com/Zhengmingming1/tidebot/internal/tasksvc"
	"github.com/Zhengmingming1/tidebot/internal/workflow"
)

// parallelWorkflowTask makes a task whose workflow has two skill nodes with no
// dependency, so both start together (MaxParallel 2).
func parallelWorkflowTask(t *testing.T, a *App, name string) tasksvc.TaskView {
	t.Helper()
	ctx := context.Background()
	sid := importTestSkill(t, a, "lead")
	b := []tasksvc.SkillBinding{{SkillID: sid, Mode: "follow", Role: "primary"}}
	w, err := a.Workflows.Save(ctx, "", 0, workflow.Definition{Name: "Par " + name, RunMode: "read", MaxParallel: 2, Nodes: []workflow.Node{
		{ID: "a", Kind: "skill", Prompt: "first", SkillBindings: b},
		{ID: "b", Kind: "skill", Prompt: "second", SkillBindings: b},
	}})
	if err != nil {
		t.Fatal(err)
	}
	tv, err := a.Tasks.Create(ctx, tasksvc.CreateInput{Name: name, WorkflowID: w.ID, WorkflowVersion: 1, Actor: "user"})
	if err != nil {
		t.Fatal(err)
	}
	return tv
}

func setGlobalDayBudget(t *testing.T, a *App, usd float64) {
	t.Helper()
	a.Cfg.DefaultProvider = "deepseek"
	a.Runner = runner.New(a.Store, a.Log, 3)
	if calculator(mustProfile(t, a, "deepseek")).Billing.Mode != pricing.ModeMetered {
		t.Skip("deepseek preset is not metered")
	}
	f := a.cachedFX()
	if err := a.Cost.UpsertBudget(context.Background(), cost.Budget{Scope: "global", Period: "day", Action: "pause_notify", WarnAtPct: 100,
		MaxUSD: sql.NullFloat64{Float64: f.Convert(usd, pricing.USD, f.Display), Valid: true}, Currency: f.Display}); err != nil {
		t.Fatal(err)
	}
}

func nodeOutcomes(t *testing.T, a *App, taskID string) map[string]string {
	t.Helper()
	rows, err := a.DB.Query(`SELECT n.node_id, n.status || ' / ' || COALESCE(r.status,'') || ' ' || COALESCE(r.error_message,'') FROM workflow_run_nodes n JOIN workflow_runs w ON w.id=n.workflow_run_id LEFT JOIN runs r ON r.id=n.child_run_id WHERE w.task_id=?`, taskID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id, s string
		_ = rows.Scan(&id, &s)
		out[id] = s
	}
	return out
}

// Two parallel nodes of one workflow run must not hold the optional daily
// budget against each other. Before, the node that started first reserved all
// that was left of the day's budget (it has no cap of its own), its sibling was
// skipped "budget blocked: … cap held by 1 running", and the workflow ended
// "canceled: workflow stopped: budget held" with nothing else running.
func TestParallelWorkflowNodesShareDailyBudget(t *testing.T) {
	t.Setenv("TIDEBOT_MOCK_STEPS", "8")
	t.Setenv("TIDEBOT_MOCK_STEP_SLEEP", "0.3")
	a := newTestApp(t)
	fakeHome(t)
	a.retryScale = 0.0001
	ctx := context.Background()
	setGlobalDayBudget(t, a, 5)
	tv := parallelWorkflowTask(t, a, "par budget")
	ch := a.Events.Subscribe(64)

	a.runWithPolicy(ctx, tv.Task, "cron", cost.BucketProduction, 0)

	got := workflowStatuses(t, a, tv.Task.ID)
	if len(got) != 1 || got[0][0] != "succeeded" {
		t.Fatalf("workflow runs = %+v, want one succeeded", got)
	}
	var ok, skipped int
	_ = a.DB.QueryRow(`SELECT COUNT(*) FROM runs WHERE task_id=? AND status='succeeded'`, tv.Task.ID).Scan(&ok)
	_ = a.DB.QueryRow(`SELECT COUNT(*) FROM runs WHERE task_id=? AND status='skipped'`, tv.Task.ID).Scan(&skipped)
	if ok != 2 || skipped != 0 {
		t.Errorf("node runs: succeeded=%d skipped=%d, want 2 / 0: %v", ok, skipped, nodeOutcomes(t, a, tv.Task.ID))
	}
	if failed, tripped := countEvents(ch); failed != 0 || tripped != 0 {
		t.Errorf("events: run_failed=%d breaker=%d", failed, tripped)
	}
	if _, n := a.Cost.Held("global", "", "", pricing.USD); n != 0 {
		t.Errorf("holds left after the run: %d", n)
	}
}

// Waiting for a sibling must not hide a hold by another run: when the sibling
// ends and another task's run still holds what is left, the node is still
// turned away as budget held and the workflow ends canceled, as before.
func TestParallelWorkflowNodeHeldByOtherRunStillCancels(t *testing.T) {
	t.Setenv("TIDEBOT_MOCK_STEPS", "40")
	t.Setenv("TIDEBOT_MOCK_STEP_SLEEP", "0.5")
	a := newTestApp(t)
	fakeHome(t)
	a.retryScale = 0.0001
	ctx := context.Background()
	running := holdGlobalBudget(t, a)
	defer a.StopRun(ctx, running)
	tv := parallelWorkflowTask(t, a, "par held")

	start := time.Now()
	a.runWithPolicy(ctx, tv.Task, "cron", cost.BucketProduction, 0)
	if took := time.Since(start); took > 10*time.Second {
		t.Errorf("held by another run took %s", took)
	}
	got := workflowStatuses(t, a, tv.Task.ID)
	if len(got) != 1 || got[0][0] != "canceled" || got[0][1] != "workflow stopped: budget held" {
		t.Fatalf("workflow runs = %+v, want canceled / workflow stopped: budget held", got)
	}
}

// Stopping the workflow while a node waits for its sibling ends the wait.
func TestParallelWorkflowNodeBudgetWaitStops(t *testing.T) {
	t.Setenv("TIDEBOT_MOCK_STEPS", "60")
	t.Setenv("TIDEBOT_MOCK_STEP_SLEEP", "0.5")
	a := newTestApp(t)
	fakeHome(t)
	a.retryScale = 0.0001
	ctx := context.Background()
	setGlobalDayBudget(t, a, 5)
	tv := parallelWorkflowTask(t, a, "par stop")

	done := make(chan struct{})
	go func() { a.runWithPolicy(ctx, tv.Task, "cron", cost.BucketProduction, 0); close(done) }()
	var rid string
	waitFor(t, 10*time.Second, func() bool {
		_ = a.DB.QueryRow(`SELECT id FROM workflow_runs WHERE task_id=? AND status='running'`, tv.Task.ID).Scan(&rid)
		var n int
		_ = a.DB.QueryRow(`SELECT COUNT(*) FROM runs WHERE task_id=? AND status='running'`, tv.Task.ID).Scan(&n)
		return rid != "" && n == 1
	})
	time.Sleep(500 * time.Millisecond) // the sibling is now waiting for the budget
	if err := a.Workflows.Stop(rid); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(15 * time.Second):
		t.Fatal("workflow did not end after stop")
	}
	got := workflowStatuses(t, a, tv.Task.ID)
	if len(got) != 1 || got[0][0] == "succeeded" || got[0][0] == "running" {
		t.Fatalf("workflow runs = %+v, want stopped", got)
	}
	t.Logf("after stop: %+v %v", got, nodeOutcomes(t, a, tv.Task.ID))
}

func heldBudgetRecords(t *testing.T, a *App) (events, notes int) {
	t.Helper()
	_ = a.DB.QueryRow(`SELECT COUNT(*) FROM budget_events WHERE kind='held'`).Scan(&events)
	_ = a.DB.QueryRow(`SELECT COUNT(*) FROM notifications WHERE event='budget_held'`).Scan(&notes)
	return events, notes
}

// A parallel node that only waits for its sibling's reservation is not a run
// skipped for budget: before, every such wait wrote a "held" budget event and a
// budget_held notification, so a workflow that succeeded still showed up as
// budget held in the budget event list.
func TestParallelWorkflowSiblingWaitLogsNoHeldEvent(t *testing.T) {
	t.Setenv("TIDEBOT_MOCK_STEPS", "8")
	t.Setenv("TIDEBOT_MOCK_STEP_SLEEP", "0.3")
	a := newTestApp(t)
	fakeHome(t)
	a.retryScale = 0.0001
	ctx := context.Background()
	setGlobalDayBudget(t, a, 5)
	tv := parallelWorkflowTask(t, a, "par quiet")

	a.runWithPolicy(ctx, tv.Task, "cron", cost.BucketProduction, 0)

	got := workflowStatuses(t, a, tv.Task.ID)
	if len(got) != 1 || got[0][0] != "succeeded" {
		t.Fatalf("workflow runs = %+v, want one succeeded: %v", got, nodeOutcomes(t, a, tv.Task.ID))
	}
	if be, nt := heldBudgetRecords(t, a); be != 0 || nt != 0 {
		t.Errorf("held records after a successful parallel workflow: budget_events=%d notifications=%d, want 0 / 0", be, nt)
	}
}

// Held by another run is still a skipped run and is logged once, as before.
func TestParallelWorkflowHeldByOtherRunLogsHeldEvent(t *testing.T) {
	t.Setenv("TIDEBOT_MOCK_STEPS", "40")
	t.Setenv("TIDEBOT_MOCK_STEP_SLEEP", "0.5")
	a := newTestApp(t)
	fakeHome(t)
	a.retryScale = 0.0001
	ctx := context.Background()
	running := holdGlobalBudget(t, a)
	defer a.StopRun(ctx, running)
	tv := parallelWorkflowTask(t, a, "par held log")

	a.runWithPolicy(ctx, tv.Task, "cron", cost.BucketProduction, 0)

	got := workflowStatuses(t, a, tv.Task.ID)
	if len(got) != 1 || got[0][0] != "canceled" || got[0][1] != "workflow stopped: budget held" {
		t.Fatalf("workflow runs = %+v, want canceled / workflow stopped: budget held", got)
	}
	if be, nt := heldBudgetRecords(t, a); be < 1 || nt != be {
		t.Errorf("held records: budget_events=%d notifications=%d, want at least 1 and equal", be, nt)
	}
}

// Stopping the workflow while a node waits for its sibling's reservation ends
// the wait as the user's stop: before, the waiting node returned "budget
// blocked: … held by …" and, had it been the workflow's outcome, would have
// been recorded as budget held.
func TestParallelWorkflowSiblingWaitStopReturnsStop(t *testing.T) {
	t.Setenv("TIDEBOT_MOCK_STEPS", "60")
	t.Setenv("TIDEBOT_MOCK_STEP_SLEEP", "0.5")
	a := newTestApp(t)
	fakeHome(t)
	a.retryScale = 0.0001
	ctx := context.Background()
	setGlobalDayBudget(t, a, 5)
	tv := parallelWorkflowTask(t, a, "par stop quiet")

	done := make(chan struct{})
	go func() { a.runWithPolicy(ctx, tv.Task, "cron", cost.BucketProduction, 0); close(done) }()
	var rid string
	waitFor(t, 10*time.Second, func() bool {
		_ = a.DB.QueryRow(`SELECT id FROM workflow_runs WHERE task_id=? AND status='running'`, tv.Task.ID).Scan(&rid)
		var n int
		_ = a.DB.QueryRow(`SELECT COUNT(*) FROM runs WHERE task_id=? AND status='running'`, tv.Task.ID).Scan(&n)
		return rid != "" && n == 1
	})
	time.Sleep(500 * time.Millisecond) // the sibling is now waiting for the budget
	if err := a.Workflows.Stop(rid); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(15 * time.Second):
		t.Fatal("workflow did not end after stop")
	}
	got := workflowStatuses(t, a, tv.Task.ID)
	if len(got) != 1 || got[0][0] != "canceled" || got[0][1] != "workflow stopped by user" {
		t.Fatalf("workflow runs = %+v, want canceled / workflow stopped by user", got)
	}
	var heldRuns int
	_ = a.DB.QueryRow(`SELECT COUNT(*) FROM runs WHERE task_id=? AND error_message LIKE '%held by%'`).Scan(&heldRuns)
	if be, nt := heldBudgetRecords(t, a); be != 0 || nt != 0 || heldRuns != 0 {
		t.Errorf("after stop: held budget_events=%d notifications=%d runs saying held=%d, want 0 / 0 / 0: %v", be, nt, heldRuns, nodeOutcomes(t, a, tv.Task.ID))
	}
}

// A sibling node waiting for another node's budget reservation must yield its
// concurrency slot instead of hogging it: with max_concurrent=2 and a
// task-scoped daily budget on the parallel workflow, an unrelated run must be
// able to acquire the second slot and finish while the workflow's first node
// is still running.
func TestParallelWorkflowSiblingWaitYieldsSlot(t *testing.T) {
	t.Setenv("TIDEBOT_MOCK_STEPS", "20")
	t.Setenv("TIDEBOT_MOCK_STEP_SLEEP", "0.2")
	a := newTestApp(t)
	fakeHome(t)
	a.retryScale = 0.0001
	ctx := context.Background()
	a.Cfg.DefaultProvider = "deepseek"
	a.Runner = runner.New(a.Store, a.Log, 2)
	if calculator(mustProfile(t, a, "deepseek")).Billing.Mode != pricing.ModeMetered {
		t.Skip("deepseek preset is not metered")
	}
	// Remove any default global budget so only the workflow task's daily budget applies.
	if _, err := a.DB.ExecContext(ctx, `DELETE FROM budgets WHERE scope='global'`); err != nil {
		t.Fatal(err)
	}
	tv := parallelWorkflowTask(t, a, "par yield slot")
	f := a.cachedFX()
	if err := a.Cost.UpsertBudget(ctx, cost.Budget{Scope: "task", ScopeID: tv.Task.ID, Period: "day", Action: "pause_notify", WarnAtPct: 100,
		MaxUSD: sql.NullFloat64{Float64: f.Convert(5, pricing.USD, f.Display), Valid: true}, Currency: f.Display}); err != nil {
		t.Fatal(err)
	}

	wfDone := make(chan struct{})
	go func() {
		a.runWithPolicy(ctx, tv.Task, "cron", cost.BucketProduction, 0)
		close(wfDone)
	}()

	// Wait until one node of the parallel workflow is running and its sibling
	// has created its run row and is waiting for the budget.
	waitFor(t, 10*time.Second, func() bool {
		var running, queued int
		_ = a.DB.QueryRow(`SELECT COUNT(*) FROM runs WHERE task_id=? AND status='running'`, tv.Task.ID).Scan(&running)
		_ = a.DB.QueryRow(`SELECT COUNT(*) FROM runs WHERE task_id=? AND status='queued'`, tv.Task.ID).Scan(&queued)
		return running == 1 && queued == 1
	})

	// Run an unrelated quick prompt (using a fast mock) on the second slot while
	// node 1 of the workflow is still running. Before yielding, node 2 hogged
	// slot 2 so this run was stuck in the queue until node 1 finished.
	t.Setenv("TIDEBOT_MOCK_STEPS", "1")
	t.Setenv("TIDEBOT_MOCK_STEP_SLEEP", "0.01")
	otherRes, err := a.RunPromptEx(ctx, runner.Options{
		Prompt: "unrelated quick run", TriggerKind: "quick", CostBucket: cost.BucketProduction, RunMode: "read",
	}, "deepseek", 0)
	if err != nil || otherRes.Status != "succeeded" {
		t.Fatalf("unrelated run while sibling waited for budget: res=%+v err=%v", otherRes, err)
	}

	// Verify node 1 was still running when the unrelated run finished (i.e. it
	// genuinely ran in parallel on the yielded slot, not after node 1 ended).
	var stillRunning int
	_ = a.DB.QueryRow(`SELECT COUNT(*) FROM runs WHERE task_id=? AND status='running'`, tv.Task.ID).Scan(&stillRunning)
	if stillRunning != 1 {
		t.Errorf("expected workflow node 1 to still be running when unrelated run finished, running=%d", stillRunning)
	}

	select {
	case <-wfDone:
	case <-time.After(30 * time.Second):
		t.Fatal("parallel workflow did not finish")
	}
	got := workflowStatuses(t, a, tv.Task.ID)
	if len(got) != 1 || got[0][0] != "succeeded" {
		t.Fatalf("workflow runs = %+v, want one succeeded: %v", got, nodeOutcomes(t, a, tv.Task.ID))
	}
	if be, nt := heldBudgetRecords(t, a); be != 0 || nt != 0 {
		t.Errorf("held records: budget_events=%d notifications=%d, want 0 / 0", be, nt)
	}
}

// When a parallel workflow's sibling node has to queue for a concurrency slot
// (waited == true) before reaching AtStart, BeforeStart must not reject it as
// "budget held" against its own sibling. Before, BeforeStart redundantly called
// admitRunRetry without sibling-wait deferral, logging a held event, skipping
// the node, and canceling the entire workflow.
func TestParallelWorkflowQueuedSiblingSharesDailyBudget(t *testing.T) {
	t.Setenv("TIDEBOT_MOCK_STEPS", "6")
	t.Setenv("TIDEBOT_MOCK_STEP_SLEEP", "0.2")
	a := newTestApp(t)
	fakeHome(t)
	a.retryScale = 0.0001
	ctx := context.Background()
	a.Cfg.DefaultProvider = "deepseek"
	a.Runner = runner.New(a.Store, a.Log, 2)
	if calculator(mustProfile(t, a, "deepseek")).Billing.Mode != pricing.ModeMetered {
		t.Skip("deepseek preset is not metered")
	}
	if _, err := a.DB.ExecContext(ctx, `DELETE FROM budgets WHERE scope='global'`); err != nil {
		t.Fatal(err)
	}
	tv := parallelWorkflowTask(t, a, "par queued sibling")
	f := a.cachedFX()
	if err := a.Cost.UpsertBudget(ctx, cost.Budget{Scope: "task", ScopeID: tv.Task.ID, Period: "day", Action: "pause_notify", WarnAtPct: 100,
		MaxUSD: sql.NullFloat64{Float64: f.Convert(5, pricing.USD, f.Display), Valid: true}, Currency: f.Display}); err != nil {
		t.Fatal(err)
	}

	// One slot is occupied by an unrelated quick run while the parallel workflow
	// starts: node 1 takes slot 2 and holds the task's daily budget, and node 2
	// enters the slot queue (waited = true). When the quick run frees slot 1,
	// node 2 wakes up into BeforeStart while node 1 still holds the budget.
	blockerDone := make(chan struct{})
	go func() {
		defer close(blockerDone)
		_, _ = a.RunPromptEx(ctx, runner.Options{
			Prompt: "short slot occupier", TriggerKind: "quick", CostBucket: cost.BucketProduction, RunMode: "read",
		}, "deepseek", 0)
	}()
	waitFor(t, 5*time.Second, func() bool {
		var n int
		_ = a.DB.QueryRow(`SELECT COUNT(*) FROM runs WHERE status='running'`).Scan(&n)
		return n == 1
	})

	a.runWithPolicy(ctx, tv.Task, "cron", cost.BucketProduction, 0)
	<-blockerDone

	got := workflowStatuses(t, a, tv.Task.ID)
	if len(got) != 1 || got[0][0] != "succeeded" {
		t.Fatalf("workflow runs = %+v, want one succeeded: %v", got, nodeOutcomes(t, a, tv.Task.ID))
	}
	var ok, skipped int
	_ = a.DB.QueryRow(`SELECT COUNT(*) FROM runs WHERE task_id=? AND status='succeeded'`, tv.Task.ID).Scan(&ok)
	_ = a.DB.QueryRow(`SELECT COUNT(*) FROM runs WHERE task_id=? AND status='skipped'`, tv.Task.ID).Scan(&skipped)
	if ok != 2 || skipped != 0 {
		t.Errorf("node runs: succeeded=%d skipped=%d, want 2 / 0: %v", ok, skipped, nodeOutcomes(t, a, tv.Task.ID))
	}
	if be, nt := heldBudgetRecords(t, a); be != 0 || nt != 0 {
		t.Errorf("held records: budget_events=%d notifications=%d, want 0 / 0", be, nt)
	}
}
