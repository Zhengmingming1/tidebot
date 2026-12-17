package app

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/power"
)

// TestDeleteTaskDropsPendingRetry: a scheduled run failed and its retry waits; the
// owner deletes the task. Before, the retry fired 1–5 minutes later, found the task
// gone and sent "Run failed" for the deleted task (policy.retries kept it until
// then). Now the delete cancels it at once, silently. Pausing still keeps it.
func TestDeleteTaskDropsPendingRetry(t *testing.T) {
	counter := filepath.Join(t.TempDir(), "fails")
	if err := os.WriteFile(counter, []byte("2"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TIDEBOT_MOCK_STEPS", "1")
	t.Setenv("TIDEBOT_MOCK_STEP_SLEEP", "0")
	t.Setenv("TIDEBOT_MOCK_FAIL_MSG", "API Error: overloaded_error")
	t.Setenv("TIDEBOT_MOCK_FAIL_COUNTER", counter)
	a := newTestApp(t)
	a.retryScale = 1.0 / 120 // backoff 1–5 min -> 0.5–2.5 s
	ctx := context.Background()
	gone, err := a.EnsureTask(ctx, "deleted", "do it", "", "", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	kept, err := a.EnsureTask(ctx, "kept", "do it", "", "", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ch := a.Events.Subscribe(64)
	a.runWithPolicy(ctx, gone, "cron", "production", 0)
	a.runWithPolicy(ctx, kept, "cron", "production", 0)
	if n := len(storedRetries(t, a)); n != 2 {
		t.Fatalf("stored retries after the failures %d, want 2", n)
	}

	if err := a.Tasks.SetStatus(ctx, gone.ID, "archived", "deleted in WebUI"); err != nil {
		t.Fatal(err)
	}
	list := storedRetries(t, a)
	if len(list) != 1 || list[0].TaskID != kept.ID {
		t.Fatalf("stored retries after the delete %+v, want only the kept task's", list)
	}
	if h := a.TaskHolds(); !h[gone.ID].RetryAt.IsZero() || h[kept.ID].RetryAt.IsZero() {
		t.Fatalf("holds after the delete %+v", h)
	}
	a.policyRuns.mu.Lock()
	timers := len(a.policyRuns.timers)
	a.policyRuns.mu.Unlock()
	if timers != 1 {
		t.Fatalf("retry timers %d, want 1", timers)
	}
	// deleting again (a stale tab) changes nothing
	if err := a.Tasks.SetStatus(ctx, gone.ID, "archived", "again"); err != nil {
		t.Fatal(err)
	}

	waitRuns(t, a, kept.ID, "succeeded", 1) // the kept task's retry still runs
	time.Sleep(3 * time.Second)             // the deleted task's retry would have fired by now
	var retries int
	_ = a.DB.QueryRow(`SELECT COUNT(*) FROM runs WHERE task_id=? AND trigger_kind='retry'`, gone.ID).Scan(&retries)
	if retries != 0 {
		t.Fatalf("retry runs of the deleted task %d, want 0", retries)
	}
	for len(ch) > 0 {
		if e := <-ch; e.Kind == EventRunFailed && e.TaskID == gone.ID {
			t.Fatalf("failure notice for the deleted task: %+v", e)
		}
	}
}

// TestRetryOfPausedOrDeletedTask: a retry that fires after its task was deleted
// (the timer had already fired, or a delete the hook did not see) runs nothing and
// sends no notice; one of a paused task still sends the earlier failure.
func TestRetryOfPausedOrDeletedTask(t *testing.T) {
	a := newTestApp(t)
	ctx := context.Background()
	gone, err := a.EnsureTask(ctx, "deleted", "do it", "", "", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	paused, err := a.EnsureTask(ctx, "paused", "do it", "", "", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a.Tasks.OnDeleted = nil
	if err := a.Tasks.SetStatus(ctx, gone.ID, "archived", "x"); err != nil {
		t.Fatal(err)
	}
	if err := a.Tasks.SetStatus(ctx, paused.ID, "paused", "x"); err != nil {
		t.Fatal(err)
	}
	if !a.taskGone(ctx, gone.ID) || a.taskGone(ctx, paused.ID) || !a.taskGone(ctx, "no-such-task") {
		t.Fatal("taskGone")
	}
	ch := a.Events.Subscribe(16)
	since := time.Now().Add(-time.Minute)
	for _, task := range []struct {
		id, name string
	}{{gone.ID, gone.Name}, {paused.ID, paused.Name}} {
		held := &Event{Kind: EventRunFailed, TaskID: task.id, TaskName: task.name}
		tk, _ := a.Store.GetTask(ctx, task.id)
		a.runRetry(ctx, *tk, "production", 1, held, since)
	}
	var got []string
	for len(ch) > 0 {
		if e := <-ch; e.Kind == EventRunFailed {
			got = append(got, e.TaskID)
		}
	}
	if len(got) != 1 || got[0] != paused.ID {
		t.Fatalf("failure notices for %v, want only the paused task", got)
	}
	var runs int
	_ = a.DB.QueryRow(`SELECT COUNT(*) FROM runs`).Scan(&runs)
	if runs != 0 {
		t.Fatalf("runs %d, want 0", runs)
	}
}

// TestDeleteTaskDropsPowerHold: a run held back to save battery whose task is
// deleted leaves the waiting set (and settings) at once; before it stayed listed
// as "a deleted task" and kept the power watcher polling until power was back.
func TestDeleteTaskDropsPowerHold(t *testing.T) {
	a := newTestApp(t)
	ctx := context.Background()
	var mu sync.Mutex
	st := power.State{Known: true, HasBattery: true, OnBattery: true, Percent: 15}
	fakePower(a, &st, &mu)
	gone, err := a.EnsureTask(ctx, "deleted", "do it", "", "", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	other, err := a.EnsureTask(ctx, "still waiting", "do it", "", "", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a.runWithPolicy(ctx, gone, "cron", "production", 0)
	a.runWithPolicy(ctx, other, "cron", "production", 0)
	if a.PowerWaiting() != 2 {
		t.Fatalf("waiting %d, want 2", a.PowerWaiting())
	}
	if err := a.Tasks.SetStatus(ctx, gone.ID, "archived", "deleted in WebUI"); err != nil {
		t.Fatal(err)
	}
	if n := a.PowerWaiting(); n != 1 {
		t.Fatalf("waiting after the delete %d, want 1", n)
	}
	v := a.powerView(ctx)
	if len(v.WaitingTasks) != 1 || v.WaitingTasks[0].ID != other.ID {
		t.Fatalf("settings list %+v", v.WaitingTasks)
	}
	restartPower(a)
	a.restorePowerDeferred(ctx)
	if a.PowerWaiting() != 1 || !a.TaskHolds()[gone.ID].PowerSince.IsZero() {
		t.Fatalf("deleted task restored: waiting %d", a.PowerWaiting())
	}
}
