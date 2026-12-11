package webui

import (
	"context"

	"net/http"

	"sort"

	"time"

	"github.com/robfig/cron/v3"

	"github.com/Zhengmingming1/tidebot/internal/scheduler"
)

// ---------- schedule ----------

type scheduleItem struct {
	TaskID   string `json:"task_id"`
	TaskName string `json:"task_name"`
	At       string `json:"at"`
	Cron     string `json:"cron"`
	// Skipped: this run was skipped by hand (still listed, dimmed, so it can be put back).
	Skipped bool `json:"skipped,omitempty"`
	// QuietUntil: the run falls in quiet hours and starts when they end (RFC3339 UTC).
	QuietUntil string `json:"quiet_until,omitempty"`
	// SkillMissing: what this task's firing would find gone (see taskSkillMissing), so
	// the home page's "Next 24 hours" can say the run will pause the task instead of
	// listing it like any other. Workflow: the task runs a workflow (tooltip wording).
	SkillMissing []string `json:"skill_missing,omitempty"`
	Workflow     bool     `json:"workflow,omitempty"`
}

var cronParser = cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow | cron.Descriptor)

func (s *Server) upcoming(ctx context.Context, horizon time.Duration, max int) ([]scheduleItem, error) {
	rows, err := s.deps.DB.QueryContext(ctx, `SELECT id, name, cron_expr, skip_runs FROM tasks WHERE status='active' AND cron_expr <> ''`)
	if err != nil {
		return nil, err
	}
	type t3 struct{ id, name, expr, skips string }
	var list []t3
	for rows.Next() {
		var x t3
		if err := rows.Scan(&x.id, &x.name, &x.expr, &x.skips); err != nil {
			rows.Close()
			return nil, err
		}
		list = append(list, x)
	}
	rows.Close()
	now := time.Now().In(s.loc())
	end := now.Add(horizon)
	out := []scheduleItem{}
	for _, x := range list {
		sch, err := cronParser.Parse(x.expr)
		if err != nil {
			continue
		}
		skipped := map[string]bool{}
		for _, k := range scheduler.ParseSkips(x.skips) {
			skipped[k] = true
		}
		next := now
		for i := 0; i < 6; i++ {
			next = scheduler.NextIn(sch, next, s.loc())
			if next.IsZero() || next.After(end) {
				break
			}
			at := next.UTC().Format(time.RFC3339)
			it := scheduleItem{TaskID: x.id, TaskName: x.name, At: at, Cron: x.expr, Skipped: skipped[at]}
			if s.deps.QuietAt != nil {
				if in, qe := s.deps.QuietAt(next); in {
					it.QuietUntil = qe.UTC().Format(time.RFC3339)
				}
			}
			out = append(out, it)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].At < out[j].At })
	if len(out) > max {
		out = out[:max]
	}
	s.markScheduleSkillMissing(ctx, out)
	return out, nil
}

// markScheduleSkillMissing fills SkillMissing / Workflow of the upcoming runs that are
// listed (after the cut), one task lookup per distinct task.
func (s *Server) markScheduleSkillMissing(ctx context.Context, items []scheduleItem) {
	if s.deps.Tasks == nil || len(items) == 0 {
		return
	}
	type gone struct {
		names []string
		wf    bool
	}
	byTask := map[string]gone{}
	seen, steps := map[string]bool{}, map[string][]string{}
	for i := range items {
		id := items[i].TaskID
		g, ok := byTask[id]
		if !ok {
			if v, err := s.deps.Tasks.Get(ctx, id); err == nil {
				g.names = s.taskSkillMissing(ctx, toTaskDTO(v), v.Spec, seen, steps)
				g.wf = v.Spec != nil && v.Spec.WorkflowID != ""
			}
			byTask[id] = g
		}
		if len(g.names) > 0 {
			items[i].SkillMissing, items[i].Workflow = g.names, g.wf
		}
	}
}

func (s *Server) handleSchedule(w http.ResponseWriter, r *http.Request) {
	items, err := s.upcoming(r.Context(), 7*24*time.Hour, limitParam(r, 20, 100))
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"items": items, "timezone": s.loc().String()})
}

// ---------- overview (home) ----------

func (s *Server) handleOverview(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	sched, _ := s.upcoming(ctx, 48*time.Hour, 4)
	runs, err := s.queryRuns(ctx, "ORDER BY r.created_at DESC LIMIT 8")
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	sum, _ := s.deps.Cost.Summary(ctx, "")
	var maxUSD float64
	for _, b := range sum.Budgets {
		if b.Scope == "global" && b.Period == "day" {
			maxUSD = b.MaxUSD
		}
	}
	// budgets reset at next local midnight of the configured timezone
	reset := s.deps.Cost.ResetsAt()
	var active int
	_ = s.deps.DB.QueryRowContext(ctx, `SELECT COUNT(1) FROM runs WHERE status IN ('queued','running')`).Scan(&active)
	writeJSON(w, 200, map[string]any{
		"buttons":  s.buttonViews(ctx, s.loadButtons(ctx)),
		"schedule": sched,
		"runs":     runs,
		"spend": map[string]any{
			"used_usd": sum.TotalUSD, "max_usd": maxUSD, "currency": sum.Currency, "tokens": sum.TotalTokens,
			"by_bucket": sum.ByBucket, "resets_at": reset.UTC().Format(time.RFC3339), "timezone": sum.Timezone,
		},
		"active_runs": active,
		"timezone":    s.loc().String(),
	})
}
