package app

import (
	"context"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/db"
)

// Automatic retries of failed scheduled runs (1–5 minutes later) are scheduled
// work too: when every schedule is paused ("pause all") or quiet hours are active,
// a retry whose timer fires must not start and spend tokens, nor emit a failure
// notice into quiet hours. Instead it stays parked (in memory and in settings
// policy.retries) until the pause or quiet window ends (or is turned off), then
// follows the same runnability, superseding and missed-run rules as a resumed
// retry (retry_supersede.go, policy_retry_store.go).
//
// Same idea as powersave.go holding battery-deferred runs across quiet hours and
// "pause all", and Sidekiq's retry set keeping deferred work in the store until
// it is eligible to run.

type gatedRetry struct {
	ctx     context.Context
	task    db.Task
	bucket  string
	attempt int
	held    *Event
	since   time.Time
	due     time.Time // original due time (for catch-up window on wake)
	quiet   bool      // held at least once by quiet hours (grace counts from quiet end)
	keep    storedRetry
	timer   *time.Timer // non-nil when the hold has a known end time
}

// retryGate reports whether a scheduled retry must wait at now because every
// schedule is paused or quiet hours are active, and when that hold is known to
// end (zero for a manual pause with no end time).
func (a *App) retryGate(now time.Time) (why string, until time.Time) {
	if a.Sched == nil {
		return "", time.Time{}
	}
	if p, u := a.Sched.PauseState(now); p {
		return "schedules paused", u
	}
	if q, end := a.Sched.QuietState(now); q {
		return "quiet hours", end
	}
	return "", time.Time{}
}

// parkPolicyRetry holds a due retry while schedules are paused or quiet hours
// are active. Returns false only when tidebot is quitting or ctx is canceled.
func (a *App) parkPolicyRetry(ctx context.Context, task db.Task, bucket string, attempt int, held *Event, since, due time.Time, quiet bool, until time.Time) bool {
	s := &a.policyRuns
	s.mu.Lock()
	if s.closing || ctx.Err() != nil {
		s.mu.Unlock()
		return false
	}
	keepDue := due
	if !until.IsZero() {
		keepDue = until
	}
	if keepDue.IsZero() {
		keepDue = time.Now()
	}
	g := &gatedRetry{
		ctx:     ctx,
		task:    task,
		bucket:  bucket,
		attempt: attempt,
		held:    held,
		since:   since,
		due:     due,
		quiet:   quiet,
		keep: storedRetry{
			TaskID:  task.ID,
			Attempt: attempt,
			Bucket:  bucket,
			Due:     keepDue.UTC().Format(time.RFC3339),
			Since:   since.UTC().Format(time.RFC3339),
		},
	}
	if s.gated == nil {
		s.gated = map[*gatedRetry]struct{}{}
	}
	s.gated[g] = struct{}{}
	if !until.IsZero() {
		delay := time.Until(until)
		if delay < time.Millisecond {
			delay = time.Millisecond
		}
		g.timer = time.AfterFunc(delay, func() { a.fireGatedRetry(g) })
	}
	s.mu.Unlock()
	a.savePolicyRetries(ctx)
	return true
}

func (a *App) fireGatedRetry(g *gatedRetry) {
	s := &a.policyRuns
	s.mu.Lock()
	if s.closing {
		s.mu.Unlock()
		return
	}
	if _, ok := s.gated[g]; !ok {
		s.mu.Unlock()
		return
	}
	delete(s.gated, g)
	if g.timer != nil {
		g.timer.Stop()
	}
	s.wg.Add(1)
	s.mu.Unlock()
	defer s.wg.Done()
	a.savePolicyRetries(g.ctx)
	a.resumeGatedRetry(g)
}

// wakeGatedRetries re-evaluates retries parked for "pause all" or quiet hours
// (called when a schedule pause ends/changes or quiet hours are updated).
func (a *App) wakeGatedRetries(ctx context.Context) {
	s := &a.policyRuns
	s.mu.Lock()
	if s.closing || len(s.gated) == 0 {
		s.mu.Unlock()
		return
	}
	list := make([]*gatedRetry, 0, len(s.gated))
	for g := range s.gated {
		if g.timer != nil {
			g.timer.Stop()
		}
		delete(s.gated, g)
		list = append(list, g)
	}
	s.wg.Add(len(list))
	s.mu.Unlock()
	a.savePolicyRetries(ctx)
	for _, g := range list {
		go func(g *gatedRetry) {
			defer s.wg.Done()
			a.resumeGatedRetry(g)
		}(g)
	}
}

func (a *App) resumeGatedRetry(g *gatedRetry) {
	if a.policyRunsClosing() || g.ctx.Err() != nil {
		if g.held != nil {
			a.emitPolicyNotice(*g.held)
		}
		return
	}
	if !a.taskStillRunnable(g.ctx, g.task.ID, "retry") {
		if a.taskGone(g.ctx, g.task.ID) {
			a.Log.Info("pending retry moot", "task_id", g.task.ID, "why", "task deleted")
		} else {
			a.Log.Info("pending retry moot", "task_id", g.task.ID, "why", "task not active")
			if g.held != nil {
				a.emitPolicyNotice(*g.held)
			}
		}
		return
	}
	if why, rescued := a.retrySuperseded(g.ctx, g.task.ID, g.since); why != "" {
		a.Log.Info("pending retry moot", "task_id", g.task.ID, "why", why)
		if !rescued && g.held != nil {
			a.emitPolicyNotice(*g.held)
		}
		return
	}
	now := time.Now()
	if why, until := a.retryGate(now); why != "" {
		a.Log.Info("pending retry held", "task_id", g.task.ID, "why", why)
		if !a.parkPolicyRetry(g.ctx, g.task, g.bucket, g.attempt, g.held, g.since, g.due, g.quiet || why == "quiet hours", until) && g.held != nil {
			a.emitPolicyNotice(*g.held)
		}
		return
	}
	if why := a.gatedRetryExpired(g.ctx, g.task.ID, g.due, g.quiet, now); why != "" {
		a.Log.Info("pending retry not caught up", "task_id", g.task.ID, "why", why)
		if g.held != nil {
			a.emitPolicyNotice(*g.held)
		}
		return
	}
	a.runPolicyAttempt(g.ctx, g.task, "retry", g.bucket, g.attempt, g.held)
}

func (a *App) gatedRetryExpired(ctx context.Context, taskID string, due time.Time, quiet bool, now time.Time) string {
	if a.Policy == nil {
		return ""
	}
	ref := due
	if quiet && a.Sched != nil {
		// Held through quiet hours: the catch-up window counts from when they ended
		// (same rule as powersave.go catchUpAfterPower).
		if end := a.Sched.Quiet().LastEnd(now, a.Loc()); end.After(ref) {
			ref = end
		}
	}
	p := a.Policy.Get(ctx, taskID)
	if p.Catchup == "skip" {
		return "missed runs: skip"
	}
	if !ref.IsZero() && now.Sub(ref) > time.Duration(p.CatchupGraceMinutes)*time.Minute {
		return "catch-up window passed"
	}
	return ""
}
