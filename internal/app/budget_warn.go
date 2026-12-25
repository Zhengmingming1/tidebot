package app

import (
	"strings"
	"sync"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/cost"
)

// budgetWarnState remembers which budget scopes have already emitted a
// budget_warning event today, scoped to one App instance and cleared on day
// rollover so old days do not accumulate.
type budgetWarnState struct {
	mu   sync.Mutex
	day  string
	seen map[string]struct{}
}

func (s *budgetWarnState) mark(day, key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.day != day {
		s.day = day
		s.seen = make(map[string]struct{})
	}
	if _, dup := s.seen[key]; dup {
		return false
	}
	s.seen[key] = struct{}{}
	return true
}

// warnBudget logs and emits at most one budget_warning event per scope/task/metric per day.
func (a *App) warnBudget(chk cost.CheckResult) {
	if len(chk.Warnings) == 0 {
		if chk.Warn && chk.WarnDetail != "" {
			a.Log.Warn("budget warning", "detail", chk.WarnDetail)
			a.warnOnce(chk.WarnDetail)
		}
		return
	}
	for _, w := range chk.Warnings {
		a.Log.Warn("budget warning", "scope", w.Scope, "scope_id", w.ScopeID, "metric", w.Metric, "detail", w.Detail)
		a.warnOnceScope(w.Scope, w.ScopeID, w.Metric, w.Detail)
	}
}

// warnOnce emits one budget_warning event per scope per day when spend crosses warn_at_pct.
func (a *App) warnOnce(detail string) {
	scope := detail
	if i := strings.Index(detail, " "); i > 0 {
		scope = detail[:i]
	}
	a.warnOnceScope(scope, "", "money", detail)
}

func (a *App) warnOnceScope(scope, scopeID, metric, detail string) {
	a.warnOnceAt(time.Now(), scope, scopeID, metric, detail)
}

func (a *App) warnOnceAt(now time.Time, scope, scopeID, metric, detail string) {
	if metric == "" {
		metric = "money"
	}
	day := now.In(a.Loc()).Format("2006-01-02")
	key := scope + "|" + scopeID + "|" + metric
	if !a.budgetWarn.mark(day, key) {
		return
	}
	ev := Event{Kind: EventBudgetWarning, Detail: detail}
	if scope == "task" && scopeID != "" {
		ev.TaskID = scopeID
		ev.TaskName = a.taskName(scopeID)
		if ev.TaskName != "" {
			ev.Detail = ev.TaskName + ": " + detail
		}
	}
	a.Events.Emit(ev)
}
