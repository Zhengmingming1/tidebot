package app

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/cost"
	"github.com/Zhengmingming1/tidebot/internal/pricing"
	"github.com/Zhengmingming1/tidebot/internal/runner"
)

// holdGlobalBudget sets a small global daily budget and starts a long metered run
// that holds all of what is left. It returns the long run's id.
func holdGlobalBudget(t *testing.T, a *App) string {
	t.Helper()
	ctx := context.Background()
	a.Cfg.DefaultProvider = "deepseek"
	a.Runner = runner.New(a.Store, a.Log, 3)
	if calculator(mustProfile(t, a, "deepseek")).Billing.Mode != pricing.ModeMetered {
		t.Skip("deepseek preset is not metered")
	}
	f := a.cachedFX()
	if err := a.Cost.UpsertBudget(ctx, cost.Budget{Scope: "global", Period: "day", Action: "pause_notify", WarnAtPct: 100,
		MaxUSD: sql.NullFloat64{Float64: f.Convert(0.055, pricing.USD, f.Display), Valid: true}, Currency: f.Display}); err != nil {
		t.Fatal(err)
	}
	long, err := a.EnsureTask(ctx, "long", "take your time", "", "deepseek", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	go a.runWithPolicy(ctx, long, "cron", cost.BucketProduction, 0)
	var running string
	waitFor(t, 10*time.Second, func() bool {
		runs, _ := a.Store.ListRuns(ctx, long.ID, 1)
		if len(runs) == 1 && runs[0].Status == "running" {
			running = runs[0].ID
		}
		return running != ""
	})
	if _, n := a.Cost.Held("global", "", "", pricing.USD); n != 1 {
		t.Fatalf("long run holds %d", n)
	}
	return running
}

func countEvents(ch <-chan Event) (failed, tripped int) {
	for len(ch) > 0 {
		switch e := <-ch; e.Kind {
		case EventRunFailed:
			failed++
		case EventBreakerTripped:
			tripped++
		}
	}
	return
}

// When what is left of the optional daily budget is held by a run already going,
// a workflow task's run must not fail, retry, emit run_failed or trip the circuit
// breaker, matching a single-skill task (TestConcurrentRunsShareBudget). Before,
// the entry node was skipped, the workflow ended "failed", emitted run_failed and
// the breaker paused the task after 3 runs.
func TestBudgetHeldSkipsWorkflowTask(t *testing.T) {
	t.Setenv("TIDEBOT_MOCK_STEPS", "40")
	t.Setenv("TIDEBOT_MOCK_STEP_SLEEP", "0.5")
	a := newTestApp(t)
	fakeHome(t)
	a.retryScale = 0.0001
	ctx := context.Background()
	running := holdGlobalBudget(t, a)
	tv := workflowTask(t, a, "daily wf held")
	ch := a.Events.Subscribe(64)

	for i := 0; i < 4; i++ { // more than the breaker's 3
		a.runWithPolicy(ctx, tv.Task, "cron", cost.BucketProduction, 0)
	}

	got := workflowStatuses(t, a, tv.Task.ID)
	if len(got) != 4 {
		t.Fatalf("workflow runs = %d, want 4: %+v", len(got), got)
	}
	for i, row := range got {
		if row[0] != "canceled" || row[1] != "workflow stopped: budget held" {
			t.Errorf("workflow run %d = %+v, want canceled / workflow stopped: budget held", i, row)
		}
	}
	var skipped int
	_ = a.DB.QueryRow("SELECT COUNT(*) FROM runs WHERE task_id=? AND status='skipped' AND started_at IS NULL AND error_message LIKE '%cap held by%'", tv.Task.ID).Scan(&skipped)
	var other int
	_ = a.DB.QueryRow("SELECT COUNT(*) FROM runs WHERE task_id=? AND status<>'skipped'", tv.Task.ID).Scan(&other)
	tk, _ := a.Store.GetTask(ctx, tv.Task.ID)
	if skipped != 4 || other != 0 || tk.Status != "active" || a.Policy.Get(ctx, tv.Task.ID).ConsecutiveFailures != 0 {
		t.Errorf("skipped=%d other=%d status=%s fails=%d", skipped, other, tk.Status, a.Policy.Get(ctx, tv.Task.ID).ConsecutiveFailures)
	}
	if failed, tripped := countEvents(ch); failed != 0 || tripped != 0 {
		t.Errorf("events: run_failed=%d breaker=%d", failed, tripped)
	}

	// The holding run ends: its hold goes, the next workflow run succeeds.
	if _, err := a.StopRun(ctx, running); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 10*time.Second, func() bool { _, n := a.Cost.Held("global", "", "", pricing.USD); return n == 0 })
	t.Setenv("TIDEBOT_MOCK_STEPS", "1")
	t.Setenv("TIDEBOT_MOCK_STEP_SLEEP", "0")
	a.runWithPolicy(ctx, tv.Task, "cron", cost.BucketProduction, 0)
	var ok int
	_ = a.DB.QueryRow("SELECT COUNT(*) FROM workflow_runs WHERE task_id=? AND status='succeeded'", tv.Task.ID).Scan(&ok)
	if ok != 1 {
		t.Errorf("after the holding run ended: succeeded workflow runs = %d", ok)
	}
}

// If the budget becomes held by another run between step A and step B of a
// workflow task, step A's completed result is kept, step B does not start, and
// the workflow ends canceled (no run_failed notice, no breaker strike).
func TestBudgetHeldStopsWorkflowMidRun(t *testing.T) {
	t.Setenv("TIDEBOT_MOCK_STEPS", "20")
	t.Setenv("TIDEBOT_MOCK_STEP_SLEEP", "0.2")
	a := newTestApp(t)
	fakeHome(t)
	a.retryScale = 0.0001
	ctx := context.Background()
	a.Cfg.DefaultProvider = "deepseek"
	a.Runner = runner.New(a.Store, a.Log, 3)
	if calculator(mustProfile(t, a, "deepseek")).Billing.Mode != pricing.ModeMetered {
		t.Skip("deepseek preset is not metered")
	}
	f := a.cachedFX()
	if err := a.Cost.UpsertBudget(ctx, cost.Budget{Scope: "global", Period: "day", Action: "pause_notify", WarnAtPct: 100,
		MaxUSD: sql.NullFloat64{Float64: f.Convert(0.055, pricing.USD, f.Display), Valid: true}, Currency: f.Display}); err != nil {
		t.Fatal(err)
	}
	tv := workflowTask(t, a, "mid wf held")

	ch := a.Events.Subscribe(64)
	done := make(chan struct{})
	go func() { a.runWithPolicy(ctx, tv.Task, "cron", cost.BucketProduction, 0); close(done) }()
	// step A is running and holds the rest of the budget: add a hold of our own
	// (standing in for another run) that stays after step A ends
	waitFor(t, 10*time.Second, func() bool {
		var n int
		_ = a.DB.QueryRow("SELECT COUNT(*) FROM runs WHERE task_id=? AND status='running'", tv.Task.ID).Scan(&n)
		return n == 1
	})
	h := a.Cost.Reserve("", cost.BucketProduction, f.Convert(0.055, pricing.USD, f.Display), f.Display)
	defer h.Release()
	waitClosed(t, done)

	got := workflowStatuses(t, a, tv.Task.ID)
	if len(got) != 1 || got[0][0] != "canceled" || got[0][1] != "workflow stopped: budget held" {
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
	if failed, tripped := countEvents(ch); failed != 0 || tripped != 0 {
		t.Errorf("events: run_failed=%d breaker=%d", failed, tripped)
	}
}
