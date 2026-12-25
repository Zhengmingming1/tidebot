package app

import (
	"context"
	"database/sql"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/cost"
	"github.com/Zhengmingming1/tidebot/internal/pricing"
)

func drainBudgetWarnings(ch <-chan Event) []Event {
	var out []Event
	for {
		select {
		case e := <-ch:
			if e.Kind == EventBudgetWarning {
				out = append(out, e)
			}
		case <-time.After(40 * time.Millisecond):
			return out
		}
	}
}

func TestBudgetWarningIsolatedPerAppInstance(t *testing.T) {
	a1 := newTestApp(t)
	a2 := newTestApp(t)
	ch1 := a1.Events.Subscribe(8)
	ch2 := a2.Events.Subscribe(8)

	a1.warnOnce("global spend at 85% of daily USD cap")
	a2.warnOnce("global spend at 85% of daily USD cap")

	if got := len(drainBudgetWarnings(ch1)); got != 1 {
		t.Fatalf("app1: want 1 warning, got %d", got)
	}
	if got := len(drainBudgetWarnings(ch2)); got != 1 {
		t.Fatalf("app2: want 1 warning, got %d", got)
	}
}

func TestBudgetWarningPerTaskGlobalAndRollover(t *testing.T) {
	a := newTestApp(t)
	ctx := context.Background()
	alpha, err := a.EnsureTask(ctx, "Alpha", "do alpha", "", "", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	beta, err := a.EnsureTask(ctx, "Beta", "do beta", "", "", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Cost.UpsertBudget(ctx, cost.Budget{
		Scope: "global", Period: "day",
		MaxUSD: sql.NullFloat64{Float64: 10, Valid: true}, Currency: pricing.USD,
		Action: "block_notify", WarnAtPct: 80,
	}); err != nil {
		t.Fatal(err)
	}
	for _, tid := range []string{alpha.ID, beta.ID} {
		if err := a.Cost.UpsertBudget(ctx, cost.Budget{
			Scope: "task", ScopeID: tid, Period: "day",
			MaxUSD: sql.NullFloat64{Float64: 5, Valid: true}, Currency: pricing.USD,
			Action: "block_notify", WarnAtPct: 80,
		}); err != nil {
			t.Fatal(err)
		}
	}
	// Alpha spends 4.25 (85% of task cap) and another run brings global to 8.50 (85% of global cap).
	if err := a.Cost.RecordEntry(ctx, cost.Entry{RunID: "r-alpha", TaskID: alpha.ID, Amount: 4.25, Currency: pricing.USD, Source: pricing.SourceClaude}); err != nil {
		t.Fatal(err)
	}
	if err := a.Cost.RecordEntry(ctx, cost.Entry{RunID: "r-other", TaskID: "other", Amount: 4.25, Currency: pricing.USD, Source: pricing.SourceClaude}); err != nil {
		t.Fatal(err)
	}

	ch := a.Events.Subscribe(16)
	prof := modeMeteredProfile()

	// 1. Alpha run: both global AND alpha warnings must fire (neither dropped).
	if _, _, err := a.admitRun(ctx, alpha.ID, cost.BucketProduction, prof, 0); err != nil {
		t.Fatalf("admitRun alpha: %v", err)
	}
	ev1 := drainBudgetWarnings(ch)
	if len(ev1) != 2 {
		t.Fatalf("want 2 warnings (global + alpha), got %d: %+v", len(ev1), ev1)
	}
	if ev1[0].TaskID != "" || !strings.Contains(ev1[0].Detail, "global spend at 85%") {
		t.Fatalf("unexpected global event: %+v", ev1[0])
	}
	if ev1[1].TaskID != alpha.ID || ev1[1].TaskName != "Alpha" || !strings.Contains(ev1[1].Detail, "Alpha: task spend at 85%") {
		t.Fatalf("unexpected alpha event: %+v", ev1[1])
	}

	// 2. Second Alpha run on the same day: both deduped.
	if _, _, err := a.admitRun(ctx, alpha.ID, cost.BucketProduction, prof, 0); err != nil {
		t.Fatalf("admitRun alpha 2: %v", err)
	}
	if ev2 := drainBudgetWarnings(ch); len(ev2) != 0 {
		t.Fatalf("want 0 duplicate warnings, got %+v", ev2)
	}

	// 3. Beta crosses its own task cap: Beta must warn even though Alpha already warned.
	// Keep global under cap (8.50 + 1.00 = 9.50 < 10) by setting Beta's cap to 1.00 and spending 0.85.
	if err := a.Cost.UpsertBudget(ctx, cost.Budget{
		Scope: "task", ScopeID: beta.ID, Period: "day",
		MaxUSD: sql.NullFloat64{Float64: 1, Valid: true}, Currency: pricing.USD,
		Action: "block_notify", WarnAtPct: 80,
	}); err != nil {
		t.Fatal(err)
	}
	if err := a.Cost.RecordEntry(ctx, cost.Entry{RunID: "r-beta", TaskID: beta.ID, Amount: 0.85, Currency: pricing.USD, Source: pricing.SourceClaude}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := a.admitRun(ctx, beta.ID, cost.BucketProduction, prof, 0); err != nil {
		t.Fatalf("admitRun beta: %v", err)
	}
	ev3 := drainBudgetWarnings(ch)
	if len(ev3) != 1 || ev3[0].TaskID != beta.ID || ev3[0].TaskName != "Beta" {
		t.Fatalf("want 1 warning for Beta (not silenced by Alpha), got %+v", ev3)
	}

	// 4. Token warning is independent of money warning for the same task.
	a.warnOnceScope("task", alpha.ID, "tokens", "task token spend at 85% of daily token cap")
	if ev4 := drainBudgetWarnings(ch); len(ev4) != 1 || ev4[0].TaskID != alpha.ID {
		t.Fatalf("want 1 token warning for Alpha, got %+v", ev4)
	}

	// 5. Day rollover clears old entries and allows warning again tomorrow.
	tomorrow := time.Now().Add(25 * time.Hour)
	a.warnOnceAt(tomorrow, "global", "", "money", "global spend at 85% of daily USD cap")
	if ev5 := drainBudgetWarnings(ch); len(ev5) != 1 {
		t.Fatalf("want 1 warning after day rollover, got %+v", ev5)
	}
	a.budgetWarn.mu.Lock()
	seenCount := len(a.budgetWarn.seen)
	a.budgetWarn.mu.Unlock()
	if seenCount != 1 {
		t.Fatalf("expected old day keys pruned on rollover, got %d keys", seenCount)
	}
}

func TestBudgetWarningConcurrentOnce(t *testing.T) {
	a := newTestApp(t)
	ch := a.Events.Subscribe(32)
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			a.warnOnceScope("global", "", "money", "global spend at 85% of daily USD cap")
		}()
	}
	wg.Wait()
	if got := len(drainBudgetWarnings(ch)); got != 1 {
		t.Fatalf("concurrent warnOnceScope: want 1 warning, got %d", got)
	}
}
