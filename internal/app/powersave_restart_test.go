package app

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/power"
)

// restartPower drops the waiting set the core keeps in memory, as quitting and
// reopening tidebot does (the database stays). The struct itself stays: the
// test's watcher goroutine (sleeping an hour) still reads it.
func restartPower(a *App) {
	w := &a.power
	w.mu.Lock()
	w.deferred = nil
	w.mu.Unlock()
}

// TestPowerHeldRunsSurviveRestart: scheduled runs held back to save battery still
// run once power is back when tidebot was quit or restarted in between. Before,
// the waiting set lived only in memory and the cron slot was already used: after
// a restart nothing was waiting and the tasks ran only at their next slot.
func TestPowerHeldRunsSurviveRestart(t *testing.T) {
	a := newTestApp(t)
	a.retryScale = 0.0001
	ctx := context.Background()
	var mu sync.Mutex
	st := power.State{Known: true, HasBattery: true, OnBattery: true, Percent: 15}
	fakePower(a, &st, &mu)
	normal, err := a.EnsureTask(ctx, "normal", "do it", "", "", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	bg, err := a.EnsureTask(ctx, "bg", "do it", "", "", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	setPrio(t, a, bg.ID, "background", "")
	a.runWithPolicy(ctx, normal, "cron", "production", 0)
	a.runWithPolicy(ctx, bg, "cron", "production", 0)
	if countRuns(t, a, normal.ID, "skipped") != 1 || countRuns(t, a, bg.ID, "skipped") != 1 || a.PowerWaiting() != 2 {
		t.Fatalf("not held: waiting %d", a.PowerWaiting())
	}

	restartPower(a)
	a.restorePowerDeferred(ctx)
	if n := a.PowerWaiting(); n != 2 {
		t.Fatalf("waiting after restart %d, want 2", n)
	}
	if v := a.powerView(ctx); v.Waiting != 2 {
		t.Fatalf("settings page waiting %d", v.Waiting)
	}
	// Still low: nobody leaves, and a second restart still has both.
	if left := a.powerTick(ctx, time.Now()); left != 2 {
		t.Fatalf("left on battery %d", left)
	}
	restartPower(a)
	a.restorePowerDeferred(ctx)
	if a.PowerWaiting() != 2 {
		t.Fatalf("waiting after second restart %d", a.PowerWaiting())
	}
	// Plugged in: each runs once, and the stored set is emptied.
	mu.Lock()
	st.OnBattery = false
	mu.Unlock()
	if left := a.powerTick(ctx, time.Now()); left != 0 {
		t.Fatalf("left plugged in %d", left)
	}
	waitRuns(t, a, normal.ID, "succeeded", 1)
	waitRuns(t, a, bg.ID, "succeeded", 1)
	raw, _ := a.Auth.GetSetting(ctx, setPowerDeferred)
	if raw != "{}" {
		t.Fatalf("stored after release %q", raw)
	}
	restartPower(a)
	a.restorePowerDeferred(ctx)
	if a.PowerWaiting() != 0 {
		t.Fatal("released tasks restored again")
	}
	time.Sleep(200 * time.Millisecond)
	if countRuns(t, a, normal.ID, "succeeded") != 1 || countRuns(t, a, bg.ID, "succeeded") != 1 {
		t.Fatal("caught up twice")
	}
}

// A hold restored past the catch-up window (counted from the first hold, not
// the restart) is dropped without a run; unreadable entries are ignored.
func TestPowerHeldRestoreRules(t *testing.T) {
	a := newTestApp(t)
	ctx := context.Background()
	var mu sync.Mutex
	st := power.State{Known: true, HasBattery: true, OnBattery: false, Percent: 90}
	fakePower(a, &st, &mu)
	tk, err := a.EnsureTask(ctx, "old", "do it", "", "", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-7 * time.Hour).UTC().Format(time.RFC3339) // default window 6 h
	_ = a.Auth.SetSetting(ctx, setPowerDeferred, `{"`+tk.ID+`":"`+old+`","task_bad":"yesterday","":"`+old+`"}`)
	a.restorePowerDeferred(ctx)
	if a.PowerWaiting() != 1 {
		t.Fatalf("restored %d, want 1", a.PowerWaiting())
	}
	if left := a.powerTick(ctx, time.Now()); left != 0 {
		t.Fatalf("left %d", left)
	}
	time.Sleep(200 * time.Millisecond)
	if n := countRuns(t, a, tk.ID, "succeeded"); n != 0 {
		t.Fatalf("ran %d past the catch-up window", n)
	}
	if raw, _ := a.Auth.GetSetting(ctx, setPowerDeferred); raw != "{}" {
		t.Fatalf("stored %q", raw)
	}

	// Corrupt setting: nothing restored, no panic.
	_ = a.Auth.SetSetting(ctx, setPowerDeferred, `not json`)
	restartPower(a)
	a.restorePowerDeferred(ctx)
	if a.PowerWaiting() != 0 {
		t.Fatal("restored from a corrupt setting")
	}
}
