package app

import (
	"context"
	"database/sql"
	"errors"
)

// Deleting or pausing a task left what tidebot had promised to run for it outside
// the runs table in place: a pending automatic retry (in memory and in settings
// policy.retries) and a scheduled run held back to save battery (power.deferred).
// The retry still fired 1–5 minutes later and, when it got a run slot at once,
// ran the deleted or paused task (the runner checks the task's status only for a
// run that queued for a slot): one more full run, and its cost, of a task the
// owner had just stopped. The held-back run kept the power watcher checking once a
// minute and Settings › General › Power listing "a deleted task" until power came
// back. Now:
//   - deleting the task (any path: task page, batch, agentctl, pack removal, a
//     failed import) drops both at once, with the failure notice the retry carried;
//   - a retry checks the task when it fires: a deleted task ends silently, a paused
//     one runs nothing and sends the earlier failure's notice (the failure is still
//     the news). A paused task resumed before the retry is due keeps its retry, as a
//     retry restored at startup does (retryMoot).
//
// Same idea as Sidekiq's retry set (sidekiq/sidekiq lib/sidekiq/api.rb, RetrySet /
// SortedEntry#delete): pending work is an entry in a store that is removed when
// what it refers to goes, not left for the worker to trip over.

// taskDeleted forgets the task's pending retries and held-back run.
func (a *App) taskDeleted(ctx context.Context, taskID string) {
	if n := a.dropPendingRetries(ctx, taskID); n > 0 {
		a.Log.Info("pending retry canceled: task deleted", "task_id", taskID, "count", n)
	}
	if a.forgetPowerHold(ctx, taskID) {
		a.Log.Info("held-back run dropped: task deleted", "task_id", taskID)
	}
	if a.forgetSchedHold(ctx, taskID) {
		a.Log.Info("held scheduled run dropped: task deleted", "task_id", taskID)
	}
	if n := a.withdrawQueuedRuns(ctx, taskID); n > 0 {
		a.Log.Info("queued runs withdrawn: task deleted", "task_id", taskID, "count", n)
	}
}

// withdrawQueuedRuns ends the task's runs that are still waiting for a slot in
// this process as "skipped: task deleted" right away. Before, they stayed
// "queued" on the run page (and in the queue count, ahead of other tasks' runs
// in the "N ahead" line) until a slot freed — possibly an hour behind a long run
// — and were skipped only then (taskStartRefusal). The outcome is the same
// (never started, no cost, no notice, no retry, no breaker strike; a workflow
// node run ends its workflow run canceled), it just shows when the owner
// deleted the task. Runs already going are left to finish, as the delete dialog
// says; a run queued in another process is still skipped at its slot.
//
// Same idea as Sidekiq's queue API (sidekiq/sidekiq lib/sidekiq/api.rb,
// JobRecord#delete: a job still waiting in a queue is removed from the list
// itself, LREM, instead of being left for a worker to pick up and drop).
func (a *App) withdrawQueuedRuns(ctx context.Context, taskID string) int {
	if a.Runner == nil || a.DB == nil || taskID == "" {
		return 0
	}
	rows, err := a.DB.QueryContext(ctx, `SELECT id FROM runs WHERE task_id=? AND status='queued'`, taskID)
	if err != nil {
		a.Log.Warn("list queued runs of deleted task failed", "task_id", taskID, "error", err)
		return 0
	}
	var ids []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	n := 0
	for _, id := range ids {
		if a.Runner.Withdraw(id, errTaskDeleted) {
			n++
		}
	}
	return n
}

// taskGone reports whether the task was deleted (or never existed). A read
// error is not "gone": a failure notice must not be lost to a busy database.
func (a *App) taskGone(ctx context.Context, taskID string) bool {
	if a.Store == nil || taskID == "" {
		return false
	}
	t, err := a.Store.GetTask(ctx, taskID)
	if errors.Is(err, sql.ErrNoRows) {
		return true
	}
	return err == nil && t.Status == "archived"
}
