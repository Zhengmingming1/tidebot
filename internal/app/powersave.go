package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/cost"
	"github.com/Zhengmingming1/tidebot/internal/power"
	"github.com/Zhengmingming1/tidebot/internal/workflow"
)

// Power saving for laptops (final-plan §12 "电源感知"): a Claude Code session keeps a
// CPU core busy for minutes, so on an unplugged laptop scheduled runs of tasks that
// can wait are held back. Each task has a priority (task form): urgent always runs,
// normal waits while the battery is low (≤ 20 % or the OS power saver is on), and
// background only runs on mains power. Settings › General › Power picks how strict
// that is, or turns it off.
//
// Only scheduled runs (cron and their retries) are held: a run you start yourself,
// a button, a webhook or a plugin trigger always starts. A held run ends as skipped
// with the reason (no retry, no failure strike) and the task is remembered; once
// power is back, each remembered task runs once, unless its "missed runs" policy is
// "skip" or the catch-up window has passed (the same rules as a missed schedule).
// The waiting tasks are kept in settings (power.deferred), so quitting or
// restarting tidebot while they wait doesn't drop them: the cron slot was already
// used, so nothing else would run them before the next one.
// A run of the task that succeeds while it waits (you pressed "Run now", a
// button, a webhook, a later slot) ends the wait: catching up after it would only
// run the task twice (same rule as a pending retry, retry_supersede.go).
//
// Idea from Duplicati (Library/Main/Options.cs "disable-on-battery": only scheduled
// backups are skipped, manual ones run; Library/Utility/Power/*: unknown power source
// = proceed). The battery threshold and the per-task tiers are tidebot's own.

const (
	setPowerMode     = "power.mode"
	setPowerDeferred = "power.deferred" // task id → first held-back run (RFC 3339 UTC)
	PowerModeOff     = "off"            // never hold runs back
	PowerModeLow     = "low"            // default: background waits on battery, normal when low
	PowerModeBattery = "battery"        // on battery only urgent tasks run
	DefaultPowerMode = PowerModeLow
	lowBatteryPct    = 20
	powerCacheFor    = 15 * time.Second
	powerRecheck     = time.Minute
)

// errPowerSaving: a scheduled run was held back to save battery. The message is
// "power saving: <battery|low|saver> <percent>", shown in the viewer's language.
var errPowerSaving = errors.New("power saving")

type powerWatch struct {
	mu       sync.Mutex
	saveMu   sync.Mutex         // orders writes of deferred to settings
	read     func() power.State // tests swap this
	cached   power.State
	at       time.Time
	deferred map[string]time.Time // task id → first held-back run
	watching bool
	closed   bool
	stop     chan struct{} // closes the active watchPower goroutine (nil when !watching)
	wg       sync.WaitGroup
	every    time.Duration // tests shrink this
}

// stopWatcherLocked signals the active watchPower goroutine (if any) to exit
// and clears watching. Caller must hold w.mu.
func (w *powerWatch) stopWatcherLocked() {
	if w.stop != nil {
		close(w.stop)
		w.stop = nil
	}
	w.watching = false
}

func validPowerMode(m string) bool {
	return m == PowerModeOff || m == PowerModeLow || m == PowerModeBattery
}

// PowerMode is the stored mode or the default.
func (a *App) PowerMode(ctx context.Context) string {
	m := ""
	a.loadJSONSetting(ctx, setPowerMode, &m)
	if !validPowerMode(m) {
		return DefaultPowerMode
	}
	return m
}

// powerState is the current reading, cached briefly so a burst of scheduled runs
// (e.g. several tasks at 09:00) reads the battery once. fresh skips the cache.
func (a *App) powerState(fresh bool) power.State {
	w := &a.power
	w.mu.Lock()
	defer w.mu.Unlock()
	if !fresh && !w.at.IsZero() && time.Since(w.at) < powerCacheFor {
		return w.cached
	}
	rd := w.read
	if rd == nil {
		rd = power.Read
	}
	w.cached, w.at = rd(), time.Now()
	return w.cached
}

// powerHold says why a run of this priority must wait ("" = it may start):
// "saver" (OS power saver on), "low" (battery at or under 20 %), "battery".
func powerHold(mode, priority string, st power.State) string {
	if mode == PowerModeOff || priority == "urgent" || !st.Known || !st.OnBattery {
		return ""
	}
	low := st.Saver || (st.Percent >= 0 && st.Percent <= lowBatteryPct)
	why := "battery"
	if st.Saver {
		why = "saver"
	} else if low {
		why = "low"
	}
	switch {
	case priority == "background":
		return why
	case mode == PowerModeBattery:
		return why
	case low:
		return why
	}
	return ""
}

func (a *App) taskPriority(ctx context.Context, taskID string) string {
	if a.Policy == nil {
		return "normal"
	}
	return a.Policy.Get(ctx, taskID).Priority
}

// powerStartCheck runs with the disk check when a run gets its slot.
func (a *App) powerStartCheck(ctx context.Context, taskID, trigger string) error {
	if taskID == "" || (trigger != "cron" && trigger != "retry") {
		return nil
	}
	mode := a.PowerMode(ctx)
	if mode == PowerModeOff {
		return nil
	}
	pr := a.taskPriority(ctx, taskID)
	if pr == "urgent" {
		return nil
	}
	st := a.powerState(false)
	why := powerHold(mode, pr, st)
	if why == "" {
		return nil
	}
	return a.holdRunForPower(ctx, taskID, why, st.Percent)
}

// holdRunForPower remembers the task for the catch-up once power is back and
// returns the errPowerSaving reason its scheduled run ends with.
func (a *App) holdRunForPower(ctx context.Context, taskID, why string, percent int) error {
	a.Log.Info("run held back to save battery", "task_id", taskID, "why", why, "percent", percent)
	a.deferForPower(ctx, taskID, time.Now())
	return fmt.Errorf("%w: %s %d", errPowerSaving, why, percent)
}

// powerWorkflowHold holds back a scheduled run (cron, retry) of a workflow task
// to save battery, as powerStartCheck does for a skill task's run when it gets
// its slot. A workflow task's run is a workflow run whose node runs are
// triggered "workflow", so the runner's check never saw it: on battery the
// scheduled workflow ran (and spent) in full and nothing was caught up later.
// nil when the run may start.
func (a *App) powerWorkflowHold(ctx context.Context, taskID, trigger string) error {
	if taskID == "" || (trigger != "cron" && trigger != "retry") {
		return nil
	}
	mode := a.PowerMode(ctx)
	if mode == PowerModeOff {
		return nil
	}
	pr := a.taskPriority(ctx, taskID)
	if pr == "urgent" {
		return nil
	}
	st := a.powerState(false)
	if why := powerHold(mode, pr, st); why != "" {
		return a.holdRunForPower(ctx, taskID, why, st.Percent)
	}
	return nil
}

// workflowNodePowerHold holds back a scheduled (cron, retry) workflow task run
// whose nodes are about to start on battery, when no node of this workflow run
// has started yet. powerWorkflowHold checks when the workflow is asked for; when
// its entry node then waited for a slot, the laptop may have been unplugged
// meanwhile, and the node's run is triggered "workflow", which powerStartCheck
// lets through: the whole workflow ran (and spent) on battery. Same rule as a
// skill task's queued run, which is checked when it gets its slot. A workflow
// with a node already started finishes, as it does when the task is paused.
func (a *App) workflowNodePowerHold(ctx context.Context, ri workflow.RunInfo) error {
	if ri.TaskID == "" || (ri.Trigger != "cron" && ri.Trigger != "retry") {
		return nil
	}
	if wfRunOf(ri.RunID).isStarted() {
		return nil
	}
	return a.powerWorkflowHold(ctx, ri.TaskID, ri.Trigger)
}

// deferForPower remembers the task (in memory and in settings) and starts the
// (one) watcher, which checks the power once a minute and stops as soon as
// nothing waits: no polling otherwise.
func (a *App) deferForPower(ctx context.Context, taskID string, at time.Time) {
	if a.holdForPower(taskID, at) {
		a.savePowerDeferred(ctx)
	}
}

// holdForPower adds the task to the waiting set (keeping an earlier first
// hold) and makes sure the watcher runs; it reports whether the set changed.
func (a *App) holdForPower(taskID string, at time.Time) bool {
	w := &a.power
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.deferred == nil {
		w.deferred = map[string]time.Time{}
	}
	_, had := w.deferred[taskID]
	if !had {
		w.deferred[taskID] = at
	}
	if !w.watching && !w.closed {
		w.watching = true
		stop := make(chan struct{})
		w.stop = stop
		every := w.every
		if every <= 0 {
			every = powerRecheck
		}
		w.wg.Add(1)
		go a.watchPower(stop, every)
	}
	return !had
}

// savePowerDeferred writes the waiting set to settings. The snapshot is taken
// under saveMu, so the last write always holds the latest set.
func (a *App) savePowerDeferred(ctx context.Context) {
	w := &a.power
	w.saveMu.Lock()
	defer w.saveMu.Unlock()
	w.mu.Lock()
	m := make(map[string]string, len(w.deferred))
	for id, at := range w.deferred {
		m[id] = at.UTC().Format(time.RFC3339)
	}
	w.mu.Unlock()
	if err := a.saveJSONSetting(context.WithoutCancel(ctx), setPowerDeferred, m); err != nil {
		a.Log.Warn("save held-back runs", "error", err)
	}
}

// restorePowerDeferred takes back the tasks a previous core held back to save
// battery (called at startup). The watcher's first check is a minute later, by
// when the scheduler runs; each task then follows the usual catch-up rules, the
// window counting from its first hold, so a long-gone one is dropped.
func (a *App) restorePowerDeferred(ctx context.Context) {
	m := map[string]string{}
	a.loadJSONSetting(ctx, setPowerDeferred, &m)
	n := 0
	for id, s := range m {
		at, err := time.Parse(time.RFC3339, s)
		if id == "" || err != nil {
			continue
		}
		a.holdForPower(id, at)
		n++
	}
	if n != len(m) {
		a.savePowerDeferred(ctx) // drop unreadable entries
	}
	if n > 0 {
		a.Log.Info("held-back runs restored", "tasks", n)
	}
}

// dropPowerHold forgets the task's held-back run because one of its own runs
// succeeded since (a manual run, a button, a webhook, a later slot on mains
// power): catching up once power is back would only run it a second time. The
// watcher stops by itself at its next check when nothing else waits.
func (a *App) dropPowerHold(ctx context.Context, taskID string) {
	if a.forgetPowerHold(ctx, taskID) {
		a.Log.Info("held-back run dropped: a later run succeeded", "task_id", taskID)
	}
}

// forgetPowerHold removes the task from the waiting set (and settings) and
// reports whether it was there.
func (a *App) forgetPowerHold(ctx context.Context, taskID string) bool {
	w := &a.power
	w.mu.Lock()
	_, had := w.deferred[taskID]
	delete(w.deferred, taskID)
	if len(w.deferred) == 0 {
		w.stopWatcherLocked()
	}
	w.mu.Unlock()
	if had {
		a.savePowerDeferred(ctx)
	}
	return had
}

// PowerWaiting is the number of tasks that will run once power is back.
func (a *App) PowerWaiting() int {
	a.power.mu.Lock()
	defer a.power.mu.Unlock()
	return len(a.power.deferred)
}

// stopPowerWatch stops the power watcher (if running) and waits for any
// in-flight tick to finish so shutdown neither spawns catch-up runs nor leaks
// a sleeping goroutine. Persisted power.deferred entries are left intact for
// the next startup. Safe to call more than once.
func (a *App) stopPowerWatch() {
	w := &a.power
	w.mu.Lock()
	w.closed = true
	w.stopWatcherLocked()
	w.mu.Unlock()
	w.wg.Wait()
}

func (a *App) watchPower(stop <-chan struct{}, every time.Duration) {
	w := &a.power
	defer w.wg.Done()
	timer := time.NewTimer(every)
	defer timer.Stop()
	for {
		select {
		case <-stop:
			return
		case <-timer.C:
		}
		a.powerTick(context.Background(), time.Now())
		select {
		case <-stop:
			return
		default:
		}
		timer.Reset(every)
	}
}

// powerTick releases the tasks that may run now and returns how many still wait.
// When none wait, the watcher is signaled to stop and watching is cleared under
// the same lock.
func (a *App) powerTick(ctx context.Context, now time.Time) int {
	w := &a.power
	w.mu.Lock()
	if w.closed || len(w.deferred) == 0 {
		left := len(w.deferred)
		if left == 0 {
			w.stopWatcherLocked()
		}
		w.mu.Unlock()
		return left
	}
	w.mu.Unlock()
	// Quiet hours, and "pause all schedules", hold scheduled runs, held-back ones
	// too: they go once the window is over or the pause ends (or runs out).
	if a.Sched != nil {
		in, _ := a.Sched.QuietState(now)
		if !in {
			in, _ = a.Sched.PauseState(now)
		}
		if in {
			w.mu.Lock()
			left := len(w.deferred)
			if left == 0 {
				w.stopWatcherLocked()
			}
			w.mu.Unlock()
			return left
		}
	}
	mode := a.PowerMode(ctx)
	st := a.powerState(true)
	w.mu.Lock()
	if w.closed || len(w.deferred) == 0 {
		left := len(w.deferred)
		if left == 0 {
			w.stopWatcherLocked()
		}
		w.mu.Unlock()
		return left
	}
	ids := make([]string, 0, len(w.deferred))
	for id := range w.deferred {
		ids = append(ids, id)
	}
	w.mu.Unlock()
	sort.Strings(ids)
	released := false
	for _, id := range ids {
		if powerHold(mode, a.taskPriority(ctx, id), st) != "" {
			continue
		}
		w.mu.Lock()
		if w.closed {
			w.mu.Unlock()
			break
		}
		first, ok := w.deferred[id]
		delete(w.deferred, id)
		w.mu.Unlock()
		if !ok {
			continue
		}
		released = true
		a.catchUpAfterPower(ctx, id, first, now)
	}
	if released {
		a.savePowerDeferred(ctx)
	}
	w.mu.Lock()
	left := len(w.deferred)
	if left == 0 {
		w.stopWatcherLocked()
	}
	w.mu.Unlock()
	return left
}

// catchUpAfterPower runs a held-back task once, by the task's missed-run policy.
func (a *App) catchUpAfterPower(ctx context.Context, taskID string, first, now time.Time) {
	t, err := a.Store.GetTask(ctx, taskID)
	if err != nil || t.Status != "active" {
		return
	}
	// The task already succeeded since it was held back (also covers a success
	// before a restart, or one that finished while the watcher was releasing).
	if a.taskSucceededSince(ctx, taskID, first) {
		a.Log.Info("held-back run not caught up: a later run succeeded", "task_id", taskID)
		return
	}
	// held on through quiet hours: the catch-up window counts from when they ended
	if a.Sched != nil {
		if end := a.Sched.Quiet().LastEnd(now, a.Loc()); end.After(first) {
			first = end
		}
	}
	if a.Policy != nil {
		p := a.Policy.Get(ctx, taskID)
		if p.Catchup == "skip" || now.Sub(first) > time.Duration(p.CatchupGraceMinutes)*time.Minute {
			a.Log.Info("held-back run not caught up", "task_id", taskID, "catchup", p.Catchup)
			return
		}
	}
	a.Log.Info("power back: running held-back task", "task_id", taskID)
	go a.runWithPolicy(context.Background(), *t, "cron", cost.BucketProduction, 0)
}

// PowerView is Settings › General › Power.
type PowerView struct {
	Mode        string      `json:"mode"`
	DefaultMode string      `json:"default_mode"`
	State       power.State `json:"state"`
	LowPct      int         `json:"low_pct"`
	Waiting     int         `json:"waiting"` // tasks that run once power is back
	// WaitingTasks names them, longest-waiting first, so the notice says which
	// tasks are held rather than only how many. Name is empty for a task that
	// no longer exists (it is dropped, not run, when power is back).
	WaitingTasks []PowerWaitingTask `json:"waiting_tasks,omitempty"`
}

// PowerWaitingTask is one task held back to save battery.
type PowerWaitingTask struct {
	ID    string    `json:"id"`
	Name  string    `json:"name"`
	Since time.Time `json:"since"` // first held-back run
}

func (a *App) powerView(ctx context.Context) PowerView {
	list := a.powerWaitingTasks(ctx)
	return PowerView{Mode: a.PowerMode(ctx), DefaultMode: DefaultPowerMode, State: a.powerState(false), LowPct: lowBatteryPct, Waiting: len(list), WaitingTasks: list}
}

// powerWaitingTasks snapshots the waiting set and looks the names up outside
// the lock (the watcher takes it too). Count and list come from one snapshot,
// so the notice never says "2 tasks" next to one name.
func (a *App) powerWaitingTasks(ctx context.Context) []PowerWaitingTask {
	a.power.mu.Lock()
	out := make([]PowerWaitingTask, 0, len(a.power.deferred))
	for id, at := range a.power.deferred {
		out = append(out, PowerWaitingTask{ID: id, Since: at.UTC()})
	}
	a.power.mu.Unlock()
	for i := range out {
		if t, err := a.Store.GetTask(ctx, out[i].ID); err == nil && t != nil {
			out[i].Name = t.Name
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].Since.Equal(out[j].Since) {
			return out[i].Since.Before(out[j].Since)
		}
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].ID < out[j].ID
	})
	if len(out) == 0 {
		return nil
	}
	return out
}

func (a *App) powerRPC() map[string]rpcFunc {
	return map[string]rpcFunc{
		"power.get": func(ctx context.Context, _ json.RawMessage) (any, error) { return a.powerView(ctx), nil },
		"power.settings": func(ctx context.Context, raw json.RawMessage) (any, error) {
			in, err := decode[struct {
				Mode string `json:"mode"`
			}](raw)
			if err != nil || !validPowerMode(in.Mode) {
				return nil, errors.New("mode must be off, low or battery")
			}
			if err := a.saveJSONSetting(ctx, setPowerMode, in.Mode); err != nil {
				return nil, err
			}
			// A looser mode may let waiting tasks go right away.
			if a.PowerWaiting() > 0 {
				a.powerTick(context.WithoutCancel(ctx), time.Now())
			}
			return a.powerView(ctx), nil
		},
	}
}
