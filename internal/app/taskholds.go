package app

import (
	"time"

	"github.com/Zhengmingming1/tidebot/internal/webui"
)

// TaskHolds lists the tasks that tidebot has promised to run again before their
// next scheduled slot: a pending automatic retry of a failed scheduled run, or a
// scheduled run held back to save battery that runs once power is back. Both
// live outside the runs table (a timer, the power watcher), so without this the
// task pages showed only the failed / skipped run and "next: tomorrow 09:00",
// as if the slot were simply lost. So is a scheduled run held at its slot by
// "pause all" or quiet hours (sched.deferred), which runs once both are over. Read from memory: the same sets kept in
// settings (policy.retries, power.deferred) for a restart.
func (a *App) TaskHolds() map[string]webui.TaskHold {
	out := map[string]webui.TaskHold{}
	s := &a.policyRuns
	s.mu.Lock()
	if !s.closing {
		addRetry := func(r storedRetry) {
			due, err := time.Parse(time.RFC3339, r.Due)
			if err != nil || r.TaskID == "" {
				return
			}
			h := out[r.TaskID]
			if h.RetryAt.IsZero() || due.Before(h.RetryAt) {
				h.RetryAt, h.RetryAttempt = due, r.Attempt
			}
			out[r.TaskID] = h
		}
		for _, r := range s.kept {
			addRetry(r)
		}
		for g := range s.gated {
			addRetry(g.keep)
		}
	}
	s.mu.Unlock()
	w := &a.power
	w.mu.Lock()
	for id, at := range w.deferred {
		h := out[id]
		h.PowerSince = at
		out[id] = h
	}
	w.mu.Unlock()
	g := &a.sgate
	g.mu.Lock()
	held := make(map[string]time.Time, len(g.deferred))
	for id, rec := range g.deferred {
		held[id] = rec.At
	}
	g.mu.Unlock()
	if len(held) > 0 {
		why, until := a.schedHoldRelease(time.Now())
		for id, at := range held {
			h := out[id]
			h.SchedSince, h.SchedUntil, h.SchedWhy = at, until, why
			out[id] = h
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// schedHoldRelease says what holds the scheduled runs kept in sched.deferred
// right now ("paused" / "quiet", "" when neither) and when that is known to end.
// A timed pause that ends inside quiet hours, or quiet hours that begin before
// the pause ends, push the end to when both are over. A manual pause has no end.
func (a *App) schedHoldRelease(now time.Time) (string, time.Time) {
	if a.Sched == nil {
		return "", time.Time{}
	}
	p, pu := a.Sched.PauseState(now)
	q, qe := a.Sched.QuietState(now)
	switch {
	case p && pu.IsZero():
		return "paused", time.Time{}
	case p:
		end := pu
		if qq, qqe := a.Sched.QuietState(pu); qq && qqe.After(end) {
			end = qqe
		}
		if q && qe.After(end) {
			end = qe
		}
		return "paused", end
	case q:
		return "quiet", qe
	}
	return "", time.Time{}
}
