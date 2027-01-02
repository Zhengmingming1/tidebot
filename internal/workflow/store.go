package workflow

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/id"
	"github.com/Zhengmingming1/tidebot/internal/policy"
)

type Service struct {
	DB      *sql.DB
	Execute Executor
	// Prepare validates references when saving and freezes versions when starting.
	Prepare func(context.Context, Definition) (Definition, error)
	OnError func(error)
	// Admit runs when a run is about to start, with the frozen snapshot: it may refuse
	// (e.g. the folder is busy) and returns what to release when the run ends.
	Admit func(ctx context.Context, rid string, d Definition) (release func(), err error)
	// OverBudget reports, before each node starts, why the run must not go on
	// ("" = go on). Only called for definitions with a budget.
	OverBudget func(ctx context.Context, rid string, d Definition) string
	// TaskGone reports whether the task that started a run was deleted. A task's
	// run asks before it starts each further node: once the task is gone no node
	// starts (nodes already going finish), and the run ends canceled with
	// ErrTaskDeleted. Not asked for runs started by hand (no task).
	TaskGone func(ctx context.Context, taskID string) bool
	// ProviderBaseURL maps a node's provider name ("" = the default) to its base URL,
	// so a failed node is classified for the provider that answered (policy.ClassifyAt).
	ProviderBaseURL func(name string) string
	// Finished runs after a run has ended and its outcome is stored (status, nodes),
	// with the task that started it ("" = started by hand on the workflow page).
	Finished func(rid, taskID string)
	mu       sync.Mutex
	active   map[string]context.CancelCauseFunc
	done     map[string]chan struct{}
	closing  bool
	wg       sync.WaitGroup
	retries  atomic.Uint64
}

func New(db *sql.DB, execute Executor) *Service {
	return &Service{DB: db, Execute: execute, active: map[string]context.CancelCauseFunc{}, done: map[string]chan struct{}{}}
}

// now is a fixed-width UTC timestamp. Lists order by these columns as text, and
// RFC3339Nano drops trailing zeros: a whole second ("…:05Z") sorted after a later
// fraction of the same second ("…:05.3Z" < "…:05Z" because '.' < 'Z').
// Migration 050 pads rows written before this change.
func now() string { return stamp(time.Now()) }

const tsLayout = "2006-01-02T15:04:05.000000000Z"

func stamp(t time.Time) string { return t.UTC().Format(tsLayout) }
func (s *Service) check(ctx context.Context, d *Definition) error {
	if err := Validate(d); err != nil {
		return err
	}
	for _, n := range d.Nodes {
		if source := n.SkillSetSource; source != nil {
			var count int
			if err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM versions WHERE id=? AND entity_type='skill_set' AND entity_id=?`, source.VersionID, source.SetID).Scan(&count); err != nil {
				return err
			}
			if count != 1 {
				return fmt.Errorf("node %s: skill set source version does not belong to set", n.ID)
			}
		}
	}
	if s.Prepare != nil {
		_, err := s.Prepare(ctx, *d)
		return err
	}
	return nil
}
func (s *Service) Save(ctx context.Context, wid string, expected int, d Definition) (Workflow, error) {
	d.Nodes = append([]Node(nil), d.Nodes...)
	for i := range d.Nodes {
		d.Nodes[i].SkillSetState = ""
	}
	if err := s.check(ctx, &d); err != nil {
		return Workflow{}, err
	}
	raw, err := json.Marshal(d)
	if err != nil {
		return Workflow{}, err
	}
	at := now()
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return Workflow{}, err
	}
	defer tx.Rollback()
	next := 1
	if wid == "" {
		wid = id.New("wf")
		_, err = tx.ExecContext(ctx, `INSERT INTO workflows(id,name,description,version,created_at,updated_at) VALUES(?,?,?,?,?,?)`, wid, d.Name, d.Description, next, at, at)
	} else {
		if expected < 1 {
			return Workflow{}, ErrConflict
		}
		next = expected + 1
		var res sql.Result
		res, err = tx.ExecContext(ctx, `UPDATE workflows SET name=?,description=?,version=?,updated_at=? WHERE id=? AND version=? AND deleted=0`, d.Name, d.Description, next, at, wid, expected)
		if err == nil {
			n, e := res.RowsAffected()
			if e != nil {
				return Workflow{}, e
			}
			if n != 1 {
				return Workflow{}, ErrConflict
			}
		}
	}
	if err != nil {
		return Workflow{}, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO workflow_versions(workflow_id,version,definition_json,created_at) VALUES(?,?,?,?)`, wid, next, string(raw), at); err != nil {
		return Workflow{}, err
	}
	if err = tx.Commit(); err != nil {
		return Workflow{}, err
	}
	return s.Get(ctx, wid)
}
func (s *Service) Get(ctx context.Context, wid string) (Workflow, error) {
	var w Workflow
	var raw string
	err := s.DB.QueryRowContext(ctx, `SELECT w.id,w.name,w.description,w.version,w.created_at,w.updated_at,v.definition_json FROM workflows w JOIN workflow_versions v ON v.workflow_id=w.id AND v.version=w.version WHERE w.id=? AND w.deleted=0`, wid).Scan(&w.ID, &w.Name, &w.Description, &w.Version, &w.CreatedAt, &w.UpdatedAt, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return w, ErrNotFound
	}
	if err != nil {
		return w, err
	}
	err = json.Unmarshal([]byte(raw), &w.Definition)
	return w, err
}
func (s *Service) List(ctx context.Context) ([]Workflow, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT w.id,w.name,w.description,w.version,w.created_at,w.updated_at,v.definition_json FROM workflows w JOIN workflow_versions v ON v.workflow_id=w.id AND v.version=w.version WHERE w.deleted=0 ORDER BY w.updated_at DESC,w.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Workflow{}
	for rows.Next() {
		var w Workflow
		var raw string
		if err := rows.Scan(&w.ID, &w.Name, &w.Description, &w.Version, &w.CreatedAt, &w.UpdatedAt, &raw); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(raw), &w.Definition); err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}
func (s *Service) Delete(ctx context.Context, wid string) error {
	res, err := s.DB.ExecContext(ctx, `UPDATE workflows SET deleted=1,updated_at=? WHERE id=? AND deleted=0`, now(), wid)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err == nil && n == 0 {
		return ErrNotFound
	}
	return err
}
func (s *Service) Start(ctx context.Context, wid, input, provider string) (string, error) {
	return s.StartWith(ctx, StartOptions{WorkflowID: wid, Input: input, Provider: provider, Trigger: "manual"})
}

// GetVersion returns one saved version of a workflow (the workflow must still exist).
func (s *Service) GetVersion(ctx context.Context, wid string, version int) (Workflow, error) {
	w, err := s.Get(ctx, wid)
	if err != nil || version == 0 || version == w.Version {
		return w, err
	}
	var raw string
	err = s.DB.QueryRowContext(ctx, `SELECT definition_json FROM workflow_versions WHERE workflow_id=? AND version=?`, wid, version).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return w, fmt.Errorf("workflow version %d not found", version)
	}
	if err != nil {
		return w, err
	}
	w.Version = version
	w.Definition = Definition{}
	err = json.Unmarshal([]byte(raw), &w.Definition)
	return w, err
}

// StartWith starts a run of a workflow version (a task's pinned one, or the current).
func (s *Service) StartWith(ctx context.Context, o StartOptions) (string, error) {
	input, provider, wid := o.Input, o.Provider, o.WorkflowID
	if len(input) > MaxOutputBytes {
		return "", fmt.Errorf("workflow input exceeds %d KB", MaxOutputBytes>>10)
	}
	w, err := s.GetVersion(ctx, wid, o.Version)
	if err != nil {
		return "", err
	}
	d := w.Definition
	if err = Validate(&d); err != nil {
		return "", err
	}
	if s.Prepare != nil {
		d, err = s.Prepare(ctx, d)
		if err != nil {
			return "", err
		}
	}
	if err = Validate(&d); err != nil {
		return "", err
	}
	snapshot, err := json.Marshal(d)
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closing {
		return "", ErrClosing
	}
	if s.Execute == nil {
		return "", errors.New("workflow executor unavailable")
	}
	rid := id.New("wfr")
	at := now()
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	taskID := strings.TrimSpace(o.TaskID)
	if _, err = tx.ExecContext(ctx, `INSERT INTO workflow_runs(id,workflow_id,workflow_version,status,input,provider,snapshot_json,created_at,task_id,trigger_kind) VALUES(?,?,?,'queued',?,?,?,?,?,?)`, rid, wid, w.Version, input, provider, string(snapshot), at, taskID, strings.TrimSpace(o.Trigger)); err != nil {
		return "", err
	}
	for _, n := range d.Nodes {
		if _, err = tx.ExecContext(ctx, `INSERT INTO workflow_run_nodes(workflow_run_id,node_id,status) VALUES(?,?,'pending')`, rid, n.ID); err != nil {
			return "", err
		}
	}
	release := func() {}
	if s.Admit != nil {
		r, err := s.Admit(ctx, rid, d)
		if err != nil {
			return "", err
		}
		if r != nil {
			release = r
		}
	}
	if err = tx.Commit(); err != nil {
		release()
		return "", err
	}
	runCtx, cancel := context.WithCancelCause(context.WithValue(context.Background(), runInfoKey{}, RunInfo{RunID: rid, TaskID: taskID, Trigger: o.Trigger, Bucket: o.Bucket, Effort: o.Effort, Def: d}))
	s.active[rid] = cancel
	finished := make(chan struct{})
	s.done[rid] = finished
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer func() {
			release()
			cancel(nil)
			s.mu.Lock()
			delete(s.active, rid)
			delete(s.done, rid)
			s.mu.Unlock()
			if s.Finished != nil {
				// the folder is free; WaitRun returns once the notice is out
				s.Finished(rid, taskID)
			}
			close(finished)
		}()
		s.run(runCtx, rid, d, input, provider)
	}()
	return rid, nil
}

// RecordHeld writes a workflow run that was held back before it started (a
// scheduled run of a workflow task held to save battery) as already finished:
// status canceled with message, every node canceled with nodeMessage, nothing
// started, no executor, no admission. Before, such a hold left no record at
// all, while the same hold found later, when the entry node got its slot,
// left a canceled workflow run. Recording never starts anything; an error
// only means no record was written.
func (s *Service) RecordHeld(ctx context.Context, o StartOptions, message, nodeMessage string) (string, error) {
	input := o.Input
	if len(input) > MaxOutputBytes {
		return "", fmt.Errorf("workflow input exceeds %d KB", MaxOutputBytes>>10)
	}
	w, err := s.GetVersion(ctx, o.WorkflowID, o.Version)
	if err != nil {
		return "", err
	}
	d := w.Definition
	if err = Validate(&d); err != nil {
		return "", err
	}
	if s.Prepare != nil {
		d, err = s.Prepare(ctx, d)
		if err != nil {
			return "", err
		}
	}
	if err = Validate(&d); err != nil {
		return "", err
	}
	snapshot, err := json.Marshal(d)
	if err != nil {
		return "", err
	}
	rid := id.New("wfr")
	at := now()
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `INSERT INTO workflow_runs(id,workflow_id,workflow_version,status,input,provider,snapshot_json,error,created_at,finished_at,task_id,trigger_kind) VALUES(?,?,?,'canceled',?,?,?,?,?,?,?,?)`, rid, o.WorkflowID, w.Version, input, o.Provider, string(snapshot), message, at, at, strings.TrimSpace(o.TaskID), strings.TrimSpace(o.Trigger)); err != nil {
		return "", err
	}
	for _, n := range d.Nodes {
		if _, err = tx.ExecContext(ctx, `INSERT INTO workflow_run_nodes(workflow_run_id,node_id,status,error,finished_at) VALUES(?,?,'canceled',?,?)`, rid, n.ID, nodeMessage, at); err != nil {
			return "", err
		}
	}
	return rid, tx.Commit()
}

func (s *Service) GetRun(ctx context.Context, rid string) (Run, error) {
	var r Run
	var raw string
	err := s.DB.QueryRowContext(ctx, `SELECT id,workflow_id,workflow_version,status,input,provider,snapshot_json,error,created_at,started_at,finished_at,task_id,trigger_kind FROM workflow_runs WHERE id=?`, rid).Scan(&r.ID, &r.WorkflowID, &r.WorkflowVersion, &r.Status, &r.Input, &r.Provider, &raw, &r.Error, &r.CreatedAt, &r.StartedAt, &r.FinishedAt, &r.TaskID, &r.Trigger)
	if errors.Is(err, sql.ErrNoRows) {
		return r, ErrNotFound
	}
	if err != nil {
		return r, err
	}
	if err = json.Unmarshal([]byte(raw), &r.Snapshot); err != nil {
		return r, err
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT n.node_id,CASE WHEN n.status='running' AND child.status='queued' THEN 'queued' ELSE n.status END,n.child_run_id,n.output,n.error,n.branch,n.started_at,n.finished_at FROM workflow_run_nodes n LEFT JOIN runs child ON child.id=n.child_run_id WHERE n.workflow_run_id=? ORDER BY n.node_id`, rid)
	if err != nil {
		return r, err
	}
	defer rows.Close()
	r.Nodes = []NodeRun{}
	for rows.Next() {
		var n NodeRun
		if err = rows.Scan(&n.NodeID, &n.Status, &n.ChildRunID, &n.Output, &n.Error, &n.Branch, &n.StartedAt, &n.FinishedAt); err != nil {
			return r, err
		}
		r.Nodes = append(r.Nodes, n)
	}
	return r, rows.Err()
}
func (s *Service) ListRuns(ctx context.Context, wid string) ([]Run, error) {
	// History is a summary; large node outputs and complete snapshots belong to
	// GetRun, otherwise polling 100 graphs could repeatedly transfer hundreds of MB.
	return s.listRuns(ctx, strings.TrimSpace(wid), "", 100)
}

// ListRunsByTask returns recent executions started by this task. An empty
// taskID yields an empty list (it is not a request for every manual run).
func (s *Service) ListRunsByTask(ctx context.Context, taskID string, limit int) ([]Run, error) {
	taskID = strings.TrimSpace(taskID)
	if taskID == "" {
		return []Run{}, nil
	}
	return s.listRuns(ctx, "", taskID, limit)
}

func (s *Service) listRuns(ctx context.Context, wid, taskID string, limit int) ([]Run, error) {
	if limit <= 0 {
		limit = 10
	}
	if limit > 100 {
		limit = 100
	}
	// p: the earlier run whose answer this one repeated (answer_same_as), joined on its
	// primary key so a list row can mark "same as last time" without one query per row;
	// a deleted earlier run joins as NULL and the row is unmarked.
	q := `SELECT w.id,w.workflow_id,w.workflow_version,w.status,substr(w.input,1,240),w.provider,w.error,w.created_at,w.started_at,w.finished_at,w.task_id,w.trigger_kind,json_extract(w.snapshot_json,'$.name'),
		p.id,CASE WHEN p.finished_at<>'' THEN p.finished_at ELSE p.created_at END
		FROM workflow_runs w LEFT JOIN workflow_runs p ON w.answer_same_as<>'' AND p.id=w.answer_same_as`
	args := []any{}
	if taskID != "" {
		q += ` WHERE w.task_id=?`
		args = append(args, taskID)
	} else if wid != "" {
		q += ` WHERE w.workflow_id=?`
		args = append(args, wid)
	}
	q += ` ORDER BY w.created_at DESC,w.id DESC LIMIT ?`
	args = append(args, limit)
	rows, err := s.DB.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Run{}
	for rows.Next() {
		var r Run
		var name, sameID, sameAt sql.NullString
		if err = rows.Scan(&r.ID, &r.WorkflowID, &r.WorkflowVersion, &r.Status, &r.Input, &r.Provider, &r.Error, &r.CreatedAt, &r.StartedAt, &r.FinishedAt, &r.TaskID, &r.Trigger, &name, &sameID, &sameAt); err != nil {
			return nil, err
		}
		r.Snapshot.Name = name.String
		r.AnswerSameAs, r.AnswerSameAt = sameID.String, sameAt.String
		r.Nodes = []NodeRun{}
		out = append(out, r)
	}
	return out, rows.Err()
}

// errStoppedWithCaller: the caller's context ended the workflow run. The workflow
// run itself ends as it does for Stop, but its node runs
// were not stopped by the owner, so the runner keeps their generic cancellation.
var errStoppedWithCaller = errors.New("workflow stopped by user")

// Stop stops a workflow run on the owner's behalf.
func (s *Service) Stop(rid string) error {
	return s.stop(rid, ErrCanceled)
}

// StopWithCaller stops a workflow run whose caller no longer waits for it: the
// caller's context ended.
func (s *Service) StopWithCaller(rid string) error {
	return s.stop(rid, errStoppedWithCaller)
}

// taskTimeoutCause records which limit ended a workflow run. It is not
// ErrCanceled, so the node runs are not recorded as stopped by the owner.
type taskTimeoutCause string

func (e taskTimeoutCause) Error() string { return string(e) }

// StopWithTimeout stops a workflow run at its task's optional time limit (minutes
// > 0) or at its caller's deadline (minutes == 0).
func (s *Service) StopWithTimeout(rid string, minutes int) error {
	cause := taskTimeoutCause(policy.WorkflowTimeoutMsg)
	if minutes > 0 {
		cause = taskTimeoutCause(fmt.Sprintf("%s (%d min)", policy.TaskTimeoutMsg, minutes))
	}
	return s.stop(rid, cause)
}

func (s *Service) stop(rid string, cause error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if cancel := s.active[rid]; cancel != nil {
		ctx, done := context.WithTimeout(context.Background(), 3*time.Second)
		defer done()
		var status string
		if err := s.DB.QueryRowContext(ctx, `SELECT status FROM workflow_runs WHERE id=?`, rid).Scan(&status); err != nil {
			return err
		}
		if status != "queued" && status != "running" {
			return ErrNotActive
		}
		cancel(cause)
		return nil
	}
	return ErrNotActive
}

// WaitRun blocks until a run this service started has finished (at once when it is
// not running here). Canceling ctx stops waiting, not the run.
func (s *Service) WaitRun(ctx context.Context, rid string) error {
	s.mu.Lock()
	ch := s.done[rid]
	s.mu.Unlock()
	if ch == nil {
		return nil
	}
	select {
	case <-ch:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (s *Service) BeginShutdown() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closing = true
	for _, cancel := range s.active {
		cancel(ErrInterrupted)
	}
}
func (s *Service) Wait(ctx context.Context) error {
	done := make(chan struct{})
	go func() { s.wg.Wait(); close(done) }()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (s *Service) Recover(ctx context.Context) error {
	// Never interrupt executions owned by this live service.
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.active) != 0 {
		return errors.New("cannot recover workflows while executions are active")
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	at := now()
	if _, err = tx.ExecContext(ctx, `UPDATE workflow_run_nodes SET status='interrupted',error='workflow interrupted before completion',finished_at=? WHERE status IN ('pending','running','queued') AND workflow_run_id IN (SELECT id FROM workflow_runs WHERE status IN ('queued','running'))`, at); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE workflow_runs SET status='interrupted',error='workflow interrupted before completion; rerun explicitly',finished_at=? WHERE status IN ('queued','running')`, at); err != nil {
		return err
	}
	return tx.Commit()
}
func (s *Service) putNode(rid string, n NodeRun) error {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, err := s.DB.ExecContext(ctx, `UPDATE workflow_run_nodes SET status=?,child_run_id=?,output=?,error=?,branch=?,started_at=?,finished_at=? WHERE workflow_run_id=? AND node_id=?`, n.Status, n.ChildRunID, n.Output, n.Error, n.Branch, n.StartedAt, n.FinishedAt, rid, n.NodeID)
	return err
}
func (s *Service) putRun(rid, status, message string, started bool) error {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	q := `UPDATE workflow_runs SET status=?,error=?,finished_at=? WHERE id=?`
	if started {
		q = `UPDATE workflow_runs SET status=?,error=?,started_at=? WHERE id=?`
	}
	_, err := s.DB.ExecContext(ctx, q, status, message, now(), rid)
	return err
}
func (s *Service) report(err error) {
	if err != nil && s.OnError != nil {
		s.OnError(err)
	}
}
