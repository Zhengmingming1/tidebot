package app

import (
	"context"
	"encoding/json"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/power"
	"github.com/Zhengmingming1/tidebot/internal/scheduler"
)

// Regression test: when all held-back tasks are cleared (deleted or succeeded
// manually) during quiet hours, watchPower exits on powerTick() == 0. Before
// the fix, powerTick's quiet-hours early return never cleared w.watching, so
// w.watching stayed true permanently with no watcher goroutine running and no
// subsequent held-back task could ever catch up when mains power returned.
func TestPowerWatchSurvivesQuietHoursDrain(t *testing.T) {
	a := newTestApp(t)
	ctx := context.Background()
	var mu sync.Mutex
	st := power.State{Known: true, HasBattery: true, OnBattery: true, Percent: 15}
	a.power.every = 20 * time.Millisecond
	a.power.read = func() power.State { mu.Lock(); defer mu.Unlock(); return st }

	now := time.Now().In(a.Loc())
	if _, err := a.SetQuiet(ctx, scheduler.Quiet{
		On:   true,
		From: now.Add(-time.Hour).Format("15:04"),
		To:   now.Add(time.Hour).Format("15:04"),
	}); err != nil {
		t.Fatal(err)
	}

	first, err := a.EnsureTask(ctx, "first", "do it", "", "", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	second, err := a.EnsureTask(ctx, "second", "do it", "", "", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	if err := a.powerStartCheck(ctx, first.ID, "cron"); err == nil {
		t.Fatal("first cron run on low battery not held")
	}
	// Clear the only waiting task while quiet hours are active.
	a.dropPowerHold(ctx, first.ID)
	// Also exercise a quiet-hours powerTick when deferred is already empty.
	if left := a.powerTick(ctx, time.Now()); left != 0 {
		t.Fatalf("empty quiet-hours tick left %d, want 0", left)
	}
	waitFor(t, 2*time.Second, func() bool {
		a.power.mu.Lock()
		defer a.power.mu.Unlock()
		return !a.power.watching
	})

	// Quiet hours end; a new task is held back on battery, then mains returns.
	if _, err := a.SetQuiet(ctx, scheduler.Quiet{On: false, From: "23:00", To: "07:00"}); err != nil {
		t.Fatal(err)
	}
	if err := a.powerStartCheck(ctx, second.ID, "cron"); err == nil {
		t.Fatal("second cron run on low battery not held")
	}
	mu.Lock()
	st.OnBattery = false
	mu.Unlock()

	// Without calling powerTick manually, watchPower must catch up second.
	waitFor(t, 3*time.Second, func() bool {
		return countRuns(t, a, second.ID, "succeeded") >= 1
	})
	waitFor(t, 2*time.Second, func() bool {
		a.power.mu.Lock()
		defer a.power.mu.Unlock()
		return !a.power.watching
	})
}

// Switching power.settings to "off" releases waiting tasks via powerTick outside
// watchPower; stopping the old watcher via its stop channel prevents duplicate
// watchPower goroutines when another task is held back right afterwards.
func TestPowerWatchSettingsToggleCatchUp(t *testing.T) {
	a := newTestApp(t)
	ctx := context.Background()
	var mu sync.Mutex
	st := power.State{Known: true, HasBattery: true, OnBattery: true, Percent: 50}
	a.power.every = 20 * time.Millisecond
	a.power.read = func() power.State { mu.Lock(); defer mu.Unlock(); return st }

	setMode := func(mode string) {
		raw, _ := json.Marshal(map[string]any{"mode": mode})
		if _, err := a.CallExt(ctx, "power.settings", raw); err != nil {
			t.Fatalf("power.settings %s: %v", mode, err)
		}
	}
	t1, err := a.EnsureTask(ctx, "t1", "do it", "", "", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t2, err := a.EnsureTask(ctx, "t2", "do it", "", "", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	setMode(PowerModeBattery)
	if err := a.powerStartCheck(ctx, t1.ID, "cron"); err == nil {
		t.Fatal("t1 not held in battery mode")
	}
	setMode(PowerModeOff)
	waitRuns(t, a, t1.ID, "succeeded", 1)

	setMode(PowerModeBattery)
	if err := a.powerStartCheck(ctx, t2.ID, "cron"); err == nil {
		t.Fatal("t2 not held in battery mode")
	}
	mu.Lock()
	st.OnBattery = false
	mu.Unlock()
	waitFor(t, 3*time.Second, func() bool {
		return countRuns(t, a, t2.ID, "succeeded") >= 1
	})
	waitFor(t, 2*time.Second, func() bool {
		a.power.mu.Lock()
		defer a.power.mu.Unlock()
		return !a.power.watching
	})
}

// App.Close must stop watchPower immediately (even with a long recheck interval)
// and wait for it to exit so no post-close ticks touch the closed DB or leak
// goroutines, while preserving power.deferred for the next startup.
func TestPowerWatchStopsOnClose(t *testing.T) {
	t.Run("stops ticking immediately", func(t *testing.T) {
		a := newTestApp(t)
		ctx := context.Background()
		var reads atomic.Int32
		a.power.every = 15 * time.Millisecond
		a.power.read = func() power.State {
			reads.Add(1)
			return power.State{Known: true, HasBattery: true, OnBattery: true, Percent: 15}
		}
		tk, err := a.EnsureTask(ctx, "held", "do it", "", "", t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		if err := a.powerStartCheck(ctx, tk.ID, "cron"); err == nil {
			t.Fatal("cron run on low battery not held")
		}
		waitFor(t, 2*time.Second, func() bool { return reads.Load() >= 2 })

		if err := a.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
		after := reads.Load()
		time.Sleep(80 * time.Millisecond)
		if got := reads.Load(); got != after {
			t.Fatalf("watchPower kept ticking after Close: reads %d -> %d", after, got)
		}
		a.power.mu.Lock()
		watching := a.power.watching
		a.power.mu.Unlock()
		if watching {
			t.Fatal("watching still true after Close")
		}
	})

	t.Run("long interval exits fast and keeps deferred", func(t *testing.T) {
		a := newTestApp(t)
		cfg := a.Cfg
		ctx := context.Background()
		var mu sync.Mutex
		st := power.State{Known: true, HasBattery: true, OnBattery: true, Percent: 15}
		fakePower(a, &st, &mu) // every = time.Hour

		tk, err := a.EnsureTask(ctx, "held-long", "do it", "", "", t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		if err := a.powerStartCheck(ctx, tk.ID, "cron"); err == nil {
			t.Fatal("cron run on low battery not held")
		}
		at := time.Now()
		if err := a.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
		if took := time.Since(at); took > 2*time.Second {
			t.Fatalf("Close waited %v for hourly power watcher", took)
		}
		b, err := Open(cfg)
		if err != nil {
			t.Fatalf("reopen: %v", err)
		}
		t.Cleanup(func() { _ = b.Close() })
		b.restorePowerDeferred(ctx)
		if got := b.PowerWaiting(); got != 1 {
			t.Fatalf("reopened PowerWaiting = %d, want 1", got)
		}
	})
}
