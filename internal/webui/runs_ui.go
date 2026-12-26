package webui

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/cost"
	"github.com/Zhengmingming1/tidebot/internal/guard"
	"github.com/Zhengmingming1/tidebot/internal/policy"
	"github.com/Zhengmingming1/tidebot/internal/tasksvc"
)

// rerun: POST /api/runs/<id>/rerun — a task run reruns the task; an ad-hoc run reruns its prompt.
// The answer carries the new run's id (see writeStarted).
func (s *Server) rerun(w http.ResponseWriter, r *http.Request, id string) {
	// the whole prompt: the list preview ends in "…" after 300 bytes
	runs, err := s.queryRunsFull(r.Context(), "WHERE r.id=?", id)
	if err != nil || len(runs) == 0 {
		writeErr(w, 404, "run not found")
		return
	}
	run := runs[0]
	var bindings []tasksvc.SkillBinding
	var source *tasksvc.SkillSetSource
	if run.TaskID == "" && s.deps.Skills != nil {
		bindings, err = s.deps.Skills.RunBindings(r.Context(), id)
		if err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		if len(bindings) == 0 {
			bindings = nil
		}
		if snapshot, e := s.deps.Skills.RunSource(r.Context(), id); e != nil {
			writeErr(w, 500, e.Error())
			return
		} else if snapshot != nil {
			source = snapshot.SkillSetSource
		}
	}
	var newID string
	if run.TaskDeleted {
		// the task was deleted after this run: rerunning "by task" has nothing to run
		writeJSON(w, 404, map[string]string{"error": "task was deleted", "code": "task_deleted"})
		return
	}
	if run.TaskID != "" {
		if s.deps.RunTask == nil {
			writeErr(w, 503, "runner not available")
			return
		}
		if newID, err = s.deps.RunTask(run.TaskID, cost.BucketProduction); err != nil {
			writeStartErr(w, 400, err)
			return
		}
	} else if len(bindings) > 0 || run.SkillID != "" || run.RunMode != "" || run.Effort != "" {
		if s.deps.StartRun == nil {
			writeErr(w, 503, "runner not available")
			return
		}
		ws := run.Workspace
		if run.RunMode == "" || s.internalDir(ws) {
			ws = "" // skill or command run in a scratch folder
		}
		if newID, err = s.deps.StartRun(RunRequest{Prompt: run.Prompt, Provider: run.Provider, SkillID: run.SkillID,
			VersionID: run.SkillVerID, SkillBindings: bindings, SkillSetSource: source, Workspace: ws, Mode: run.RunMode, Effort: run.Effort}); err != nil {
			writeStartErr(w, 400, err)
			return
		}
	} else {
		if s.deps.QuickRun == nil {
			writeErr(w, 503, "runner not available")
			return
		}
		if newID, err = s.deps.QuickRun(run.Prompt, run.Provider); err != nil {
			writeStartErr(w, 400, err)
			return
		}
	}
	s.writeStarted(w, newID)
}

// writeStartErr answers a start that was refused before its run existed. The
// working folder's problems answer as in the Run dialog ("problem" for the page's
// own text): 400 with guard's problem, 409 "busy" when another run is changing the
// folder. Anything else is status with the message.
func writeStartErr(w http.ResponseWriter, status int, err error) {
	var de *guard.DirError
	switch {
	case errors.As(err, &de):
		writeJSON(w, 400, map[string]string{"error": err.Error(), "problem": de.Problem})
	case errors.Is(err, guard.ErrDirBusy):
		writeJSON(w, 409, map[string]string{"error": err.Error(), "problem": "busy"})
	case errors.Is(err, tasksvc.ErrTaskArchived):
		// deleted (elsewhere, or between the page load and the click)
		writeJSON(w, 404, map[string]string{"error": err.Error(), "code": "task_deleted"})
	case errors.Is(err, tasksvc.ErrTaskNotFound):
		writeJSON(w, 404, map[string]string{"error": err.Error(), "code": "not_found"})
	case errors.Is(err, ErrUnknownSkill):
		// the skill (or its pinned version) is gone, e.g. removed with its extension
		writeJSON(w, 404, map[string]string{"error": err.Error(), "code": "skill_missing"})
	default:
		writeErr(w, status, err.Error())
	}
}

// writeStarted answers a start request: 202 with the new run's id when its row exists
// already, so the UI opens exactly that run. A run waiting for a free slot also gets
// its place in line (queue_pos, 1 = next).
func (s *Server) writeStarted(w http.ResponseWriter, runID string) {
	out := map[string]any{"ok": true}
	if runID != "" {
		out["run_id"] = runID
		if n := s.queuePos(runID); n > 0 {
			out["queue_pos"] = n
		}
	}
	writeJSON(w, 202, out)
}

func (s *Server) queueWait(runID string) string {
	if s.deps.QueueWait == nil {
		return ""
	}
	return s.deps.QueueWait(runID)
}

func (s *Server) queuePos(runID string) int {
	if s.deps.QueuePos == nil {
		return 0
	}
	return s.deps.QueuePos(runID)
}

// stopRun: POST /api/runs/<id>/stop — a queued run leaves the line, a running one is
// killed; both end as canceled ("stopped: by user"). 409 once the run has finished.
func (s *Server) stopRun(w http.ResponseWriter, r *http.Request, id string) {
	if s.deps.StopRun == nil {
		writeErr(w, 503, "runner not available")
		return
	}
	was, err := s.deps.StopRun(id)
	switch {
	case err == nil:
		writeJSON(w, 202, map[string]any{"ok": true, "was": was})
	case was == "":
		writeErr(w, 404, "run not found")
	default:
		writeErr(w, 409, "run is not queued or running")
	}
}

type beat struct {
	ID         string  `json:"id"`
	Status     string  `json:"status"`
	At         string  `json:"at"`
	DurationMS int64   `json:"duration_ms"`
	CostUSD    float64 `json:"cost_usd"`
}

// heartbeats returns the last n runs per active/paused task, oldest first.
func (s *Server) heartbeats(ctx context.Context, n int) (map[string][]beat, error) {
	return s.recentBeats(ctx, "t.status IN ('active','paused')", n)
}

// recentBeats returns the last n runs of every task matching taskWhere (a fixed condition
// on tasks t, no user input), oldest first per task. Each task reads its newest n entries
// of idx_runs_task_created and stops (the rowid is in the index, so the inner query never
// touches the table), then only those rows are fetched. The ROW_NUMBER() OVER (PARTITION
// BY task_id) it replaces numbered — and copied, prompt and answer included — every run
// ever made before keeping 10 per task: ~230 ms per call at 50 000 runs, now ~0.1 ms.
// Idea: louislam/uptime-kuma server/client.js (sendHeartbeatList: per monitor ORDER BY
// time DESC LIMIT 100 on the (monitor_id, time) index, db/old_migrations/
// patch-improve-performance.sql) and sendHeartbeatLists (narrow column list, join on the
// picked ids instead of reading whole rows).
func (s *Server) recentBeats(ctx context.Context, taskWhere string, n int) (map[string][]beat, error) {
	rows, err := s.deps.DB.QueryContext(ctx, `SELECT r.task_id, r.id, r.status, r.created_at, COALESCE(r.duration_ms,0), `+s.runAmt("r.")+`
FROM tasks t JOIN runs r ON r.rowid IN (SELECT rowid FROM runs WHERE task_id = t.id ORDER BY created_at DESC, id DESC LIMIT ?)
WHERE `+taskWhere+` ORDER BY r.task_id, r.created_at ASC, r.id ASC`, n)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]beat{}
	for rows.Next() {
		var tid string
		var b beat
		if err := rows.Scan(&tid, &b.ID, &b.Status, &b.At, &b.DurationMS, &b.CostUSD); err != nil {
			return nil, err
		}
		out[tid] = append(out[tid], b)
	}
	return out, rows.Err()
}

// handleDashboard: GET /api/dashboard — running now, next 24h, KPIs, heartbeat bars.
func (s *Server) handleDashboard(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	running, err := s.queryRuns(ctx, "WHERE r.status IN ('queued','running') ORDER BY r.created_at DESC, r.id DESC LIMIT 20")
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	now := time.Now()
	next, _ := s.upcoming(ctx, 24*time.Hour, 12)
	next = s.promisedRuns(ctx, next, now, now.Add(24*time.Hour), 12)
	beats, err := s.heartbeats(ctx, 20)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	type trow struct {
		ID     string `json:"id"`
		Name   string `json:"name"`
		Status string `json:"status"`
		Beats  []beat `json:"beats"`
		// paused rows: why and when (the pill's word and tooltip)
		PauseKind   string `json:"pause_kind,omitempty"`
		PauseDetail string `json:"pause_detail,omitempty"`
		PausedAt    string `json:"paused_at,omitempty"`
		BreakerAt   int    `json:"breaker_at,omitempty"`
		// active rows: what the next run would find gone (see taskSkillMissing)
		SkillMissing []string `json:"skill_missing,omitempty"`
		Workflow     bool     `json:"workflow,omitempty"`
	}
	tasks := []trow{}
	seen, steps := map[string]bool{}, map[string][]string{}
	rows, err := s.deps.DB.QueryContext(ctx, `SELECT id, name, status, pause_kind, pause_detail, COALESCE(paused_at, '') FROM tasks WHERE status IN ('active','paused') ORDER BY name`)
	if err == nil {
		for rows.Next() {
			var t trow
			if rows.Scan(&t.ID, &t.Name, &t.Status, &t.PauseKind, &t.PauseDetail, &t.PausedAt) == nil {
				if t.Status != "paused" {
					t.PauseKind, t.PauseDetail, t.PausedAt = "", "", ""
				} else if t.PauseKind == tasksvc.PauseBreaker {
					t.BreakerAt = policy.BreakerThreshold
				}
				t.Beats = beats[t.ID]
				if t.Beats == nil {
					t.Beats = []beat{}
				}
				tasks = append(tasks, t)
			}
		}
		rows.Close()
	}
	// After the rows are closed: the pool has one connection, and reading a task
	// takes one too (inside the loop it would wait for itself forever).
	if s.deps.Tasks != nil {
		for i := range tasks {
			t := &tasks[i]
			if t.Status == "paused" {
				continue
			}
			if v, err := s.deps.Tasks.Get(ctx, t.ID); err == nil {
				if m := s.taskSkillMissing(ctx, toTaskDTO(v), v.Spec, seen, steps); len(m) > 0 {
					t.SkillMissing, t.Workflow = m, v.Spec != nil && v.Spec.WorkflowID != ""
				}
			}
		}
	}
	start := time.Now().In(s.loc())
	day := time.Date(start.Year(), start.Month(), start.Day(), 0, 0, 0, 0, s.loc()).UTC().Format(time.RFC3339)
	var total, ok int
	_ = s.deps.DB.QueryRowContext(ctx, `SELECT COUNT(1), COALESCE(SUM(CASE WHEN status='succeeded' THEN 1 ELSE 0 END),0) FROM runs WHERE created_at >= ?`, day).Scan(&total, &ok)
	sum, _ := s.deps.Cost.Summary(ctx, "")
	var maxUSD float64
	for _, b := range sum.Budgets {
		if b.Scope == "global" && b.Period == "day" {
			maxUSD = b.MaxUSD
		}
	}
	out := map[string]any{
		"running": running, "next": next, "tasks": tasks,
		"kpi": map[string]any{"runs_today": total, "succeeded_today": ok, "spent_today": sum.TotalUSD, "budget_usd": maxUSD},
	}
	if s.deps.SchedPause != nil {
		out["sched_pause"] = s.deps.SchedPause(ctx)
	}
	writeJSON(w, 200, out)
}
