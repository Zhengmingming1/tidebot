package app

import (
	"context"
	"testing"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/db"
	"github.com/Zhengmingming1/tidebot/internal/scheduler"
)

// TestSchedDueCountIncludesHeldQueuedAndGatedRetries verifies that SchedPause.Due
// and QuietView.Due include active tasks held in sgate.deferred (queued runs held
// at start) and policyRuns.gated (scheduled retries parked for the gate), even
// though their next_run_at has already moved to a future slot — while deduplicating
// tasks present in multiple sets and excluding paused or deleted tasks.
func TestSchedDueCountIncludesHeldQueuedAndGatedRetries(t *testing.T) {
	a := newTestApp(t)
	ctx := context.Background()

	mk := func(name string, next time.Time) db.Task {
		t.Helper()
		tk, err := a.EnsureTask(ctx, name, "x", "0 * * * *", "", t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		if err := a.Store.UpdateTaskSchedule(ctx, tk.ID, nil, &next); err != nil {
			t.Fatal(err)
		}
		return tk
	}

	now := time.Now()
	past := now.Add(-10 * time.Minute)
	future := now.Add(time.Hour)

	_ = mk("due-past", past)
	tHeld := mk("held-queued", future)
	tGated := mk("held-retry", future)
	tBoth := mk("both-past-and-held", past)
	tPaused := mk("paused-but-held", future)
	if _, err := a.DB.ExecContext(ctx, `UPDATE tasks SET status='paused' WHERE id=?`, tPaused.ID); err != nil {
		t.Fatal(err)
	}

	a.sgate.mu.Lock()
	a.sgate.deferred = map[string]schedHoldRec{
		tHeld.ID:           {At: now.Add(-2 * time.Minute), Quiet: true},
		tBoth.ID:           {At: now.Add(-2 * time.Minute), Quiet: true},
		tPaused.ID:         {At: now.Add(-2 * time.Minute), Quiet: true},
		"task_deleted_xxx": {At: now.Add(-2 * time.Minute), Quiet: true},
	}
	a.sgate.mu.Unlock()

	// Quiet hours active around now before holding the queued run and retry.
	locNow := now.In(a.Loc())
	if _, err := a.SetQuiet(ctx, scheduler.Quiet{
		On:   true,
		From: locNow.Add(-time.Hour).Format("15:04"),
		To:   locNow.Add(time.Hour).Format("15:04"),
	}); err != nil {
		t.Fatal(err)
	}

	a.policyRuns.mu.Lock()
	a.policyRuns.gated = map[*gatedRetry]struct{}{
		{ctx: ctx, task: tGated, due: now, quiet: true}:                        {},
		{ctx: ctx, task: db.Task{ID: "task_deleted_2"}, due: now, quiet: true}: {},
	}
	a.policyRuns.mu.Unlock()
	if qv := a.QuietView(ctx); !qv.Active || qv.Due != 4 {
		t.Fatalf("QuietView.Due=%d (active=%v), want 4", qv.Due, qv.Active)
	}
	if sp := a.SchedPauseBrief(ctx); sp.Paused || sp.QuietUntil == "" || sp.Due != 4 {
		t.Fatalf("SchedPauseBrief (quiet) Due=%d, want 4 (%+v)", sp.Due, sp)
	}

	// Pause all schedules: same 4 active tasks counted.
	if _, err := a.SetSchedPause(ctx, true, "1h"); err != nil {
		t.Fatal(err)
	}
	a.policyRuns.wg.Wait()
	if sp := a.SchedPause(ctx); !sp.Paused || sp.Due != 4 {
		t.Fatalf("SchedPause (paused) Due=%d, want 4 (%+v)", sp.Due, sp)
	}
}
