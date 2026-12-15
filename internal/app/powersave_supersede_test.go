package app

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/power"
)

// TestManualSuccessDropsPowerHold: a scheduled run was held back to save battery;
// the owner runs the task by hand (it must not wait for power) and it succeeds.
// Before, the task stayed in the waiting set ("runs once power is back" on the
// task page, "1 task waiting" in Settings) and ran a second time when the laptop
// was plugged in. Now the success ends the wait at once.
func TestManualSuccessDropsPowerHold(t *testing.T) {
	a := newTestApp(t)
	ctx := context.Background()
	var mu sync.Mutex
	st := power.State{Known: true, HasBattery: true, OnBattery: true, Percent: 15}
	fakePower(a, &st, &mu)
	task, err := a.EnsureTask(ctx, "fixed by hand", "do it", "", "", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	other, err := a.EnsureTask(ctx, "still waiting", "do it", "", "", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a.runWithPolicy(ctx, task, "cron", "production", 0)
	a.runWithPolicy(ctx, other, "cron", "production", 0)
	if a.PowerWaiting() != 2 || a.TaskHolds()[task.ID].PowerSince.IsZero() {
		t.Fatalf("not held: waiting %d", a.PowerWaiting())
	}

	if err := a.runTaskTrigger(ctx, task, "manual", "production"); err != nil {
		t.Fatalf("manual run: %v", err)
	}
	if n := a.PowerWaiting(); n != 1 {
		t.Fatalf("waiting after the manual success %d, want 1 (the other task)", n)
	}
	if h := a.TaskHolds()[task.ID]; !h.PowerSince.IsZero() {
		t.Fatalf("still shown as waiting for power since %s", h.PowerSince)
	}
	// the stored set lost it too, so a restart does not bring it back
	restartPower(a)
	a.restorePowerDeferred(ctx)
	if a.PowerWaiting() != 1 || !a.TaskHolds()[task.ID].PowerSince.IsZero() {
		t.Fatalf("restored after the manual success: waiting %d", a.PowerWaiting())
	}

	mu.Lock()
	st.OnBattery = false
	mu.Unlock()
	if left := a.powerTick(ctx, time.Now()); left != 0 {
		t.Fatalf("left plugged in %d", left)
	}
	waitRuns(t, a, other.ID, "succeeded", 1)
	time.Sleep(300 * time.Millisecond)
	if n := countRuns(t, a, task.ID, "succeeded"); n != 1 {
		t.Fatalf("succeeded runs %d, want 1 (the manual one)", n)
	}
}

// TestPowerCatchUpSkipsAfterSuccess: the catch-up itself checks the runs table,
// so a success the hook did not see (before a restart, or one that finished as
// the watcher released the task) still stops it; runs of an unadopted copy, a
// failure or a success from before the hold do not.
func TestPowerCatchUpSkipsAfterSuccess(t *testing.T) {
	a := newTestApp(t)
	ctx := context.Background()
	var mu sync.Mutex
	st := power.State{Known: true, HasBattery: true, OnBattery: false, Percent: 90}
	fakePower(a, &st, &mu)
	first := time.Now().Add(-30 * time.Minute)
	after := first.Add(10 * time.Minute).UTC().Format(time.RFC3339Nano)
	before := first.Add(-10 * time.Minute).UTC().Format(time.RFC3339Nano)
	cases := []struct {
		name, status, trigger, at string
		catchUp                   bool
	}{
		{"manual", "succeeded", "manual", after, false},
		{"webhook", "succeeded", "webhook", after, false},
		{"dry run", "succeeded", "dry_run", after, true},
		{"failed", "failed", "manual", after, true},
		{"earlier", "succeeded", "manual", before, true},
	}
	ids := make([]string, len(cases))
	stored := map[string]string{}
	for i, c := range cases {
		task, err := a.EnsureTask(ctx, c.name, "do it", "", "", t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		ids[i] = task.ID
		if _, err := a.DB.Exec(`INSERT INTO runs(id, user_id, task_id, status, trigger_kind, prompt, workspace_dir, created_at, finished_at)
VALUES(?, 'owner', ?, ?, ?, 'p', '', ?, ?)`, "seed"+task.ID, task.ID, c.status, c.trigger, c.at, c.at); err != nil {
			t.Fatal(err)
		}
		stored[task.ID] = first.UTC().Format(time.RFC3339)
	}
	if err := a.saveJSONSetting(ctx, setPowerDeferred, stored); err != nil {
		t.Fatal(err)
	}
	a.restorePowerDeferred(ctx)
	if a.PowerWaiting() != len(cases) {
		t.Fatalf("restored %d", a.PowerWaiting())
	}
	if left := a.powerTick(ctx, time.Now()); left != 0 {
		t.Fatalf("left %d", left)
	}
	catchUps := func(id string) int {
		var n int
		_ = a.DB.QueryRow(`SELECT COUNT(*) FROM runs WHERE task_id=? AND trigger_kind='cron'`, id).Scan(&n)
		return n
	}
	deadline := time.Now().Add(5 * time.Second)
	for i, c := range cases {
		if !c.catchUp {
			continue
		}
		for catchUps(ids[i]) == 0 && time.Now().Before(deadline) {
			time.Sleep(50 * time.Millisecond)
		}
	}
	time.Sleep(300 * time.Millisecond)
	for i, c := range cases {
		want := 0
		if c.catchUp {
			want = 1
		}
		if n := catchUps(ids[i]); n != want {
			t.Errorf("%s: %d catch-up runs, want %d", c.name, n, want)
		}
	}
}
