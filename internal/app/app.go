// Package app wires config, database, providers, runner and scheduler for agentd/agentctl.
package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/freepool"
	"github.com/Zhengmingming1/tidebot/internal/guard"
	"github.com/Zhengmingming1/tidebot/internal/notify"
	"github.com/Zhengmingming1/tidebot/internal/optimize"
	"github.com/Zhengmingming1/tidebot/internal/plugin"
	"github.com/Zhengmingming1/tidebot/internal/policy"
	"github.com/Zhengmingming1/tidebot/internal/pricing"

	"github.com/Zhengmingming1/tidebot/internal/amend"
	"github.com/Zhengmingming1/tidebot/internal/auth"
	"github.com/Zhengmingming1/tidebot/internal/config"
	"github.com/Zhengmingming1/tidebot/internal/cost"
	"github.com/Zhengmingming1/tidebot/internal/db"
	"github.com/Zhengmingming1/tidebot/internal/id"
	"github.com/Zhengmingming1/tidebot/internal/logging"
	"github.com/Zhengmingming1/tidebot/internal/provider"
	"github.com/Zhengmingming1/tidebot/internal/runner"
	"github.com/Zhengmingming1/tidebot/internal/scheduler"
	"github.com/Zhengmingming1/tidebot/internal/secrets"
	"github.com/Zhengmingming1/tidebot/internal/skillstore"
	"github.com/Zhengmingming1/tidebot/internal/tasksvc"
	"github.com/Zhengmingming1/tidebot/internal/version"
	"github.com/Zhengmingming1/tidebot/internal/webui"
	"github.com/Zhengmingming1/tidebot/internal/workflow"
)

// App is the core runtime shared by daemon and CLI.
type App struct {
	Cfg               config.Config
	Log               *slog.Logger
	DB                *sql.DB
	suOnce            sync.Once
	fxCache           atomic.Pointer[pricing.FX]
	quotaHolds        map[string]*quotaReservation  // guarded by db.CostPolicyMutex
	accountingFailure atomic.Pointer[string]        // fail closed while a final ledger write is pending
	pendingLedger     map[string]pendingLedgerEntry // guarded by db.CostPolicyMutex (ledger_retry.go)
	ledgerRetrying    bool                          // guarded by db.CostPolicyMutex
	ledgerQuit        bool                          // guarded by db.CostPolicyMutex
	ledgerStop        chan struct{}                 // closed on quit to end the retries
	suState           *selfUpdate
	Store             *db.Store
	Registry          *provider.Registry
	Secrets           secrets.Backend
	Runner            *runner.Runner
	Sched             *scheduler.Scheduler
	Ver               *version.Service
	Tasks             *tasksvc.Service
	Amend             *amend.Service
	Skills            *skillstore.Service
	Workflows         *workflow.Service
	Cost              *cost.Service
	Auth              *auth.Service
	WebUI             *webui.Server
	Events            *Bus
	Policy            *policy.Store
	Notify            *notify.Service
	Optimize          *optimize.Service
	Plugins           *plugin.Store
	PluginHost        *plugin.Host
	freePool          freePoolState

	trig       *triggerState
	disk       diskWatch
	dataSize   dataSizeCache // data folder size for the dashboard (datasize.go)
	gzRaw      gzRawCache    // original sizes of packed run logs (storage_scan.go)
	power      powerWatch
	sgate      schedHoldWatch                // scheduled runs held at their slot by "pause all" / quiet hours (schedgate.go)
	loc        atomic.Pointer[time.Location] // scheduling timezone (see timezone.go)
	deskHeld   desktopHeld                   // desktop notices held during quiet hours (desktop_quiet.go)
	budgetWarn budgetWarnState               // once-per-day budget warning dedup (budget_warn.go)

	capState   capabilityState
	skillEvals skillEvalState
	policyRuns policyRunState

	retryScale float64
	// handNotifyAfter: tests shorten chatNotifyAfter for workflow runs started by hand
	handNotifyAfter time.Duration
}

// Open loads config, opens DB, and builds subsystems.
func Open(cfg config.Config) (*App, error) {
	if err := cfg.EnsureDirs(); err != nil {
		return nil, err
	}
	log := logging.New(logging.Options{Level: cfg.LogLevel, Format: cfg.LogFormat})
	sqlDB, err := db.Open(cfg.DBPath)
	if err != nil {
		return nil, err
	}
	store := db.NewStore(sqlDB)

	fileProfiles, err := provider.LoadFile(cfg.ProvidersFile)
	if err != nil {
		_ = sqlDB.Close()
		return nil, err
	}
	reg, err := provider.NewRegistry(fileProfiles)
	if err != nil {
		_ = sqlDB.Close()
		return nil, err
	}

	ver := version.New(sqlDB)
	a := &App{
		Cfg:      cfg,
		Log:      log,
		DB:       sqlDB,
		Store:    store,
		Registry: reg,
		Secrets:  secrets.Chain{secrets.NewFileBackend(cfg.HomeDir), secrets.EnvBackend{}},
		Runner:   runner.New(store, log, cfg.MaxConcurrency),
		Ver:      ver,
	}
	a.Runner.LogDir = filepath.Join(cfg.DataDir, "runs")
	a.Policy = &policy.Store{DB: sqlDB}
	a.Notify = notify.New(sqlDB, a.Secrets)
	a.Notify.LocFn = a.Loc
	a.Sched = scheduler.New(store, log, cfg.SchedulerTick, a.runTaskScheduled)
	a.Sched.SetLocation(cfg.Location()) // until the stored zone is read below
	a.Sched.Catchup = a.catchup
	a.Sched.Settled = a.settledSlots
	if v, err := strconv.ParseFloat(os.Getenv("TIDEBOT_RETRY_SCALE"), 64); err == nil && v > 0 {
		a.retryScale = v
	}
	a.Tasks = tasksvc.New(store, ver, a.Sched)
	a.Tasks.OnDeleted = func(id string) { a.taskDeleted(context.Background(), id) }
	structurer := amend.Structurer(amend.MockStructurer{})
	if os.Getenv("TIDEBOT_AMEND_AI") == "1" {
		structurer = &ClaudeStructurer{App: a}
	}
	a.Amend = amend.New(sqlDB, a.Tasks, ver, structurer)
	a.Events = &Bus{}
	a.wireChannelHealth()
	a.Amend.OnProposed = func(taskID string, items []amend.Item) {
		a.Events.Emit(Event{Kind: EventApprovalNeeded, TaskID: taskID, TaskName: a.taskName(taskID), Count: len(items)})
	}
	a.Skills = skillstore.New(sqlDB, ver, a.Tasks, "")
	a.Skills.TempRoot = a.scratchRoot
	a.initWorkflows()
	a.initSkillSetEvals()
	a.Optimize = optimize.New(sqlDB, a.Skills, ver)
	a.Optimize.OnEvent = func(kind, skillID, detail string) {
		a.Events.Emit(Event{Kind: kind, Detail: detail, TaskName: a.skillName(skillID)})
	}
	a.initPlugins()
	a.Cost = cost.New(sqlDB, log)
	a.Cost.LocFn = a.Loc
	a.Cost.FX = a.cachedFX
	a.Auth = auth.New(sqlDB)
	if mk, err := secrets.NewFileBackend(cfg.HomeDir).MasterKey(); err != nil {
		log.Error("2fa key unavailable", "error", err)
	} else if err := a.Auth.SetMasterKey(mk); err != nil {
		log.Error("2fa key", "error", err)
	}
	if err := a.Cost.EnsureDefaults(context.Background()); err != nil {
		log.Warn("cost defaults", "error", err)
	}
	if err := a.Auth.EnsureOwner(context.Background()); err != nil {
		log.Warn("auth owner", "error", err)
	}
	if n, err := a.Auth.MigrateTOTP(context.Background()); err != nil {
		log.Warn("2fa secret migration", "error", err)
	} else if n > 0 {
		log.Info("2fa secret encrypted at rest", "rows", n)
	}
	a.applyLoc(a.resolveLoc(context.Background()))
	a.applyProviderSettings(context.Background())
	a.syncFreePool(context.Background())
	var savedDefault string
	a.loadJSONSetting(context.Background(), setProvidersDefault, &savedDefault)
	if savedDefault == freepool.ProviderName {
		a.Cfg.DefaultProvider = savedDefault
	}
	a.Sched.OnAutoResume = a.onSchedPauseEnded
	a.Sched.Wake = a.wakeSnoozedTasks
	a.loadSchedPause(context.Background())
	a.loadQuiet(context.Background())
	// Restore webui.enabled from settings if present.
	if v, err := a.Auth.GetSetting(context.Background(), "webui.enabled"); err == nil && v != "" {
		a.Cfg.WebUIEnabled = v == "true" || v == "1"
	}
	a.WebUI = webui.New(webui.Deps{
		DependencyPreflight: a.dependencyPreflight,
		StartSkillSetEval:   a.startSkillSetEval, GetSkillSetEval: a.getSkillSetEval, ListSkillSetEvals: a.listSkillSetEvals, CancelSkillSetEval: a.cancelSkillSetEval,
		StartDependencyCheck: a.startDependencyCheck, DependencyCheckStatus: a.dependencyCheckStatus, Sandbox: a.SandboxStatus,
		Cfg: &a.Cfg, DB: sqlDB, Store: store, Auth: a.Auth, Cost: a.Cost,
		Tasks: a.Tasks, Amend: a.Amend, Skills: a.Skills, Workflows: a.Workflows, Ver: ver, Reg: reg, Log: log,
		RunTask: a.startTaskAsync, QuickRun: a.startQuickRunAsync, CapabilityBindings: a, CapabilitySecrets: a, RunCapabilityButton: a.startCapabilityButton,
		StopRun:  func(id string) (string, error) { return a.StopRun(context.Background(), id) },
		QueuePos: a.Runner.QueuePos, QueueWait: a.Runner.QueueWait,
		LogPath: a.Runner.LogPath, LogWait: a.Runner.LogWait, Location: cfg.Location(), LocFn: a.Loc,
		Ext: a.CallExt,
		ClaudeStatus: func(ctx context.Context, force bool) any {
			st := a.ClaudeStatus(ctx, force)
			sp := a.SchedPauseBrief(ctx)
			st.Sched = &sp
			return st
		},
		SchedPause:    func(ctx context.Context) any { return a.SchedPauseBrief(ctx) },
		QuietAt:       a.QuietAt,
		PolicyWaits:   a.PolicyWaits,
		TaskHolds:     a.TaskHolds,
		QuietHeld:     a.Sched.QuietHeld,
		QuickRunSkill: a.startQuickRunSkill, StartRun: a.startRun, UndoRunChanges: a.undoRunChanges, CheckRunUndo: a.checkRunUndo,
		Providers: providerAdmin{a}, ChatSessions: a, Capabilities: a,
		Public: map[string]http.Handler{"/hooks/": a.WebhookHandler(), "/metrics": a.MetricsHandler()},
	})
	return a, nil
}

// Close releases DB resources.
func (a *App) Close() error {
	a.cancelCapabilityDeviceLogins()
	a.closeFreePool()
	if a.Sched != nil {
		a.Sched.Stop()
	}
	a.stopPowerWatch()
	a.stopSchedHoldWatch()
	a.stopPolicyRuns()
	a.stopSkillSetEvals()
	a.stopWorkflows()
	a.drainRuns()
	a.waitWorkflows()
	a.waitSkillSetEvals()
	a.waitPolicyRuns()
	a.flushPolicyNotices()
	a.flushLedgerOnQuit()
	if a.WebUI != nil {
		sctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = a.WebUI.Stop(sctx)
		cancel()
	}
	if a.DB != nil {
		octx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = db.Optimize(octx, a.DB)
		cancel()
		return a.DB.Close()
	}
	return nil
}

// ResolveAPIKey loads the key for a profile (env / secret backend). Never log the return value.
func (a *App) ResolveAPIKey(p provider.Profile) (string, error) {
	if managedFreePool(p) {
		return a.freePoolKey(p)
	}
	if key, err := a.Secrets.Get("provider:" + p.Name); err == nil && key != "" {
		return key, nil
	}
	return provider.EnvFromOS(p)
}

// ResolveProfile picks a provider by name (or default).
func (a *App) ResolveProfile(name string) (provider.Profile, error) {
	if name == "" {
		name = a.Cfg.DefaultProvider
	}
	p, ok := a.Registry.Get(name)
	if !ok {
		return provider.Profile{}, fmt.Errorf("unknown provider %q", name)
	}
	if managedFreePool(p) {
		if _, err := a.freePoolKey(p); err != nil {
			return provider.Profile{}, err
		}
	}
	return p, nil
}

// RunPrompt executes an ad-hoc or task-bound prompt once.
func (a *App) RunPrompt(ctx context.Context, prompt, workspace, providerName, taskID, trigger string, timeout time.Duration) (runner.Result, error) {
	return a.RunPromptEx(ctx, runner.Options{
		Prompt: prompt, WorkspaceDir: workspace, TriggerKind: trigger, TaskID: taskID,
	}, providerName, timeout)
}

// RunPromptEx is the full run entry used by task execution.
func (a *App) RunPromptEx(ctx context.Context, opts runner.Options, providerName string, timeout time.Duration) (runner.Result, error) {
	prof, err := a.ResolveProfile(providerName)
	if err != nil {
		return runner.Result{}, err
	}
	key, err := a.ResolveAPIKey(prof)
	if err != nil {
		if !isMockBin(a.Cfg.ClaudeBin) {
			return runner.Result{}, fmt.Errorf("resolve api key for %s: %w", prof.Name, err)
		}
		key = ""
	}
	// 0 = no time limit. Tasks set their own (optional) limit; other runs use the
	// configured default_timeout, which is 0 (unlimited) unless the owner set one.
	if timeout <= 0 && opts.TaskID == "" {
		timeout = a.Cfg.DefaultTimeout
	}
	if opts.WorkspaceDir == "" {
		opts.WorkspaceDir = a.Cfg.DataDir
	}
	bin, env := a.claudeExec(ctx)
	opts.ClaudeBin = bin
	if opts.EnvBase == nil {
		opts.EnvBase = env
	}
	opts.Timeout = timeout
	opts.Bare = true
	opts.Profile = prof
	opts.APIKey = key
	opts.Logger = a.Log
	bucket := opts.CostBucket
	if bucket == "" {
		bucket = cost.BucketProduction
	}
	callerCap := runCallerCap(opts)
	// Admit with a short independent timeout, retried while the database is
	// busy. The caller context used to make this first check fail before a
	// run row was even created. Permanent budget/quota refusals are not retried.
	runMax, cc, err := a.admitRunRetry(ctx, "admit before queue", opts.TaskID, opts.TaskID, bucket, prof, callerCap)
	if err != nil {
		return runner.Result{}, err
	}
	opts.Cost = cc
	if len(opts.ExtraArgs) == 0 {
		opts.ExtraArgs = []string{
			"--permission-mode", "dontAsk",
			"--permission-prompts", "none",
		}
		if opts.RunMode != "exec" { // command runs get Bash, inside the sandbox (applyExecSandbox)
			opts.ExtraArgs = append(opts.ExtraArgs, "--restricted")
		}
	}
	opts.ExtraArgs = a.budgetArgs(opts.ExtraArgs, prof, runMax)
	if err := a.applyGuard(ctx, &opts); err != nil {
		return runner.Result{}, err
	}
	capCleanup, capErr := a.applyCapabilityRuntime(ctx, &opts)
	if capErr != nil {
		return runner.Result{}, capErr
	}
	defer capCleanup()
	defer a.applyRunMCP(ctx, &opts, bucket)()
	if opts.RunMode == "exec" {
		sbCleanup, err := a.applyExecSandbox(ctx, &opts)
		if err != nil {
			return runner.Result{}, err
		}
		defer sbCleanup()
		allowExecEditTools(&opts)
	} else {
		a.allowEditTools(ctx, &opts)
	}
	// Keep Claude Code from self-updating mid-run; version is recorded per run.
	opts.EnvBase = append(opts.EnvBase, "DISABLE_AUTOUPDATER=1")
	// Its own state for the run stays in tidebot's directory, not the owner's home.
	// Only for --bare runs: they authenticate strictly with the provider's key
	// (Claude Code never reads its subscription login or the keychain there), so
	// moving the config dir can't sign anything out. A run that used the owner's
	// `claude login` must not get CLAUDE_CONFIG_DIR: the login lives under the
	// config dir (.credentials.json) or in a keychain item named after it (macOS).
	if opts.Bare {
		opts.EnvBase = append(opts.EnvBase, a.isolationEnv()...)
	}
	if opts.KeepSession && !hasEnv(opts.EnvBase, "CLAUDE_CONFIG_DIR="+a.claudeConfigDir()) {
		// a saved transcript must land in tidebot's folder, never ~/.claude
		return runner.Result{}, errors.New("session turn without tidebot's Claude Code config dir")
	}
	if a.modernClaude() && !opts.KeepSession {
		opts.ContextArgs = append(opts.ContextArgs, "--no-session-persistence")
	}
	// The run's cap is held against the daily budgets from its start until it ends
	// (see cost.ReserveRun), so runs going at the same time share what is left.
	var hold atomic.Pointer[cost.Hold]
	var accountingAt time.Time
	var accountingDay string
	retainReservation := false
	var launchedID string
	policyMu := db.CostPolicyMutex(a.Store.DB)
	defer func() {
		policyMu.Lock()
		defer policyMu.Unlock()
		if !retainReservation {
			hold.Load().Release()
			delete(a.quotaHolds, launchedID)
		}
	}()
	if a.Cost != nil {
		// Keep the ledger current while the run goes, so budgets and the spend page
		// see a long run's cost before it ends, and a crash doesn't lose it.
		opts.OnUsage = func(runID string, c pricing.Cost) {
			wctx, done := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
			defer done()
			policyMu.Lock()
			defer policyMu.Unlock()
			e := cost.EntryFromCost(runID, opts.TaskID, bucket, prof.Name, prof.Model, c)
			e.AccountingAt = accountingAt
			e.AccountingDay = accountingDay
			if err := a.Cost.RecordEntryHeld(wctx, e, hold.Load()); err != nil {
				a.Log.Error("cost ledger update failed", "run_id", runID, "error", err)
				return
			}
			if h := a.quotaHolds[runID]; h != nil {
				h.SpentTokens = c.Totals.Total()
				h.SpentRequests = c.Totals.Requests
			}
		}
		callerAt := opts.AtStart // e.g. capability runtime pinning & the Run dialog's "before" snapshot
		opts.AtStart = func(sctx context.Context, o *runner.Options) error {
			// Admit and reserve with a short independent timeout, retried
			// while the database is busy. Do not use the (possibly canceled)
			// run context for those calls: that used to skip a run before the
			// snapshot was written. A user stop is still honored. The snapshot
			// is written after the policy lock is released.
			// Run before callerAt so yielding a slot or failing admission never
			// snapshots or pins capabilities prematurely.
			res, err := a.admitAtStart(sctx, o, bucket, prof, callerCap)
			if err != nil {
				return err
			}
			if callerAt != nil {
				if err := callerAt(sctx, o); err != nil {
					a.releaseStartReservation(&res)
					return err
				}
			}
			hold.Store(res.hold)
			accountingAt = res.accountingAt
			accountingDay = res.accountingDay
			launchedID = res.launchedID
			return a.saveCostSnapshot(o, bucket, accountingAt)
		}
	}
	wfInfo, isWF := workflow.RunFrom(ctx)
	if isWF && wfInfo.RunID != "" {
		prevAt := opts.AtStart
		opts.AtStart = func(sctx context.Context, o *runner.Options) error {
			if prevAt != nil {
				if err := prevAt(sctx, o); err != nil {
					return err
				}
			}
			wfRunOf(wfInfo.RunID).markStarted()
			return nil
		}
	}
	// A run that waited for a slot is checked again before it starts: runs ahead
	// of it may have used up the day's budget, or the task was paused meanwhile.
	taskID, trigger := opts.TaskID, opts.TriggerKind
	opts.StartCheck = func(sctx context.Context) error {
		if err := a.diskStartCheck(sctx); err != nil {
			return err
		}
		if err := a.powerStartCheck(sctx, taskID, trigger); err != nil { // scheduled runs of non-urgent tasks on battery
			return err
		}
		// A dispatched run that got a free slot at once never queued, so BeforeStart
		// doesn't run for it. The task may have been paused or deleted, or "pause
		// all" / quiet hours may have begun, while it was being prepared (prompt,
		// skills, context): check here, where every run passes once it has a slot.
		if why := a.taskStartRefusal(sctx, taskID, trigger); why != nil {
			return why
		}
		if err := a.schedGateHold(sctx, taskID, trigger); err != nil {
			return err
		}
		if isWF && wfInfo.RunID != "" {
			if err := a.workflowNodePowerHold(sctx, wfInfo); err != nil {
				return err
			}
			if why := a.workflowNodePauseRefusal(sctx, wfInfo); why != nil {
				return why
			}
			return a.workflowNodeSchedGate(sctx, wfInfo)
		}
		return nil
	}
	opts.BeforeStart = func(sctx context.Context, o *runner.Options) error {
		if managedFreePool(prof) {
			currentKey, err := a.freePoolKey(prof)
			if err != nil {
				return err
			}
			o.APIKey = currentKey
		}
		// The task's status (paused / deleted), "pause all" / quiet hours and the
		// workflow task's pause / gate are checked in StartCheck, which also runs
		// for a run that never queued (and again after a YieldSlot wait).
		// When a.Cost != nil, AtStart runs admitAtStart right after this under
		// policyMu (and handles yielding for a parallel workflow sibling's hold).
		// Calling admitRunRetry here too would reject a queued sibling node as
		// "budget held" before AtStart ever gets to wait for its sibling.
		if a.Cost == nil {
			rm, ncc, err := a.admitRunRetry(sctx, "admit before start", o.RunID, o.TaskID, bucket, prof, callerCap)
			if err != nil {
				return err
			}
			o.Cost = ncc
			o.ExtraArgs = a.budgetArgs(o.ExtraArgs, prof, rm)
		}
		return nil
	}
	if err := a.planRunContext(ctx, &opts); err != nil {
		return runner.Result{}, err
	}
	if h := beforeRunOnceHook; h != nil {
		h(opts.TaskID, opts.TriggerKind)
	}
	res, err := a.Runner.RunOnce(ctx, opts)
	a.recordRunMeta(ctx, res.RunID)
	// failed / stopped runs still spent tokens: record them too. The caller's
	// context may already be canceled (quit, user stop), so don't write under it.
	if res.RunID != "" && a.Cost != nil {
		wctx, done := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		policyMu.Lock()
		e := cost.EntryFromCost(res.RunID, opts.TaskID, bucket, prof.Name, prof.Model, res.Cost)
		e.AccountingAt = accountingAt
		e.AccountingDay = accountingDay
		if e.AccountingAt.IsZero() {
			e.AccountingAt = time.Now()
		}
		if writeErr := a.Cost.RecordEntry(wctx, e); writeErr != nil {
			a.Log.Error("final cost ledger update failed", "error", writeErr, "run_id", res.RunID)
			// Kept and retried in the background; the hold stays until it lands.
			message := a.deferLedgerEntry(e, hold.Load(), launchedID, writeErr)
			retainReservation = true
			err = errors.Join(err, errors.New(message))
		}
		policyMu.Unlock()
		done()
	}
	if err == nil && (res.Status == "" || res.Status == "succeeded") && rescuesRetry(opts.TaskID, opts.TriggerKind) {
		// the task is fine again: a retry of an earlier failed slot would only run it twice
		a.taskRecovered(ctx, opts.TaskID)
	}
	if opts.TriggerKind == "session" && res.DurationMS < chatNotifyAfter.Milliseconds() && err == nil {
		// The owner is usually watching the session page: a quick turn needs no
		// notice. A long one (they may have left) and one that could not run do.
		return res, err
	}
	if outcomeOwnedTriggers[opts.TriggerKind] {
		// Whoever started it shows the outcome: no task / quick-run notice for it.
		return res, err
	}
	if errors.Is(err, runner.ErrShuttingDown) || errors.Is(err, runner.ErrStoppedByUser) || errors.Is(err, runner.ErrSkipped) {
		// The user stopped it, or is quitting, or it was skipped at its slot (a budget
		// notice was already sent): the run row says so, no "failed" notice.
		return res, err
	}
	ev := Event{Kind: EventRunFinished, TaskID: opts.TaskID, TaskName: a.taskName(opts.TaskID), RunID: res.RunID,
		CostUSD: a.RunCostUSD(res), Trigger: opts.TriggerKind}
	if err != nil {
		ev.Kind, ev.Detail = EventRunFailed, err.Error()
		if res.ErrorMessage != "" && !strings.Contains(ev.Detail, res.ErrorMessage) {
			// claude exits 1 after an API error: the provider's words (masked, as on
			// the run page) say why, "exit status 1" alone does not
			ev.Detail = res.ErrorMessage + ": " + ev.Detail
		}
	} else if res.Status != "" && res.Status != "succeeded" {
		ev.Kind, ev.Detail = EventRunFailed, res.Status+": "+res.ErrorMessage
	} else {
		a.markAnswerSame(ctx, &ev)
		a.attachAnswer(ctx, &ev)
	}
	if ev.Kind == EventRunFailed && holdFailure(ctx, ev) {
		// a scheduled attempt: runWithPolicy sends it only if no retry follows
		return res, err
	}
	a.Events.Emit(ev)
	return res, err
}

// outcomeOwnedTriggers are runs whose outcome is shown by what started them, so they
// send no run notice of their own: a workflow's node runs (the workflow run notifies),
// a skill-set evaluation, and the helper runs behind a dialog: structuring a requirement
// (its JSON is not the task's answer, a failure is shown in the requirement dialog),
// generating a plugin (the AI drawer) and the dependency check (its report panel).
// Before, those helpers reached the bell, channels and desktop as the task's
// "Run finished / failed" or as a "Quick task" run. The optimizer is background work
// and still notifies.
var outcomeOwnedTriggers = map[string]bool{"workflow": true, "skill_set_eval": true,
	"amend_structure": true, "plugin_ai": true, "dependency_check": true}

// errTaskInactive: a scheduled run's task was paused, archived or deleted while
// the run waited for a slot. Not the task's failure: no retry, no breaker strike.
var errTaskInactive = errors.New("task paused")

// errTaskDeleted: the task was deleted while a run of it waited for a slot. It is
// an errTaskInactive (same handling: no retry, no breaker strike, no failure
// notice), with its own message so the run page says "deleted", not "paused".
var errTaskDeleted error = taskDeletedError{}

type taskDeletedError struct{}

func (taskDeletedError) Error() string        { return "task deleted" }
func (taskDeletedError) Is(target error) bool { return target == errTaskInactive }

// externalTrigger: a run started by an outside event (webhook, file change, a
// plugin trigger or a plugin's RunsStart). fireTask refuses these while the task
// is paused, so one that was accepted while the task was active and then queued
// behind busy slots must not start either if the task is paused when its turn
// comes. Runs the owner starts (Run now, buttons, dry runs) stay allowed on a
// paused task.
func externalTrigger(trigger string) bool {
	switch trigger {
	case "webhook", "file_change", "email", "im", "rss", "web_monitor", "poll", "plugin":
		return true
	}
	return false
}

// pauseRefusesTrigger reports whether pausing a task prevents a run with this
// trigger from starting (scheduled runs and outside events; runs the owner
// starts by hand stay allowed).
func pauseRefusesTrigger(trigger string) bool {
	return trigger == "cron" || trigger == "retry" || externalTrigger(trigger)
}

// taskStillRunnable reports whether a queued run may still start (see
// taskStartRefusal).
func (a *App) taskStillRunnable(ctx context.Context, taskID, trigger string) bool {
	return a.taskStartRefusal(ctx, taskID, trigger) == nil
}

// taskStartRefusal says why a run of a task that waited for a slot must not start
// now, or nil. External triggers (externalTrigger) of a paused task are refused
// too, as fireTask refuses them when they arrive. A deleted task starts nothing: before, only scheduled runs (cron,
// retry) were checked, so a Run now, button, webhook / file / plugin trigger, dry
// run or optimizer variant that queued behind busy slots still ran — and spent —
// for a task the owner had deleted meanwhile. Scheduled runs (cron, retry) of a
// task that is merely paused don't start either; ad-hoc runs and runs the user
// started by hand still may (Run now works on a paused task too). A
// workflow node run queued for a slot is skipped only when its task was deleted
// (the workflow run then ends canceled, workflow.ErrTaskDeleted); a paused task's
// workflow run goes on. A read error never refuses a run.
func (a *App) taskStartRefusal(ctx context.Context, taskID, trigger string) error {
	if taskID == "" || a.Store == nil {
		return nil
	}
	t, err := a.Store.GetTask(ctx, taskID)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return errTaskDeleted
	case err != nil:
		return nil // a read error must not drop the run
	case t.Status == "archived":
		return errTaskDeleted
	case trigger == "workflow":
		return nil
	case t.Status != "active" && pauseRefusesTrigger(trigger):
		return errTaskInactive
	}
	return nil
}

// beforeRunOnceHook is called for every run after it was prepared and before it
// asks the runner for a slot (tests only).
var beforeRunOnceHook func(taskID, trigger string)

// admitRunHook is used by tests to inject a busy or permanent error into
// admitRun. Production leaves it nil.
var admitRunHook func() error

// admitRun checks the budgets (global and task) and the provider quota, and
// returns the per-run cap (display currency) with the cost control for the run.
// A breach is logged, notified and (per the budget's action) pauses the task.
// It runs when a run is asked for and again when a queued run gets its slot.
func (a *App) admitRun(ctx context.Context, taskID, bucket string, prof provider.Profile, callerCap float64) (float64, *runner.CostControl, error) {
	if hook := admitRunHook; hook != nil {
		if err := hook(); err != nil {
			return 0, nil, err
		}
	}
	if failure := a.accountingFailure.Load(); failure != nil {
		return 0, nil, fmt.Errorf("%w: %s", errAccountingPending, *failure)
	}
	mode, _, err := a.taskCostMode(ctx, taskID)
	if err != nil {
		return 0, nil, err
	}
	runMax := float64(0)
	var tokenMax int64
	var sources []string
	if a.Cost != nil {
		var chk cost.CheckResult
		if taskID == "" {
			// Runs the owner starts outside a task carry no per-run cap: only the
			// optional global daily budget applies (none set = unlimited).
			chk, err = a.Cost.CheckBeforeRun(ctx, taskID, bucket, 0)
		} else {
			chk, err = a.Cost.CheckBeforeRunPolicy(ctx, taskID, bucket, 0, mode)
		}
		if err != nil {
			return 0, nil, err
		}
		if !chk.OK {
			return 0, nil, a.budgetBreach(ctx, taskID, bucket, chk)
		}
		if chk.Warn {
			a.warnBudget(chk)
		}
		runMax, tokenMax = chk.RunMaxUSD, chk.RunMaxTokens
		sources = chk.LimitSources
	}
	f := a.cachedFX()
	if callerCap > 0 {
		runMax = minPositiveAmount(runMax, f.Convert(callerCap, pricing.USD, f.Display))
	}
	cc, err := a.costControl(ctx, prof, runMax)
	if err != nil {
		if a.Cost != nil {
			_ = a.Cost.LogBreach(ctx, "provider", prof.Name, bucket, "quota", err.Error(), "skip")
		}
		a.Events.Emit(Event{Kind: EventBudgetBreached, TaskID: taskID, TaskName: a.taskName(taskID), Detail: err.Error()})
		return 0, nil, fmt.Errorf("%w: %w", errBudgetBlocked, err)
	}
	cc.MaxTokens = minPositiveInt(cc.MaxTokens, tokenMax)
	cc.BudgetSources = sources
	return runMax, cc, nil
}

// errAccountingPending: a finished run's cost is still waiting to be written to
// the ledger (ledger_retry.go); no run starts until it is. Temporary: a scheduled
// run waits it out (runWithPolicy) instead of failing.
var errAccountingPending = errors.New("accounting unavailable")

// errAccountingStopped: a workflow that had already run a node was stopped
// because a finished run's cost was still waiting to be written to the ledger.
// Not the task's fault and not run again (a completed node may have acted
// outside tidebot): no retry, no breaker strike, no pause.
var errAccountingStopped = errors.New("workflow stopped: accounting pending")

// errBudgetHeld: what is left of a daily budget is held by runs already going.
// Not the task's fault: the run is skipped, no retry, no breaker strike, no pause.
var errBudgetHeld = errors.New("budget blocked")

// errBudgetBlocked: a daily budget cap or provider quota was reached before the
// run started. budgetBreach / admitRun already logged the breach, emitted
// EventBudgetBreached, and paused the task if the budget action is pause_notify;
// with block_notify ("Block run only") or a provider quota the task must stay
// enabled, so runWithPolicy must not retry or count it toward the breaker.
var errBudgetBlocked = errors.New("budget blocked")

// budgetBreach logs and notifies a refused run and (per the budget's action)
// pauses the task. A Held refusal is only logged: the task stays on.
func (a *App) budgetBreach(ctx context.Context, taskID, bucket string, chk cost.CheckResult) error {
	if chk.Held {
		if p, ok := ctx.Value(deferSiblingHeldKey{}).(**cost.CheckResult); ok && p != nil && a.budgetHeldByGroup(cost.HoldGroupOf(ctx)) {
			// a sibling node of the same workflow run holds it: the node waits,
			// so this is not a skipped run; log it only if it ends up final
			c := chk
			*p = &c
			return fmt.Errorf("%w: %s", errBudgetHeld, chk.Reason)
		}
		_ = a.Cost.LogBreach(ctx, chk.BreachScope, taskID, bucket, "held", chk.Reason, chk.BreachAction)
		a.Log.Info("run skipped: budget held by running runs", "task_id", taskID, "detail", chk.Reason)
		return fmt.Errorf("%w: %s", errBudgetHeld, chk.Reason)
	}
	_ = a.Cost.LogBreach(ctx, chk.BreachScope, taskID, bucket, "cap", chk.Reason, chk.BreachAction)
	a.Events.Emit(Event{Kind: EventBudgetBreached, TaskID: taskID, TaskName: a.taskName(taskID), Detail: chk.Reason})
	if taskID != "" && (chk.BreachAction == "pause_notify" || chk.BreachAction == "") {
		_ = a.Cost.PauseTask(ctx, taskID, chk.Reason)
	}
	return fmt.Errorf("%w: %s", errBudgetBlocked, chk.Reason)
}

// holdRunBudget runs right before a run launches: it holds the run's money cap
// against the daily budgets and lowers it to what runs already going left over.
// Non-metered runs reserve only tokens; bypass runs reserve neither budget scope.
func (a *App) holdRunBudget(ctx context.Context, o *runner.Options, bucket string, prof provider.Profile) (*cost.Hold, error) {
	if o.Cost == nil {
		return nil, nil
	}
	mode, _, err := a.taskCostMode(ctx, o.TaskID)
	if err != nil {
		return nil, err
	}
	var h *cost.Hold
	var capAmt float64
	var chk cost.CheckResult
	h, capAmt, chk, err = a.Cost.ReserveRunPolicy(ctx, o.TaskID, bucket, o.Cost.MaxAmount, o.Cost.Currency, mode, o.Cost.Calc.Billing.Mode == pricing.ModeMetered)
	if err != nil {
		return nil, fmt.Errorf("budget reservation: %w", err)
	}
	if !chk.OK {
		return nil, a.budgetBreach(ctx, o.TaskID, bucket, chk)
	}
	cc := *o.Cost
	if cc.Calc.Billing.Mode == pricing.ModeMetered {
		cc.MaxAmount = capAmt
	}
	cc.MaxTokens = minPositiveInt(cc.MaxTokens, chk.RunMaxTokens)
	cc.BudgetSources = chk.LimitSources
	o.Cost = &cc
	o.ExtraArgs = a.budgetArgs(o.ExtraArgs, prof, cc.FX.Convert(cc.MaxAmount, cc.Currency, cc.FX.Display))

	return h, nil
}

// runCallerCap is the caller's own cap on a run, in USD (0 = none): the lower of a
// --max-budget-usd it passed and Options.CapUSD (e.g. a workflow budget's rest).
func runCallerCap(o runner.Options) float64 {
	c := callerCapUSD(o.ExtraArgs)
	if o.CapUSD > 0 && (c <= 0 || o.CapUSD < c) {
		c = o.CapUSD
	}
	return c
}

func isMockBin(bin string) bool {
	return bin != "" && (strings.Contains(bin, "mock-claude") || bin == "true")
}

// taskOwnerWorkspace is a folder the owner chose (not the per-task default in
// tidebot's home, and not the data folder that applyGuard remaps to it).
func (a *App) taskOwnerWorkspace(taskID, ws string) bool {
	if ws == "" {
		return false
	}
	if a.Cfg.DataDir != "" && filepath.Clean(ws) == filepath.Clean(a.Cfg.DataDir) {
		return false
	}
	if taskID != "" && filepath.Clean(ws) == filepath.Clean(guard.TaskWorkspace(a.Cfg.HomeDir, taskID)) {
		return false
	}
	return true
}

// taskProviderName is the provider a task's run uses: its spec's, else the legacy
// provider_id column's, else the default.
func (a *App) taskProviderName(ctx context.Context, task db.Task, view *tasksvc.TaskView) string {
	providerName := a.Cfg.DefaultProvider
	if view != nil && view.Spec != nil && view.Spec.Provider != "" {
		providerName = view.Spec.Provider
	} else if task.ProviderID.Valid && task.ProviderID.String != "" {
		if prow, err := a.Store.GetProviderByID(ctx, task.ProviderID.String); err == nil {
			providerName = prow.Name
		}
	}
	return providerName
}

// providerBaseURL is the base URL of a provider by name ("" = the default); "" when
// unknown or Anthropic's own API. For policy.ClassifyAt.
func (a *App) providerBaseURL(name string) string {
	if name == "" {
		name = a.Cfg.DefaultProvider
	}
	if a.Registry == nil {
		return ""
	}
	p, _ := a.Registry.Get(name)
	return p.BaseURL
}

// taskTimeout is a task run's optional time limit: its spec's, else the legacy
// column's; 0 = none.
func taskTimeout(task db.Task, view *tasksvc.TaskView) time.Duration {
	if view != nil && view.Spec != nil {
		return time.Duration(view.Spec.TimeoutMinutes) * time.Minute
	}
	return time.Duration(task.TimeoutMinutes) * time.Minute
}

func (a *App) runTaskTrigger(ctx context.Context, task db.Task, trigger, bucket string) error {
	return a.runTaskTriggerOn(ctx, task, trigger, bucket, nil)
}

// runTaskTriggerOn is runTaskTrigger with an OnStart hook that receives the run id.
func (a *App) runTaskTriggerOn(ctx context.Context, task db.Task, trigger, bucket string, onStart func(string)) error {
	view, err := a.Tasks.Get(ctx, task.ID)
	if err != nil {
		return err
	}
	providerName := a.taskProviderName(ctx, task, &view)
	if view.Spec != nil && view.Spec.WorkflowID != "" {
		return a.runTaskWorkflow(ctx, task, *view.Spec, providerName, bucket, trigger, onStart)
	}
	prompt, versionID, nextIDs, err := a.Tasks.CompilePromptView(ctx, view)
	if err != nil {
		return err
	}
	if prompt == "" {
		prompt = task.Prompt
	}
	prompt = externalPrompt(ctx, prompt)
	ws := task.WorkspaceDir
	if view.Spec != nil && view.Spec.WorkspaceDir != "" {
		ws = view.Spec.WorkspaceDir
	}
	// the owner's folder, not the task's own one in tidebot's home (or the data
	// folder, which applyGuard remaps to that default)
	ownerDir := a.taskOwnerWorkspace(task.ID, ws)
	if ws == "" {
		ws = guard.TaskWorkspace(a.Cfg.HomeDir, task.ID)
		_ = os.MkdirAll(ws, 0o755)
	} else if ownerDir {
		// Check again at run time, as the Run dialog, sessions and workflows do:
		// a folder moved away, swapped for a link into ~/.ssh, or a still-missing
		// path under a sensitive folder, is refused before a run row is created
		// and before applyGuard would mkdir it.
		home, _ := os.UserHomeDir()
		real, prob := guard.CheckPlannedDir(ws, home, a.Cfg.HomeDir)
		if prob != "" {
			return &guard.DirError{Problem: prob}
		}
		ws = real
	}
	var choices []skillChoice
	var skillArgs []string
	var staged *skillStage
	displayPrompt := prompt
	var setSource *tasksvc.SkillSetSource
	var declared []tasksvc.SkillBinding
	if view.Spec != nil {
		setSource, declared = view.Spec.SkillSetSource, view.Spec.SkillBindings
		if err := a.Skills.ValidateSetSource(ctx, setSource); err != nil {
			return err
		}
	}
	if view.Spec != nil && len(view.Spec.SkillBindings) > 0 {
		var bindings []tasksvc.SkillBinding
		if len(view.Spec.SkillBindings) == 1 {
			bindings, choices = a.chooseSkillVersions(ctx, task.ID, bucket, view.Spec.SkillBindings)
		} else {
			bindings = view.Spec.SkillBindings
		}
		for _, c := range choices {
			if c.Candidate {
				bucket = cost.BucketCanary
			}
		}
		// Staged in tidebot's own directory, never in ws (see skillstage.go).
		st, err := a.stageSkills(ctx, bindings)
		if err != nil {
			// a bound skill (or its pinned version) is gone: 404 skill_missing, as buttons
			return unknownSkill(fmt.Errorf("stage skills: %w", err))
		}
		defer st.Close()
		staged = st
		modern := a.modernClaude()
		explicit := len(st.Skills) > 1
		skillArgs, err = st.CheckedArgs(modern, explicit)
		if err != nil {
			return err
		}
		if explicit {
			prompt = st.Invoke(modern, prompt)
		}
	}
	timeout := taskTimeout(task, &view)
	// Permission level: "" (saved before the three levels) runs as "edit" always did.
	mode := ""
	effort := ""
	if view.Spec != nil {
		mode = view.Spec.RunMode
		effort = view.Spec.Effort
	}
	if mode == "read" {
		skillArgs = append(skillArgs, "--disallowedTools", strings.Join(readOnlyDeny, ","))
	} else if ownerDir {
		// A task that may change the owner's folder takes the same one-at-a-time
		// hold as the Run dialog, sessions and workflows: before its run row, so a
		// busy folder answers like theirs (guard.ErrDirBusy) and a scheduled run
		// waits it out (runWithPolicy). The task's own runs share the hold: how many
		// go at once stays its overlap policy's call (a manual run beside a queued
		// one, "parallel"). The task's own folder in tidebot's home is left as before.
		key := editLockKey(ws)
		if !lockEditDirAs(key, "task:"+task.ID) {
			return guard.ErrDirBusy
		}
		defer unlockEditDir(key)
	}
	opts := runner.Options{
		Prompt: prompt, DisplayPrompt: displayPrompt, WorkspaceDir: ws, TriggerKind: trigger, TaskID: task.ID,
		TaskVersionID: versionID, HasNextRunItems: len(nextIDs) > 0, CostBucket: bucket, RunMode: mode, Effort: effort,
		OnStart: a.skillStart(staged, a.sourceStart(setSource, declared, onStart)), ContextArgs: skillArgs, ContextRequest: staged.contextRequest(a.modernClaude(), staged != nil && len(staged.Skills) > 1),
		OnSuccess: func(ctx context.Context, tx *sql.Tx, runID string) error {
			return a.Amend.MarkConsumedTx(ctx, tx, runID, nextIDs)
		},
	}
	if mode != "read" && ownerDir {
		// what the task changed in the owner's folder (git work trees), for the run page
		tr := &changeTracker{a: a, dir: ws}
		defer tr.close()
		opts.OnStart, opts.AtStart, opts.AfterExit = tr.onStart(opts.OnStart), tr.atStart, tr.afterExit
	}
	res, err := a.RunPromptEx(ctx, opts, providerName, timeout)
	a.recordSkillOutcomes(ctx, choices, res, err, len(nextIDs) > 0)
	if err != nil && res.ErrorMessage != "" && !strings.Contains(err.Error(), res.ErrorMessage) {
		err = fmt.Errorf("%s: %w", res.ErrorMessage, err)
	}
	if err == nil && res.Status != "" && res.Status != "succeeded" {
		err = fmt.Errorf("run %s: %s", res.Status, res.ErrorMessage)
	}
	return err
}

// EnsureTask creates a versioned task (Phase 1) with optional cron.
func (a *App) EnsureTask(ctx context.Context, name, prompt, cronExpr, providerName, workspace string) (db.Task, error) {
	tv, err := a.Tasks.Create(ctx, tasksvc.CreateInput{
		Name: name, Prompt: prompt, WorkspaceDir: workspace, ProviderName: providerName,
		CronExpr: cronExpr, OverlapPolicy: "skip",
		TimeoutMinutes: 0, Actor: "user",
	})
	if err != nil {
		return db.Task{}, err
	}
	return tv.Task, nil
}

// SeedBuiltinProviders writes built-in presets into SQLite (idempotent by name).
func (a *App) SeedBuiltinProviders(ctx context.Context) error {
	now := time.Now().UTC().Format(time.RFC3339)
	for _, p := range a.Registry.List() {
		if _, err := a.Store.GetProviderByName(ctx, p.Name); err == nil {
			continue
		}
		row := db.ProviderRow{
			ID: id.New("prov"), Name: p.Name,
			Preset:  sql.NullString{String: p.Preset, Valid: p.Preset != ""},
			BaseURL: p.BaseURL, AuthEnv: p.AuthEnv, Model: p.Model,
			OpusModel: p.OpusModel, SonnetModel: p.SonnetModel, HaikuModel: p.HaikuModel,
			FableModel: p.FableModel, SmallFastModel: p.SmallFastModel, SubagentModel: p.SubagentModel,
			ExtraEnvJSON: "{}", Enabled: true, CreatedAt: now, UpdatedAt: now,
		}
		if err := a.Store.UpsertProvider(ctx, row); err != nil {
			return err
		}
	}
	return nil
}

// StopRun stops a run on the user's behalf (WebUI Stop, agentctl runs stop): a queued
// run leaves the line and never starts, a running one is killed. It reports the
// status the run had ("queued" or "running"); an error means it isn't active here.
func (a *App) StopRun(ctx context.Context, runID string) (string, error) {
	var st string
	if err := a.DB.QueryRowContext(ctx, `SELECT status FROM runs WHERE id=?`, runID).Scan(&st); err != nil {
		return "", ErrRunNotFound
	}
	if (st != "queued" && st != "running") || !a.Runner.Cancel(runID) {
		return st, ErrRunNotActive
	}
	return st, nil
}

// ErrRunNotFound / ErrRunNotActive are StopRun's answers for unknown and finished runs.
var (
	ErrRunNotFound  = errors.New("run not found")
	ErrRunNotActive = errors.New("run is not queued or running")
)

// startWait is how long a WebUI start waits for the new run's row, so it can answer with
// the run id. The row is written before the run waits for a slot, so queued runs answer
// with their id too; only a start held up before that (e.g. a busy database) has none.
const startWait = 3 * time.Second

// launch runs fn in the background and waits until the run row exists (its id is returned),
// fn fails before creating a row (that error is returned, e.g. budget blocked), or wait
// passes (empty id, the run keeps going). fn's final error is passed to onErr either way.
func launch(wait time.Duration, fn func(onStart func(string)) error, onErr func(error)) (string, error) {
	started := make(chan string, 1)
	done := make(chan error, 1)
	go func() {
		err := fn(func(id string) {
			select {
			case started <- id:
			default:
			}
		})
		if err != nil && onErr != nil {
			onErr(err)
		}
		done <- err
	}()
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case id := <-started:
		return id, nil
	case err := <-done:
		select {
		case id := <-started: // ran (and maybe failed) quickly: the run page shows why
			return id, nil
		default:
		}
		return "", err
	case <-t.C:
		return "", nil
	}
}

// startTaskAsync runs a task in the background (WebUI buttons / Run now) and returns the
// new run's id once it exists ("" if it is still queued).
func (a *App) startTaskAsync(taskID, bucket string) (string, error) {
	task, err := a.Store.GetTask(context.Background(), taskID)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return "", tasksvc.ErrTaskNotFound
	case err != nil:
		return "", err
	case task.Status == "archived": // a deleted task is not run by hand either
		return "", tasksvc.ErrTaskArchived
	}
	return launch(startWait, func(onStart func(string)) error {
		return a.runTaskTriggerOn(context.Background(), *task, "manual", bucket, onStart)
	}, func(err error) { a.Log.Warn("manual task run", "task_id", taskID, "error", err) })
}

// startQuickRunAsync runs an ad-hoc prompt in the background and returns the run id.
func (a *App) startQuickRunAsync(prompt, providerName string) (string, error) {
	return a.startQuickRunWith(prompt, providerName, "")
}

// startQuickRunWith is startQuickRunAsync plus an optional --effort ("" = not passed).
func (a *App) startQuickRunWith(prompt, providerName, effort string) (string, error) {
	if _, err := a.ResolveProfile(providerName); err != nil {
		return "", err
	}
	return launch(startWait, func(onStart func(string)) error {
		_, err := a.RunPromptEx(context.Background(), runner.Options{
			Prompt: prompt, TriggerKind: "quick", CostBucket: cost.BucketProduction, OnStart: onStart,
			Effort: effort,
		}, providerName, 0)
		return err
	}, func(err error) { a.Log.Warn("quick run", "error", err) })
}

// startQuickRunSkill runs an ad-hoc prompt with one skill (buttons). The skill is
// staged in tidebot's own directory and invoked as its slash command; the run's
// working folder is an empty scratch folder inside the same stage.
func (a *App) startQuickRunSkill(prompt, providerName, skillID, versionID string) (string, error) {
	if _, err := a.ResolveProfile(providerName); err != nil {
		return "", err
	}
	mode := "follow"
	if versionID != "" {
		mode = "pinned"
	}
	st, err := a.stageSkills(context.Background(), []tasksvc.SkillBinding{{SkillID: skillID, Mode: mode, VersionID: versionID}})
	if err != nil {
		return "", fmt.Errorf("skill: %w", unknownSkill(err))
	}
	ws := filepath.Join(st.Dir, "work")
	if err := os.MkdirAll(ws, 0o700); err != nil {
		st.Close()
		return "", err
	}
	modern := a.modernClaude()
	args, err := st.CheckedArgs(modern, true)
	if err != nil {
		st.Close()
		return "", err
	}
	return launch(startWait, func(onStart func(string)) error {
		defer st.Close()
		_, err := a.RunPromptEx(context.Background(), runner.Options{Prompt: st.Invoke(modern, prompt), WorkspaceDir: ws, TriggerKind: "quick",
			CostBucket: cost.BucketProduction, OnStart: a.skillStart(st, onStart), ContextArgs: args, ContextRequest: st.contextRequest(modern, true)}, providerName, 0)
		return err
	}, func(err error) { a.Log.Warn("button run", "error", err) })
}
