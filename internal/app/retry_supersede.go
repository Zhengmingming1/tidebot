package app

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/db"
)

// A scheduled run that failed waits 1–5 minutes for its automatic retry. If the
// task succeeds meanwhile (the owner pressed "Run now" after seeing the failure,
// a button or webhook ran it, or its next slot came), the retry has nothing left
// to fix. Before, it ran anyway: one more full run (and its cost) right after the
// owner's successful one, and the task page kept showing "retry at HH:MM" until it
// did. Now a run of the task that succeeds cancels the pending retry at once, and a
// retry checks again when it fires and before it starts after waiting for a busy
// folder (the owner's run may still have been going then). A retry made moot by a
// success sends no failure notice: the task recovered, as when the retry itself
// succeeds. One made moot by a later scheduled run that has not succeeded yet still
// sends the earlier failure's notice; the later run reports its own outcome.
//
// Same idea as uptime-kuma's monitor loop (louislam/uptime-kuma
// server/model/monitor.js, beat(): an UP beat sets retries = 0, and
// isImportantBeat treats PENDING -> UP as not worth a notice): a success while
// retries are pending ends the retrying and the pending failure stays unsent. The
// rules for which runs count are tidebot's own.

// notRescueKinds are the trigger kinds whose success says nothing about the task's
// own run: runs of a not-yet-adopted copy (dry run, optimizer variant), a workflow's
// node runs, helper runs behind a dialog, session turns.
var notRescueKinds = map[string]bool{"workflow": true, "amend_structure": true, "dry_run": true,
	"optimization": true, "skill_set_eval": true, "plugin_ai": true, "dependency_check": true, "session": true}

// notRescueSQL is notRescueKinds as an SQL list ('a', 'b', …), sorted.
var notRescueSQL = func() string {
	kinds := make([]string, 0, len(notRescueKinds))
	for k := range notRescueKinds {
		kinds = append(kinds, "'"+k+"'")
	}
	sort.Strings(kinds)
	return strings.Join(kinds, ", ")
}()

// rescuesRetry reports whether a run of this trigger that succeeded makes the
// task's pending retry moot.
func rescuesRetry(taskID, trigger string) bool {
	return taskID != "" && !notRescueKinds[trigger]
}

// cancelPendingRetries stops the task's pending retries after one of its runs
// succeeded (see above). Their failure notices are dropped with them. A retry
// whose timer already fired is caught by retrySuperseded when it goes to start.
func (a *App) cancelPendingRetries(ctx context.Context, taskID string) {
	if n := a.dropPendingRetries(ctx, taskID); n > 0 {
		a.Log.Info("pending retry canceled: a later run succeeded", "task_id", taskID, "count", n)
	}
}

// dropPendingRetries stops the task's pending retry timers (and the notices they
// carry), updates settings and returns how many it stopped.
func (a *App) dropPendingRetries(ctx context.Context, taskID string) int {
	s := &a.policyRuns
	s.mu.Lock()
	n := 0
	for timer, r := range s.kept {
		if r.TaskID != taskID || !timer.Stop() {
			continue
		}
		delete(s.kept, timer)
		delete(s.timers, timer)
		n++
	}
	for g := range s.gated {
		if g.task.ID != taskID {
			continue
		}
		if g.timer != nil {
			g.timer.Stop()
		}
		delete(s.gated, g)
		n++
	}
	s.mu.Unlock()
	if n > 0 {
		a.savePolicyRetries(ctx)
	}
	return n
}

// retrySinceKey carries, on a retry's context, when the failed attempt gave up.
type retrySinceKey struct{}

// runRetry is a pending retry firing: it runs the attempt unless a later run made
// it moot (retrySuperseded) or schedules are paused / quiet hours are active.
func (a *App) runRetry(ctx context.Context, task db.Task, bucket string, attempt int, held *Event, since time.Time) {
	a.runRetryDue(ctx, task, bucket, attempt, held, since, time.Now())
}

func (a *App) runRetryDue(ctx context.Context, task db.Task, bucket string, attempt int, held *Event, since, due time.Time) {
	ctx = context.WithValue(ctx, retrySinceKey{}, since)
	if !a.taskStillRunnable(ctx, task.ID, "retry") {
		// Paused or deleted while the retry waited. The runner only checks this
		// for a run that queued for a slot, so a retry that got one at once ran
		// anyway (a paused task ran, and cost, 1–5 minutes later). A paused task's
		// earlier failure is still the news; a deleted task's is not.
		if a.taskGone(ctx, task.ID) {
			a.Log.Info("pending retry moot", "task_id", task.ID, "why", "task deleted")
			return
		}
		a.Log.Info("pending retry moot", "task_id", task.ID, "why", "task paused")
		if held != nil {
			a.emitPolicyNotice(*held)
		}
		return
	}
	if why, rescued := a.retrySuperseded(ctx, task.ID, since); why != "" {
		a.Log.Info("pending retry moot", "task_id", task.ID, "why", why)
		if !rescued && held != nil {
			a.emitPolicyNotice(*held)
		}
		return
	}
	now := time.Now()
	if why, until := a.retryGate(now); why != "" {
		a.Log.Info("pending retry held", "task_id", task.ID, "why", why)
		if !a.parkPolicyRetry(ctx, task, bucket, attempt, held, since, due, why == "quiet hours", until) && held != nil {
			a.emitPolicyNotice(*held)
		}
		return
	}
	a.runPolicyAttempt(ctx, task, "retry", bucket, attempt, held)
}

// retrySuperseded says why the task's retry of a failure at since is moot ("" =
// it is not), and whether that is because a later run succeeded.
func (a *App) retrySuperseded(ctx context.Context, taskID string, since time.Time) (string, bool) {
	if a.DB == nil {
		return "", false
	}
	if a.taskSucceededSince(ctx, taskID, since) {
		return "a later run succeeded", true
	}
	if a.scheduledRunSince(ctx, taskID, since) {
		return "a later scheduled run started", false
	}
	return "", false
}

// taskSucceededSince reports whether a run of the task that counts as its own
// (rescuesRetry) finished successfully after since.
func (a *App) taskSucceededSince(ctx context.Context, taskID string, since time.Time) bool {
	if a.DB == nil {
		return false
	}
	at := since.UTC().Format(time.RFC3339Nano)
	var n int
	err := a.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM runs WHERE task_id=? AND status='succeeded'
AND trigger_kind NOT IN (`+notRescueSQL+`) AND finished_at IS NOT NULL AND finished_at<>'' AND julianday(finished_at) > julianday(?)`, taskID, at).Scan(&n)
	if err == nil && n > 0 {
		return true
	}
	// a workflow task's run is a workflow run (its node runs are not the task's)
	err = a.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM workflow_runs WHERE task_id=? AND status='succeeded'
AND finished_at IS NOT NULL AND finished_at<>'' AND julianday(finished_at) > julianday(?)`, taskID, at).Scan(&n)
	return err == nil && n > 0
}

// taskRecovered is called when a run of the task that counts as its own
// succeeded: whatever tidebot had promised to run again for an earlier slot (a
// pending retry, a run held back to save battery) has nothing left to do.
func (a *App) taskRecovered(ctx context.Context, taskID string) {
	a.cancelPendingRetries(ctx, taskID)
	a.dropPowerHold(ctx, taskID)
	if a.forgetSchedHold(ctx, taskID) {
		a.Log.Info("held scheduled run dropped: a later run succeeded", "task_id", taskID)
	}
}
