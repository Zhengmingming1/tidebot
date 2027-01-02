package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/cost"
	"github.com/Zhengmingming1/tidebot/internal/db"
	"github.com/Zhengmingming1/tidebot/internal/guard"
	"github.com/Zhengmingming1/tidebot/internal/policy"
	"github.com/Zhengmingming1/tidebot/internal/pricing"
	"github.com/Zhengmingming1/tidebot/internal/runner"
	"github.com/Zhengmingming1/tidebot/internal/tasksvc"
	"github.com/Zhengmingming1/tidebot/internal/workflow"
)

func (a *App) initWorkflows() {
	a.Workflows = workflow.New(a.DB, a.executeWorkflowNode)
	a.Workflows.Prepare = a.prepareWorkflow
	a.Workflows.Admit = a.admitWorkflow
	a.Workflows.OverBudget = a.workflowOverBudget
	a.Workflows.TaskGone = a.taskGone // a deleted workflow task starts no further node
	a.Workflows.ProviderBaseURL = a.providerBaseURL
	a.Workflows.OnError = func(err error) { a.Log.Error("workflow persistence", "error", err) }
	a.Workflows.Finished = func(rid, taskID string) {
		if taskID == "" { // a task's run is notified by runTaskWorkflow
			a.notifyHandWorkflow(rid)
		}
	}
}
func (a *App) prepareWorkflow(ctx context.Context, d workflow.Definition) (workflow.Definition, error) {
	// The folder is checked like any run's (symlinks resolved, sensitive folders
	// refused); the run's snapshot keeps the resolved path.
	if ws := guard.ExpandHome(d.WorkspaceDir); ws != "" {
		home, _ := os.UserHomeDir()
		real, prob := guard.CheckRunDir(ws, home, a.Cfg.HomeDir)
		if prob != "" {
			return d, &guard.DirError{Problem: prob}
		}
		d.WorkspaceDir = real
	}
	// Resolve once per binding for the whole graph, before any model call starts.
	d.Nodes = append([]workflow.Node(nil), d.Nodes...)
	resolved := map[string]tasksvc.SkillBinding{}
	for i := range d.Nodes {
		n := &d.Nodes[i]
		if n.Kind != "skill" {
			continue
		}
		if err := a.Skills.ValidateSetSource(ctx, n.SkillSetSource); err != nil {
			return d, fmt.Errorf("node %s: %w", n.ID, err)
		}
		n.SkillSetState = ""
		if n.SkillSetSource != nil {
			n.SkillSetState = a.Skills.SourceState(ctx, n.SkillSetSource, n.SkillBindings)
		}
		bs, err := tasksvc.NormalizeBindings(n.SkillBindings)
		if err != nil {
			return d, err
		}
		for j, b := range bs {
			key := b.SkillID + "\x00" + b.Mode + "\x00" + b.VersionID
			frozen, ok := resolved[key]
			if !ok {
				one, err := a.Skills.ResolveBindings(ctx, []tasksvc.SkillBinding{{SkillID: b.SkillID, Mode: b.Mode, VersionID: b.VersionID}})
				if err != nil {
					// a node's skill (or pinned version) is gone: ErrUnknownSkill, as for a
					// skill task, so a scheduled workflow task pauses on the first firing
					// and a run by hand answers 404 skill_missing
					return d, fmt.Errorf("node %s: %w", n.ID, unknownSkill(err))
				}
				frozen = one[0]
				resolved[key] = frozen
			}
			frozen.Role = b.Role
			bs[j] = frozen
		}
		n.SkillBindings = bs
	}
	return d, nil
}

// wfRun is what a workflow run holds while it goes: its shared scratch folder
// (edit / exec without a folder) and its nodes' runs (for the total budget).
type wfRun struct {
	mu       sync.Mutex
	scratch  string
	children []string
	started  bool // at least one skill node got a slot and started running
}

func (w *wfRun) isStarted() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.started
}

func (w *wfRun) markStarted() {
	w.mu.Lock()
	w.started = true
	w.mu.Unlock()
}

var wfRuns sync.Map // workflow run id → *wfRun

func wfRunOf(rid string) *wfRun {
	v, _ := wfRuns.LoadOrStore(rid, &wfRun{})
	return v.(*wfRun)
}

// admitWorkflow starts a run's hold on its folder: nodes that may change the
// owner's folder lock it for the whole run (one run changing a folder at a time,
// like any run), and edit / exec nodes without a folder share a scratch folder
// that is removed when the run ends.
func (a *App) admitWorkflow(_ context.Context, rid string, d workflow.Definition) (func(), error) {
	w := wfRunOf(rid)
	done := func() { wfRuns.Delete(rid) }
	if !d.Writes() {
		return done, nil
	}
	if d.WorkspaceDir != "" {
		if !lockEditDir(d.WorkspaceDir) {
			done()
			return nil, guard.ErrDirBusy
		}
		return func() { unlockEditDir(d.WorkspaceDir); done() }, nil
	}
	dir, err := os.MkdirTemp(a.runWorkDir(), "wfr-")
	if err != nil {
		done()
		return nil, err
	}
	w.mu.Lock()
	w.scratch = dir
	w.mu.Unlock()
	return func() { _ = os.RemoveAll(dir); done() }, nil
}

// workflowSpent is what the run's nodes cost so far, in the budget's currency.
func (a *App) workflowSpent(ctx context.Context, rid string, d workflow.Definition) (float64, error) {
	w := wfRunOf(rid)
	w.mu.Lock()
	ids := append([]string(nil), w.children...)
	w.mu.Unlock()
	f := a.cachedFX()
	total := 0.0
	for _, id := range ids {
		var amount float64
		var currency string
		err := a.DB.QueryRowContext(ctx, `SELECT COALESCE(cost_amount,0),COALESCE(cost_currency,'USD') FROM runs WHERE id=?`, id).Scan(&amount, &currency)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return 0, err
		}
		total += f.Convert(amount, currency, d.BudgetCurrency)
	}
	return total, nil
}

func (a *App) workflowOverBudget(ctx context.Context, rid string, d workflow.Definition) string {
	spent, err := a.workflowSpent(ctx, rid, d)
	if err != nil {
		return "cannot read what the run cost: " + err.Error()
	}
	if spent >= d.Budget {
		return fmt.Sprintf("spent %.2f of %.2f %s", spent, d.Budget, d.BudgetCurrency)
	}
	return ""
}

// executeWorkflowNode runs one skill node with the workflow's folder and permission
// level ("" = saved before the three levels: read-only, as before). Nodes carry no
// limits of their own: a node started by hand has only the global daily budget and
// the configured default timeout (none unless set); a task's node runs under the
// task's budgets (its run cap per node); the workflow's own budget caps what is left.
func (a *App) executeWorkflowNode(ctx context.Context, n workflow.Node, prompt, provider string, onChild func(string)) (string, error) {
	ri, _ := workflow.RunFrom(ctx)
	d := ri.Def
	mode := d.RunMode
	if mode == "" {
		mode = "read"
	}
	capUSD := 0.0
	if d.Budget > 0 && ri.RunID != "" {
		spent, err := a.workflowSpent(ctx, ri.RunID, d)
		if err != nil {
			return "", err
		}
		if spent >= d.Budget {
			return "", fmt.Errorf("%w: spent %.2f of %.2f %s", workflow.ErrBudget, spent, d.Budget, d.BudgetCurrency)
		}
		capUSD = a.cachedFX().Convert(d.Budget-spent, d.BudgetCurrency, pricing.USD)
	}
	st, err := a.stageSkills(ctx, n.SkillBindings)
	if err != nil {
		return "", err
	}
	defer st.Close()
	if st == nil {
		return "", fmt.Errorf("node %s has no skills", n.ID)
	}
	ws := d.WorkspaceDir
	if ws == "" && mode != "read" && ri.RunID != "" {
		w := wfRunOf(ri.RunID)
		w.mu.Lock()
		ws = w.scratch
		w.mu.Unlock()
	}
	if ws == "" { // read-only without a folder: an empty folder of its own, as before
		ws = filepath.Join(st.Dir, "work")
		if err := os.MkdirAll(ws, 0o700); err != nil {
			return "", err
		}
	}
	modern := a.modernClaude()
	args, err := st.CheckedArgs(modern, true)
	if err != nil {
		return "", err
	}
	if mode == "read" {
		args = append(args, "--disallowedTools", strings.Join(readOnlyDeny, ","))
	}
	contextRequest, err := workflowContext(st, n, modern, ws)
	if err != nil {
		return "", err
	}
	primary := n.SkillBindings[0]
	if n.ContextRunID != "" {
		var workflowID string
		if e := a.DB.QueryRowContext(ctx, `SELECT workflow_id FROM workflow_runs WHERE id=?`, n.ContextRunID).Scan(&workflowID); e != nil {
			return "", e
		}
		ctx = context.WithValue(ctx, capabilityOwnerKey{}, capabilityOwner{"workflow_node", workflowID + ":" + n.ID})
	}
	childCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	bucket := ri.Bucket
	if bucket == "" {
		bucket = cost.BucketProduction
	}
	var recordErr error
	onStart := func(id string) {
		// The public callback records the child link before the run can wait for a slot.
		onChild(id)
		if ri.RunID != "" {
			w := wfRunOf(ri.RunID)
			w.mu.Lock()
			w.children = append(w.children, id)
			w.mu.Unlock()
		}
		recordErr = a.Skills.RecordRunBindings(context.WithoutCancel(ctx), id, n.SkillBindings)
		if recordErr == nil {
			state := n.SkillSetState
			if state == "" {
				state = a.Skills.SourceState(ctx, n.SkillSetSource, n.SkillBindings)
			}
			recordErr = a.Skills.RecordRunSourceState(context.WithoutCancel(ctx), id, n.SkillSetSource, state)
		}
		if recordErr != nil {
			cancel()
		}
	}
	opts := runner.Options{
		Prompt: st.Invoke(modern, prompt), PromptStdin: true, DisplayPrompt: prompt,
		WorkspaceDir: ws, TriggerKind: "workflow", TaskID: ri.TaskID, CostBucket: bucket, CapUSD: capUSD,
		ContextArgs: args, ContextRequest: contextRequest, SkillID: primary.SkillID, SkillVersionID: primary.VersionID, RunMode: mode, Effort: ri.Effort,
		OnStart: onStart,
	}
	if mode != "read" && d.WorkspaceDir != "" {
		// what the node changed in the owner's folder (git work trees), for its run page
		tr := &changeTracker{a: a, dir: ws}
		defer tr.close()
		opts.OnStart, opts.AtStart, opts.AfterExit = tr.onStart(onStart), tr.atStart, tr.afterExit
	}
	res, err := a.RunPromptEx(childCtx, opts, provider, 0)
	if recordErr != nil {
		return "", fmt.Errorf("cannot record skill versions: %w", recordErr)
	}
	if err != nil {
		if errors.Is(err, errTaskInactive) && !errors.Is(err, errTaskDeleted) {
			return "", workflow.ErrTaskPaused
		}
		if errors.Is(err, errPowerSaving) {
			// held back at its slot to save battery before any node started
			return "", workflow.ErrPowerSaving
		}
		if errors.Is(err, errSchedHeld) {
			// held back at its start because every schedule is paused or quiet hours
			// are active, before any node started
			return "", workflow.ErrSchedHeld
		}
		if errors.Is(err, errDiskFull) {
			// turned away at its slot because free disk space is below the minimum
			return "", workflow.ErrDiskFull
		}
		if errors.Is(err, errBudgetHeld) {
			// turned away at its start because what is left of a daily budget is
			// held by runs already going
			return "", workflow.ErrBudgetHeld
		}
		if errors.Is(err, errBudgetBlocked) {
			// turned away at its start because a daily budget cap or provider
			// quota was reached (budget_breached and pause_notify already applied)
			return "", workflow.ErrBudgetBlocked
		}
		if errors.Is(err, errAccountingPending) {
			// turned away at its start because a finished run's cost was still
			// waiting to be written to the ledger
			return "", workflow.ErrAccountingPending
		}
		if res.ErrorMessage != "" && !strings.Contains(err.Error(), res.ErrorMessage) {
			// claude exits 1 after an API error: the provider's words (masked, as on
			// the run page) say why, for the node's and the task's retry decision
			// (policy.ClassifyAt), the execution page and the notice
			return "", fmt.Errorf("%s: %w", res.ErrorMessage, err)
		}
		return "", err
	}
	if res.Status != "succeeded" {
		return "", fmt.Errorf("node run %s: %s", res.Status, res.ErrorMessage)
	}
	return res.ResultText, nil
}

// runTaskWorkflow runs a workflow task: the task's prompt is the workflow's input,
// its budgets apply to every node's run, and its timeout to the whole workflow run.
// Node runs send no task notices (RunPromptEx), so the workflow run's outcome is
// notified here, as a single-skill task's run is: run_failed (held for the retry
// decision of a scheduled attempt), or run_finished; none for a stop or quit.
// workflowNodePauseRefusal refuses a workflow task's queued entry node when the
// task was paused before any node of this workflow run started. Only scheduled
// and external triggers are refused (matching single-skill tasks); runs started
// by hand (manual, button, dry_run) stay allowed on a paused task, and an
// already-started workflow finishes even if the task is paused mid-run.
func (a *App) workflowNodePauseRefusal(ctx context.Context, ri workflow.RunInfo) error {
	if ri.TaskID == "" || !pauseRefusesTrigger(ri.Trigger) {
		return nil
	}
	if wfRunOf(ri.RunID).isStarted() {
		return nil
	}
	return a.taskStartRefusal(ctx, ri.TaskID, ri.Trigger)
}

func (a *App) runTaskWorkflow(ctx context.Context, task db.Task, spec tasksvc.Spec, provider, bucket, trigger string, onStart func(string)) error {
	if a.Workflows == nil {
		return errors.New("workflows unavailable")
	}
	if why := a.taskStartRefusal(ctx, task.ID, trigger); why != nil {
		return why
	}
	if err := a.powerWorkflowHold(ctx, task.ID, trigger); err != nil {
		// Leave the same trace as a hold found later, when the entry node got
		// its slot: a canceled workflow run saying why. The hold itself stands
		// even if the record cannot be written.
		a.recordHeldWorkflow(ctx, task, spec, provider, trigger)
		return err
	}
	rid, err := a.Workflows.StartWith(ctx, workflow.StartOptions{WorkflowID: spec.WorkflowID, Version: spec.WorkflowVersion,
		Input: externalPrompt(ctx, spec.Prompt), Provider: provider, TaskID: task.ID, Trigger: trigger, Bucket: bucket, Effort: spec.Effort})
	if err != nil {
		return fmt.Errorf("workflow: %w", err)
	}
	if onStart != nil {
		onStart(rid)
	}
	err = a.waitTaskWorkflow(ctx, rid, spec)
	a.notifyTaskWorkflow(ctx, task, rid, trigger, err)
	return err
}

func (a *App) waitTaskWorkflow(ctx context.Context, rid string, spec tasksvc.Spec) error {
	wait := ctx
	if spec.TimeoutMinutes > 0 {
		var done context.CancelFunc
		wait, done = context.WithTimeout(ctx, time.Duration(spec.TimeoutMinutes)*time.Minute)
		defer done()
	}
	if err := a.Workflows.WaitRun(wait, rid); err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			_ = a.Workflows.StopWithTimeout(rid, spec.TimeoutMinutes)
		} else {
			_ = a.Workflows.StopWithCaller(rid)
		}
		c, done := context.WithTimeout(context.Background(), 30*time.Second)
		_ = a.Workflows.WaitRun(c, rid)
		done()
		if errors.Is(err, context.DeadlineExceeded) {
			return taskTimeoutError(rid, spec.TimeoutMinutes)
		}
		return err
	}
	r, err := a.Workflows.GetRun(context.WithoutCancel(ctx), rid)
	if err != nil {
		return err
	}
	if r.Status != "succeeded" {
		if r.Status == "canceled" && strings.Contains(r.Error, workflow.ErrAccountingPending.Error()) {
			return workflowRunErrorWait(r.Status, r.Error, !a.workflowNodeStarted(context.WithoutCancel(ctx), rid))
		}
		return workflowRunError(r.Status, r.Error)
	}
	return nil
}

// workflowRunError is a workflow task run's outcome as an error. A run the owner
// stopped (canceled) or tidebot's quit interrupted unwraps to the runner's sentinels,
// so the retry policy, the notices and the start path treat it as they treat a stopped
// single-skill run: not the task's fault, no retry, no breaker strike. Before, the
// stop read "workflow run canceled: …", classified "unknown" and counted toward the
// breaker: a scheduled workflow task stopped three times was paused as failing.
func workflowRunError(status, msg string) error {
	return workflowRunErrorWait(status, msg, false)
}

// workflowRunErrorWait is workflowRunError; accountingWait makes a workflow
// stopped for a pending ledger write (before any node started) unwrap to
// errAccountingPending, so a scheduled run waits it out and goes then.
func workflowRunErrorWait(status, msg string, accountingWait bool) error {
	err := fmt.Errorf("workflow run %s: %s", status, msg)
	switch status {
	case "canceled":
		if strings.Contains(msg, workflow.ErrTaskPaused.Error()) {
			return &outsideStopError{err: err, cause: errTaskInactive}
		}
		if strings.Contains(msg, workflow.ErrPowerSaving.Error()) {
			return &outsideStopError{err: err, cause: errPowerSaving}
		}
		if strings.Contains(msg, workflow.ErrSchedHeld.Error()) {
			return &outsideStopError{err: err, cause: errSchedHeld}
		}
		if strings.Contains(msg, workflow.ErrDiskFull.Error()) {
			return &outsideStopError{err: err, cause: errDiskFull}
		}
		if strings.Contains(msg, workflow.ErrBudgetHeld.Error()) {
			return &outsideStopError{err: err, cause: errBudgetHeld}
		}
		if strings.Contains(msg, workflow.ErrBudgetBlocked.Error()) {
			return &outsideStopError{err: err, cause: errBudgetBlocked}
		}
		if strings.Contains(msg, workflow.ErrAccountingPending.Error()) {
			if accountingWait {
				// no node had started: a scheduled run waits for the ledger
				// and goes then, as a single-skill task does
				return &outsideStopError{err: err, cause: errAccountingPending}
			}
			return &outsideStopError{err: err, cause: errAccountingStopped}
		}
		if strings.Contains(msg, workflow.ErrTaskDeleted.Error()) {
			return &outsideStopError{err: err, cause: errTaskDeleted}
		}
		return &outsideStopError{err: err, cause: runner.ErrStoppedByUser}
	case "interrupted":
		return &outsideStopError{err: err, cause: runner.ErrShuttingDown}
	}
	return err
}

// workflowNodeStarted reports whether any node run of the workflow run started
// (a refused node run is skipped and never started). On a read error it says
// yes, so the workflow is not run again.
func (a *App) workflowNodeStarted(ctx context.Context, rid string) bool {
	var n int
	err := a.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM workflow_run_nodes n JOIN runs r ON r.id = n.child_run_id WHERE n.workflow_run_id=? AND r.started_at IS NOT NULL`, rid).Scan(&n)
	return err != nil || n > 0
}

// outsideStopError keeps the workflow's own words and matches a runner sentinel.
type outsideStopError struct {
	err   error
	cause error
}

func (e *outsideStopError) Error() string { return e.err.Error() }
func (e *outsideStopError) Unwrap() error { return e.cause }

// notifyTaskWorkflow sends a workflow task run's outcome. The event's RunID is the
// workflow run (wfr_…), which the bell opens on its execution page; the cost is what
// its node runs cost.
func (a *App) notifyTaskWorkflow(ctx context.Context, task db.Task, rid, trigger string, err error) {
	if errors.Is(err, context.Canceled) || errors.Is(err, runner.ErrShuttingDown) || errors.Is(err, runner.ErrStoppedByUser) {
		return
	}
	rctx, done := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer done()
	r, gerr := a.Workflows.GetRun(rctx, rid)
	if gerr != nil {
		a.Log.Warn("workflow task notice", "run", rid, "error", gerr)
		return
	}
	timedOut := err != nil && strings.Contains(err.Error(), policy.TaskTimeoutMsg)
	if (r.Status == "canceled" || r.Status == "interrupted") && !timedOut {
		// the owner stopped it, or tidebot is quitting: the run page says so (a run
		// stopped at the task's max duration is a failure, as a single run's is)
		return
	}
	ev := Event{Kind: EventRunFinished, TaskID: task.ID, TaskName: task.Name, RunID: rid,
		CostUSD: a.workflowRunCostUSD(rctx, r), Trigger: trigger}
	if err != nil {
		ev.Kind, ev.Detail = EventRunFailed, err.Error()
		if r.Error != "" && !strings.Contains(ev.Detail, r.Error) {
			ev.Detail = r.Error + ": " + ev.Detail
		}
	} else {
		a.markWorkflowAnswer(rctx, &ev, r)
		if rescuesRetry(task.ID, trigger) {
			a.taskRecovered(rctx, task.ID)
		}
	}
	if ev.Kind == EventRunFailed && holdFailure(ctx, ev) {
		return // a scheduled attempt: runWithPolicy sends it only if no retry follows
	}
	a.Events.Emit(ev)
}

// workflowRunCostUSD is what a workflow run's node runs cost, in USD.
func (a *App) workflowRunCostUSD(ctx context.Context, r workflow.Run) float64 {
	f := a.cachedFX()
	total := 0.0
	for _, n := range r.Nodes {
		if n.ChildRunID == "" {
			continue
		}
		var amount float64
		var currency string
		if a.DB.QueryRowContext(ctx, `SELECT COALESCE(cost_amount,0),COALESCE(cost_currency,'USD') FROM runs WHERE id=?`, n.ChildRunID).Scan(&amount, &currency) == nil {
			total += f.Convert(amount, currency, pricing.USD)
		}
	}
	return total
}

// taskTimeoutError: a workflow task's run was stopped at the task's max duration. It
// classifies as policy "time_limit", so a scheduled run is not tried again.
func taskTimeoutError(rid string, minutes int) error {
	return fmt.Errorf("workflow run %s: %s (%d min)", rid, policy.TaskTimeoutMsg, minutes)
}

func (a *App) stopWorkflows() {
	if a.Workflows != nil {
		a.Workflows.BeginShutdown()
	}
}
func (a *App) waitWorkflows() {
	if a.Workflows == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), shutdownWriteWait)
	defer cancel()
	if err := a.Workflows.Wait(ctx); err != nil {
		a.Log.Warn("workflow shutdown", "error", err)
	}
}

// kept local to the workflow lifecycle: interrupted graphs are never replayed
// automatically, because a completed node may have performed external actions.
func (a *App) recoverWorkflows(ctx context.Context) error {
	if a.Workflows != nil {
		c, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		if err := a.Workflows.Recover(c); err != nil {
			a.Log.Error("workflow recovery", "error", err)
			return err
		}
	}
	return nil
}

// recordHeldWorkflow records a scheduled workflow task run held back to save
// battery before the workflow started, as the canceled workflow run a hold at
// the entry node's slot leaves (workflow.ErrPowerSaving, nodes "held back to
// save battery before this node started"). Best effort: a failure is logged.
func (a *App) recordHeldWorkflow(ctx context.Context, task db.Task, spec tasksvc.Spec, provider, trigger string) {
	if a.Workflows == nil {
		return
	}
	wctx, done := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer done()
	if _, err := a.Workflows.RecordHeld(wctx, workflow.StartOptions{WorkflowID: spec.WorkflowID, Version: spec.WorkflowVersion,
		Input: externalPrompt(ctx, spec.Prompt), Provider: provider, TaskID: task.ID, Trigger: trigger, Bucket: "", Effort: spec.Effort},
		workflow.ErrPowerSaving.Error(), "held back to save battery before this node started"); err != nil {
		a.Log.Warn("record held workflow run", "task_id", task.ID, "error", err)
	}
}
