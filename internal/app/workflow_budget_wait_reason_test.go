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

// A parallel workflow node that gave its slot back while waiting for its
// sibling's daily budget hold reports queue wait "budget", so the run page can
// say "waiting for budget" instead of "queued"; once the workflow ends nothing
// reports it any more.
func TestParallelWorkflowSiblingWaitReportsBudgetReason(t *testing.T) {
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
	if _, err := a.DB.ExecContext(ctx, `DELETE FROM budgets WHERE scope='global'`); err != nil {
		t.Fatal(err)
	}
	tv := parallelWorkflowTask(t, a, "par wait reason")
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

	var waiting string
	waitFor(t, 10*time.Second, func() bool {
		rows, err := a.DB.Query(`SELECT id FROM runs WHERE task_id=? AND status='queued'`, tv.Task.ID)
		if err != nil {
			return false
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			_ = rows.Scan(&id)
			if a.Runner.QueueWait(id) == "budget" {
				waiting = id
				return true
			}
		}
		return false
	})
	if waiting == "" {
		t.Fatal("no queued node reported waiting for budget")
	}
	var running int
	_ = a.DB.QueryRow(`SELECT COUNT(*) FROM runs WHERE task_id=? AND status='running'`, tv.Task.ID).Scan(&running)
	if running != 1 {
		t.Errorf("running sibling nodes = %d, want 1", running)
	}

	select {
	case <-wfDone:
	case <-time.After(30 * time.Second):
		t.Fatal("parallel workflow did not finish")
	}
	if got := a.Runner.QueueWait(waiting); got != "" {
		t.Errorf("QueueWait after workflow ended = %q, want empty", got)
	}
	got := workflowStatuses(t, a, tv.Task.ID)
	if len(got) != 1 || got[0][0] != "succeeded" {
		t.Fatalf("workflow runs = %+v, want one succeeded", got)
	}
}
