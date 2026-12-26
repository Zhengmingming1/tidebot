package runner

import (
	"context"
	"errors"
	"sync"
)

// ErrStoppedByUser is the cancel cause (and returned error) of a run the user
// stopped from the WebUI or agentctl. Like ErrShuttingDown it is not a failure:
// no retry, no breaker strike, no "run failed" notice.
var ErrStoppedByUser = errors.New("run stopped by user")

// slots is the concurrency limit as a first-come, first-served queue. Unlike a
// buffered channel it knows who is waiting and in which order, so the WebUI can
// show "queued · #2" and a waiting run can be taken out of the line.
type slots struct {
	mu      sync.Mutex
	max     int
	busy    int
	waiting []*slotWaiter
}

type slotWaiter struct {
	id      string
	ready   chan struct{}
	granted bool // set under mu when the slot is handed over
}

// acquire takes a slot for runID, waiting in line while all are busy. It returns
// nil with the slot held, or the reason it gave up (ctx's cause, or errQuit when
// quit closes) without one. onQueued is called once if it has to wait, with the
// number of runs ahead of it.
func (s *slots) acquire(ctx context.Context, quit <-chan struct{}, runID string, onQueued func(ahead int)) error {
	s.mu.Lock()
	if s.busy < s.max && len(s.waiting) == 0 {
		s.busy++
		s.mu.Unlock()
		return nil
	}
	w := &slotWaiter{id: runID, ready: make(chan struct{})}
	s.waiting = append(s.waiting, w)
	ahead := len(s.waiting) - 1
	s.mu.Unlock()
	if onQueued != nil {
		onQueued(ahead)
	}
	var why error
	select {
	case <-w.ready:
		return nil
	case <-ctx.Done():
		why = context.Cause(ctx)
	case <-quit:
		why = errQuit
	}
	s.mu.Lock()
	if w.granted { // handed a slot at the same moment: pass it on
		s.mu.Unlock()
		s.release()
		return why
	}
	for i, x := range s.waiting {
		if x == w {
			s.waiting = append(s.waiting[:i], s.waiting[i+1:]...)
			break
		}
	}
	s.mu.Unlock()
	return why
}

// release frees a slot, handing it straight to the first run in line.
func (s *slots) release() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.waiting) > 0 {
		w := s.waiting[0]
		s.waiting = s.waiting[1:]
		w.granted = true
		close(w.ready)
		return
	}
	s.busy--
}

// withdraw takes runID out of the line if it is still waiting (not yet handed
// a slot) and reports whether it did. Its acquire then returns its context's
// cause; release can no longer hand it a slot.
func (s *slots) withdraw(runID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, w := range s.waiting {
		if w.id == runID && !w.granted {
			s.waiting = append(s.waiting[:i], s.waiting[i+1:]...)
			return true
		}
	}
	return false
}

// position is runID's place in line (1 = next), 0 when it isn't waiting.
func (s *slots) position(runID string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, w := range s.waiting {
		if w.id == runID {
			return i + 1
		}
	}
	return 0
}

var errQuit = errors.New("quit")

// QueuePos reports a queued run's place in line for a concurrency slot
// (1 = starts next), or 0 when the run isn't waiting.
func (r *Runner) QueuePos(runID string) int { return r.slots.position(runID) }

// Withdraw takes a run of this process that is still waiting for a slot out of
// the line at once and ends it as skipped with why ("skipped: <why>"), as if
// BeforeStart had said no when its turn came: never started, no cost. Used when
// what the run was for went away (its task was deleted), so the run page stops
// showing it as queued and the runs behind it move up now rather than when a
// slot frees. False if the run isn't waiting here (already running, finished,
// or another process's); a running run is only ever stopped by Cancel.
func (r *Runner) Withdraw(runID string, why error) bool {
	if why == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	c, ok := r.cancels[runID]
	if !ok || !r.slots.withdraw(runID) {
		return false
	}
	c(withdrawnError{why: why})
	return true
}

// withdrawnError is the cancel cause of a run taken out of the line by Withdraw.
type withdrawnError struct{ why error }

func (w withdrawnError) Error() string { return w.why.Error() }
func (w withdrawnError) Unwrap() error { return w.why }

// YieldSlot, returned from Options.AtStart, tells RunOnce to release its
// concurrency slot, wait for wait(ctx) without holding a slot, and then
// re-acquire a slot and re-run StartCheck, BeforeStart, and AtStart.
// If wait returns a non-nil error, RunOnce finishes the run unstarted (when
// canceled or shutting down) or skipped.
func YieldSlot(wait func(context.Context) error) error {
	return YieldSlotFor("", wait)
}

// YieldSlotFor is YieldSlot with a reason QueueWait reports while the run waits
// without a slot, so the UI can say what it is waiting for instead of "queued"
// ("budget": a parallel workflow node waiting for a sibling node's budget hold).
func YieldSlotFor(reason string, wait func(context.Context) error) error {
	if wait == nil {
		return nil
	}
	return &yieldSlotError{wait: wait, reason: reason}
}

type yieldSlotError struct {
	wait   func(context.Context) error
	reason string
}

// QueueWait reports why a run of this process is waiting without a concurrency
// slot after yielding it ("" when it isn't).
func (r *Runner) QueueWait(runID string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.yields[runID]
}

func (r *Runner) setYield(runID, reason string) {
	if reason == "" {
		return
	}
	r.mu.Lock()
	if r.yields == nil {
		r.yields = map[string]string{}
	}
	r.yields[runID] = reason
	r.mu.Unlock()
}

func (r *Runner) clearYield(runID string) {
	r.mu.Lock()
	delete(r.yields, runID)
	r.mu.Unlock()
}

func (e *yieldSlotError) Error() string { return "yield slot" }
