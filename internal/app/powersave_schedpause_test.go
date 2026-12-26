package app

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/power"
)

func storedPowerDeferred(t *testing.T, a *App) map[string]string {
	t.Helper()
	m := map[string]string{}
	a.loadJSONSetting(context.Background(), setPowerDeferred, &m)
	return m
}

func watcherAlive(a *App) bool {
	a.power.mu.Lock()
	defer a.power.mu.Unlock()
	return a.power.watching
}

// While every schedule is paused ("pause all"), power coming back does not start
// the held-back scheduled runs: they stay remembered (in memory and in settings)
// and run once after the pause ends or runs out. Before, the catch-up started
// them as cron runs during the pause, and the waiting set was emptied.
func TestPowerCatchUpWaitsForSchedulePause(t *testing.T) {
	a := newTestApp(t)
	ctx := context.Background()
	var mu sync.Mutex
	st := power.State{Known: true, HasBattery: true, OnBattery: true, Percent: 15}
	fakePower(a, &st, &mu)
	tk, err := a.EnsureTask(ctx, "held", "do it", "", "", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	wf := workflowTask(t, a, "held wf")
	a.runWithPolicy(ctx, tk, "cron", "production", 0)
	a.runWithPolicy(ctx, wf.Task, "cron", "production", 0)
	if a.PowerWaiting() != 2 {
		t.Fatalf("waiting %d, want 2", a.PowerWaiting())
	}
	if _, err := a.SetSchedPause(ctx, true, "manual"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	st.OnBattery = false
	mu.Unlock()
	if left := a.powerTick(ctx, time.Now()); left != 2 {
		t.Fatalf("plugged in while paused: left %d, want 2", left)
	}
	time.Sleep(500 * time.Millisecond)
	if n := countRuns(t, a, tk.ID, "succeeded"); n != 0 {
		t.Fatalf("caught up during pause all: %d succeeded runs", n)
	}
	if n := countWorkflowRuns(t, a, wf.Task.ID); n != 1 {
		t.Fatalf("workflow runs during pause all: %d, want only the held record", n)
	}
	if st := workflowStatuses(t, a, wf.Task.ID); st[0][0] != "canceled" {
		t.Fatalf("workflow caught up during pause all: %v", st)
	}
	if m := storedPowerDeferred(t, a); len(m) != 2 {
		t.Fatalf("stored waiting set %v, want 2 tasks", m)
	}
	if !watcherAlive(a) {
		t.Fatal("watcher stopped while tasks still wait for the pause to end")
	}
	// A run by hand is not held by the pause; its success ends that task's wait.
	if err := a.runTaskTrigger(ctx, tk, "manual", "production"); err != nil {
		t.Fatal(err)
	}
	if a.PowerWaiting() != 1 {
		t.Fatalf("waiting after manual success %d, want 1", a.PowerWaiting())
	}

	// Resumed by hand: the next check catches up once.
	if _, err := a.SetSchedPause(ctx, false, ""); err != nil {
		t.Fatal(err)
	}
	if left := a.powerTick(ctx, time.Now()); left != 0 {
		t.Fatalf("after resume left %d, want 0", left)
	}
	waitWorkflowRuns(t, a, wf.Task.ID, 1, 2)
	time.Sleep(300 * time.Millisecond)
	if n := countRuns(t, a, tk.ID, "succeeded"); n != 1 {
		t.Fatalf("manually run task ran again: %d succeeded", n)
	}
	if n := countWorkflowRuns(t, a, wf.Task.ID); n != 2 {
		t.Fatalf("workflow runs after catch-up %d, want 2 (held + caught up)", n)
	}
}

// A timed pause that ran out counts as resumed (even before the poll clears it),
// and the usual catch-up window still counts from the first hold: a hold older
// than the window is dropped, not run.
func TestPowerCatchUpAfterTimedSchedulePause(t *testing.T) {
	a := newTestApp(t)
	ctx := context.Background()
	var mu sync.Mutex
	st := power.State{Known: true, HasBattery: true, OnBattery: false, Percent: 90}
	fakePower(a, &st, &mu)
	fresh, err := a.EnsureTask(ctx, "fresh", "do it", "", "", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	old, err := a.EnsureTask(ctx, "old", "do it", "", "", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a.deferForPower(ctx, fresh.ID, time.Now())
	a.deferForPower(ctx, old.ID, time.Now().Add(-7*time.Hour)) // grace is 6 h by default
	a.Sched.PauseUntil(true, time.Now().Add(500*time.Millisecond))
	if left := a.powerTick(ctx, time.Now()); left != 2 {
		t.Fatalf("during timed pause left %d, want 2", left)
	}
	// The pause's end has passed (in real time too: the catch-up run checks the
	// pause again when it gets its slot).
	time.Sleep(600 * time.Millisecond)
	if left := a.powerTick(ctx, time.Now()); left != 0 {
		t.Fatalf("after the timed pause ran out left %d, want 0", left)
	}
	waitRuns(t, a, fresh.ID, "succeeded", 1)
	time.Sleep(300 * time.Millisecond)
	if n := countRuns(t, a, old.ID, "succeeded"); n != 0 {
		t.Fatalf("hold older than the catch-up window ran: %d", n)
	}
	if m := storedPowerDeferred(t, a); len(m) != 0 {
		t.Fatalf("stored waiting set %v, want empty", m)
	}
}
