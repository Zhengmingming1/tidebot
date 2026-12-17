package app

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/power"
)

// TestPowerWaitingMovesRev: the open Settings page follows the power card by
// /api/rev, which is SQLite's total_changes(). Every change to the waiting set
// (a run held back, a hold dropped because the task succeeded, the set released
// once power is back) must therefore write settings; a no-op must not.
func TestPowerWaitingMovesRev(t *testing.T) {
	a := newTestApp(t)
	ctx := context.Background()
	var mu sync.Mutex
	st := power.State{Known: true, HasBattery: true, OnBattery: true, Percent: 15}
	fakePower(a, &st, &mu)
	rev := func() int64 {
		var n int64
		if err := a.DB.QueryRow(`SELECT total_changes()`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	one, err := a.EnsureTask(ctx, "one", "p", "", "", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	two, err := a.EnsureTask(ctx, "two", "p", "", "", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	r0 := rev()
	if err := a.powerStartCheck(ctx, one.ID, "cron"); err == nil {
		t.Fatal("cron run on low battery not held")
	}
	r1 := rev()
	if r1 == r0 {
		t.Fatal("holding a run did not move rev")
	}
	_ = a.powerStartCheck(ctx, one.ID, "cron") // already waiting
	if rev() != r1 {
		t.Fatal("a second hold of the same task wrote settings")
	}
	_ = a.powerStartCheck(ctx, two.ID, "cron")
	r2 := rev()
	a.dropPowerHold(ctx, two.ID)
	r3 := rev()
	if r3 == r2 || a.PowerWaiting() != 1 {
		t.Fatalf("dropping a hold: rev %d→%d, waiting %d", r2, r3, a.PowerWaiting())
	}
	a.dropPowerHold(ctx, two.ID) // not waiting any more
	if rev() != r3 {
		t.Fatal("dropping a task that isn't waiting wrote settings")
	}
	mu.Lock()
	st = power.State{Known: true, HasBattery: true, Percent: 80}
	mu.Unlock()
	if left := a.powerTick(ctx, time.Now()); left != 0 {
		t.Fatalf("left %d", left)
	}
	if rev() == r3 || a.PowerWaiting() != 0 {
		t.Fatal("releasing on mains power did not move rev")
	}
}
