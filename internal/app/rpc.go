package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"database/sql"

	"github.com/Zhengmingming1/tidebot/internal/auth"
	"github.com/Zhengmingming1/tidebot/internal/capability"
	"github.com/Zhengmingming1/tidebot/internal/cost"
	"github.com/Zhengmingming1/tidebot/internal/guard"
	"github.com/Zhengmingming1/tidebot/internal/ipc"
	"github.com/Zhengmingming1/tidebot/internal/skillstore"
	"github.com/Zhengmingming1/tidebot/internal/tasksvc"
	"github.com/Zhengmingming1/tidebot/internal/version"
)

// RegisterRPC wires JSON-RPC methods onto the IPC server.
func (a *App) RegisterRPC(srv *ipc.Server) {
	srv.Register("capability.headers", a.rpcCapabilityHeaders)
	srv.Register("session.tool", a.rpcSessionTool)
	srv.Register("status", a.rpcStatus)
	srv.Register("ping", a.rpcPing)
	srv.Register("providers.list", a.rpcProvidersList)
	srv.Register("tasks.list", a.rpcTasksList)
	srv.Register("tasks.get", a.rpcTasksGet)
	srv.Register("tasks.create", a.rpcTasksCreate)
	srv.Register("tasks.pause", a.rpcTasksPause)
	srv.Register("tasks.resume", a.rpcTasksResume)
	srv.Register("tasks.run", a.rpcTasksRun)
	srv.Register("tasks.versions", a.rpcTasksVersions)
	srv.Register("tasks.rollback", a.rpcTasksRollback)
	srv.Register("tasks.tag", a.rpcTasksTag)
	srv.Register("runs.list", a.rpcRunsList)
	srv.Register("runs.stop", a.rpcRunsStop)
	srv.Register("amendments.propose", a.rpcAmendPropose)
	srv.Register("amendments.list", a.rpcAmendList)
	srv.Register("amendments.confirm", a.rpcAmendConfirm)
	srv.Register("amendments.reject", a.rpcAmendReject)
	srv.Register("amendments.resolve", a.rpcAmendResolve)
	srv.Register("skills.import", a.rpcSkillsImport)
	srv.Register("skills.list", a.rpcSkillsList)
	srv.Register("skills.rollback", a.rpcSkillsRollback)
	srv.Register("skills.pin", a.rpcSkillsPin)
	srv.Register("spend.summary", a.rpcSpendSummary)
	srv.Register("spend.set_budget", a.rpcSpendSetBudget)
	srv.Register("webui.status", a.rpcWebUIStatus)
	srv.Register("webui.set", a.rpcWebUISet)
	srv.Register("auth.set_password", a.rpcAuthSetPassword)
	srv.Register("auth.totp_setup", a.rpcAuthTOTPSetup)
	srv.Register("auth.totp_disable", a.rpcAuthTOTPDisable)
	a.registerRPC2(srv)
}

// rpcPing is the tray's liveness probe (every 2 s): it only proves the IPC server answers.
// No database read and no runtime.ReadMemStats (a stop-the-world pause), unlike "status".
func (a *App) rpcPing(context.Context, json.RawMessage) (any, error) {
	return map[string]bool{"ok": true}, nil
}

func (a *App) rpcStatus(ctx context.Context, _ json.RawMessage) (any, error) {
	active, _ := a.Store.CountActiveRuns(ctx)
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	return map[string]any{
		"ok":               true,
		"db":               a.Cfg.DBPath,
		"ipc":              a.Cfg.IPCPath,
		"max_concurrency":  a.Cfg.MaxConcurrency,
		"active_runs":      active,
		"default_provider": a.Cfg.DefaultProvider,
		"webui":            a.WebUI != nil && a.WebUI.Enabled(),
		"webui_configured": a.Cfg.EffectiveWebUI(),
		"heap_alloc_mib":   float64(ms.HeapAlloc) / (1024 * 1024),
		"go_version":       runtime.Version(),
		"time":             time.Now().UTC().Format(time.RFC3339),
	}, nil
}

func (a *App) rpcProvidersList(ctx context.Context, _ json.RawMessage) (any, error) {
	_ = a.SeedBuiltinProviders(ctx)
	type row struct {
		Name    string `json:"name"`
		BaseURL string `json:"base_url"`
		Model   string `json:"model"`
		AuthEnv string `json:"auth_env"`
	}
	var out []row
	for _, p := range a.Registry.List() {
		out = append(out, row{Name: p.Name, BaseURL: p.BaseURL, Model: p.Model, AuthEnv: p.AuthEnv})
	}
	return out, nil
}

func (a *App) rpcTasksList(ctx context.Context, _ json.RawMessage) (any, error) {
	return a.Tasks.List(ctx)
}

func (a *App) rpcTasksGet(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(params, &p); err != nil || p.ID == "" {
		return nil, fmt.Errorf("id required")
	}
	return a.Tasks.Get(ctx, p.ID)
}

// rpcTaskCreate is tasks.create's input: the basic fields plus the rest of v1 the
// WebUI task form sets (permission level, effort, skills), so a task made from the
// command line is the same task the form would make, not a legacy one without a level.
type rpcTaskCreate struct {
	tasksvc.CreateInput
	// RunMode: read | edit | exec; omitted = exec, the new-task default (commands in the
	// system sandbox, as in the WebUI form).
	RunMode *string `json:"run_mode,omitempty"`
	Effort  string  `json:"effort,omitempty"`
	// SkillID (+ SkillVersionID to pin it) is the one-skill shorthand; SkillBindings
	// is the full list and wins when both are given.
	SkillID        string                 `json:"skill_id,omitempty"`
	SkillVersionID string                 `json:"skill_version_id,omitempty"`
	SkillBindings  []tasksvc.SkillBinding `json:"skill_bindings,omitempty"`
}

// rpcTaskCreated is tasks.create's answer: the task view as before, plus a warning
// when the task can't run as saved here (command runs without a working sandbox).
type rpcTaskCreated struct {
	tasksvc.TaskView
	Warning string `json:"warning,omitempty"`
}

// rpcCreateDefaultMode is the permission level of a task created without one.
const rpcCreateDefaultMode = "exec"

// taskCreateInput turns tasks.create params into the CreateInput the WebUI form would
// build: same checks (name, prompt, provider, level, effort, skills), v1 complete.
func (a *App) taskCreateInput(ctx context.Context, params json.RawMessage) (tasksvc.CreateInput, error) {
	var p rpcTaskCreate
	if err := json.Unmarshal(params, &p); err != nil {
		return tasksvc.CreateInput{}, err
	}
	in := p.CreateInput
	in.Name, in.Prompt = strings.TrimSpace(in.Name), strings.TrimSpace(in.Prompt)
	in.CronExpr = strings.TrimSpace(in.CronExpr)
	if in.Name == "" || utf8.RuneCountInString(in.Name) > 80 {
		return in, errors.New("name is required (max 80 characters)")
	}
	if in.Prompt == "" && in.WorkflowID == "" || len(in.Prompt) > 32<<10 {
		return in, errors.New("prompt is required (max 32 KB)")
	}
	if in.ProviderName != "" && a.Registry != nil {
		if _, ok := a.Registry.Get(in.ProviderName); !ok {
			return in, fmt.Errorf("unknown provider: %s", in.ProviderName)
		}
	}
	if in.Actor == "" {
		in.Actor = "user"
	}
	mode := rpcCreateDefaultMode
	if p.RunMode != nil {
		mode = strings.TrimSpace(*p.RunMode)
	}
	if mode == "" || !tasksvc.ValidRunMode(mode) {
		return in, errors.New("run mode must be read, edit or exec")
	}
	if !tasksvc.ValidEffort(p.Effort) {
		return in, errors.New("effort must be low, medium or high")
	}
	bindings := p.SkillBindings
	if len(bindings) == 0 && strings.TrimSpace(p.SkillID) != "" {
		b := tasksvc.SkillBinding{SkillID: strings.TrimSpace(p.SkillID), Mode: "follow", Role: "primary"}
		if v := strings.TrimSpace(p.SkillVersionID); v != "" {
			b.Mode, b.VersionID = "pinned", v
		}
		bindings = []tasksvc.SkillBinding{b}
	} else if p.SkillVersionID != "" && len(bindings) == 0 {
		return in, errors.New("skill version without a skill")
	}
	if in.WorkflowID != "" && len(bindings) > 0 {
		return in, errors.New("a workflow task cannot also bind skills")
	}
	normalized, err := tasksvc.NormalizeBindings(bindings)
	if err != nil {
		return in, err
	}
	if len(normalized) > 0 {
		if a.Skills == nil {
			return in, errors.New("skills unavailable")
		}
		// the skill (and a pinned version) must exist now, not fail at the first run
		if _, err := a.Skills.ResolveBindings(ctx, normalized); err != nil {
			return in, err
		}
	}
	in.Spec = &tasksvc.Spec{RunMode: mode, Effort: p.Effort, SkillBindings: normalized}
	return in, nil
}

func (a *App) rpcTasksCreate(ctx context.Context, params json.RawMessage) (any, error) {
	in, err := a.taskCreateInput(ctx, params)
	if err != nil {
		return nil, err
	}
	tv, err := a.Tasks.Create(ctx, in)
	if err != nil {
		return nil, err
	}
	out := rpcTaskCreated{TaskView: tv}
	if in.Spec.RunMode == "exec" && in.WorkflowID == "" {
		out.Warning = execSandboxWarning(a.SandboxStatus())
	}
	return out, nil
}

// execSandboxWarning says why a command run can't start here ("" = it can).
func execSandboxWarning(st guard.SandboxStatus) string {
	switch st.Status {
	case guard.SandboxMissing:
		return fmt.Sprintf("command runs need the system sandbox, missing here: %s (install: %s); or create the task with --mode edit / read", strings.Join(st.Missing, ", "), st.Install)
	case guard.SandboxBroken:
		return "command runs need the system sandbox, which can't start here (see Settings › Security › Command sandbox); or create the task with --mode edit / read"
	}
	return ""
}

// tasks.pause {"id"} pauses by hand; with "for": "1h" | "4h" | "tomorrow" the task resumes
// by itself then (fire times in between are skipped); "manual" = until resumed by hand.
func (a *App) rpcTasksPause(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		ID  string `json:"id"`
		For string `json:"for"`
	}
	if err := json.Unmarshal(params, &p); err != nil || p.ID == "" {
		return nil, fmt.Errorf("id required")
	}
	if p.For == "" {
		return nil, taskErr(a.Tasks.SetStatus(ctx, p.ID, "paused", "user"))
	}
	until, err := schedPauseEnd(p.For, time.Now(), a.Loc())
	if err != nil {
		return nil, err
	}
	if err := a.Tasks.PauseFor(ctx, p.ID, until); err != nil {
		return nil, taskErr(err)
	}
	out := map[string]any{"ok": true, "status": "paused"}
	if !until.IsZero() {
		out["until"] = until.UTC().Format(time.RFC3339)
	}
	return out, nil
}

func (a *App) rpcTasksResume(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(params, &p); err != nil || p.ID == "" {
		return nil, fmt.Errorf("id required")
	}
	return nil, taskErr(a.Tasks.SetStatus(ctx, p.ID, "active", "user"))
}

// errTaskNotFound is how tasks.* answers an unknown or deleted task id: 404 not_found,
// so agentctl says so instead of printing "done".
var errTaskNotFound = capError(404, "not_found", "task not found (unknown id, or the task was deleted)")

// taskErr maps tasksvc's not-found / deleted errors to errTaskNotFound.
func taskErr(err error) error {
	if errors.Is(err, tasksvc.ErrTaskNotFound) || errors.Is(err, tasksvc.ErrTaskArchived) {
		return errTaskNotFound
	}
	return err
}

// taskVerErr is taskErr plus the version / tag errors of tasks.rollback and tasks.tag:
// 404 version_not_found, 400 version_mismatch / bad_tag (before, a foreign version
// was tagged without complaint and an unknown one failed as a 500 foreign-key error).
func taskVerErr(err error) error {
	switch {
	case errors.Is(err, tasksvc.ErrVersionNotFound):
		return capError(404, "version_not_found", "version not found")
	case errors.Is(err, tasksvc.ErrVersionNotOfTask):
		return capError(400, "version_mismatch", "this version belongs to another task; list this task's versions with agentctl tasks versions --id <task>")
	case errors.Is(err, tasksvc.ErrBadTag):
		return capError(400, "bad_tag", tasksvc.ErrBadTag.Error())
	}
	return taskErr(err)
}

func (a *App) rpcTasksRun(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(params, &p); err != nil || p.ID == "" {
		return nil, fmt.Errorf("id required")
	}
	task, err := a.Store.GetTask(ctx, p.ID)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && task.Status == "archived") {
		return nil, errTaskNotFound
	}
	if err != nil {
		return nil, err
	}
	// Started by hand (agentctl tasks run): like Run now in the WebUI, not held back
	// by power saving and allowed on a paused task.
	return nil, a.runTaskTrigger(ctx, *task, "manual", cost.BucketProduction)
}

func (a *App) rpcTasksVersions(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(params, &p); err != nil || p.ID == "" {
		return nil, fmt.Errorf("id required")
	}
	// An unknown id is 404 (before: an empty list, as if the task had no versions). A
	// deleted task's history stays readable, like tasks.get.
	if _, err := a.Store.GetTask(ctx, p.ID); errors.Is(err, sql.ErrNoRows) {
		return nil, errTaskNotFound
	} else if err != nil {
		return nil, err
	}
	vers, err := a.Ver.ListVersions(ctx, version.EntityTask, p.ID)
	if err != nil {
		return nil, err
	}
	cur, _ := a.Ver.GetPointer(ctx, version.EntityTask, p.ID, version.PointerCurrent)
	return map[string]any{"versions": vers, "current": cur.String}, nil
}

func (a *App) rpcTasksRollback(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		ID        string `json:"id"`
		VersionID string `json:"version_id"`
		Reason    string `json:"reason"`
	}
	if err := json.Unmarshal(params, &p); err != nil || p.ID == "" || p.VersionID == "" {
		return nil, fmt.Errorf("id and version_id required")
	}
	return nil, taskVerErr(a.Tasks.Rollback(ctx, p.ID, p.VersionID, "user", p.Reason))
}

func (a *App) rpcTasksTag(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		ID        string `json:"id"`
		Tag       string `json:"tag"`
		VersionID string `json:"version_id"`
	}
	if err := json.Unmarshal(params, &p); err != nil || p.ID == "" || p.Tag == "" || p.VersionID == "" {
		return nil, fmt.Errorf("id, tag, version_id required")
	}
	return nil, taskVerErr(a.Tasks.Tag(ctx, p.ID, p.Tag, p.VersionID, "user"))
}

func (a *App) rpcRunsList(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		TaskID string `json:"task_id"`
		Limit  int    `json:"limit"`
	}
	_ = json.Unmarshal(params, &p)
	return a.Store.ListRuns(ctx, p.TaskID, p.Limit)
}

func (a *App) rpcRunsStop(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(params, &p); err != nil || p.ID == "" {
		return nil, fmt.Errorf("id required")
	}
	was, err := a.StopRun(ctx, p.ID)
	if err != nil {
		return nil, err
	}
	return map[string]string{"id": p.ID, "was": was}, nil
}

func (a *App) rpcAmendPropose(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		TaskID    string `json:"task_id"`
		Utterance string `json:"utterance"`
	}
	if err := json.Unmarshal(params, &p); err != nil || p.TaskID == "" || p.Utterance == "" {
		return nil, fmt.Errorf("task_id and utterance required")
	}
	return a.Amend.Propose(ctx, p.TaskID, p.Utterance, "user")
}

func (a *App) rpcAmendList(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		TaskID string `json:"task_id"`
		Status string `json:"status"`
	}
	if err := json.Unmarshal(params, &p); err != nil || p.TaskID == "" {
		return nil, fmt.Errorf("task_id required")
	}
	return a.Amend.List(ctx, p.TaskID, p.Status)
}

func (a *App) rpcAmendConfirm(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		ID    string   `json:"id"`
		Batch string   `json:"batch"`
		Only  []string `json:"only"`
	}
	if err := json.Unmarshal(params, &p); err != nil || (p.ID == "" && p.Batch == "") {
		return nil, fmt.Errorf("id or batch required")
	}
	if p.Batch != "" {
		return a.Amend.ConfirmBatch(ctx, p.Batch, p.Only, "user")
	}
	ids := strings.Split(p.ID, ",")
	if len(ids) > 1 {
		return a.Amend.ConfirmItems(ctx, ids, "user")
	}
	return a.Amend.Confirm(ctx, p.ID, "user")
}

func (a *App) rpcAmendReject(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		ID    string   `json:"id"`
		Batch string   `json:"batch"`
		Only  []string `json:"only"`
	}
	if err := json.Unmarshal(params, &p); err != nil || (p.ID == "" && p.Batch == "") {
		return nil, fmt.Errorf("id or batch required")
	}
	if p.Batch != "" {
		n, err := a.Amend.RejectBatch(ctx, p.Batch, p.Only)
		return map[string]int{"rejected": n}, err
	}
	return nil, a.Amend.Reject(ctx, p.ID)
}

func (a *App) rpcAmendResolve(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		ID         string `json:"id"`
		Resolution string `json:"resolution"`
	}
	if err := json.Unmarshal(params, &p); err != nil || p.ID == "" {
		return nil, fmt.Errorf("id and resolution required")
	}
	return nil, a.Amend.ResolveConflict(ctx, p.ID, p.Resolution)
}

func (a *App) rpcSkillsImport(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		Name        string `json:"name"`
		Dir         string `json:"dir"`
		ConfirmRisk string `json:"confirm_risk"`
	}
	if err := json.Unmarshal(params, &p); err != nil || p.Dir == "" {
		return nil, fmt.Errorf("dir required")
	}
	if _, err := os.Stat(p.Dir); err != nil {
		return nil, err
	}
	// same scan as extension installs; high risk needs --confirm-risk
	files, err := skillstore.ReadTree(p.Dir)
	if err != nil {
		return nil, err
	}
	if rv, err := capability.CheckImport(files, p.ConfirmRisk == "1"); err != nil {
		if errors.Is(err, capability.ErrRiskConfirm) {
			return nil, fmt.Errorf("%w (%d findings, first: %s); re-run with --confirm-risk after reviewing", err, len(rv.Scan.Findings), firstFinding(rv.Scan))
		}
		return nil, err
	}
	return a.Skills.ImportDir(ctx, p.Name, p.Dir, "user")
}

func (a *App) rpcSkillsList(ctx context.Context, _ json.RawMessage) (any, error) {
	return a.Skills.List(ctx)
}

func (a *App) rpcSkillsRollback(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		ID        string `json:"id"`
		VersionID string `json:"version_id"`
	}
	if err := json.Unmarshal(params, &p); err != nil || p.ID == "" || p.VersionID == "" {
		return nil, fmt.Errorf("id and version_id required")
	}
	return nil, skillVerErr(a.Skills.Rollback(ctx, p.ID, p.VersionID, "user"))
}

// skillVerErr maps skills.rollback / skills.pin errors: an unknown skill or version
// 404 version_not_found, another skill's version 400 version_mismatch, an unknown or
// deleted task 404 not_found (before: all 500 with a raw "sql: no rows" message, and
// pinning on a deleted task rewrote it).
func skillVerErr(err error) error {
	switch {
	case errors.Is(err, skillstore.ErrSkillVersionNotFound):
		return capError(404, "version_not_found", "skill or version not found (agentctl skills ls shows each skill and its current version)")
	case errors.Is(err, skillstore.ErrVersionNotOfSkill):
		return capError(400, "version_mismatch", "this version belongs to another skill or a task")
	case errors.Is(err, sql.ErrNoRows):
		return errTaskNotFound // Tasks.Get of an unknown task id
	}
	return taskErr(err)
}

func (a *App) rpcSkillsPin(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		TaskID         string `json:"task_id"`
		SkillID        string `json:"skill_id"`
		SkillVersionID string `json:"skill_version_id"`
	}
	if err := json.Unmarshal(params, &p); err != nil || p.TaskID == "" || p.SkillID == "" || p.SkillVersionID == "" {
		return nil, fmt.Errorf("task_id, skill_id, skill_version_id required")
	}
	return nil, skillVerErr(a.Skills.PinOnTask(ctx, p.TaskID, p.SkillID, p.SkillVersionID, "user"))
}

func (a *App) rpcSpendSummary(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		Day string `json:"day"`
	}
	_ = json.Unmarshal(params, &p)
	return a.Cost.Summary(ctx, p.Day)
}

func (a *App) rpcSpendSetBudget(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		Scope     string  `json:"scope"`
		ScopeID   string  `json:"scope_id"`
		Period    string  `json:"period"`
		Bucket    string  `json:"bucket"`
		MaxUSD    float64 `json:"max_usd"`
		MaxTokens int64   `json:"max_tokens"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, err
	}
	if p.Scope == "" {
		p.Scope = "global"
	}
	if p.Period == "" {
		p.Period = "day"
	}
	b := cost.Budget{
		Scope: p.Scope, ScopeID: p.ScopeID, Period: p.Period, Bucket: p.Bucket,
		MaxUSD:    sql.NullFloat64{Float64: p.MaxUSD, Valid: p.MaxUSD > 0},
		MaxTokens: sql.NullInt64{Int64: p.MaxTokens, Valid: p.MaxTokens > 0},
		Action:    "pause_notify", WarnAtPct: 80,
	}
	return nil, a.Cost.UpsertBudget(ctx, b)
}

func (a *App) rpcWebUIStatus(ctx context.Context, _ json.RawMessage) (any, error) {
	_ = ctx
	return map[string]any{
		"enabled":    a.WebUI != nil && a.WebUI.Enabled(),
		"addr":       a.Cfg.WebUIAddr,
		"configured": a.Cfg.WebUIEnabled,
	}, nil
}

func (a *App) rpcWebUISet(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		Enabled bool `json:"enabled"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, err
	}
	if a.WebUI == nil {
		return nil, fmt.Errorf("webui not initialized")
	}
	if err := a.WebUI.SetEnabled(ctx, p.Enabled); err != nil {
		return nil, err
	}
	return map[string]any{"enabled": a.WebUI.Enabled()}, nil
}

func (a *App) rpcAuthSetPassword(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		Password string `json:"password"`
	}
	if err := json.Unmarshal(params, &p); err != nil || p.Password == "" {
		return nil, fmt.Errorf("password required")
	}
	return nil, a.Auth.SetPassword(ctx, p.Password)
}

func (a *App) rpcAuthTOTPSetup(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		Code   string `json:"code"`
		Secret string `json:"secret"`
	}
	_ = json.Unmarshal(params, &p)
	if p.Secret == "" {
		sec, uri, err := auth.GenerateTOTPSecret("tidebot", "owner")
		if err != nil {
			return nil, err
		}
		return map[string]any{"secret": sec, "uri": uri, "note": "confirm with auth.totp_setup code+secret"}, nil
	}
	if err := a.Auth.EnableTOTPWithCode(ctx, p.Secret, p.Code); err != nil {
		if errors.Is(err, auth.ErrBadTOTP) {
			return nil, fmt.Errorf("invalid totp code")
		}
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

func (a *App) rpcAuthTOTPDisable(ctx context.Context, _ json.RawMessage) (any, error) {
	return nil, a.Auth.DisableTOTP(ctx)
}

func firstFinding(sc capability.Scan) string {
	for _, f := range sc.Findings {
		if f.Severity == "high" {
			return f.File + ":" + strconv.Itoa(f.Line) + " " + f.ID
		}
	}
	return ""
}
