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
// as if the slot were simply lost. Read from memory: the same sets kept in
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
	if len(out) == 0 {
		return nil
	}
	return out
}
