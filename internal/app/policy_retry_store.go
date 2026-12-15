package app

import (
	"context"
	"sort"
	"time"
)

// Automatic retries of scheduled runs (1–5 minutes after a retryable failure) are
// timers in memory. The cron slot that failed is already used, so quitting or
// restarting tidebot while a retry waits used to drop it for good: the task did not
// run again until its next slot (a daily task lost a day), and only the failure
// notice written at quit told of it. The pending retries are now also kept in
// settings (policy.retries) and resumed at startup, by the same rules as a missed
// schedule: the task must still be active, its missed-runs policy not "skip", and
// the catch-up window (counted from when the retry was due) not passed. A
// scheduled run that started after the failure (the next slot, a catch-up) makes
// the retry moot.
//
// Same idea as Sidekiq's retry set (sidekiq/sidekiq lib/sidekiq/job_retry.rb):
// a job waiting for its retry lives in the store with its due time, not in the
// process, so a restart picks it up. The rules for resuming are tidebot's own.

const setPolicyRetries = "policy.retries"

// retryResumeDelay is the shortest wait for a retry resumed at startup, so the
// scheduler and the rest of the core are up first (a var for tests).
var retryResumeDelay = time.Minute

// storedRetry is one pending retry in settings.
type storedRetry struct {
	TaskID  string `json:"task_id"`
	Attempt int    `json:"attempt"` // the attempt it runs (1 = first retry)
	Bucket  string `json:"bucket"`
	Due     string `json:"due"`   // RFC 3339 UTC
	Since   string `json:"since"` // when the failed attempt gave up (RFC 3339 UTC)
}

func newStoredRetry(taskID string, attempt int, bucket string, since time.Time, delay time.Duration) storedRetry {
	return storedRetry{TaskID: taskID, Attempt: attempt, Bucket: bucket,
		Due:   since.Add(delay).UTC().Format(time.RFC3339),
		Since: since.UTC().Format(time.RFC3339)}
}

// savePolicyRetries writes the pending retries to settings. Once tidebot is
// quitting the stored set is left as it was: the retries stopped by the quit are
// exactly the ones the next start resumes.
func (a *App) savePolicyRetries(ctx context.Context) {
	if a.Auth == nil {
		return
	}
	s := &a.policyRuns
	s.saveMu.Lock()
	defer s.saveMu.Unlock()
	s.mu.Lock()
	if s.closing {
		s.mu.Unlock()
		return
	}
	list := make([]storedRetry, 0, len(s.kept))
	for _, r := range s.kept {
		list = append(list, r)
	}
	s.mu.Unlock()
	sort.Slice(list, func(i, j int) bool {
		if list[i].Due != list[j].Due {
			return list[i].Due < list[j].Due
		}
		return list[i].TaskID < list[j].TaskID
	})
	if err := a.saveJSONSetting(context.WithoutCancel(ctx), setPolicyRetries, list); err != nil {
		a.Log.Warn("save pending retries", "error", err)
	}
}

// restorePolicyRetries resumes the retries a previous core had pending (called at
// startup). Each waits until it was due, at least retryResumeDelay; the ones that
// may no longer run are dropped (their failure notice went out at quit).
func (a *App) restorePolicyRetries(ctx context.Context) {
	if a.Auth == nil {
		return
	}
	var list []storedRetry
	a.loadJSONSetting(ctx, setPolicyRetries, &list)
	now := time.Now()
	resumed := 0
	for _, r := range list {
		due, err1 := time.Parse(time.RFC3339, r.Due)
		since, err2 := time.Parse(time.RFC3339, r.Since)
		if r.TaskID == "" || r.Attempt < 1 || err1 != nil || err2 != nil {
			continue
		}
		if why := a.retryMoot(ctx, r.TaskID, due, now); why != "" {
			a.Log.Info("pending retry not resumed", "task_id", r.TaskID, "why", why)
			continue
		}
		t, err := a.Store.GetTask(ctx, r.TaskID)
		if err != nil {
			continue
		}
		delay := due.Sub(now)
		if delay < retryResumeDelay {
			delay = retryResumeDelay
		}
		task, attempt, bucket := *t, r.Attempt, r.Bucket
		keep := newStoredRetry(task.ID, attempt, bucket, since, now.Add(delay).Sub(since))
		rctx := context.WithValue(context.Background(), failureSinkKey{}, (*failureSink)(nil))
		if a.schedulePolicyRetry(rctx, delay, nil, &keep, func() {
			if a.scheduledRunSince(rctx, task.ID, since) {
				a.Log.Info("pending retry moot: a later scheduled run started", "task_id", task.ID)
				return
			}
			a.runPolicyAttempt(rctx, task, "retry", bucket, attempt, nil)
		}) {
			resumed++
		}
	}
	if resumed != len(list) {
		a.savePolicyRetries(ctx) // drop the ones not resumed
	}
	if resumed > 0 {
		a.Log.Info("pending retries resumed", "count", resumed)
	}
}

// retryMoot says why a stored retry may not run any more ("" = it may).
func (a *App) retryMoot(ctx context.Context, taskID string, due, now time.Time) string {
	t, err := a.Store.GetTask(ctx, taskID)
	if err != nil {
		return "task gone"
	}
	if t.Status != "active" {
		return "task not active"
	}
	if a.Policy != nil {
		p := a.Policy.Get(ctx, taskID)
		if p.Catchup == "skip" {
			return "missed runs: skip"
		}
		if now.Sub(due) > time.Duration(p.CatchupGraceMinutes)*time.Minute {
			return "catch-up window passed"
		}
	}
	return ""
}

// scheduledRunSince reports whether a scheduled run of the task (a later slot or
// a catch-up) was created after since.
func (a *App) scheduledRunSince(ctx context.Context, taskID string, since time.Time) bool {
	var n int
	err := a.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM runs WHERE task_id=? AND trigger_kind='cron' AND created_at > ?`,
		taskID, since.UTC().Format(time.RFC3339)).Scan(&n)
	return err == nil && n > 0
}
