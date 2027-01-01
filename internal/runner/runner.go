// Package runner spawns Claude Code (or a mock), parses stream-json, and records usage.
package runner

import (
	"bufio"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/freepool"
	"github.com/Zhengmingming1/tidebot/internal/netproxy"

	"github.com/Zhengmingming1/tidebot/internal/contextplan"
	"github.com/Zhengmingming1/tidebot/internal/db"
	"github.com/Zhengmingming1/tidebot/internal/id"
	"github.com/Zhengmingming1/tidebot/internal/pricing"
	"github.com/Zhengmingming1/tidebot/internal/provider"
	"github.com/Zhengmingming1/tidebot/internal/workflow"
)

// Options configure a single Claude Code invocation.
type Options struct {
	ContextRequest *contextplan.Request // immutable inputs planned by App before launch
	ClaudeBin      string
	Prompt         string
	// PromptStdin keeps composed workflow inputs out of OS command-line size limits.
	PromptStdin  bool
	WorkspaceDir string
	Timeout      time.Duration
	Bare         bool
	ExtraArgs    []string
	// CapUSD is the caller's own cost cap for this run in USD (0 = none), e.g. what a
	// workflow's total budget has left; the run's cap is the lower of it and budgets.
	CapUSD float64
	// DisplayPrompt, if set, is the prompt the run row keeps (what the owner typed)
	// when Prompt carries more, e.g. a leading /skill command.
	DisplayPrompt string
	// SkillID / SkillVersionID / RunMode ('read' | 'edit' | 'exec') label runs started from
	// the Run dialog. Effort ('low' | 'medium' | 'high'; "" = not passed) is written
	// with the row and added as --effort when set; Claude Code decides otherwise.
	SkillID, SkillVersionID, RunMode, Effort string
	// ContextArgs are added after ExtraArgs whether or not the caller set ExtraArgs
	// (e.g. --plugin-dir for skills tidebot staged in its own directory).
	ContextArgs     []string
	Profile         provider.Profile
	APIKey          string // injected into child env only; never logged
	EnvBase         []string
	TriggerKind     string
	TaskID          string
	TaskVersionID   string
	HasNextRunItems bool
	CostBucket      string // production|canary|optimization|dry_run|assist
	Logger          *slog.Logger
	// RunID is filled in by RunOnce (used to label the live process list).
	RunID string
	// OnStart, if set, receives the run id once the run has joined the wait queue
	// or taken a concurrency slot (live progress / API id handoff). When the run
	// had to wait, QueuePos is already > 0 by the time OnStart runs.
	OnStart func(runID string)
	// NoPluginMCP keeps the owner's plugin connectors out of this run (AI plugin builder).
	NoPluginMCP bool
	// MCPServers are servers tidebot itself adds to this run's MCP config (a
	// session's read-only "tidebot" tools, bound capabilities), merged with the
	// bound plugin connectors into the run's one 0600 config file.
	MCPServers map[string]any
	// KeepSession lets Claude Code save the run's transcript (a session turn: the
	// caller passes --session-id or --resume in ContextArgs). Other runs get
	// --no-session-persistence. The transcript goes to CLAUDE_CONFIG_DIR, which
	// App points at tidebot's own folder; never the owner's ~/.claude.
	KeepSession bool
	// Cost prices the run from token usage and enforces caps mid-run (nil = no pricing).
	Cost *CostControl
	// OnUsage, if set, receives the run's usage so far each time the runner saves it
	// mid-run (see Runner.UsageSaveEvery), e.g. to keep the spend ledger current.
	// Not called for the final cost: that is the returned Result.Cost.
	OnUsage func(runID string, c pricing.Cost)
	// BeforeStart, if set, runs once a run that had to wait in line gets its slot,
	// just before Claude Code is launched. Things checked when the run was queued
	// (budgets, the task still being active) may have changed during the wait: it
	// can tighten the options (e.g. a smaller cost cap) or return an error to not
	// start at all. Such a run ends as skipped (see ErrSkipped) and frees the slot.
	BeforeStart func(ctx context.Context, o *Options) error
	// StartCheck, if set, runs for every run once it has its slot (queued or not),
	// before BeforeStart. Conditions of the machine rather than the run, e.g. the
	// data disk being almost full: an error ends the run as skipped, never started.
	StartCheck func(ctx context.Context) error
	// AtStart, if set, runs for every run last, right before Claude Code is
	// launched (after StartCheck and BeforeStart). It may tighten the options
	// (e.g. the cost cap once runs already going are counted) or return an error:
	// the run then ends as skipped, like with BeforeStart.
	AtStart func(ctx context.Context, o *Options) error
	// AfterExit, if set, runs once Claude Code has exited (whatever the outcome),
	// before the run is marked finished, so what it records is there when the page
	// sees the run end. It gets a context that isn't canceled with the run; a
	// non-empty return is written to the run log.
	AfterExit func(ctx context.Context, runID string) string
	// OnSuccess runs only for a successful process, inside the terminal run-row
	// transaction. An error rolls back both the callback writes and the finish.
	OnSuccess func(ctx context.Context, tx *sql.Tx, runID string) error
	// StopGrace > 0 (unix): stopping the run sends Claude Code SIGTERM and waits up
	// to this long before killing its process group. Command runs need it: on
	// Linux the sandbox puts empty placeholder files (.bashrc, .gitconfig, .vscode
	// …) in the working folder while a command runs and removes them only when
	// Claude Code exits normally; SIGKILL leaves them behind.
	StopGrace time.Duration
	// Web (command runs): commands may reach any host; otherwise the sandbox lets none through.
	Web bool
}

// Result is the outcome of one run.
type Result struct {
	RunID        string
	Status       string // succeeded|failed|canceled|timeout
	SessionID    string
	ExitCode     int
	ErrorMessage string
	TotalCostUSD float64
	InputTokens  int
	OutputTokens int
	DurationMS   int64
	ResultText   string
	// Cost is tidebot's own pricing of the run (zero when Options.Cost is nil).
	Cost pricing.Cost
}

// ErrShuttingDown is returned for runs refused or stopped because the core is
// quitting (Drain). Callers treat it as "not a failure": no retry, no breaker
// strike, no "run failed" notice.
var ErrShuttingDown = errors.New("tidebot is shutting down")

// Runner manages concurrency and persists runs to SQLite.
type Runner struct {
	store   *db.Store
	log     *slog.Logger
	slots   slots
	mu      sync.Mutex
	cancels map[string]context.CancelCauseFunc
	// yields: runs that gave their slot back in AtStart and wait without one, by reason.
	yields map[string]string
	// Drain state: once closing is set, RunOnce refuses new work and queued runs
	// stop waiting for a slot. active counts RunOnce calls in flight; idle is
	// closed when it drops to zero while a Drain is waiting.
	closing  bool
	stopping bool // grace period over: runs registered from now on are canceled at once
	quit     chan struct{}
	active   int
	idle     chan struct{}
	bells    logBells
	metrics  executionMetrics
	// LogDir, when set, receives a human-readable log per run (<LogDir>/<run_id>.log)
	// that the WebUI tails for live SSE output. Secrets are masked before writing.
	LogDir string
	// UsageSaveEvery is how often a running run's usage is saved (0 = default 5s,
	// < 0 = only at the end). Saving mid-run means a crash keeps the spend.
	UsageSaveEvery time.Duration
}

// LogPath returns the log file path for a run ("" if logging disabled).
func (r *Runner) LogPath(runID string) string {
	if r.LogDir == "" {
		return ""
	}
	return filepath.Join(r.LogDir, runID+".log")
}

// New creates a Runner with a concurrency limit (default 2).
func New(store *db.Store, log *slog.Logger, maxConcurrency int) *Runner {
	if maxConcurrency < 1 {
		maxConcurrency = 2
	}
	if log == nil {
		log = slog.Default()
	}
	return &Runner{
		store:   store,
		log:     log,
		slots:   slots{max: maxConcurrency},
		cancels: map[string]context.CancelCauseFunc{},
		quit:    make(chan struct{}),
	}
}

// enter registers a RunOnce call; false once Drain has started.
func (r *Runner) enter() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closing {
		return false
	}
	r.active++
	return true
}

func (r *Runner) leave() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.active--
	if r.active == 0 && r.idle != nil {
		close(r.idle)
		r.idle = nil
	}
}

// Active reports how many runs are queued or running in this process.
func (r *Runner) Active() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.active
}

// DrainResult says how a Drain went.
type DrainResult struct {
	Active   int      // runs in flight when Drain started
	Stopped  []string // run ids canceled after the grace period
	TimedOut bool     // some run still hadn't written its final state at the end
}

// Drain prepares the runner for exit. It refuses new runs, releases runs still
// waiting for a concurrency slot, gives running ones up to grace to finish on
// their own, then cancels the rest (status canceled, partial token usage kept)
// and waits up to writeWait for them to record that. It never blocks longer
// than grace+writeWait, so a stuck child can't hold up quitting. Safe to call
// more than once.
func (r *Runner) Drain(grace, writeWait time.Duration) DrainResult {
	r.mu.Lock()
	if !r.closing {
		r.closing = true
		close(r.quit)
	}
	res := DrainResult{Active: r.active}
	if r.active == 0 {
		r.mu.Unlock()
		return res
	}
	if r.idle == nil {
		r.idle = make(chan struct{})
	}
	idle := r.idle
	r.mu.Unlock()

	if waitClosed(idle, grace) {
		return res
	}
	r.mu.Lock()
	r.stopping = true
	for runID, c := range r.cancels {
		c(ErrShuttingDown)
		res.Stopped = append(res.Stopped, runID)
	}
	r.mu.Unlock()
	res.TimedOut = !waitClosed(idle, writeWait)
	return res
}

func waitClosed(ch <-chan struct{}, d time.Duration) bool {
	if d <= 0 {
		select {
		case <-ch:
			return true
		default:
			return false
		}
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ch:
		return true
	case <-t.C:
		return false
	}
}

// RunOnce executes a prompt under the concurrency limit and records the run.
// The run row is written first (status queued), so a run waiting for a slot is
// visible, counts as active for its task's overlap policy, and can be stopped
// (Cancel) before it starts. Its timeout only starts once it has a slot.
func (r *Runner) RunOnce(ctx context.Context, opts Options) (outcome Result, runErr error) {
	if !r.enter() {
		r.metrics.rejected.Add(1)
		return Result{}, ErrShuttingDown
	}
	defer r.leave()
	defer func() { r.metrics.record(outcome, runErr) }()
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}

	runID := id.New("run")
	opts.RunID = runID // available to admission/audit hooks before the process starts
	created := time.Now().UTC().Format(time.RFC3339)
	row := db.Run{
		ID:           runID,
		Status:       "queued",
		TriggerKind:  nullDefault(opts.TriggerKind, "manual"),
		Prompt:       nullDefault(opts.DisplayPrompt, opts.Prompt),
		WorkspaceDir: opts.WorkspaceDir,
		CreatedAt:    created,
		ProviderName: sql.NullString{String: opts.Profile.Name, Valid: opts.Profile.Name != ""},
		Model:        sql.NullString{String: opts.Profile.Model, Valid: opts.Profile.Model != ""},
	}
	if opts.TaskID != "" {
		row.TaskID = sql.NullString{String: opts.TaskID, Valid: true}
	}
	if opts.TaskVersionID != "" {
		row.TaskVersionID = sql.NullString{String: opts.TaskVersionID, Valid: true}
	}
	row.HasNextRunItems = opts.HasNextRunItems
	row.CostBucket = opts.CostBucket
	row.SkillID, row.SkillVersionID, row.RunMode = opts.SkillID, opts.SkillVersionID, opts.RunMode
	row.Effort = claudeEffort(opts.Effort)
	if err := r.store.InsertRun(ctx, row); err != nil {
		return Result{}, fmt.Errorf("insert run: %w", err)
	}

	// The cause tells execute why it was canceled (user, or Drain on quit).
	// Registered before waiting for a slot, so a queued run can be stopped too.
	runCtx, cancel := context.WithCancelCause(ctx)
	r.mu.Lock()
	r.cancels[runID] = cancel
	if r.stopping { // Drain already canceled the others
		cancel(ErrShuttingDown)
	}
	r.mu.Unlock()
	defer func() {
		cancel(nil)
		r.mu.Lock()
		delete(r.cancels, runID)
		r.mu.Unlock()
	}()

	log := opts.Logger
	if log == nil {
		log = r.log
	}
	var logW io.Writer = io.Discard
	if lp := r.LogPath(runID); lp != "" {
		if err := os.MkdirAll(r.LogDir, 0o700); err == nil {
			if f, ferr := os.OpenFile(lp, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); ferr == nil {
				defer f.Close()
				defer r.bells.release(runID)
				logW = r.LogWriter(runID, f)
			}
		}
	}
	// Hand the id back only after the run is visible in the queue (or already
	// holding a slot). Callers that return the id from OnStart used to see
	// QueuePos 0 for a beat, and a slot freeing in that window skipped BeforeStart.
	onStart := opts.OnStart
	notifyStart := func() {
		if onStart != nil {
			onStart(runID)
			onStart = nil
		}
	}

	waited := false
	holdingSlot := false
	defer func() {
		if holdingSlot {
			r.slots.release()
		}
	}()
	for {
		queuedAt := time.Now()
		queuedThisTry := false
		err := r.slots.acquire(runCtx, r.quit, runID, func(ahead int) {
			waited = true
			queuedThisTry = true
			notifyStart() // already in waiting[]; QueuePos > 0
			fmt.Fprintf(logW, "[%s] queued: waiting for a free slot (%d ahead)\n", time.Now().Format("15:04:05"), ahead)
			log.Info("run queued", "run_id", runID, "task_id", opts.TaskID, "ahead", ahead)
		})
		if queuedThisTry {
			r.metrics.queued.Add(1)
			r.metrics.queueNS.Add(uint64(time.Since(queuedAt)))
		}
		if err == nil {
			select { // a slot and quitting may have come together; quitting wins
			case <-r.quit:
				r.slots.release()
				err = errQuit
			default:
			}
		}
		if err != nil {
			notifyStart() // row exists; launch() still needs the id
			return r.finishUnstarted(runID, opts, logW, err)
		}
		holdingSlot = true
		notifyStart()
		if runCtx.Err() != nil {
			return r.finishUnstarted(runID, opts, logW, context.Cause(runCtx))
		}

		if opts.StartCheck != nil {
			if why := opts.StartCheck(runCtx); why != nil {
				if runCtx.Err() != nil {
					return r.finishUnstarted(runID, opts, logW, context.Cause(runCtx))
				}
				return r.finishSkipped(runID, opts, logW, why)
			}
		}
		if waited && opts.BeforeStart != nil {
			if why := opts.BeforeStart(runCtx, &opts); why != nil {
				if runCtx.Err() != nil {
					return r.finishUnstarted(runID, opts, logW, context.Cause(runCtx))
				}
				return r.finishSkipped(runID, opts, logW, why)
			}
		}
		if opts.AtStart != nil {
			if why := opts.AtStart(runCtx, &opts); why != nil {
				var y *yieldSlotError
				if errors.As(why, &y) {
					holdingSlot = false
					r.slots.release()
					r.setYield(runID, y.reason)
					waited = true // time may pass while waiting; re-run BeforeStart on re-acquire
					fmt.Fprintf(logW, "[%s] waiting before start (released slot)\n", time.Now().Format("15:04:05"))
					waitCtx, cancelWait := context.WithCancelCause(runCtx)
					stopQuit := make(chan struct{})
					quitDone := make(chan struct{})
					go func() {
						defer close(quitDone)
						select {
						case <-r.quit:
							cancelWait(errQuit)
						case <-stopQuit:
						case <-waitCtx.Done():
						}
					}()
					werr := y.wait(waitCtx)
					r.clearYield(runID)
					close(stopQuit)
					cancelWait(nil)
					<-quitDone
					if werr != nil {
						if runCtx.Err() != nil {
							return r.finishUnstarted(runID, opts, logW, context.Cause(runCtx))
						}
						if errors.Is(werr, errQuit) {
							return r.finishUnstarted(runID, opts, logW, errQuit)
						}
						return r.finishSkipped(runID, opts, logW, werr)
					}
					select {
					case <-r.quit:
						return r.finishUnstarted(runID, opts, logW, errQuit)
					default:
					}
					if runCtx.Err() != nil {
						return r.finishUnstarted(runID, opts, logW, context.Cause(runCtx))
					}
					continue
				}
				if runCtx.Err() != nil {
					return r.finishUnstarted(runID, opts, logW, context.Cause(runCtx))
				}
				return r.finishSkipped(runID, opts, logW, why)
			}
		}
		break
	}

	if opts.Timeout > 0 {
		var stop context.CancelFunc
		runCtx, stop = context.WithTimeout(runCtx, opts.Timeout)
		defer stop()
	}

	started := time.Now().UTC()
	if err := r.store.MarkRunRunning(runCtx, runID, started); err != nil {
		// Cancellation can race this write. Preserve the user's stop/quit
		// reason instead of reporting a database failure or a skipped run.
		if runCtx.Err() != nil {
			return r.finishUnstarted(runID, opts, logW, context.Cause(runCtx))
		}
		r.metrics.persistenceErrors.Add(1)
		return r.finishSkipped(runID, opts, logW, fmt.Errorf("cannot persist run start: %w", err))
	}
	r.metrics.started.Add(1)

	log.Info("run started",
		"run_id", runID,
		"task_id", opts.TaskID,
		"provider", opts.Profile.Name,
		"model", opts.Profile.Model,
		"base_url", displayBase(opts.Profile.BaseURL),
		"claude_bin", opts.ClaudeBin,
	)

	fmt.Fprintf(logW, "[%s] run %s started (provider=%s)\n", started.Local().Format("15:04:05"), runID, opts.Profile.Name)
	var onUsage func(pricing.Cost)
	if every := r.usageEvery(); every > 0 && opts.Cost != nil {
		onUsage = func(c pricing.Cost) {
			// Own short deadline: the run's context may be canceled, and a busy
			// database must not hold the saver (stop waits for it).
			wctx, done := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
			defer done()
			if err := r.store.UpdateRunCost(wctx, runID, c); err != nil {
				log.Warn("save run usage", "error", err, "run_id", runID)
				return
			}
			if opts.OnUsage != nil {
				opts.OnUsage(runID, c)
			}
		}
	}
	res, err := execute(runCtx, opts, logW, r.usageEvery(), onUsage)
	res.ErrorMessage = provider.MaskSecret(res.ErrorMessage, opts.APIKey)
	res.ResultText = provider.MaskSecret(res.ResultText, opts.APIKey)
	if err != nil && provider.MaskSecret(err.Error(), opts.APIKey) != err.Error() {
		err = redactedError{message: provider.MaskSecret(err.Error(), opts.APIKey), cause: err}
	}
	res.RunID = runID
	if opts.AfterExit != nil {
		if msg := opts.AfterExit(context.WithoutCancel(ctx), runID); msg != "" {
			fmt.Fprintf(logW, "[%s] %s\n", time.Now().Format("15:04:05"), msg)
		}
	}
	finished := time.Now().UTC()
	res.DurationMS = finished.Sub(started).Milliseconds()

	status := res.Status
	if status == "" {
		if err != nil {
			status = "failed"
			res.ErrorMessage = err.Error()
		} else {
			status = "succeeded"
		}
	}
	res.Status = status

	finish := db.Run{
		ID:           runID,
		Status:       status,
		SessionID:    nullStr(res.SessionID),
		ExitCode:     sql.NullInt64{Int64: int64(res.ExitCode), Valid: true},
		ErrorMessage: nullStr(res.ErrorMessage),
		TotalCostUSD: sql.NullFloat64{Float64: res.TotalCostUSD, Valid: res.TotalCostUSD > 0 || status == "succeeded"},
		InputTokens:  sql.NullInt64{Int64: int64(res.InputTokens), Valid: true},
		OutputTokens: sql.NullInt64{Int64: int64(res.OutputTokens), Valid: true},
		DurationMS:   sql.NullInt64{Int64: res.DurationMS, Valid: true},
		StartedAt:    sql.NullString{String: started.Format(time.RFC3339), Valid: true},
		FinishedAt:   sql.NullString{String: finished.Format(time.RFC3339), Valid: true},
		ProviderName: sql.NullString{String: opts.Profile.Name, Valid: opts.Profile.Name != ""},
		Model:        sql.NullString{String: opts.Profile.Model, Valid: opts.Profile.Model != ""},
	}
	if opts.TaskID != "" {
		finish.TaskID = sql.NullString{String: opts.TaskID, Valid: true}
	}
	resultText := ""
	if txt := strings.TrimSpace(res.ResultText); txt != "" && res.ResultText != res.ErrorMessage {
		resultText = provider.MaskSecret(txt, opts.APIKey)
	}
	var finalCost *pricing.Cost
	if opts.Cost != nil {
		finalCost = &res.Cost
	}
	if dbErr := r.updateRunFinish(context.Background(), finish, opts, resultText, finalCost); dbErr != nil {
		r.metrics.persistenceErrors.Add(1)
		log.Error("persist run finish failed", "error", dbErr, "run_id", runID)
		err = errors.Join(err, fmt.Errorf("persist run finish: %w", dbErr))
	}
	if opts.Cost != nil {
		fmt.Fprintf(logW, "[%s] run finished: %s (cost %.4f %s [%s], %d ms)\n[[end]]\n", time.Now().Format("15:04:05"), status, res.Cost.Amount, res.Cost.Currency, res.Cost.Source, res.DurationMS)
	} else {
		fmt.Fprintf(logW, "[%s] run finished: %s (cost $%.4f, %d ms)\n[[end]]\n", time.Now().Format("15:04:05"), status, res.TotalCostUSD, res.DurationMS)
	}
	log.Info("run finished",
		"run_id", runID,
		"status", status,
		"exit_code", res.ExitCode,
		"duration_ms", res.DurationMS,
		"cost_usd", res.TotalCostUSD,
		"session_id", res.SessionID,
	)
	return res, err
}

func (r *Runner) usageEvery() time.Duration {
	if r.UsageSaveEvery == 0 {
		return DefaultUsageSaveEvery
	}
	return r.UsageSaveEvery
}

// Cancel stops a run of this process on the user's behalf: a queued one leaves
// the line and never starts, a running one is killed (usage so far is kept).
// Either ends as canceled with db.RunStoppedByUserMsg. False if the run isn't
// queued or running here.
func (r *Runner) Cancel(runID string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	c, ok := r.cancels[runID]
	if ok {
		c(ErrStoppedByUser)
	}
	return ok
}

// finishUnstarted records a run that gave up waiting for a slot (stopped by the
// user, quitting, or the caller's context) as canceled. It never started, so it
// has no start time, no duration and no cost.
func (r *Runner) finishUnstarted(runID string, opts Options, logW io.Writer, why error) (Result, error) {
	var w withdrawnError
	if errors.As(why, &w) { // Withdraw: skipped, not canceled
		return r.finishSkipped(runID, opts, logW, w.why)
	}
	res := Result{RunID: runID, Status: "canceled"}
	var err error
	switch {
	case errors.Is(why, errQuit), errors.Is(why, ErrShuttingDown):
		res.ErrorMessage, err = db.RunStoppedOnQuitMsg, ErrShuttingDown
	case errors.Is(why, ErrStoppedByUser), errors.Is(why, workflow.ErrCanceled):
		// A workflow node still queued when the owner stopped the workflow run.
		res.ErrorMessage, err = db.RunStoppedByUserMsg, ErrStoppedByUser
	case errors.Is(why, workflow.ErrInterrupted):
		res.ErrorMessage, err = db.RunStoppedOnQuitMsg, ErrShuttingDown
	default:
		res.ErrorMessage, err = "run canceled", why
	}
	fin := db.Run{
		ID: runID, Status: res.Status, ErrorMessage: nullStr(res.ErrorMessage),
		FinishedAt:   sql.NullString{String: time.Now().UTC().Format(time.RFC3339), Valid: true},
		ProviderName: sql.NullString{String: opts.Profile.Name, Valid: opts.Profile.Name != ""},
		Model:        sql.NullString{String: opts.Profile.Model, Valid: opts.Profile.Model != ""},
	}
	if dbErr := r.store.UpdateRunFinish(context.Background(), fin); dbErr != nil {
		r.metrics.persistenceErrors.Add(1)
		r.log.Error("persist run finish failed", "error", dbErr, "run_id", runID)
		err = errors.Join(err, fmt.Errorf("persist run finish: %w", dbErr))
	}
	fmt.Fprintf(logW, "[%s] run finished: canceled before it started (%s)\n[[end]]\n", time.Now().Format("15:04:05"), res.ErrorMessage)
	return res, err
}

// ErrSkipped wraps the reason a run was not started when it got its slot
// (Options.StartCheck, BeforeStart or AtStart said no). The run row ends as skipped, with no start time
// and no cost.
var ErrSkipped = errors.New("skipped")

// finishSkipped records a run that StartCheck / BeforeStart turned away. The stored
// message is "skipped: <why>" so the WebUI can explain it in the viewer's language.
func (r *Runner) finishSkipped(runID string, opts Options, logW io.Writer, why error) (Result, error) {
	why = redactedError{message: provider.MaskSecret(why.Error(), opts.APIKey), cause: why}
	msg := "skipped: " + why.Error()
	res := Result{RunID: runID, Status: "skipped", ErrorMessage: msg}
	fin := db.Run{
		ID: runID, Status: res.Status, ErrorMessage: nullStr(msg),
		FinishedAt:   sql.NullString{String: time.Now().UTC().Format(time.RFC3339), Valid: true},
		ProviderName: sql.NullString{String: opts.Profile.Name, Valid: opts.Profile.Name != ""},
		Model:        sql.NullString{String: opts.Profile.Model, Valid: opts.Profile.Model != ""},
	}
	if opts.TaskID != "" {
		fin.TaskID = sql.NullString{String: opts.TaskID, Valid: true}
	}
	err := error(fmt.Errorf("%w: %w", ErrSkipped, why))
	if dbErr := r.store.UpdateRunFinish(context.Background(), fin); dbErr != nil {
		r.metrics.persistenceErrors.Add(1)
		r.log.Error("persist run finish failed", "error", dbErr, "run_id", runID)
		err = errors.Join(err, fmt.Errorf("persist run finish: %w", dbErr))
	}
	fmt.Fprintf(logW, "[%s] run finished: skipped before it started (%s)\n[[end]]\n", time.Now().Format("15:04:05"), why)
	r.log.Info("run skipped at start", "run_id", runID, "task_id", opts.TaskID, "why", why.Error())
	return res, err
}

func displayBase(u string) string {
	if u == "" {
		return "(default)"
	}
	return u
}

func nullDefault(v, d string) string {
	if v == "" {
		return d
	}
	return v
}

func nullStr(s string) sql.NullString {
	if s == "" {
		return sql.NullString{}
	}
	return sql.NullString{String: s, Valid: true}
}

func claudeArgs(opts Options) []string {
	args := []string{"-p"}
	if !opts.PromptStdin {
		args = append(args, opts.Prompt)
	}
	args = append(args, "--output-format", "stream-json", "--verbose")
	if opts.Bare {
		args = append(args, "--bare")
	}
	args = append(args, opts.ExtraArgs...)
	args = append(args, opts.ContextArgs...)
	if e := claudeEffort(opts.Effort); e != "" {
		args = append(args, "--effort", e)
	}
	return args
}

// claudeEffort is a --effort value Claude Code accepts. Anything else
// (including "") is ignored: Claude Code decides, and the run row stays empty.
func claudeEffort(e string) string {
	switch e {
	case "low", "medium", "high":
		return e
	}
	return ""
}

func execute(ctx context.Context, opts Options, logW io.Writer, usageEvery time.Duration, onUsage func(pricing.Cost)) (Result, error) {
	if logW == nil {
		logW = io.Discard
	}
	bin := opts.ClaudeBin
	if bin == "" {
		bin = "claude"
	}
	args := claudeArgs(opts)

	// budgetStop kills the run when CostControl says the caps are exceeded.
	ctx, budgetStop := context.WithCancel(ctx)
	defer budgetStop()
	var meter *pricing.Meter
	if opts.Cost != nil {
		meter = pricing.NewMeter(opts.Cost.Calc)
	}
	budgetMsg := ""
	var resultEv *Event
	var streamErr error // written by stdout reader, read only after wg.Wait

	cmd := exec.CommandContext(ctx, bin, args...)
	if opts.PromptStdin {
		cmd.Stdin = strings.NewReader(opts.Prompt)
	}
	if opts.WorkspaceDir != "" {
		cmd.Dir = opts.WorkspaceDir
	}
	baseEnv := opts.EnvBase
	if baseEnv == nil {
		baseEnv = os.Environ()
	}
	cmd.Env = withProxyEnv(provider.ChildEnv(baseEnv, opts.Profile, opts.APIKey))
	if opts.Profile.ManagedBy == freepool.PluginID {
		cmd.Env = withLoopbackBypass(cmd.Env)
	}
	// Own process group (unix) / job object (windows) so the whole tree dies on cancel.
	exited := setupProcess(cmd, opts.StopGrace)
	defer exited()

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return Result{Status: "failed", ErrorMessage: err.Error()}, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return Result{Status: "failed", ErrorMessage: err.Error()}, err
	}

	if err := cmd.Start(); err != nil {
		if ctx.Err() != nil { // stopped, quit or timed out right before the start
			return endedByContext(ctx, Result{ExitCode: -1}, logW)
		}
		return Result{Status: "failed", ErrorMessage: err.Error(), ExitCode: -1}, err
	}
	release := afterStart(cmd)
	defer release()
	untrack := trackProc(cmd.Process.Pid, opts.RunID)
	defer untrack()

	var (
		result Result
		mu     sync.Mutex
		wg     sync.WaitGroup
		saver  *usageSaver
	)
	if meter != nil && onUsage != nil && usageEvery > 0 {
		var saved pricing.Usage
		saver = startUsageSaver(usageEvery, func() (pricing.Cost, bool) {
			mu.Lock()
			defer mu.Unlock()
			c := meter.Now()
			if !usageChanged(c.Totals, saved) {
				return c, false
			}
			saved = c.Totals
			return c, true
		}, onUsage)
	}
	// Stopped before the caller's final write, so a mid-run save never lands after it.
	defer saver.stop()
	wg.Add(2)
	go func() {
		defer wg.Done()
		_ = drainMasked(stderr, opts.APIKey)
	}()
	go func() {
		defer wg.Done()
		sc := bufio.NewScanner(stdout)
		// stream-json lines can be large
		buf := make([]byte, 0, 64*1024)
		sc.Buffer(buf, 10*1024*1024)
		for sc.Scan() {
			line := sc.Bytes()
			if len(bytesTrimSpace(line)) == 0 {
				continue
			}
			ev, err := ParseEvent(line)
			if err != nil {
				continue // skip malformed lines; mock/tests still pass on valid ones
			}
			if s := FormatEvent(ev); s != "" {
				fmt.Fprintf(logW, "[%s] %s\n", time.Now().Format("15:04:05"), provider.MaskSecret(s, opts.APIKey))
			}
			// Events are not kept: a long run streams megabytes of tool output,
			// and everything needed afterwards is read here as it arrives.
			mu.Lock()
			if meter != nil && budgetMsg == "" {
				if mid, u, ok := assistantUsage(ev); ok {
					meter.Add(mid, u)
					saver.changed()
					if msg := opts.Cost.exceeded(meter.Now()); msg != "" {
						budgetMsg = msg
						fmt.Fprintf(logW, "[%s] %s — stopping run\n", time.Now().Format("15:04:05"), msg)
						budgetStop()
					}
				}
			}
			if ev.IsResult() {
				evc := ev
				resultEv = &evc
				result.SessionID = ev.SessionID
				result.TotalCostUSD = ev.TotalCostUSD
				result.ResultText = ev.Result
				result.DurationMS = ev.DurationMS
				if ev.Usage != nil {
					result.InputTokens = ev.Usage.InputTokens
					result.OutputTokens = ev.Usage.OutputTokens
				}
				if ev.IsError {
					result.Status = "failed"
					result.ErrorMessage = ev.Result
				}
			}
			if ev.SessionID != "" && result.SessionID == "" {
				result.SessionID = ev.SessionID
			}
			mu.Unlock()
		}
		if err := sc.Err(); err != nil {
			streamErr = fmt.Errorf("read Claude output: %w", err)
			budgetStop() // unblock the child if its output exceeded the scanner limit
		}
	}()

	// Read everything before Wait: Wait closes the pipes and would drop the tail
	// (including the final result event) on a fast-exiting process.
	wg.Wait()
	waitErr := cmd.Wait()

	saver.stop()
	mu.Lock()
	defer mu.Unlock()
	if cmd.ProcessState != nil {
		result.ExitCode = cmd.ProcessState.ExitCode()
	}
	if meter != nil {
		var totals map[string]pricing.Usage
		if resultEv != nil {
			totals = resultTotals(*resultEv, opts.Profile.Model)
		}
		result.Cost = opts.Cost.Calc.Compute(meter.Requests(), totals, result.TotalCostUSD)
	}
	if budgetMsg != "" {
		result.Status = "canceled"
		result.ErrorMessage = budgetMsg
		return result, errors.New(budgetMsg)
	}
	if streamErr != nil {
		result.Status, result.ErrorMessage = "failed", streamErr.Error()
		return result, streamErr
	}

	if ctx.Err() != nil {
		return endedByContext(ctx, result, logW)
	}
	if waitErr != nil {
		if result.Status == "" {
			result.Status = "failed"
		}
		if result.ErrorMessage == "" {
			result.ErrorMessage = waitErr.Error()
		}
		return result, waitErr
	}
	if resultEv == nil {
		err := errors.New("Claude exited without a result event")
		result.Status, result.ErrorMessage = "failed", err.Error()
		return result, err
	}
	if result.Status == "" {
		result.Status = "succeeded"
	}
	return result, nil
}

// endedByContext maps a done run context to the run's end: quit, user stop,
// timeout or plain cancel. Also used when the context is done before the process
// could start (exec refuses to start on a done context).
func endedByContext(ctx context.Context, result Result, logW io.Writer) (Result, error) {
	if errors.Is(context.Cause(ctx), ErrShuttingDown) || errors.Is(context.Cause(ctx), workflow.ErrInterrupted) {
		fmt.Fprintf(logW, "[%s] tidebot is quitting — run stopped\n", time.Now().Format("15:04:05"))
		result.Status = "canceled"
		result.ErrorMessage = db.RunStoppedOnQuitMsg
		return result, ErrShuttingDown
	}
	// Stopping the workflow run cancels its node runs with workflow.ErrCanceled:
	// the owner stopped them, as if each had been stopped on its own run page.
	if errors.Is(context.Cause(ctx), ErrStoppedByUser) || errors.Is(context.Cause(ctx), workflow.ErrCanceled) {
		fmt.Fprintf(logW, "[%s] stopped by user\n", time.Now().Format("15:04:05"))
		result.Status = "canceled"
		result.ErrorMessage = db.RunStoppedByUserMsg
		return result, ErrStoppedByUser
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		result.Status = "timeout"
		result.ErrorMessage = "run timed out"
		return result, ctx.Err()
	}
	result.Status = "canceled"
	result.ErrorMessage = "run canceled"
	return result, ctx.Err()
}

func bytesTrimSpace(b []byte) []byte {
	return []byte(strings.TrimSpace(string(b)))
}

func drainMasked(r io.Reader, secret string) error {
	// Discard without a line-size limit. Stopping at Scanner's 64 KiB limit
	// leaves the pipe full and can deadlock a verbose child before Wait.
	_, err := io.Copy(io.Discard, r)
	return err
}

type redactedError struct {
	message string
	cause   error
}

func (e redactedError) Error() string { return e.message }
func (e redactedError) Unwrap() error { return e.cause }

// withProxyEnv adds tidebot's resolved proxy (Settings → 网络 or the OS proxy)
// to Claude Code's environment, unless the variables are already set there.
func withProxyEnv(env []string) []string {
	have := map[string]bool{}
	for _, kv := range env {
		k, _, _ := strings.Cut(kv, "=")
		have[k] = true
	}
	for _, kv := range netproxy.Env() {
		k, _, _ := strings.Cut(kv, "=")
		if !have[k] {
			env = append(env, kv)
		}
	}
	return env
}

// Local gateway tokens and prompts must never be sent to a configured proxy.
// Apply last, after inherited and Tidebot-resolved proxy settings have merged.
func withLoopbackBypass(env []string) []string {
	out := make([]string, 0, len(env)+2)
	var hosts []string
	seen := map[string]bool{}
	add := func(host string) {
		host = strings.TrimSpace(host)
		if host != "" && !seen[host] {
			hosts = append(hosts, host)
			seen[host] = true
		}
	}
	for _, kv := range env {
		key, value, _ := strings.Cut(kv, "=")
		if key == "NO_PROXY" || key == "no_proxy" {
			for _, host := range strings.Split(value, ",") {
				add(host)
			}
		} else {
			out = append(out, kv)
		}
	}
	for _, host := range []string{"127.0.0.1", "localhost", "::1"} {
		add(host)
	}
	value := strings.Join(hosts, ",")
	return append(out, "NO_PROXY="+value, "no_proxy="+value)
}
