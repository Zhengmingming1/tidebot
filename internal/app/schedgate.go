package app

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/cost"
	"github.com/Zhengmingming1/tidebot/internal/workflow"
)

// A scheduled run (cron, or its retry) can be dispatched while schedules run and
// then wait for a concurrency slot behind long runs. If "pause all" or quiet hours
// began meanwhile, it used to start when its turn came: a full run, and its cost,
// while the owner had asked scheduled runs not to start. Now such a run is checked
// again when it is about to start; if a gate holds scheduled runs it ends as
// skipped (no retry, no breaker strike, no notice) and the task is remembered, in
// memory and in settings (sched.deferred), until the pause ends (or runs out) and
// quiet hours are over. Then it runs once, by the same rules as a retry parked for
// the same gates (retry_gate.go): the task still active, no run of it succeeded
// meanwhile, missed runs not "skip", catch-up window not passed (counted from the
// end of quiet hours when quiet hours held it).
//
// Runs started by hand, buttons and webhooks are not held by these gates.

const setSchedDeferred = "sched.deferred" // task id → first hold

// errSchedHeld: a scheduled run was held back at its start because every schedule
// is paused or quiet hours are active. Shown as "skipped: <reason>".
var errSchedHeld = errors.New("schedules held")

type schedHoldRec struct {
	At    time.Time
	Quiet bool
}

type storedSchedHold struct {
	At    string `json:"at"`
	Quiet bool   `json:"quiet,omitempty"`
}

type schedHoldWatch struct {
	mu       sync.Mutex
	saveMu   sync.Mutex
	deferred map[string]schedHoldRec
	watching bool
	closed   bool
	stop     chan struct{}
	wake     chan struct{}
	wg       sync.WaitGroup
	every    time.Duration // tests shrink this
}

const schedHoldRecheck = 30 * time.Second

// schedGateHold holds back a scheduled run (cron, retry) about to start while
// every schedule is paused or quiet hours are active. nil when it may start.
func (a *App) schedGateHold(ctx context.Context, taskID, trigger string) error {
	if taskID == "" || (trigger != "cron" && trigger != "retry") || a.Sched == nil {
		return nil
	}
	why, _ := a.retryGate(time.Now())
	if why == "" {
		return nil
	}
	a.Log.Info("scheduled run held back at its start", "task_id", taskID, "why", why)
	a.deferForSchedGate(ctx, taskID, time.Now(), why == "quiet hours")
	return fmt.Errorf("%w: %s", errSchedHeld, why)
}

// workflowNodeSchedGate holds back a scheduled workflow task run whose node is
// about to start while no node of this workflow run has started yet.
func (a *App) workflowNodeSchedGate(ctx context.Context, ri workflow.RunInfo) error {
	if ri.TaskID == "" || (ri.Trigger != "cron" && ri.Trigger != "retry") {
		return nil
	}
	if wfRunOf(ri.RunID).isStarted() {
		return nil
	}
	return a.schedGateHold(ctx, ri.TaskID, ri.Trigger)
}

func (a *App) deferForSchedGate(ctx context.Context, taskID string, at time.Time, quiet bool) {
	w := &a.sgate
	w.mu.Lock()
	if w.deferred == nil {
		w.deferred = map[string]schedHoldRec{}
	}
	rec, had := w.deferred[taskID]
	if !had {
		rec = schedHoldRec{At: at}
	}
	rec.Quiet = rec.Quiet || quiet
	w.deferred[taskID] = rec
	a.startSchedHoldWatcherLocked()
	w.mu.Unlock()
	if !had || rec.Quiet != quiet {
		a.saveSchedDeferred(ctx)
	}
}

// startSchedHoldWatcherLocked starts the watcher if it isn't running. Caller holds w.mu.
func (a *App) startSchedHoldWatcherLocked() {
	w := &a.sgate
	if w.watching || w.closed || len(w.deferred) == 0 {
		return
	}
	w.watching = true
	w.stop = make(chan struct{})
	if w.wake == nil {
		w.wake = make(chan struct{}, 1)
	}
	every := w.every
	if every <= 0 {
		every = schedHoldRecheck
	}
	w.wg.Add(1)
	go a.watchSchedHolds(w.stop, every)
}

func (a *App) watchSchedHolds(stop <-chan struct{}, every time.Duration) {
	w := &a.sgate
	defer w.wg.Done()
	t := time.NewTimer(every)
	defer t.Stop()
	for {
		select {
		case <-stop:
			return
		case <-w.wake:
		case <-t.C:
		}
		a.schedHoldTick(context.Background(), time.Now())
		if !t.Stop() {
			select {
			case <-t.C:
			default:
			}
		}
		t.Reset(every)
	}
}

// wakeSchedHolds re-evaluates held scheduled runs now (pause or quiet hours changed).
func (a *App) wakeSchedHolds() {
	w := &a.sgate
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.watching || w.wake == nil {
		return
	}
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

// schedHoldTick runs the held tasks once no gate holds scheduled runs any more.
func (a *App) schedHoldTick(ctx context.Context, now time.Time) {
	w := &a.sgate
	w.mu.Lock()
	if w.closed || len(w.deferred) == 0 {
		if len(w.deferred) == 0 && w.stop != nil {
			close(w.stop)
			w.stop = nil
			w.watching = false
		}
		w.mu.Unlock()
		return
	}
	w.mu.Unlock()
	if why, _ := a.retryGate(now); why != "" {
		if why == "quiet hours" {
			// paused first, then quiet hours began: the window counts from its end
			w.mu.Lock()
			changed := false
			for id, rec := range w.deferred {
				if !rec.Quiet {
					rec.Quiet = true
					w.deferred[id] = rec
					changed = true
				}
			}
			w.mu.Unlock()
			if changed {
				a.saveSchedDeferred(ctx)
			}
		}
		return
	}
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return
	}
	ids := make([]string, 0, len(w.deferred))
	for id := range w.deferred {
		ids = append(ids, id)
	}
	released := make(map[string]schedHoldRec, len(ids))
	for _, id := range ids {
		released[id] = w.deferred[id]
		delete(w.deferred, id)
	}
	if w.stop != nil {
		close(w.stop)
		w.stop = nil
		w.watching = false
	}
	w.mu.Unlock()
	sort.Strings(ids)
	a.saveSchedDeferred(ctx)
	for _, id := range ids {
		a.catchUpAfterSchedGate(ctx, id, released[id], now)
	}
}

func (a *App) catchUpAfterSchedGate(ctx context.Context, taskID string, rec schedHoldRec, now time.Time) {
	t, err := a.Store.GetTask(ctx, taskID)
	if err != nil || t.Status != "active" {
		return
	}
	if a.taskSucceededSince(ctx, taskID, rec.At) {
		a.Log.Info("held scheduled run not caught up: a later run succeeded", "task_id", taskID)
		return
	}
	if why := a.gatedRetryExpired(ctx, taskID, rec.At, rec.Quiet, now); why != "" {
		a.Log.Info("held scheduled run not caught up", "task_id", taskID, "why", why)
		return
	}
	if a.policyRunsClosing() {
		return
	}
	a.Log.Info("schedules resumed: running held scheduled task", "task_id", taskID)
	go a.runWithPolicy(context.Background(), *t, "cron", cost.BucketProduction, 0)
}

func (a *App) saveSchedDeferred(ctx context.Context) {
	w := &a.sgate
	w.saveMu.Lock()
	defer w.saveMu.Unlock()
	w.mu.Lock()
	m := make(map[string]storedSchedHold, len(w.deferred))
	for id, rec := range w.deferred {
		m[id] = storedSchedHold{At: rec.At.UTC().Format(time.RFC3339Nano), Quiet: rec.Quiet}
	}
	w.mu.Unlock()
	if err := a.saveJSONSetting(context.WithoutCancel(ctx), setSchedDeferred, m); err != nil {
		a.Log.Warn("save held scheduled runs", "error", err)
	}
}

// restoreSchedDeferred takes back the scheduled runs a previous core held at
// their start (called at startup).
func (a *App) restoreSchedDeferred(ctx context.Context) {
	m := map[string]storedSchedHold{}
	a.loadJSONSetting(ctx, setSchedDeferred, &m)
	w := &a.sgate
	n := 0
	for id, s := range m {
		at, err := time.Parse(time.RFC3339Nano, s.At)
		if id == "" || err != nil {
			continue
		}
		w.mu.Lock()
		if w.deferred == nil {
			w.deferred = map[string]schedHoldRec{}
		}
		w.deferred[id] = schedHoldRec{At: at, Quiet: s.Quiet}
		w.mu.Unlock()
		n++
	}
	if n > 0 {
		w.mu.Lock()
		a.startSchedHoldWatcherLocked()
		w.mu.Unlock()
		a.Log.Info("held scheduled runs restored", "tasks", n)
	}
	if n != len(m) {
		a.saveSchedDeferred(ctx)
	}
}

// forgetSchedHold drops the task's held scheduled run (deleted, or a later run succeeded).
func (a *App) forgetSchedHold(ctx context.Context, taskID string) bool {
	w := &a.sgate
	w.mu.Lock()
	_, had := w.deferred[taskID]
	delete(w.deferred, taskID)
	if len(w.deferred) == 0 && w.stop != nil {
		close(w.stop)
		w.stop = nil
		w.watching = false
	}
	w.mu.Unlock()
	if had {
		a.saveSchedDeferred(ctx)
	}
	return had
}

// stopSchedHoldWatch stops the watcher; stored holds are left for the next start.
func (a *App) stopSchedHoldWatch() {
	w := &a.sgate
	w.mu.Lock()
	w.closed = true
	if w.stop != nil {
		close(w.stop)
		w.stop = nil
		w.watching = false
	}
	w.mu.Unlock()
	w.wg.Wait()
}
