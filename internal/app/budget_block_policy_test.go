package app

import (
	"context"
	"database/sql"
	"testing"

	"github.com/Zhengmingming1/tidebot/internal/cost"
	"github.com/Zhengmingming1/tidebot/internal/pricing"
	"github.com/Zhengmingming1/tidebot/internal/runner"
	"github.com/Zhengmingming1/tidebot/internal/tasksvc"
)

func exhaustGlobalDayBudget(t *testing.T, a *App, action string) {
	t.Helper()
	ctx := context.Background()
	a.Cfg.DefaultProvider = "deepseek"
	a.Runner = runner.New(a.Store, a.Log, 3)
	if calculator(mustProfile(t, a, "deepseek")).Billing.Mode != pricing.ModeMetered {
		t.Skip("deepseek preset is not metered")
	}
	f := a.cachedFX()
	capDisplay := f.Convert(1.0, pricing.USD, f.Display)
	if err := a.Cost.UpsertBudget(ctx, cost.Budget{
		Scope: "global", Period: "day", Action: action, WarnAtPct: 100,
		MaxUSD: sql.NullFloat64{Float64: capDisplay, Valid: true}, Currency: f.Display,
	}); err != nil {
		t.Fatal(err)
	}
	if err := a.Cost.RecordEntry(ctx, cost.Entry{
		RunID: "seed-spend", TaskID: "", Bucket: cost.BucketProduction,
		Provider: "deepseek", Model: "deepseek-chat", Amount: 1.5, Currency: pricing.USD,
	}); err != nil {
		t.Fatal(err)
	}
}

func countBudgetEvents(ch <-chan Event) (breached, failed, tripped int) {
	for len(ch) > 0 {
		switch e := <-ch; e.Kind {
		case EventBudgetBreached:
			breached++
		case EventRunFailed:
			failed++
		case EventBreakerTripped:
			tripped++
		}
	}
	return
}

// A daily budget with action=block_notify ("Block run only") must keep the task
// active across repeated blocked firings so it resumes when the budget resets.
// Before, runWithPolicy counted each blocked run toward the circuit breaker and
// paused the task after 3 firings.
func TestBlockNotifyDoesNotTripBreaker(t *testing.T) {
	t.Setenv("TIDEBOT_MOCK_STEPS", "1")
	t.Setenv("TIDEBOT_MOCK_STEP_SLEEP", "0")
	a := newTestApp(t)
	fakeHome(t)
	a.retryScale = 0.0001
	ctx := context.Background()
	exhaustGlobalDayBudget(t, a, "block_notify")
	tk, err := a.EnsureTask(ctx, "daily block", "say hi", "", "deepseek", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ch := a.Events.Subscribe(64)

	for i := 0; i < 4; i++ {
		a.runWithPolicy(ctx, tk, "cron", cost.BucketProduction, 0)
	}

	got, _ := a.Store.GetTask(ctx, tk.ID)
	fails := a.Policy.Get(ctx, tk.ID).ConsecutiveFailures
	breached, failed, tripped := countBudgetEvents(ch)
	if got.Status != "active" || fails != 0 || breached != 4 || failed != 0 || tripped != 0 {
		t.Fatalf("after 4 block_notify firings: status=%s pause_kind=%s fails=%d breached=%d failed=%d tripped=%d, want active / 0 / 4 / 0 / 0",
			got.Status, got.PauseKind, fails, breached, failed, tripped)
	}

	// Budget raised (or next day): the task was never paused and runs normally.
	f := a.cachedFX()
	if err := a.Cost.UpsertBudget(ctx, cost.Budget{
		Scope: "global", Period: "day", Action: "block_notify", WarnAtPct: 100,
		MaxUSD: sql.NullFloat64{Float64: f.Convert(10.0, pricing.USD, f.Display), Valid: true}, Currency: f.Display,
	}); err != nil {
		t.Fatal(err)
	}
	a.runWithPolicy(ctx, *got, "cron", cost.BucketProduction, 0)
	var ok int
	_ = a.DB.QueryRow("SELECT COUNT(*) FROM runs WHERE task_id=? AND status='succeeded'", tk.ID).Scan(&ok)
	if ok != 1 {
		t.Fatalf("after budget raised: succeeded runs = %d, want 1", ok)
	}
}

// A workflow task hitting a block_notify daily budget must match a single-skill
// task: workflow ends canceled ("workflow stopped: budget reached"), no
// duplicate run_failed notice, no breaker strikes, and the task stays active.
func TestBlockNotifyWorkflowTaskDoesNotFailOrTripBreaker(t *testing.T) {
	t.Setenv("TIDEBOT_MOCK_STEPS", "1")
	t.Setenv("TIDEBOT_MOCK_STEP_SLEEP", "0")
	a := newTestApp(t)
	fakeHome(t)
	a.retryScale = 0.0001
	ctx := context.Background()
	exhaustGlobalDayBudget(t, a, "block_notify")
	tv := workflowTask(t, a, "wf block")
	ch := a.Events.Subscribe(64)

	for i := 0; i < 4; i++ {
		a.runWithPolicy(ctx, tv.Task, "cron", cost.BucketProduction, 0)
	}

	rows := workflowStatuses(t, a, tv.Task.ID)
	if len(rows) != 4 {
		t.Fatalf("workflow runs = %d, want 4: %+v", len(rows), rows)
	}
	for i, r := range rows {
		if r[0] != "canceled" || r[1] != "workflow stopped: budget reached" {
			t.Errorf("workflow run %d = %+v, want canceled / workflow stopped: budget reached", i, r)
		}
	}
	got, _ := a.Store.GetTask(ctx, tv.Task.ID)
	fails := a.Policy.Get(ctx, tv.Task.ID).ConsecutiveFailures
	breached, failed, tripped := countBudgetEvents(ch)
	if got.Status != "active" || fails != 0 || breached != 4 || failed != 0 || tripped != 0 {
		t.Fatalf("after 4 wf block_notify firings: status=%s pause_kind=%s fails=%d breached=%d failed=%d tripped=%d, want active / 0 / 4 / 0 / 0",
			got.Status, got.PauseKind, fails, breached, failed, tripped)
	}

	// Budget raised: the workflow task was never paused and succeeds on the next run.
	f := a.cachedFX()
	if err := a.Cost.UpsertBudget(ctx, cost.Budget{
		Scope: "global", Period: "day", Action: "block_notify", WarnAtPct: 100,
		MaxUSD: sql.NullFloat64{Float64: f.Convert(10.0, pricing.USD, f.Display), Valid: true}, Currency: f.Display,
	}); err != nil {
		t.Fatal(err)
	}
	a.runWithPolicy(ctx, *got, "cron", cost.BucketProduction, 0)
	var ok int
	_ = a.DB.QueryRow("SELECT COUNT(*) FROM workflow_runs WHERE task_id=? AND status='succeeded'", tv.Task.ID).Scan(&ok)
	if ok != 1 {
		t.Fatalf("after budget raised: succeeded workflow runs = %d, want 1", ok)
	}
}

// With pause_notify, budgetBreach pauses the task with pause_kind=budget and
// emits EventBudgetBreached; runWithPolicy must not also bump consecutive
// failures or emit a spurious breaker_tripped event.
func TestPauseNotifyDoesNotSpuriouslyTripBreaker(t *testing.T) {
	t.Setenv("TIDEBOT_MOCK_STEPS", "1")
	t.Setenv("TIDEBOT_MOCK_STEP_SLEEP", "0")
	a := newTestApp(t)
	fakeHome(t)
	a.retryScale = 0.0001
	ctx := context.Background()
	exhaustGlobalDayBudget(t, a, "pause_notify")

	tk, err := a.EnsureTask(ctx, "daily pause", "say hi", "", "deepseek", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	wf := workflowTask(t, a, "wf pause")

	// Pre-seed 2 consecutive failures (one shy of BreakerThreshold=3).
	for _, id := range []string{tk.ID, wf.Task.ID} {
		_, _, _ = a.Policy.RecordOutcome(ctx, id, false)
		_, _, _ = a.Policy.RecordOutcome(ctx, id, false)
	}
	ch := a.Events.Subscribe(64)

	a.runWithPolicy(ctx, tk, "cron", cost.BucketProduction, 0)
	a.runWithPolicy(ctx, wf.Task, "cron", cost.BucketProduction, 0)

	breached, failed, tripped := countBudgetEvents(ch)
	if breached != 2 || failed != 0 || tripped != 0 {
		t.Fatalf("events: breached=%d failed=%d tripped=%d, want 2 / 0 / 0", breached, failed, tripped)
	}
	for _, id := range []string{tk.ID, wf.Task.ID} {
		got, _ := a.Store.GetTask(ctx, id)
		fails := a.Policy.Get(ctx, id).ConsecutiveFailures
		if got.Status != "paused" || got.PauseKind != tasksvc.PauseBudget || fails != 2 {
			t.Errorf("task %s: status=%s pause_kind=%s fails=%d, want paused / budget / 2", id, got.Status, got.PauseKind, fails)
		}
	}
}
