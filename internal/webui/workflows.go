package webui

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"

	"github.com/Zhengmingming1/tidebot/internal/guard"
	"github.com/Zhengmingming1/tidebot/internal/tasksvc"
	"github.com/Zhengmingming1/tidebot/internal/workflow"
)

func workflowBody(w http.ResponseWriter, r *http.Request, v any) error {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return errors.New("expected one JSON object")
	}
	return nil
}
func workflowError(w http.ResponseWriter, err error) {
	var de *guard.DirError
	if errors.As(err, &de) { // the folder: same answers as the Run dialog
		writeJSON(w, 400, map[string]string{"error": err.Error(), "problem": de.Problem})
		return
	}
	if errors.Is(err, guard.ErrDirBusy) {
		writeJSON(w, 409, map[string]string{"error": err.Error(), "problem": "busy"})
		return
	}
	code := 400
	if errors.Is(err, workflow.ErrNotFound) {
		code = 404
	} else if errors.Is(err, workflow.ErrConflict) || errors.Is(err, workflow.ErrNotActive) {
		code = 409
	} else if errors.Is(err, workflow.ErrClosing) {
		code = 503
	}
	writeErrInfo(w, code, err.Error())
}

// workflowItem is a workflow in the list, with the tasks that run it on a schedule
// or by hand (their schedule and budgets are the workflow's "schedule / budget").
type workflowItem struct {
	workflow.Workflow
	Tasks []workflowTaskRef `json:"tasks"`
	// WorkspaceProblem is the guard.CheckRunDir problem of the current
	// definition's folder (moved, deleted, a file, or a sensitive folder), the
	// same check a run makes before it starts. Empty when the folder is fine
	// or the workflow has none (each run then gets its own scratch folder).
	WorkspaceProblem string `json:"workspace_problem,omitempty"`
	// SkillMissing lists the skill steps of the current definition that use a skill
	// (or a pinned version) that no longer exists, e.g. removed with its extension:
	// a run is refused (404 skill_missing) and a scheduled task pauses on its first
	// firing. Computed on every read, never stored.
	SkillMissing []string `json:"skill_missing,omitempty"`
}

type workflowTaskRef struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Cron    string `json:"cron"`
	Status  string `json:"status"`
	Version int    `json:"version"` // pinned workflow version (0 = current)
}

func (s *Server) workflowItems(ctx context.Context, list []workflow.Workflow) []workflowItem {
	byWF := map[string][]workflowTaskRef{}
	if s.deps.Tasks != nil {
		if tasks, err := s.deps.Tasks.List(ctx); err == nil {
			for _, v := range tasks {
				if v.Spec == nil || v.Spec.WorkflowID == "" || v.Task.Status == "archived" {
					continue
				}
				byWF[v.Spec.WorkflowID] = append(byWF[v.Spec.WorkflowID], workflowTaskRef{ID: v.Task.ID, Name: v.Task.Name, Cron: v.Task.CronExpr, Status: v.Task.Status, Version: v.Spec.WorkflowVersion})
			}
		}
	}
	out := make([]workflowItem, 0, len(list))
	seen := map[string]bool{}
	for _, w := range list {
		refs := byWF[w.ID]
		if refs == nil {
			refs = []workflowTaskRef{}
		}
		out = append(out, workflowItem{Workflow: w, Tasks: refs, WorkspaceProblem: s.workflowWorkspaceProblem(w.Definition.WorkspaceDir), SkillMissing: s.workflowSkillMissing(ctx, w.Definition, seen)})
	}
	return out
}

// workflowSkillMissing returns the ids of d's skill steps that bind a skill (or a
// pinned version) that is gone — the bindings a run's Prepare would fail to resolve.
// Bindings that do not validate are left to the run's own error.
func (s *Server) workflowSkillMissing(ctx context.Context, d workflow.Definition, seen map[string]bool) []string {
	if s.deps.DB == nil {
		return nil
	}
	var out []string
	for _, n := range d.Nodes {
		if n.Kind != "skill" {
			continue
		}
		bs, err := tasksvc.NormalizeBindings(n.SkillBindings)
		if err != nil {
			continue
		}
		for _, b := range bs {
			if s.skillGone(ctx, seen, b.SkillID, b.VersionID) { // follow → "" = current
				out = append(out, n.ID)
				break
			}
		}
	}
	return out
}

// workflowWorkspaceProblem checks a workflow's saved folder the way a run's
// Prepare does ("~" expanded, symlinks resolved, sensitive folders refused), so
// the library can mark a workflow that would be refused before Run is clicked.
// It only stats the path; nothing is created or changed.
func (s *Server) workflowWorkspaceProblem(dir string) string {
	ws := guard.ExpandHome(dir)
	if ws == "" {
		return ""
	}
	home, _ := os.UserHomeDir()
	appHome := ""
	if s.deps.Cfg != nil {
		appHome = s.deps.Cfg.HomeDir
	}
	_, prob := guard.CheckRunDir(ws, home, appHome)
	return prob
}

func (s *Server) handleWorkflows(w http.ResponseWriter, r *http.Request) {
	if s.deps.Workflows == nil {
		writeErrInfo(w, 503, "workflows unavailable")
		return
	}
	switch r.Method {
	case http.MethodGet:
		list, err := s.deps.Workflows.List(r.Context())
		if err != nil {
			workflowError(w, err)
			return
		}
		writeJSON(w, 200, s.workflowItems(r.Context(), list))
	case http.MethodPost:
		var d workflow.Definition
		if err := workflowBody(w, r, &d); err != nil {
			writeErrInfo(w, 400, "invalid workflow JSON")
			return
		}
		item, err := s.deps.Workflows.Save(r.Context(), "", 0, d)
		if err != nil {
			workflowError(w, err)
			return
		}
		writeJSON(w, 201, item)
	default:
		writeErr(w, 405, "GET or POST only")
	}
}
func (s *Server) handleWorkflowSub(w http.ResponseWriter, r *http.Request) {
	if s.deps.Workflows == nil {
		writeErrInfo(w, 503, "workflows unavailable")
		return
	}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/workflows/"), "/")
	if len(parts) < 1 || parts[0] == "" {
		writeErr(w, 404, "not found")
		return
	}
	wid := parts[0]
	if len(parts) == 2 && parts[1] == "run" {
		if r.Method != http.MethodPost {
			writeErr(w, 405, "POST only")
			return
		}
		var in struct {
			Input    string `json:"input"`
			Provider string `json:"provider"`
		}
		if err := workflowBody(w, r, &in); err != nil {
			writeErrInfo(w, 400, "invalid run JSON")
			return
		}
		if in.Provider == "" && s.deps.Cfg != nil {
			in.Provider = s.deps.Cfg.DefaultProvider
		}
		if s.deps.Reg != nil {
			if _, ok := s.deps.Reg.Get(in.Provider); !ok {
				writeErrInfo(w, 400, "unknown provider")
				return
			}
		}
		rid, err := s.deps.Workflows.Start(r.Context(), wid, in.Input, in.Provider)
		if errors.Is(err, ErrUnknownSkill) {
			// a node's skill (or pinned version) is gone, e.g. removed with its extension:
			// the same 404 skill_missing as a task's or a button's run (saving such a
			// workflow keeps its 400)
			writeJSON(w, 404, withErrInfo(map[string]any{"error": err.Error(), "code": "skill_missing"}))
			return
		}
		if err != nil {
			workflowError(w, err)
			return
		}
		writeJSON(w, 202, map[string]string{"run_id": rid})
		return
	}
	if len(parts) != 1 {
		writeErr(w, 404, "not found")
		return
	}
	switch r.Method {
	case http.MethodGet:
		item, err := s.deps.Workflows.Get(r.Context(), wid)
		if err != nil {
			workflowError(w, err)
			return
		}
		writeJSON(w, 200, s.workflowItems(r.Context(), []workflow.Workflow{item})[0])
	case http.MethodPut:
		var in struct {
			ExpectedVersion int                 `json:"expected_version"`
			Definition      workflow.Definition `json:"definition"`
		}
		if err := workflowBody(w, r, &in); err != nil {
			writeErrInfo(w, 400, "invalid workflow JSON")
			return
		}
		item, err := s.deps.Workflows.Save(r.Context(), wid, in.ExpectedVersion, in.Definition)
		if err != nil {
			workflowError(w, err)
			return
		}
		writeJSON(w, 200, item)
	case http.MethodDelete:
		if err := s.deps.Workflows.Delete(r.Context(), wid); err != nil {
			workflowError(w, err)
			return
		}
		writeJSON(w, 200, map[string]bool{"ok": true})
	default:
		writeErr(w, 405, "GET, PUT or DELETE only")
	}
}
func (s *Server) handleWorkflowRuns(w http.ResponseWriter, r *http.Request) {
	if s.deps.Workflows == nil {
		writeErrInfo(w, 503, "workflows unavailable")
		return
	}
	if r.Method != http.MethodGet {
		writeErr(w, 405, "GET only")
		return
	}
	list, err := s.deps.Workflows.ListRuns(r.Context(), r.URL.Query().Get("workflow_id"))
	if err != nil {
		workflowError(w, err)
		return
	}
	writeJSON(w, 200, s.workflowRunViews(r.Context(), list))
}
func (s *Server) handleWorkflowRunSub(w http.ResponseWriter, r *http.Request) {
	if s.deps.Workflows == nil {
		writeErrInfo(w, 503, "workflows unavailable")
		return
	}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/workflow-runs/"), "/")
	if len(parts) < 1 || parts[0] == "" {
		writeErr(w, 404, "not found")
		return
	}
	if len(parts) == 2 && parts[1] == "answer-diff" {
		if r.Method != http.MethodGet {
			writeErr(w, 405, "GET only")
			return
		}
		s.workflowAnswerDiff(w, r, parts[0])
		return
	}
	if len(parts) == 2 && parts[1] == "stop" {
		if r.Method != http.MethodPost {
			writeErr(w, 405, "POST only")
			return
		}
		if err := s.deps.Workflows.Stop(parts[0]); err != nil {
			workflowError(w, err)
			return
		}
		writeJSON(w, 200, map[string]bool{"ok": true})
		return
	}
	if len(parts) != 1 {
		writeErr(w, 404, "not found")
		return
	}
	if r.Method != http.MethodGet {
		writeErr(w, 405, "GET only")
		return
	}
	run, err := s.deps.Workflows.GetRun(r.Context(), parts[0])
	if err != nil {
		workflowError(w, err)
		return
	}
	out := s.workflowRunViews(r.Context(), []workflow.Run{run})[0]
	out.AnswerSame = s.workflowAnswerSame(r.Context(), run.ID)
	// the final answer (what a task's notice carries) once the run is over, and for a task's
	// run the earlier answer "compare with last time" diffs it against
	if run.Status != "queued" && run.Status != "running" {
		out.Result, out.ResultTruncated = workflow.Answer(run)
		if out.Result != "" && run.TaskID != "" {
			if pid, _, err := s.deps.Workflows.PrevAnswer(r.Context(), run.TaskID, run.ID, run.CreatedAt); err == nil && pid != "" {
				out.AnswerPrev = &answerSameDTO{RunID: pid, At: s.workflowRunAt(r.Context(), pid)}
			}
		}
	}
	writeJSON(w, 200, out)
}

func (s *Server) workflowRunAt(ctx context.Context, rid string) string {
	var at string
	if rid == "" {
		return ""
	}
	_ = s.deps.DB.QueryRowContext(ctx, `SELECT CASE WHEN finished_at<>'' THEN finished_at ELSE created_at END FROM workflow_runs WHERE id=?`, rid).Scan(&at)
	return at
}

// workflowAnswerDiff: the execution's answer against the task's previous answer, as
// /api/runs/{id}/answer-diff is for a skill task's run.
func (s *Server) workflowAnswerDiff(w http.ResponseWriter, r *http.Request, rid string) {
	run, err := s.deps.Workflows.GetRun(r.Context(), rid)
	if err != nil {
		workflowError(w, err)
		return
	}
	cur, _ := workflow.Answer(run)
	var pid, prev string
	if cur != "" && run.TaskID != "" {
		if pid, prev, err = s.deps.Workflows.PrevAnswer(r.Context(), run.TaskID, run.ID, run.CreatedAt); err != nil {
			writeErr(w, 500, "query failed")
			return
		}
	}
	writeJSON(w, 200, answerDiffOut(pid, s.workflowRunAt(r.Context(), pid), prev, cur))
}

// workflowAnswerSame is the task's earlier workflow run whose answer this run repeated
// (whitespace ignored; stored when the run finished), with when that run finished.
func (s *Server) workflowAnswerSame(ctx context.Context, rid string) *answerSameDTO {
	var same, at string
	if s.deps.DB.QueryRowContext(ctx, `SELECT answer_same_as FROM workflow_runs WHERE id=?`, rid).Scan(&same) != nil || same == "" {
		return nil
	}
	if s.deps.DB.QueryRowContext(ctx, `SELECT CASE WHEN finished_at<>'' THEN finished_at ELSE created_at END FROM workflow_runs WHERE id=?`, same).Scan(&at) != nil {
		return nil // that run was deleted
	}
	return &answerSameDTO{RunID: same, At: at}
}

// workflowRunDTO adds error codes to an execution, so the page can show stored
// English errors (also on executions recorded before codes existed) in its language.
// TaskName is the task that started the run, when task_id is set and the task still exists.
type workflowRunDTO struct {
	workflow.Run
	TaskName  string            `json:"task_name,omitempty"`
	ErrorInfo *errInfo          `json:"error_info,omitempty"`
	Nodes     []workflowNodeDTO `json:"nodes"`
	// AnswerSame: the task's earlier run whose answer this one repeated (execution page and
	// the run lists, where it is a small check mark)
	AnswerSame *answerSameDTO `json:"answer_same,omitempty"`
	// Result: the final answer (workflow.Answer), only on the execution page once it ended;
	// AnswerPrev: the task's earlier answer it is compared with, as on a run's page
	Result          string         `json:"result,omitempty"`
	ResultTruncated bool           `json:"result_truncated,omitempty"`
	AnswerPrev      *answerSameDTO `json:"answer_prev,omitempty"`
}
type workflowNodeDTO struct {
	workflow.NodeRun
	ErrorInfo *errInfo `json:"error_info,omitempty"`
	// QueueWait: as on the step's run, why a queued step waits without a place in
	// line ("budget" = waiting for a sibling step's daily budget hold).
	QueueWait string `json:"queue_wait,omitempty"`
}

// workflowRunView explains the run's and each step's error for the provider the run
// used (base: providerBaseLookup; every step runs on it), as the engine decided
// whether to retry the step.
func workflowRunView(r workflow.Run, base func(string) string) workflowRunDTO {
	out := workflowRunDTO{Run: r, ErrorInfo: explainAtProvider(explainError(r.Error), r.Error, r.Provider, base),
		Nodes: make([]workflowNodeDTO, len(r.Nodes))}
	for i, n := range r.Nodes {
		out.Nodes[i] = workflowNodeDTO{NodeRun: n, ErrorInfo: explainAtProvider(explainError(n.Error), n.Error, r.Provider, base)}
	}
	return out
}

func (s *Server) workflowRunViews(ctx context.Context, runs []workflow.Run) []workflowRunDTO {
	ids := make([]string, 0, len(runs))
	for _, r := range runs {
		ids = append(ids, r.TaskID)
	}
	names := taskNamesByID(ctx, s.deps.DB, ids)
	out := make([]workflowRunDTO, len(runs))
	base := s.providerBaseLookup(ctx)
	for i, r := range runs {
		out[i] = workflowRunView(r, base)
		for j := range out[i].Nodes {
			if n := &out[i].Nodes[j]; n.Status == "queued" && n.ChildRunID != "" {
				n.QueueWait = s.queueWait(n.ChildRunID)
			}
		}
		out[i].TaskName = names[r.TaskID]
		if r.AnswerSameAs != "" {
			out[i].AnswerSame = &answerSameDTO{RunID: r.AnswerSameAs, At: r.AnswerSameAt}
		}
	}
	return out
}

func taskNamesByID(ctx context.Context, db *sql.DB, ids []string) map[string]string {
	out := map[string]string{}
	if db == nil {
		return out
	}
	seen := map[string]struct{}{}
	uniq := make([]string, 0, len(ids))
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		uniq = append(uniq, id)
	}
	if len(uniq) == 0 {
		return out
	}
	q := `SELECT id, name FROM tasks WHERE id IN (?` + strings.Repeat(",?", len(uniq)-1) + `)`
	args := make([]any, len(uniq))
	for i, id := range uniq {
		args[i] = id
	}
	rows, err := db.QueryContext(ctx, q, args...)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			return out
		}
		out[id] = name
	}
	return out
}
