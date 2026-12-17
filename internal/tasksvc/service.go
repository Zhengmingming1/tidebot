// Package tasksvc provides task CRUD on top of immutable versions (D1/D3 basics).
package tasksvc

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Zhengmingming1/tidebot/internal/db"
	"github.com/Zhengmingming1/tidebot/internal/id"
	"github.com/Zhengmingming1/tidebot/internal/scheduler"
	"github.com/Zhengmingming1/tidebot/internal/version"
)

// Service manages tasks and their versioned specs.
type Service struct {
	Store *db.Store
	Ver   *version.Service
	Sched *scheduler.Scheduler // optional; used to compute next_run_at
	// OnDeleted (optional) is called after a task is deleted (its status became
	// "archived"), whichever path deleted it, so what was promised to run for it
	// outside the runs table can be forgotten at once.
	OnDeleted func(taskID string)
}

func New(store *db.Store, ver *version.Service, sched *scheduler.Scheduler) *Service {
	return &Service{Store: store, Ver: ver, Sched: sched}
}

// CreateInput creates a task with initial v1.
type CreateInput struct {
	InitialStatus string `json:"-"` // empty defaults to active; paused stages editor/import creation
	// PauseKind records why a task created paused is paused (e.g. PausePack), in
	// the same transaction: it is never active, not even for a moment.
	PauseKind      string `json:"-"`
	Name           string `json:"name"`
	Prompt         string `json:"prompt"`
	Goal           string `json:"goal"`
	WorkspaceDir   string `json:"workspace_dir"`
	ProviderName   string `json:"provider_name"`
	CronExpr       string `json:"cron_expr"`
	OverlapPolicy  string `json:"overlap_policy"`
	TimeoutMinutes int    `json:"timeout_minutes"`
	Actor          string `json:"actor"`
	// A workflow task (Spec.WorkflowID): the prompt is the workflow's input and may be empty.
	WorkflowID      string `json:"workflow_id,omitempty"`
	WorkflowVersion int    `json:"workflow_version,omitempty"`
	// Spec, when set, is the rest of the first version: skills, run mode, effort,
	// constraints, allowed tools and budget go into v1 with everything else, not
	// into a v2 right after it (whose v1 would be the task without its skills, a
	// version to roll back to that the owner never saved). Name, prompt, goal,
	// provider, folder, timeout and workflow still come from the fields above.
	Spec *Spec `json:"-"`
	// Reason is v1's reason in the version history ("" = "create task").
	Reason string `json:"-"`
}

// TaskView is task row + current version summary.
type TaskView struct {
	Task           db.Task          `json:"task"`
	CurrentVersion *version.Version `json:"current_version,omitempty"`
	Spec           *Spec            `json:"spec,omitempty"`
}

func nowUTC() string { return time.Now().UTC().Format(time.RFC3339) }

// Create inserts task + v1 + current pointer.
// CheckCreate reports what Create would refuse in the input, without writing
// anything. Callers that create several tasks (pack import) check them all
// first so a bad one does not leave the others half made.
func (s *Service) CheckCreate(in CreateInput) error {
	if in.Name == "" || in.Prompt == "" && in.WorkflowID == "" {
		return fmt.Errorf("name and prompt required")
	}
	if in.TimeoutMinutes < 0 || in.TimeoutMinutes > 1440 {
		return fmt.Errorf("timeout must be 0 (unlimited) or 1-1440 minutes")
	}
	switch in.InitialStatus {
	case "", "active", "paused":
	default:
		return fmt.Errorf("initial status must be active or paused")
	}
	if in.CronExpr != "" && s.Sched != nil {
		if _, err := s.Sched.ComputeInitialNext(in.CronExpr); err != nil {
			return fmt.Errorf("cron: %w", err)
		}
	}
	if sp := in.Spec; sp != nil { // the same checks UpdateSpec makes
		if !ValidRunMode(sp.RunMode) {
			return fmt.Errorf("run mode must be read, edit or exec")
		}
		if !ValidEffort(sp.Effort) {
			return fmt.Errorf("effort must be low, medium or high")
		}
		if _, err := NormalizeBindings(sp.SkillBindings); err != nil {
			return err
		}
		if err := ValidateSkillSetSource(sp.SkillSetSource); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) Create(ctx context.Context, in CreateInput) (TaskView, error) {
	if err := s.CheckCreate(in); err != nil {
		return TaskView{}, err
	}
	if in.Actor == "" {
		in.Actor = "user"
	}
	if in.OverlapPolicy == "" {
		in.OverlapPolicy = "skip"
	}
	if in.Goal == "" {
		in.Goal = in.Prompt
	}
	status := in.InitialStatus
	if status == "" {
		status = "active"
	}
	if in.WorkflowID != "" {
		in.WorkspaceDir = "" // a workflow task runs in the workflow's folder
	}
	tid := id.New("task")
	now := nowUTC()
	var spec Spec
	if in.Spec != nil {
		spec = *in.Spec
	}
	spec.Goal, spec.Prompt, spec.Provider = in.Goal, in.Prompt, in.ProviderName
	spec.WorkspaceDir, spec.TimeoutMinutes = in.WorkspaceDir, in.TimeoutMinutes
	spec.WorkflowID, spec.WorkflowVersion = in.WorkflowID, in.WorkflowVersion
	if err := spec.CheckTarget(); err != nil {
		return TaskView{}, err
	}
	bindings, err := NormalizeBindings(spec.SkillBindings)
	if err != nil {
		return TaskView{}, err
	}
	spec.SkillBindings = bindings
	if err := s.validateSource(ctx, spec.SkillSetSource); err != nil {
		return TaskView{}, err
	}
	reason := in.Reason
	if reason == "" {
		reason = "create task"
	}
	var next sql.NullString
	if in.CronExpr != "" && s.Sched != nil {
		t, err := s.Sched.ComputeInitialNext(in.CronExpr)
		if err != nil {
			return TaskView{}, fmt.Errorf("cron: %w", err)
		}
		next = sql.NullString{String: t.UTC().Format(time.RFC3339), Valid: true}
	}
	task := db.Task{
		ID: tid, Name: in.Name, Status: status, Prompt: in.Prompt,
		WorkspaceDir: in.WorkspaceDir, CronExpr: in.CronExpr,
		OverlapPolicy: in.OverlapPolicy, TimeoutMinutes: in.TimeoutMinutes,
		NextRunAt: next, CreatedAt: now, UpdatedAt: now,
	}
	if status == "paused" && in.PauseKind != "" {
		task.PauseKind = in.PauseKind
		task.PausedAt = sql.NullString{String: now, Valid: true}
	}
	// The row and its first version are one transaction: a task never exists
	// without a version (it would be listed, and scheduled, but not editable).
	res, err := s.Ver.Commit(ctx, version.CommitInput{
		EntityType: version.EntityTask, EntityID: tid,
		Content: spec, Source: "user_edit", Actor: in.Actor, Reason: reason, Message: "v1",
		Then: func(ctx context.Context, tx *sql.Tx, _ version.CommitResult) error {
			if err := db.InsertTaskOn(ctx, tx, task); err != nil {
				return err
			}
			if task.PauseKind == "" {
				return nil
			}
			_, err := tx.ExecContext(ctx, `UPDATE tasks SET pause_kind=?, paused_at=? WHERE id=?`,
				task.PauseKind, task.PausedAt, tid)
			return err
		},
	})
	if err != nil {
		return TaskView{}, err
	}
	// No per-run or daily cap of its own: a new task is limited only by the
	// optional global daily budget until the owner adds limits.
	task.CostControlMode = "task"
	task.CostPolicyRevision = 1
	return TaskView{Task: task, CurrentVersion: res.Version, Spec: &spec}, nil
}

// UpdateSpec commits a new task version from an edited spec (pointer move).
func (s *Service) UpdateSpec(ctx context.Context, taskID string, spec Spec, actor, reason string) (TaskView, error) {
	return s.UpdateSpecExpected(ctx, taskID, spec, actor, reason, "")
}

// UpdateSpecExpected commits only while the expected task version is current.
// Empty expected keeps compatibility with existing callers.
func (s *Service) UpdateSpecExpected(ctx context.Context, taskID string, spec Spec, actor, reason, expected string) (TaskView, error) {
	if spec.TimeoutMinutes < 0 || spec.TimeoutMinutes > 1440 {
		return TaskView{}, fmt.Errorf("timeout must be 0 (unlimited) or 1-1440 minutes")
	}
	if !ValidRunMode(spec.RunMode) {
		return TaskView{}, fmt.Errorf("run mode must be read, edit or exec")
	}
	if !ValidEffort(spec.Effort) {
		return TaskView{}, fmt.Errorf("effort must be low, medium or high")
	}
	if err := spec.CheckTarget(); err != nil {
		return TaskView{}, err
	}
	if spec.WorkflowID != "" {
		// a workflow task runs in the workflow's folder: a folder kept from before
		// it became one would only be shown, opened or checked by mistake
		spec.WorkspaceDir = ""
	}
	specWrites.Lock()
	defer specWrites.Unlock()
	// a deleted task is not edited back: every caller (skills pin, consolidation,
	// composition upgrade, the edit form) gets ErrTaskNotFound / ErrTaskArchived
	if err := liveTaskStatus(ctx, s.Store.DB, taskID); err != nil {
		return TaskView{}, err
	}
	if expected != "" {
		current, err := s.Ver.CurrentVersion(ctx, version.EntityTask, taskID)
		if err != nil {
			return TaskView{}, err
		}
		if current.ID != expected {
			return TaskView{}, ErrConflict
		}
	}
	if err := s.validateSource(ctx, spec.SkillSetSource); err != nil {
		return TaskView{}, err
	}

	bindings, err := NormalizeBindings(spec.SkillBindings)
	if err != nil {
		return TaskView{}, err
	}
	spec.SkillBindings = bindings
	task, err := s.Store.GetTask(ctx, taskID)
	if err != nil {
		return TaskView{}, err
	}
	if actor == "" {
		actor = "user"
	}
	// Keep denormalized prompt/workspace in sync for scheduler/runner, in the
	// version's transaction: a failed save changes nothing (and saving again is
	// not refused as a conflict with a version that half went in).
	task.Prompt = spec.Prompt
	task.WorkspaceDir = spec.WorkspaceDir // "" = per-task default, as in Rollback
	task.TimeoutMinutes = spec.TimeoutMinutes
	task.UpdatedAt = nowUTC()
	res, err := s.Ver.Commit(ctx, version.CommitInput{
		EntityType: version.EntityTask, EntityID: taskID,
		Content: spec, Source: "user_edit", Actor: actor, Reason: reason,
		Then: func(ctx context.Context, tx *sql.Tx, _ version.CommitResult) error {
			// deleted meanwhile: the new version is rolled back with the row update
			if err := liveTaskStatus(ctx, tx, taskID); err != nil {
				return err
			}
			return syncTaskRow(ctx, tx, taskID, spec, task.UpdatedAt)
		},
	})
	if err != nil {
		return TaskView{}, err
	}
	return TaskView{Task: *task, CurrentVersion: res.Version, Spec: &spec}, nil
}

// Get returns task + current version/spec.
func (s *Service) Get(ctx context.Context, taskID string) (TaskView, error) {
	task, err := s.Store.GetTask(ctx, taskID)
	if err != nil {
		return TaskView{}, err
	}
	view := TaskView{Task: *task}
	ver, err := s.Ver.CurrentVersion(ctx, version.EntityTask, taskID)
	if err == sql.ErrNoRows {
		return view, nil
	}
	if err != nil {
		return TaskView{}, err
	}
	view.CurrentVersion = ver
	// Historical versions omitted timeout_minutes. Only absence inherits the
	// task row; explicit zero in new versions means unlimited.
	spec := Spec{TimeoutMinutes: task.TimeoutMinutes}
	if err := json.Unmarshal([]byte(ver.ContentJSON), &spec); err == nil {
		view.Spec = &spec
	}
	return view, nil
}

// List returns all tasks (phase1: no pagination).
// Note: with MaxOpenConns(1) we must finish scanning rows before nested queries.
func (s *Service) List(ctx context.Context) ([]TaskView, error) {
	rows, err := s.Store.DB.QueryContext(ctx, `
SELECT id, user_id, name, status, prompt, workspace_dir, provider_id, cron_expr,
  overlap_policy, timeout_minutes, next_run_at, last_fired_at, created_at, updated_at,
  pause_kind, pause_detail, paused_at, skip_runs, cost_control_mode, cost_policy_revision
FROM tasks ORDER BY created_at DESC`)
	if err != nil {
		return nil, err
	}
	var tasks []db.Task
	for rows.Next() {
		var t db.Task
		if err := rows.Scan(&t.ID, &t.UserID, &t.Name, &t.Status, &t.Prompt, &t.WorkspaceDir,
			&t.ProviderID, &t.CronExpr, &t.OverlapPolicy, &t.TimeoutMinutes,
			&t.NextRunAt, &t.LastFiredAt, &t.CreatedAt, &t.UpdatedAt,
			&t.PauseKind, &t.PauseDetail, &t.PausedAt, &t.SkipRuns, &t.CostControlMode, &t.CostPolicyRevision); err != nil {
			rows.Close()
			return nil, err
		}
		tasks = append(tasks, t)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	var out []TaskView
	for _, t := range tasks {
		view := TaskView{Task: t}
		if ver, err := s.Ver.CurrentVersion(ctx, version.EntityTask, t.ID); err == nil {
			view.CurrentVersion = ver
			spec := Spec{TimeoutMinutes: t.TimeoutMinutes}
			if json.Unmarshal([]byte(ver.ContentJSON), &spec) == nil {
				view.Spec = &spec
			}
		}
		out = append(out, view)
	}
	return out, nil
}

// Why a task is paused (tasks.pause_kind).
const (
	PauseUser    = "user"    // by hand (WebUI, agentctl)
	PauseBreaker = "breaker" // consecutive failures (detail: error class)
	PauseBudget  = "budget"  // a budget cap was hit (detail: the budget reason)
	PausePack    = "pack"    // imported from a pack, waiting for review
	PausePlugin  = "plugin"  // its trigger plugin was uninstalled (detail: plugin id)
	PauseCopy    = "copy"    // made by Duplicate, waiting for review (detail: the source task's name)
	PauseImport  = "import"  // imported from a task file, waiting for review
	// PauseSkill: a scheduled run found a bound skill (or its pinned version) gone, e.g.
	// removed with its extension. Such a run can never succeed and leaves no run row, so
	// the task pauses on the first firing instead of failing silently until the breaker.
	PauseSkill = "skill"
	// PauseSnooze: paused by hand until a time (detail: the end, RFC3339 UTC). It resumes by
	// itself then (WakeSnoozed), and the fire times that fell inside it are skipped.
	PauseSnooze = "snooze"
)

// SetStatus pauses (by hand) or resumes / archives a task; see SetStatusWhy.
func (s *Service) SetStatus(ctx context.Context, taskID, status, reason string) error {
	_ = reason
	return s.SetStatusWhy(ctx, taskID, status, PauseUser, "")
}

// Pause pauses a task and records why. A task that is already paused keeps its
// first reason (a breaker trip after a manual pause does not relabel it).
func (s *Service) Pause(ctx context.Context, taskID, kind, detail string) error {
	return s.SetStatusWhy(ctx, taskID, "paused", kind, detail)
}

// ErrTaskNotFound: no task has this id.
var ErrTaskNotFound = errors.New("task not found")

// ErrTaskArchived: the task was deleted (archived). Deleting is final from every
// entry point, so pausing or resuming it by id is refused instead of bringing it back.
var ErrTaskArchived = errors.New("task was deleted")

// SetStatusWhy changes the status. Going to paused records kind / detail / time unless
// the task was paused already; leaving paused clears them. Resuming a paused task also
// clears its consecutive-failure count, so a task the breaker stopped gets the full
// number of tries again instead of being paused by its very next failure. An unknown id
// is ErrTaskNotFound; a deleted task only accepts "archived" again (a no-op), anything
// else is ErrTaskArchived — a breaker trip from a run that outlived the delete, a removed
// plugin or a stale tab must not undelete it.
func (s *Service) SetStatusWhy(ctx context.Context, taskID, status, kind, detail string) error {
	switch status {
	case "active", "paused", "archived":
	default:
		return fmt.Errorf("invalid status %q", status)
	}
	for len(detail) > 300 { // keep it short and valid UTF-8
		_, n := utf8.DecodeLastRuneInString(detail)
		detail = detail[:len(detail)-n]
	}
	tx, err := s.Store.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var old, oldKind, cronExpr string
	var next sql.NullString
	if err := tx.QueryRowContext(ctx, `SELECT status, pause_kind, cron_expr, next_run_at FROM tasks WHERE id=?`, taskID).Scan(&old, &oldKind, &cronExpr, &next); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrTaskNotFound
		}
		return err
	}
	if old == "archived" {
		if status == "archived" {
			return nil
		}
		return ErrTaskArchived
	}
	now := nowUTC()
	switch {
	case status == "paused" && old == "paused":
		_, err = tx.ExecContext(ctx, `UPDATE tasks SET updated_at=? WHERE id=?`, now, taskID)
	case status == "paused":
		_, err = tx.ExecContext(ctx, `UPDATE tasks SET status='paused', pause_kind=?, pause_detail=?, paused_at=?, updated_at=? WHERE id=?`,
			kind, detail, now, now, taskID)
	default:
		_, err = tx.ExecContext(ctx, `UPDATE tasks SET status=?, pause_kind='', pause_detail='', paused_at=NULL, updated_at=? WHERE id=?`,
			status, now, taskID)
	}
	if err != nil {
		return err
	}
	if status == "active" && old == "paused" {
		if _, err := tx.ExecContext(ctx, `UPDATE task_policies SET consecutive_failures=0 WHERE task_id=?`, taskID); err != nil {
			return err
		}
		if oldKind == PauseSnooze {
			if err := s.skipSnoozed(ctx, tx, taskID, cronExpr, next, time.Now()); err != nil {
				return err
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if status == "archived" && s.OnDeleted != nil {
		s.OnDeleted(taskID)
	}
	return nil
}

// skipSnoozed moves a waking task's next fire time past now: a snooze means "not during
// this time", so its missed fire times are skipped instead of caught up (the way Uptime
// Kuma records checks inside a monitor's maintenance window as maintenance, not as runs
// owed later). A fire time still ahead is kept.
func (s *Service) skipSnoozed(ctx context.Context, tx *sql.Tx, taskID, cronExpr string, next sql.NullString, now time.Time) error {
	if cronExpr == "" || !next.Valid || s.Sched == nil {
		return nil
	}
	if t, err := time.Parse(time.RFC3339, next.String); err == nil && t.After(now) {
		return nil
	}
	var skips string
	_ = tx.QueryRowContext(ctx, `SELECT skip_runs FROM tasks WHERE id=?`, taskID).Scan(&skips)
	nx, err := s.Sched.NextSkipping(cronExpr, now, scheduler.ParseSkips(skips))
	if err != nil {
		return nil // a broken expression is reported where it is edited
	}
	_, err = tx.ExecContext(ctx, `UPDATE tasks SET next_run_at=? WHERE id=?`, nx.UTC().Format(time.RFC3339), taskID)
	return err
}

// ErrPausedOther: the task is paused for a reason the user has to look at first
// (failures, budget, a removed plugin, an import waiting for review).
var ErrPausedOther = errors.New("task is paused for another reason; resume it first")

// PauseFor pauses a task by hand until `until` (zero = until resumed by hand). An active
// task, a task paused by hand and a snoozed task can be paused this way (pausing again
// replaces the end and keeps when the pause started); an automatic pause is left alone.
func (s *Service) PauseFor(ctx context.Context, taskID string, until time.Time) error {
	kind, detail := PauseUser, ""
	if !until.IsZero() {
		if !until.After(time.Now()) {
			return errors.New("the end must be in the future")
		}
		kind, detail = PauseSnooze, until.UTC().Format(time.RFC3339)
	}
	tx, err := s.Store.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var st, oldKind string
	if err := tx.QueryRowContext(ctx, `SELECT status, pause_kind FROM tasks WHERE id=?`, taskID).Scan(&st, &oldKind); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrTaskNotFound
		}
		return err
	}
	now := nowUTC()
	switch {
	case st == "active":
		_, err = tx.ExecContext(ctx, `UPDATE tasks SET status='paused', pause_kind=?, pause_detail=?, paused_at=?, updated_at=? WHERE id=?`, kind, detail, now, now, taskID)
	case st == "paused" && (oldKind == PauseUser || oldKind == PauseSnooze || oldKind == ""):
		_, err = tx.ExecContext(ctx, `UPDATE tasks SET pause_kind=?, pause_detail=?, paused_at=COALESCE(paused_at, ?), updated_at=? WHERE id=?`, kind, detail, now, now, taskID)
	case st == "paused":
		return ErrPausedOther
	default:
		return ErrTaskArchived
	}
	if err != nil {
		return err
	}
	return tx.Commit()
}

// WakeSnoozed resumes every task whose snooze has ended by now and returns their ids.
// Called from the scheduler's poll, so a snooze that ran out while tidebot was off ends
// on the first tick after start-up.
func (s *Service) WakeSnoozed(ctx context.Context, now time.Time) ([]string, error) {
	rows, err := s.Store.DB.QueryContext(ctx, `SELECT id FROM tasks WHERE status='paused' AND pause_kind=? AND pause_detail <= ?`,
		PauseSnooze, now.UTC().Format(time.RFC3339))
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var woke []string
	for _, id := range ids {
		if err := s.SetStatusWhy(ctx, id, "active", "", ""); err != nil {
			if errors.Is(err, ErrTaskNotFound) || errors.Is(err, ErrTaskArchived) {
				continue // deleted since the query
			}
			return woke, err
		}
		woke = append(woke, id)
	}
	return woke, nil
}

// ErrVersionNotFound: no version has this id.
var ErrVersionNotFound = errors.New("version not found")

// ErrVersionNotOfTask: the version exists but belongs to another task (or a skill).
var ErrVersionNotOfTask = errors.New("version does not belong to task")

// liveTaskStatus is the task's status, ErrTaskNotFound for an unknown id and
// ErrTaskArchived for a deleted task: like pause / resume, rolling back or tagging a
// deleted task by id is refused instead of quietly rewriting it.
func liveTaskStatus(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, taskID string) error {
	var st string
	if err := q.QueryRowContext(ctx, `SELECT status FROM tasks WHERE id=?`, taskID).Scan(&st); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrTaskNotFound
		}
		return err
	}
	if st == "archived" {
		return ErrTaskArchived
	}
	return nil
}

// taskVersion loads versionID and checks it is one of taskID's versions.
func (s *Service) taskVersion(ctx context.Context, taskID, versionID string) (*version.Version, error) {
	ver, err := s.Ver.GetVersion(ctx, versionID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrVersionNotFound
	}
	if err != nil {
		return nil, err
	}
	if ver.EntityType != version.EntityTask || ver.EntityID != taskID {
		return nil, ErrVersionNotOfTask
	}
	return ver, nil
}

// Rollback moves current pointer to versionID (no new version). An unknown or deleted
// task is ErrTaskNotFound / ErrTaskArchived, a version that is not this task's is
// ErrVersionNotFound / ErrVersionNotOfTask.
func (s *Service) Rollback(ctx context.Context, taskID, versionID, actor, reason string) error {
	specWrites.Lock()
	defer specWrites.Unlock()
	if err := liveTaskStatus(ctx, s.Store.DB, taskID); err != nil {
		return err
	}
	ver, err := s.taskVersion(ctx, taskID, versionID)
	if err != nil {
		return err
	}
	task, err := s.Store.GetTask(ctx, taskID)
	if err != nil {
		return err
	}
	if actor == "" {
		actor = "user"
	}
	if reason == "" {
		reason = "rollback"
	}
	// The denormalized fields move with the pointer (one transaction); before,
	// a failed sync was ignored and runs kept the newer version's folder.
	spec := Spec{TimeoutMinutes: task.TimeoutMinutes}
	if err := json.Unmarshal([]byte(ver.ContentJSON), &spec); err != nil {
		return fmt.Errorf("version content: %w", err)
	}
	return s.Ver.MovePointerThen(ctx, version.EntityTask, taskID, version.PointerCurrent, versionID, actor, reason, "",
		func(ctx context.Context, tx *sql.Tx) error {
			// deleted meanwhile: the whole move is rolled back
			if err := liveTaskStatus(ctx, tx, taskID); err != nil {
				return err
			}
			return syncTaskRow(ctx, tx, taskID, spec, nowUTC())
		})
}

// syncTaskRow copies the fields the tasks row keeps from the current version.
func syncTaskRow(ctx context.Context, tx *sql.Tx, taskID string, spec Spec, now string) error {
	ws := spec.WorkspaceDir
	if spec.WorkflowID != "" {
		ws = "" // also when rolling back to a version saved with one
	}
	_, err := tx.ExecContext(ctx, `
UPDATE tasks SET prompt=?, workspace_dir=?, timeout_minutes=?, updated_at=? WHERE id=?`,
		spec.Prompt, ws, spec.TimeoutMinutes, now, taskID)
	return err
}

// ErrBadTag: a tag must be 1-64 characters without control characters.
var ErrBadTag = errors.New("tag must be 1-64 characters, no control characters")

// Tag sets a version tag. The version must be one of this task's (before, any version
// id was accepted: a tag on a task could point at another task's or a skill's version,
// and an unknown id failed as a foreign-key error); an unknown or deleted task is
// refused like Rollback.
func (s *Service) Tag(ctx context.Context, taskID, tag, versionID, actor string) error {
	tag = strings.TrimSpace(tag)
	if tag == "" || utf8.RuneCountInString(tag) > 64 || strings.IndexFunc(tag, unicode.IsControl) >= 0 {
		return ErrBadTag
	}
	if err := liveTaskStatus(ctx, s.Store.DB, taskID); err != nil {
		return err
	}
	if _, err := s.taskVersion(ctx, taskID, versionID); err != nil {
		return err
	}
	return s.Ver.SetTag(ctx, version.EntityTask, taskID, tag, versionID, actor, "tag")
}

// CompilePrompt builds the run prompt from current spec + scheduled next_run amendments.
func (s *Service) CompilePrompt(ctx context.Context, taskID string) (prompt string, versionID string, nextRunItemIDs []string, err error) {
	view, err := s.Get(ctx, taskID)
	if err != nil {
		return "", "", nil, err
	}
	return s.CompilePromptView(ctx, view)
}

// CompilePromptView uses the same immutable spec as the caller's skill snapshot.
func (s *Service) CompilePromptView(ctx context.Context, view TaskView) (prompt string, versionID string, nextRunItemIDs []string, err error) {
	taskID := view.Task.ID
	if view.CurrentVersion == nil || view.Spec == nil {
		return view.Task.Prompt, "", nil, nil
	}
	versionID = view.CurrentVersion.ID
	var b strings.Builder
	b.WriteString(view.Spec.Prompt)
	if view.Spec.Goal != "" && view.Spec.Goal != view.Spec.Prompt {
		b.WriteString("\n\n# Goal\n")
		b.WriteString(view.Spec.Goal)
	}
	if len(view.Spec.Constraints) > 0 {
		b.WriteString("\n\n# Constraints\n")
		for _, c := range view.Spec.Constraints {
			b.WriteString("- [")
			b.WriteString(c.ID)
			b.WriteString("] ")
			b.WriteString(c.Text)
			b.WriteByte('\n')
		}
	}
	rows, err := s.Store.DB.QueryContext(ctx, `
SELECT id, content FROM requirement_items
WHERE task_id=? AND status='scheduled' AND scope='next_run'
ORDER BY created_at`, taskID)
	if err != nil {
		return "", "", nil, err
	}
	defer rows.Close()
	var extras []string
	for rows.Next() {
		var iid, content string
		if err := rows.Scan(&iid, &content); err != nil {
			return "", "", nil, err
		}
		nextRunItemIDs = append(nextRunItemIDs, iid)
		extras = append(extras, content)
	}
	if len(extras) > 0 {
		b.WriteString("\n\n# One-time amendments (this run only)\n")
		for _, e := range extras {
			b.WriteString("- ")
			b.WriteString(e)
			b.WriteByte('\n')
		}
	}
	return b.String(), versionID, nextRunItemIDs, nil
}

// SetSchedule changes the cron expression ("" = manual only) and recomputes next_run_at.
func (s *Service) SetSchedule(ctx context.Context, taskID, cronExpr string) error {
	// Saving the form with the same schedule keeps the runs skipped by hand; a new schedule
	// has other fire times, so they are dropped.
	var oldCron, oldSkips string
	_ = s.Store.DB.QueryRowContext(ctx, `SELECT cron_expr, skip_runs FROM tasks WHERE id=?`, taskID).Scan(&oldCron, &oldSkips)
	var skips []string
	if cronExpr != "" && cronExpr == oldCron {
		skips = scheduler.FutureSkips(scheduler.ParseSkips(oldSkips), time.Now())
	}
	var next sql.NullString
	if cronExpr != "" {
		if s.Sched == nil {
			return fmt.Errorf("scheduler unavailable")
		}
		t, err := s.Sched.NextSkipping(cronExpr, time.Now(), skips)
		if err != nil {
			return fmt.Errorf("cron: %w", err)
		}
		next = sql.NullString{String: t.UTC().Format(time.RFC3339), Valid: true}
	}
	res, err := s.Store.DB.ExecContext(ctx, `UPDATE tasks SET cron_expr=?, next_run_at=?, skip_runs=?, updated_at=? WHERE id=?`, cronExpr, next, scheduler.FormatSkips(skips), nowUTC(), taskID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("task not found")
	}
	return nil
}

// Rename changes the display name.
func (s *Service) Rename(ctx context.Context, taskID, name string) error {
	_, err := s.Store.DB.ExecContext(ctx, `UPDATE tasks SET name=?, updated_at=? WHERE id=?`, name, nowUTC(), taskID)
	return err
}

// Duplicate copies a task's current spec, schedule and settings into a new task.
// The copy starts paused so a scheduled task never fires twice by accident, and gets
// a fresh v1 (no version history, runs or triggers carry over). name must be unique
// among live tasks; UniqueName helps pick one.
func (s *Service) Duplicate(ctx context.Context, srcID, name, actor string) (TaskView, error) {
	src, err := s.Get(ctx, srcID)
	if err != nil || src.Spec == nil || src.Task.Status == "archived" {
		return TaskView{}, fmt.Errorf("task not found")
	}
	if name == "" {
		return TaskView{}, fmt.Errorf("name required")
	}
	if actor == "" {
		actor = "user"
	}
	spec := *src.Spec
	spec.Constraints = append([]SpecConstraint(nil), spec.Constraints...)
	spec.SkillBindings = append([]SkillBinding(nil), spec.SkillBindings...)
	spec.AllowedTools = append([]string(nil), spec.AllowedTools...)
	var next sql.NullString
	if src.Task.CronExpr != "" && s.Sched != nil {
		if t, err := s.Sched.ComputeInitialNext(src.Task.CronExpr); err == nil {
			next = sql.NullString{String: t.UTC().Format(time.RFC3339), Valid: true}
		}
	}
	now := nowUTC()
	task := db.Task{
		ID: id.New("task"), UserID: src.Task.UserID, Name: name, Status: "paused", Prompt: spec.Prompt,
		WorkspaceDir: src.Task.WorkspaceDir, ProviderID: src.Task.ProviderID, CronExpr: src.Task.CronExpr,
		OverlapPolicy: src.Task.OverlapPolicy, TimeoutMinutes: src.Task.TimeoutMinutes,
		NextRunAt: next, CreatedAt: now, UpdatedAt: now,
		// The copy says why it is paused from the start, like a pack import: a bare
		// "paused" with no reason or time looks like the user stopped it.
		PauseKind: PauseCopy, PauseDetail: src.Task.Name, PausedAt: sql.NullString{String: now, Valid: true},
	}
	// Row, reason, budgets and first version go in together (see Create).
	unlock := s.lockCostPolicy(ctx)
	defer unlock()
	res, err := s.Ver.Commit(ctx, version.CommitInput{
		EntityType: version.EntityTask, EntityID: task.ID,
		Content: spec, Source: "user_edit", Actor: actor, Reason: "duplicate of " + src.Task.ID, Message: "v1",
		Then: func(ctx context.Context, tx *sql.Tx, _ version.CommitResult) error {
			if err := db.InsertTaskOn(ctx, tx, task); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE tasks SET pause_kind=?, pause_detail=?, paused_at=? WHERE id=?`,
				task.PauseKind, task.PauseDetail, task.PausedAt, task.ID); err != nil {
				return err
			}
			return copyCostPolicy(ctx, tx, srcID, task.ID)
		},
	})
	if err != nil {
		return TaskView{}, err
	}
	task.CostControlMode = src.Task.CostControlMode
	task.CostPolicyRevision = 1
	return TaskView{Task: task, CurrentVersion: res.Version, Spec: &spec}, nil
}

// UniqueName returns base, or base followed by " 2", " 3", … when a live task already
// uses it. The result is cut to max runes (base shortened first, the number kept).
func (s *Service) UniqueName(ctx context.Context, base string, max int) (string, error) {
	base = strings.TrimSpace(base)
	rows, err := s.Store.DB.QueryContext(ctx, `SELECT name FROM tasks WHERE status != 'archived'`)
	if err != nil {
		return "", err
	}
	taken := map[string]bool{}
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			rows.Close()
			return "", err
		}
		taken[n] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return "", err
	}
	fit := func(b, suffix string) string {
		r := []rune(b)
		if keep := max - utf8.RuneCountInString(suffix); len(r) > keep {
			if keep < 0 {
				keep = 0
			}
			r = r[:keep]
		}
		return strings.TrimSpace(string(r)) + suffix
	}
	for i := 1; i < 1000; i++ {
		suffix := ""
		if i > 1 {
			suffix = " " + strconv.Itoa(i)
		}
		if n := fit(base, suffix); !taken[n] {
			return n, nil
		}
	}
	return "", fmt.Errorf("no free name")
}
