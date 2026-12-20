package app

import (
	"context"
	"sync"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/db"
)

type taskPolicyLock struct {
	mu      sync.Mutex
	refs    int
	waiting bool   // its holder waits for a busy folder / pending ledger write
	waitGen uint64 // bumped whenever a holder enters a policy wait; earlier waiters on mu are absorbed
}

// policyWait is a scheduled run waiting to start, including parallel tasks
// (they have no overlap lock, but the UI still needs to see why they wait).
type policyWait struct {
	reason string
	n      int // how many of this task's runs are waiting (parallel can be > 1)
}

type policyRunState struct {
	mu      sync.Mutex
	closing bool
	locks   map[string]*taskPolicyLock
	waits   map[string]*policyWait
	// timers: pending retries, each with the "run failed" notice it carries (nil if none)
	timers map[*time.Timer]*Event
	// kept: the pending retries as stored in settings (policy.retries), so a
	// restart resumes them (see restorePolicyRetries); saveMu orders the writes
	kept map[*time.Timer]storedRetry
	// gated: retries that came due while schedules were paused or quiet hours
	// were active; parked until the hold ends (retry_gate.go)
	gated  map[*gatedRetry]struct{}
	saveMu sync.Mutex
	// dropped: failure notices whose retry will never run because tidebot is
	// quitting; flushPolicyNotices writes them before the database closes
	dropped []Event
	wg      sync.WaitGroup
}

func (a *App) enterPolicyRun(task db.Task) (func(), bool) {
	s := &a.policyRuns
	s.mu.Lock()
	if s.closing {
		s.mu.Unlock()
		return nil, false
	}
	s.wg.Add(1)
	var lock *taskPolicyLock
	var seenGen uint64
	if task.OverlapPolicy != "parallel" {
		if s.locks == nil {
			s.locks = map[string]*taskPolicyLock{}
		}
		lock = s.locks[task.ID]
		if lock == nil {
			lock = &taskPolicyLock{}
			s.locks[task.ID] = lock
		}
		if lock.waiting {
			// A run of this task already waits to start (busy folder, ledger
			// write pending). Its run row comes only when it starts, so the
			// scheduler's overlap check can't see it: without this every firing
			// meanwhile queued up here and they all ran one after another once it
			// cleared ("skip" ran N times). One waiting run stands for them.
			s.mu.Unlock()
			s.wg.Done()
			a.Log.Info("skip run: an earlier run of the task waits to start", "task_id", task.ID)
			return nil, false
		}
		seenGen = lock.waitGen
		lock.refs++
	}
	s.mu.Unlock()
	if lock != nil {
		lock.mu.Lock()
		// A firing can arrive while the holder is still trying to start its
		// first attempt (e.g. a workflow entry node hitting errAccountingPending)
		// before markPolicyWaiting sets lock.waiting. Once the holder enters a
		// policy wait, waitGen advances so any firing already queued on lock.mu
		// is absorbed instead of running a duplicate after the holder succeeds.
		s.mu.Lock()
		absorbed := lock.waitGen != seenGen
		if absorbed {
			lock.refs--
			if lock.refs == 0 {
				delete(s.locks, task.ID)
			}
			s.mu.Unlock()
			lock.mu.Unlock()
			s.wg.Done()
			a.Log.Info("skip run: an earlier run of the task waited to start", "task_id", task.ID)
			return nil, false
		}
		s.mu.Unlock()
	}
	return func() {
		if lock != nil {
			lock.mu.Unlock()
			s.mu.Lock()
			lock.refs--
			if lock.refs == 0 {
				delete(s.locks, task.ID)
			}
			s.mu.Unlock()
		}
		s.wg.Done()
	}, true
}

// markPolicyWaiting records that a scheduled run of the task is waiting to
// start, and why, so the task page can show it. The returned func clears this
// one wait. Parallel tasks have no overlap lock (every firing is its own run)
// but they are still recorded here; non-parallel tasks also set the lock's
// waiting flag so later firings keep collapsing to one run.
func (a *App) markPolicyWaiting(task db.Task, reason string) func() {
	if reason == "" {
		return func() {}
	}
	s := &a.policyRuns
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.waits == nil {
		s.waits = map[string]*policyWait{}
	}
	w := s.waits[task.ID]
	if w == nil {
		w = &policyWait{}
		s.waits[task.ID] = w
	}
	w.n++
	w.reason = reason
	if task.OverlapPolicy != "parallel" {
		if lock := s.locks[task.ID]; lock != nil {
			lock.waiting = true
			lock.waitGen++
		}
	}
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if w.n > 0 {
			w.n--
		}
		if w.n == 0 {
			delete(s.waits, task.ID)
			if lock := s.locks[task.ID]; lock != nil {
				lock.waiting = false
			}
		}
	}
}

// setPolicyWaitReason updates why a task already waiting is waiting (a busy
// folder can become a pending ledger write, or the other way around).
func (a *App) setPolicyWaitReason(taskID, reason string) {
	if reason == "" {
		return
	}
	s := &a.policyRuns
	s.mu.Lock()
	defer s.mu.Unlock()
	if w := s.waits[taskID]; w != nil {
		w.reason = reason
	}
}

// PolicyWait is why a scheduled run of the task is waiting to start (dir_busy
// or accounting_pending). Empty when it is not waiting.
func (a *App) PolicyWait(taskID string) string {
	s := &a.policyRuns
	s.mu.Lock()
	defer s.mu.Unlock()
	if w := s.waits[taskID]; w != nil {
		return w.reason
	}
	return ""
}

// PolicyWaits is the in-memory map of task IDs currently waiting to start a
// scheduled run. The WebUI reads this for task APIs and the change stream;
// there is no run row yet, so SQLite's total_changes() would miss it.
func (a *App) PolicyWaits() map[string]string {
	s := &a.policyRuns
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.waits) == 0 {
		return nil
	}
	out := make(map[string]string, len(s.waits))
	for id, w := range s.waits {
		out[id] = w.reason
	}
	return out
}

func (a *App) policyRunsClosing() bool {
	s := &a.policyRuns
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closing
}

// schedulePolicyRetry runs fn after delay unless tidebot starts quitting first.
// held is the failure notice the retry carries: a retry dropped at quit still
// sends it (see stopPolicyRuns), as a firing that failed must not end silently.
// keep (nil in tests) is the retry as stored in settings: quitting or
// restarting before it fires no longer loses it (restorePolicyRetries).
func (a *App) schedulePolicyRetry(ctx context.Context, delay time.Duration, held *Event, keep *storedRetry, fn func()) bool {
	s := &a.policyRuns
	s.mu.Lock()
	if s.closing || ctx.Err() != nil {
		s.mu.Unlock()
		return false
	}
	if s.timers == nil {
		s.timers = map[*time.Timer]*Event{}
	}
	var timer *time.Timer
	timer = time.AfterFunc(delay, func() {
		s.mu.Lock()
		_, mine := s.timers[timer]
		delete(s.timers, timer)
		_, stored := s.kept[timer]
		delete(s.kept, timer)
		s.mu.Unlock()
		if !mine {
			return // stopPolicyRuns took it, notice included
		}
		if stored {
			a.savePolicyRetries(ctx)
		}
		if ctx.Err() != nil {
			if held != nil {
				a.emitPolicyNotice(*held)
			}
			return
		}
		fn()
	})
	s.timers[timer] = held
	if keep != nil {
		if s.kept == nil {
			s.kept = map[*time.Timer]storedRetry{}
		}
		s.kept[timer] = *keep
	}
	s.mu.Unlock()
	if keep != nil {
		a.savePolicyRetries(ctx)
	}
	return true
}

// stopPolicyRuns: no new scheduled attempts. Pending retries are canceled; the
// failure notices they carried are kept for flushPolicyNotices (the notifier
// loop is already stopped at this point of a quit).
func (a *App) stopPolicyRuns() {
	s := &a.policyRuns
	s.mu.Lock()
	s.closing = true
	var notices []Event
	for timer, held := range s.timers {
		timer.Stop()
		delete(s.timers, timer)
		if held != nil {
			notices = append(notices, *held)
		}
	}
	for g := range s.gated {
		if g.timer != nil {
			g.timer.Stop()
		}
		delete(s.gated, g)
		if g.held != nil {
			notices = append(notices, *g.held)
		}
	}
	s.dropped = append(s.dropped, notices...)
	s.mu.Unlock()
	for _, ev := range notices {
		a.Events.Emit(ev)
	}
}

// emitPolicyNotice sends a scheduled run's final failure notice. While quitting it
// is also kept for flushPolicyNotices: the bus alone would lose it.
func (a *App) emitPolicyNotice(ev Event) {
	s := &a.policyRuns
	s.mu.Lock()
	if s.closing {
		s.dropped = append(s.dropped, ev)
	}
	s.mu.Unlock()
	a.Events.Emit(ev)
}

// flushPolicyNotices writes the failure notices of scheduled runs that ended by
// quitting (bell row + channels, quiet hours respected), bounded by
// shutdownWriteWait. Called after waitPolicyRuns, before the database closes.
func (a *App) flushPolicyNotices() {
	s := &a.policyRuns
	s.mu.Lock()
	notices := s.dropped
	s.dropped = nil
	s.mu.Unlock()
	if len(notices) == 0 || a.Notify == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), shutdownWriteWait)
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		quiet := ""
		if a.Auth != nil {
			quiet, _ = a.settingString(ctx, "notify.quiet")
		}
		for _, ev := range notices {
			m, ok := a.EventToMessage(ev)
			if !ok {
				continue
			}
			if _, err := a.Notify.Dispatch(ctx, m, quiet); err != nil {
				a.Log.Warn("notify at quit", "error", err)
			}
		}
	}()
	select {
	case <-done:
	case <-ctx.Done():
		a.Log.Warn("failure notices at quit timed out", "count", len(notices))
	}
}
func (a *App) waitPolicyRuns() {
	done := make(chan struct{})
	go func() { a.policyRuns.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(shutdownWriteWait):
		a.Log.Warn("task policy shutdown timed out")
	}
}
