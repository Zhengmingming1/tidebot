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
	// Kind: a run promised outside the schedule (Home's "next 24 hours" only, see
	// promisedRuns): "retry" (At = when, Attempt = which retry), "power" (runs once
	// power is back; Since = when it was held back) or "catchup" (the slot Since came
	// due in quiet hours and runs at At, when they end). Empty = a scheduled slot.
	Kind    string `json:"kind,omitempty"`
	Attempt int    `json:"attempt,omitempty"`
	Since   string `json:"since,omitempty"`
	// Why: kind "sched" only: "paused", "quiet", or "" when the hold is over.
	Why string `json:"why,omitempty"`
	// Until: kind "sched" only: when the hold is known to end (RFC3339 UTC); empty
	// when all schedules are paused with no end time.
	Until string `json:"until,omitempty"`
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

// promisedRuns adds to Home's upcoming slots the runs tidebot has promised outside
// the schedule: a pending automatic retry, a run held back until power is back and a
// slot held by the quiet hours in effect now. All three were invisible here: a task
// whose 23:00 slot waited for 08:00 (quiet hours), for a retry at 09:05 or for the
// charger showed only its next regular slot, so the owner ran it by hand. Paused tasks
// are left out (none of these runs while a task is paused); a held quiet slot replaces
// the task's later slots in the same window, which fold into that one run.
func (s *Server) promisedRuns(ctx context.Context, list []scheduleItem, now, end time.Time, max int) []scheduleItem {
	var holds map[string]TaskHold
	if s.deps.TaskHolds != nil {
		holds = s.deps.TaskHolds()
	}
	var quiet map[string]time.Time
	var quietEnd time.Time
	if s.deps.QuietHeld != nil && s.deps.QuietAt != nil {
		if in, qe := s.deps.QuietAt(now); in {
			quietEnd = qe
			quiet = s.deps.QuietHeld(ctx, now)
		}
	}
	if len(holds) == 0 && len(quiet) == 0 {
		return list
	}
	type t2 struct{ name, cron string }
	names := map[string]t2{}
	rows, err := s.deps.DB.QueryContext(ctx, `SELECT id, name, cron_expr FROM tasks WHERE status='active'`)
	if err != nil {
		return list
	}
	for rows.Next() {
		var id string
		var x t2
		if rows.Scan(&id, &x.name, &x.cron) == nil {
			if _, h := holds[id]; h {
				names[id] = x
			} else if _, q := quiet[id]; q {
				names[id] = x
			}
		}
	}
	rows.Close()
	utc := func(t time.Time) string { return t.UTC().Format(time.RFC3339) }
	out := make([]scheduleItem, 0, len(list)+len(holds)+len(quiet))
	qe := utc(quietEnd)
	for _, it := range list {
		if _, held := quiet[it.TaskID]; held && it.QuietUntil == qe && !it.Skipped {
			if _, ok := names[it.TaskID]; ok {
				continue
			}
		}
		out = append(out, it)
	}
	var extra []scheduleItem
	for id, h := range holds {
		x, ok := names[id]
		if !ok {
			continue
		}
		if !h.RetryAt.IsZero() && !h.RetryAt.After(end) {
			extra = append(extra, scheduleItem{TaskID: id, TaskName: x.name, Cron: x.cron, At: utc(h.RetryAt), Kind: "retry", Attempt: h.RetryAttempt})
		}
		if !h.PowerSince.IsZero() {
			// no time of its own: listed first, as the next thing that runs once plugged in
			extra = append(extra, scheduleItem{TaskID: id, TaskName: x.name, Cron: x.cron, At: utc(now), Kind: "power", Since: utc(h.PowerSince)})
		}
		if !h.SchedSince.IsZero() {
			// At = when the hold ends, if known; otherwise now (listed first, like power)
			at := h.SchedUntil
			if at.IsZero() || at.Before(now) {
				at = now
			}
			if !at.After(end) {
				extra = append(extra, scheduleItem{TaskID: id, TaskName: x.name, Cron: x.cron, At: utc(at), Kind: "sched", Since: utc(h.SchedSince), Why: h.SchedWhy, Until: utcOrEmpty(h.SchedUntil)})
			}
		}
	}
	for id, slot := range quiet {
		if x, ok := names[id]; ok && !quietEnd.After(end) {
			extra = append(extra, scheduleItem{TaskID: id, TaskName: x.name, Cron: x.cron, At: qe, QuietUntil: qe, Kind: "catchup", Since: utc(slot)})
		}
	}
	if len(extra) == 0 {
		return out
	}
	s.markScheduleSkillMissing(ctx, extra)
	out = append(out, extra...)
	// stable: at the same minute the promised run (no kind last) keeps a fixed order
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].At != out[j].At {
			return out[i].At < out[j].At
		}
		if out[i].Kind != out[j].Kind {
			return out[i].Kind > out[j].Kind
		}
		return out[i].TaskName < out[j].TaskName
	})
	if len(out) > max {
		out = out[:max]
	}
	return out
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

func utcOrEmpty(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}
