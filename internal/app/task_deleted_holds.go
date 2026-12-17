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
