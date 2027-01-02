package workflow

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/policy"
)

// readiness waits for every predecessor even for any-joins. This makes a merge
// of mutually exclusive branches deterministic and does not race parallel results.
func readiness(n Node, states map[string]*NodeRun) (ready, skip bool) {
	if len(n.Needs) == 0 {
		return true, false
	}
	active := 0
	for _, d := range n.Needs {
		p := states[d.NodeID]
		if p.Status == "pending" || p.Status == "running" || p.Status == "queued" {
			return false, false
		}
		if p.Status == "succeeded" && (d.Branch == "" || d.Branch == p.Branch) {
			active++
		}
	}
	if n.Join == "any" {
		return active > 0, active == 0
	}
	return active == len(n.Needs), active != len(n.Needs)
}
func (s *Service) run(parent context.Context, rid string, d Definition, input, provider string) {
	ctx := parent
	if d.TimeoutMinutes > 0 { // 0 = unlimited; never an instant deadline
		var timeout context.CancelFunc
		ctx, timeout = context.WithTimeout(parent, time.Duration(d.TimeoutMinutes)*time.Minute)
		defer timeout()
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	if err := s.putRun(rid, "running", "", true); err != nil {
		s.report(err)
		s.report(s.putRun(rid, "failed", "cannot persist workflow start", false))
		return
	}
	states := map[string]*NodeRun{}
	for _, n := range d.Nodes {
		states[n.ID] = &NodeRun{NodeID: n.ID, Status: "pending"}
	}
	results := make(chan nodeResult, len(d.Nodes))
	active := 0
	var failure error
	stopped := false
	// deleted: the task that started the run was deleted while it ran. Before, a
	// workflow task deleted mid-run still started every later node, and paid for
	// it; now no further node starts (like a queued run of a deleted task, which
	// is skipped at its slot) and the nodes already going finish.
	deleted := false
	// paused: the task was paused while a scheduled or externally triggered run's
	// entry node waited for a slot, before any node started.
	paused := false
	// held: a scheduled run got its slot on battery before any node started and
	// was held back to save power.
	held := false
	schedHeld := false
	// diskFull: a node was turned away at its slot because free disk space is
	// below the configured minimum.
	diskFull := false
	// budgetHeld: a node was turned away at its start because what is left of a
	// daily budget is held by runs already going.
	budgetHeld := false
	// budgetBlocked: a node was turned away at its start because a daily budget
	// cap or provider quota was reached.
	budgetBlocked := false
	// accountingPending: a node was turned away at its start because a finished
	// run's cost was still waiting to be written to the ledger.
	accountingPending := false
	taskGone := s.taskGoneFor(ctx)
	parallel := d.MaxParallel
	if d.Writes() { // one shared writable folder: one change at a time
		parallel = 1
	}
	for {
		if ctx.Err() != nil {
			stopped = true
		}
		progressed := false
		if !stopped {
			for _, n := range d.Nodes {
				state := states[n.ID]
				if state.Status != "pending" {
					continue
				}
				ready, skip := readiness(n, states)
				if skip {
					state.Status = "skipped"
					state.Error = "dependency or branch not selected"
					state.FinishedAt = now()
					if err := s.putNode(rid, *state); err != nil {
						failure = err
						cancel(err)
						stopped = true
						break
					}
					progressed = true
					continue
				}
				if !ready || active >= parallel {
					continue
				}
				if taskGone() {
					deleted = true
					stopped = true
					break
				}
				if n.Kind == "skill" && d.Budget > 0 && s.OverBudget != nil {
					if why := s.OverBudget(ctx, rid, d); why != "" {
						// Nodes already going finish (each started capped at what was left).
						failure = fmt.Errorf("%w: %s", ErrBudget, why)
						stopped = true
						break
					}
				}
				template := n.Prompt
				if n.Kind == "condition" {
					template = n.Condition.Source
				}
				var prompt string
				var err error
				if n.Kind == "skill" && n.Context != nil {
					n, prompt, err = prepareContext(n, rid, input, states)
				} else {
					prompt, err = render(template, input, states, n.Join)
				}
				state.StartedAt = now()
				if err != nil {
					state.Status = "failed"
					state.Error = err.Error()
					state.FinishedAt = now()
					s.report(s.putNode(rid, *state))
					failure = err
					cancel(err)
					stopped = true
					break
				}
				if n.Kind == "condition" {
					state.Status = "succeeded"
					state.Branch = strconv.FormatBool(testCondition(*n.Condition, prompt))
					state.Output = state.Branch
					state.FinishedAt = now()
					if err := s.putNode(rid, *state); err != nil {
						failure = err
						cancel(err)
						stopped = true
						break
					}
					progressed = true
					continue
				}
				state.Status = "running"
				if err := s.putNode(rid, *state); err != nil {
					failure = err
					cancel(err)
					stopped = true
					break
				}
				active++
				progressed = true
				go s.executeNode(ctx, rid, n, *state, prompt, provider, results)
			}
		}
		if stopped {
			for _, n := range states {
				if n.Status == "pending" {
					n.Status = "canceled"
					n.Error = "workflow stopped before this node started"
					if deleted {
						n.Error = "task deleted before this node started"
					} else if paused {
						n.Error = "task paused before this node started"
					} else if held {
						n.Error = "held back to save battery before this node started"
					} else if schedHeld {
						n.Error = "schedules held before this node started"
					} else if diskFull {
						n.Error = "disk full before this node started"
					} else if budgetHeld {
						n.Error = "budget held before this node started"
					} else if budgetBlocked {
						n.Error = "budget reached before this node started"
					} else if accountingPending {
						n.Error = "accounting pending before this node started"
					}
					n.FinishedAt = now()
					s.report(s.putNode(rid, *n))
				}
			}
		}
		if active == 0 {
			pending := false
			for _, n := range states {
				if n.Status == "pending" {
					pending = true
				}
			}
			if !pending {
				break
			}
			if progressed {
				continue
			}
			failure = errors.New("workflow has unresolved dependencies")
			cancel(failure)
			stopped = true
			continue
		}
		if progressed && !stopped {
			continue
		}
		// Once canceled, drain results without selecting the permanently-ready Done
		// channel. Child runs must finish recording their own costs before the parent ends.
		var res nodeResult
		if stopped {
			res = <-results
		} else {
			select {
			case res = <-results:
			case <-ctx.Done():
				continue
			}
		}
		result := res.run
		active--
		if result.Status == "failed" && failure == nil && taskGone() {
			// a node turned away at its slot because the task was deleted (or one
			// that failed after): the deletion ended the run, not the task's failure
			result.Status = "canceled"
			deleted = true
			stopped = true
		} else if result.Status == "failed" && failure == nil && res.taskPaused {
			// an entry node turned away at its slot because the task was paused
			// before any node started: cancel sibling / downstream nodes and end
			// the run canceled, not failed
			result.Status = "canceled"
			paused = true
			stopped = true
			cancel(ErrTaskPaused)
		} else if result.Status == "failed" && failure == nil && res.powerHeld {
			// an entry node held back at its slot to save battery before any node
			// started: cancel sibling / downstream nodes and end the run canceled
			result.Status = "canceled"
			held = true
			stopped = true
			cancel(ErrPowerSaving)
		} else if result.Status == "failed" && failure == nil && res.schedHeld {
			// an entry node held back at its start because every schedule is paused
			// or quiet hours are active, before any node started: end the run canceled
			result.Status = "canceled"
			schedHeld = true
			stopped = true
			cancel(ErrSchedHeld)
		} else if result.Status == "failed" && failure == nil && res.diskFull {
			// a node turned away at its slot because free disk space is below
			// the minimum: cancel sibling / downstream nodes and end canceled
			result.Status = "canceled"
			diskFull = true
			stopped = true
			cancel(ErrDiskFull)
		} else if result.Status == "failed" && failure == nil && res.budgetHeld {
			// a node turned away at its start because what is left of a daily
			// budget is held by runs already going: cancel sibling / downstream
			// nodes and end canceled
			result.Status = "canceled"
			budgetHeld = true
			stopped = true
			cancel(ErrBudgetHeld)
		} else if result.Status == "failed" && failure == nil && res.budgetBlocked {
			// a node turned away at its start because a daily budget cap or
			// provider quota was reached: cancel sibling / downstream nodes and
			// end canceled (budget_breached was already emitted at admission)
			result.Status = "canceled"
			budgetBlocked = true
			stopped = true
			cancel(ErrBudgetBlocked)
		} else if result.Status == "failed" && failure == nil && res.accountingPending {
			// a node turned away at its start because a finished run's cost was
			// still waiting to be written to the ledger: cancel sibling /
			// downstream nodes and end canceled
			result.Status = "canceled"
			accountingPending = true
			stopped = true
			cancel(ErrAccountingPending)
		}
		*states[result.NodeID] = result
		if err := s.putNode(rid, result); err != nil && failure == nil {
			failure = err
			cancel(err)
			stopped = true
		}
		if result.Status == "failed" && failure == nil {
			failure = fmt.Errorf("node %s: %s", result.NodeID, result.Error)
			cancel(failure)
			stopped = true
		}
	}
	status, message := "succeeded", ""
	var timeout taskTimeoutCause
	switch {
	case errors.Is(context.Cause(parent), ErrInterrupted):
		status, message = "interrupted", ErrInterrupted.Error()
	case errors.Is(context.Cause(parent), ErrCanceled):
		status, message = "canceled", ErrCanceled.Error()
	case errors.Is(context.Cause(parent), errStoppedWithCaller):
		status, message = "canceled", errStoppedWithCaller.Error()
	case errors.As(context.Cause(parent), &timeout):
		// Like the workflow's own time limit, the task's is a failure, not a stop.
		status, message = "failed", timeout.Error()
	case failure != nil:
		status, message = "failed", failure.Error()
	case deleted:
		status, message = "canceled", ErrTaskDeleted.Error()
	case paused:
		status, message = "canceled", ErrTaskPaused.Error()
	case held:
		status, message = "canceled", ErrPowerSaving.Error()
	case schedHeld:
		status, message = "canceled", ErrSchedHeld.Error()
	case diskFull:
		status, message = "canceled", ErrDiskFull.Error()
	case budgetHeld:
		status, message = "canceled", ErrBudgetHeld.Error()
	case budgetBlocked:
		status, message = "canceled", ErrBudgetBlocked.Error()
	case accountingPending:
		status, message = "canceled", ErrAccountingPending.Error()
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		status, message = "failed", policy.WorkflowTimeoutMsg
	case ctx.Err() != nil:
		status, message = "canceled", context.Cause(ctx).Error()
	}
	s.report(s.putRun(rid, status, message, false))
}

// taskGoneFor returns a check of whether the task that started the run in ctx was
// deleted; always false for a run started by hand. Once true it stays true (a
// deleted task is not restored), so it reads the task at most until then.
func (s *Service) taskGoneFor(ctx context.Context) func() bool {
	ri, _ := RunFrom(ctx)
	if ri.TaskID == "" || s.TaskGone == nil {
		return func() bool { return false }
	}
	gone := false
	return func() bool {
		if !gone {
			gone = s.TaskGone(context.WithoutCancel(ctx), ri.TaskID)
		}
		return gone
	}
}

type nodeResult struct {
	run               NodeRun
	taskPaused        bool
	powerHeld         bool
	schedHeld         bool
	diskFull          bool
	budgetHeld        bool
	budgetBlocked     bool
	accountingPending bool
}

func (s *Service) executeNode(ctx context.Context, rid string, n Node, state NodeRun, prompt, provider string, out chan<- nodeResult) {
	var output string
	var err error
	for attempt := 0; ; attempt++ {
		if err = ctx.Err(); err != nil {
			break
		}
		var persistentFailure bool
		output, err, persistentFailure = s.nodeAttempt(ctx, rid, n, &state, prompt, provider)
		if err == nil || persistentFailure || ctx.Err() != nil || attempt >= n.RetryMax {
			break
		}
		baseURL := ""
		if s.ProviderBaseURL != nil {
			baseURL = s.ProviderBaseURL(provider)
		}
		if _, retryable := policy.ClassifyAt(err.Error(), baseURL); !retryable || errors.Is(err, context.Canceled) || errors.Is(err, errExecutorPanic) || errors.Is(err, ErrTaskPaused) || errors.Is(err, ErrPowerSaving) || errors.Is(err, ErrSchedHeld) || errors.Is(err, ErrDiskFull) || errors.Is(err, ErrBudgetHeld) || errors.Is(err, ErrBudgetBlocked) || errors.Is(err, ErrAccountingPending) {
			break
		}
		if s.taskGoneFor(ctx)() { // no retry of a deleted task's node
			break
		}
		s.retries.Add(1)
		base := n.RetryBackoffMS
		if base == 0 {
			base = 1000
		}
		delay := min(time.Duration(base)*time.Millisecond<<attempt, time.Minute)
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
		case <-timer.C:
		}
	}
	state.FinishedAt = now()
	if err == nil && len(output) > MaxOutputBytes {
		err = fmt.Errorf("node output exceeds %d KB; summarize it before passing downstream", MaxOutputBytes>>10)
	}
	if err != nil {
		state.Status = "failed"
		state.Error = err.Error()
		if ctx.Err() != nil {
			state.Status = "canceled"
		}
	} else if ctx.Err() != nil {
		state.Status = "canceled"
		state.Error = context.Cause(ctx).Error()
	} else {
		state.Status = "succeeded"
		state.Output = output
	}
	out <- nodeResult{run: state, taskPaused: errors.Is(err, ErrTaskPaused), powerHeld: errors.Is(err, ErrPowerSaving), schedHeld: errors.Is(err, ErrSchedHeld), diskFull: errors.Is(err, ErrDiskFull), budgetHeld: errors.Is(err, ErrBudgetHeld), budgetBlocked: errors.Is(err, ErrBudgetBlocked), accountingPending: errors.Is(err, ErrAccountingPending)}
}

// nodeAttempt scopes child callbacks to one attempt. Late callbacks cannot
// overwrite another attempt's link or race the final result.
func (s *Service) nodeAttempt(ctx context.Context, rid string, n Node, state *NodeRun, prompt, provider string) (string, error, bool) {
	nodeCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	var mu sync.Mutex
	var linkErr error
	closed := false
	output, err := invokeExecutor(s.Execute, nodeCtx, n, prompt, provider, func(child string) {
		mu.Lock()
		defer mu.Unlock()
		if closed {
			return
		}
		state.ChildRunID = child
		if e := s.putNode(rid, *state); e != nil {
			linkErr = e
			cancel()
		}
	})
	mu.Lock()
	defer mu.Unlock()
	closed = true
	if linkErr != nil {
		return "", fmt.Errorf("cannot persist child run: %w", linkErr), true
	}
	return output, err, false
}

var errExecutorPanic = errors.New("workflow executor panicked")

func invokeExecutor(exec Executor, ctx context.Context, n Node, prompt, provider string, child func(string)) (output string, err error) {
	defer func() {
		if recover() != nil {
			output, err = "", errExecutorPanic
		}
	}()
	return exec(ctx, n, prompt, provider, child)
}
