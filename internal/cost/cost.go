// Package cost enforces run/task/global budgets and records a cost ledger.
package cost

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/db"
	"github.com/Zhengmingming1/tidebot/internal/id"
	"github.com/Zhengmingming1/tidebot/internal/pricing"
)

const (
	BucketProduction   = "production"
	BucketCanary       = "canary"
	BucketOptimization = "optimization"
	BucketDryRun       = "dry_run"
	BucketAssist       = "assist" // amendments / consolidation
)

// Budget describes a spending limit.
type Budget struct {
	ID        string
	Scope     string // global|task|bucket
	ScopeID   string
	Period    string // run|day
	MaxUSD    sql.NullFloat64
	MaxTokens sql.NullInt64
	Action    string
	WarnAtPct int
	Bucket    string // optional filter; empty = all buckets for scope
	Currency  string // currency of MaxUSD (USD|CNY)
}

// Service manages budgets and ledger.
type Service struct {
	DB  *sql.DB
	Log *slog.Logger
	// Loc is the timezone whose midnight resets daily budgets (default time.Local).
	Loc *time.Location
	// LocFn, when set, wins over Loc (the timezone can change at runtime).
	LocFn func() *time.Location
	// Now is overridable for tests.
	Now func() time.Time
	// FX returns the display currency and fixed exchange rate (nil = DefaultFX).
	FX func() pricing.FX

	holds   holdSet    // caps of admitted runs not yet spent (see hold.go)
	admitMu sync.Mutex // ReserveRun: check and hold as one step
}

// GetFX returns the current display currency / rate.
func (s *Service) GetFX() pricing.FX {
	if s.FX != nil {
		f := s.FX()
		if f.Validate() == nil {
			return f
		}
	}
	return pricing.DefaultFX
}

// AmountExpr is a SQL expression converting a ledger row's native amount into
// currency to at the fixed rate. col is the table alias prefix ("" or "l.").
// The returned string contains only constants we format ourselves.
func AmountExpr(f pricing.FX, to, col string) string {
	// rows without a source predate tidebot pricing: only usd is meaningful
	return fmt.Sprintf("(CASE WHEN %[1]ssource='' THEN %[1]susd*%[3]g WHEN %[1]scurrency='CNY' THEN %[1]samount*%[2]g ELSE %[1]samount*%[3]g END)",
		col, f.Factor(pricing.CNY, to), f.Factor(pricing.USD, to))
}

// ConvertBudgets rewrites every budget into currency to (used when the user
// changes the display currency).
func (s *Service) ConvertBudgets(ctx context.Context, f pricing.FX, to string) error {
	for _, from := range []string{pricing.USD, pricing.CNY} {
		if from == to {
			continue
		}
		if _, err := s.DB.ExecContext(ctx, `UPDATE budgets SET max_usd = max_usd * ?, currency=?, updated_at=? WHERE currency=?`,
			f.Factor(from, to), to, nowUTC(), from); err != nil {
			return err
		}
	}
	return nil
}

func New(db *sql.DB, log *slog.Logger) *Service {
	if log == nil {
		log = slog.Default()
	}
	return &Service{DB: db, Log: log}
}

func nowUTC() string { return time.Now().UTC().Format(time.RFC3339) }

func (s *Service) loc() *time.Location {
	if s.LocFn != nil {
		if l := s.LocFn(); l != nil {
			return l
		}
	}
	if s.Loc != nil {
		return s.Loc
	}
	return time.Local
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Today returns the current local day (YYYY-MM-DD) in the configured timezone.
func (s *Service) Today() string { return s.now().In(s.loc()).Format("2006-01-02") }

// DayBounds returns [start, end) of the local calendar day containing t in loc.
// It handles DST days (23h/25h) correctly.
func DayBounds(t time.Time, loc *time.Location) (time.Time, time.Time) {
	lt := t.In(loc)
	start := time.Date(lt.Year(), lt.Month(), lt.Day(), 0, 0, 0, 0, loc)
	end := time.Date(lt.Year(), lt.Month(), lt.Day()+1, 0, 0, 0, 0, loc)
	return start, end
}

// ResetsAt returns the next local midnight when daily budgets reset.
func (s *Service) ResetsAt() time.Time {
	_, end := DayBounds(s.now(), s.loc())
	return end
}

// dayRange converts a local day string into UTC RFC3339 bounds for created_at.
func (s *Service) dayRange(day string) (string, string, error) {
	d, err := time.ParseInLocation("2006-01-02", day, s.loc())
	if err != nil {
		return "", "", fmt.Errorf("bad day %q", day)
	}
	st, en := DayBounds(d, s.loc())
	return st.UTC().Format(time.RFC3339), en.UTC().Format(time.RFC3339), nil
}

// DayRange is the exported form of dayRange.
func (s *Service) DayRange(day string) (string, string, error) { return s.dayRange(day) }

// EnsureDefaults seeds the single global daily monetary budget if missing.
func (s *Service) EnsureDefaults(ctx context.Context) error {
	defaults := []Budget{
		{Scope: "global", Period: "day", MaxUSD: sql.NullFloat64{Float64: 5, Valid: true}, Action: "pause_notify", WarnAtPct: 80},
	}
	f := s.GetFX()
	for _, b := range defaults {
		if b.MaxUSD.Valid {
			b.MaxUSD.Float64 = roundMoney(f.Convert(b.MaxUSD.Float64, pricing.USD, f.Display))
		}
		var n int
		_ = s.DB.QueryRowContext(ctx, `
SELECT COUNT(1) FROM budgets WHERE scope=? AND scope_id=? AND period=? AND bucket=?`,
			b.Scope, b.ScopeID, b.Period, b.Bucket).Scan(&n)
		if n > 0 {
			continue
		}
		now := nowUTC()
		_, err := s.DB.ExecContext(ctx, `
INSERT INTO budgets(id, scope, scope_id, period, max_usd, max_tokens, action, warn_at_pct, bucket, created_at, updated_at, currency)
VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`,
			id.New("bud"), b.Scope, b.ScopeID, b.Period, b.MaxUSD, b.MaxTokens, b.Action, b.WarnAtPct, b.Bucket, now, now, f.Display)
		if err != nil {
			return err
		}
	}
	return nil
}

// BudgetWarning describes one budget scope that has crossed its warn_at_pct threshold.
type BudgetWarning struct {
	Scope   string // "global" or "task"
	ScopeID string // "" for global, task ID for task
	Metric  string // "money" or "tokens"
	Detail  string
}

// CheckResult is the outcome of a pre-run budget check.
type CheckResult struct {
	LimitSources []string // applicable nonzero limits, stable machine-readable labels

	OK           bool
	Reason       string
	Warn         bool
	WarnDetail   string
	Warnings     []BudgetWarning
	RunMaxTokens int64   // effective remaining token cap; zero means unlimited
	RunMaxUSD    float64 // per-run cap, in Currency (name kept for compatibility)
	Currency     string  // display currency of RunMaxUSD
	BreachScope  string
	BreachAction string
	// Held (ReserveRun only): the budget is not used up, but what is left is held
	// by runs already going. Not the task's fault: skipped, the task stays on.
	Held bool
}

func (r *CheckResult) addWarning(scope, scopeID, metric, detail string) {
	r.Warn = true
	if r.WarnDetail == "" {
		r.WarnDetail = detail
	}
	r.Warnings = append(r.Warnings, BudgetWarning{
		Scope:   scope,
		ScopeID: scopeID,
		Metric:  metric,
		Detail:  detail,
	})
}

// CheckBeforeRun validates global/task daily caps and returns per-run max.
// runMaxUSD is an optional USD cap: 0 means no per-run cap, only what budgets
// the owner set apply. The result (0 = unlimited) is in the display currency.
func (s *Service) CheckBeforeRun(ctx context.Context, taskID, bucket string, runMaxUSD float64) (CheckResult, error) {
	if bucket == "" {
		bucket = BucketProduction
	}
	if runMaxUSD < 0 {
		runMaxUSD = 0
	}
	f := s.GetFX()
	out := CheckResult{OK: true, RunMaxUSD: f.Convert(runMaxUSD, pricing.USD, f.Display), Currency: f.Display}

	// Per-run budget row (scope=task period=run) can tighten runMaxUSD
	if taskID != "" {
		if b, err := s.findBudget(ctx, "task", taskID, "run", ""); err == nil && b.MaxUSD.Valid && b.MaxUSD.Float64 > 0 {
			out.RunMaxUSD = lowerCap(out.RunMaxUSD, f.Convert(b.MaxUSD.Float64, b.Currency, f.Display))
		}
	}

	checks := []struct {
		scope, scopeID, period, buck string
	}{
		{"global", "", "day", ""},
	}
	if taskID != "" {
		checks = append(checks, struct{ scope, scopeID, period, buck string }{"task", taskID, "day", ""})
	}

	day := s.Today()
	for _, c := range checks {
		b, err := s.findBudget(ctx, c.scope, c.scopeID, c.period, c.buck)
		if err == sql.ErrNoRows {
			continue
		}
		if err != nil {
			return out, err
		}
		usedUSD, usedTok, err := s.sumDay(ctx, day, c.scope, c.scopeID, c.buck, b.Currency)
		if err != nil {
			return out, err
		}
		if b.MaxUSD.Valid && b.MaxUSD.Float64 > 0 {
			pct := usedUSD / b.MaxUSD.Float64 * 100
			if usedUSD >= b.MaxUSD.Float64 {
				out.OK = false
				out.Reason = fmt.Sprintf("%s/%s daily %s cap reached (%.4f/%.4f)", c.scope, c.scopeID, b.Currency, usedUSD, b.MaxUSD.Float64)
				out.BreachScope = c.scope
				out.BreachAction = b.Action
				return out, nil
			}
			if b.WarnAtPct > 0 && pct >= float64(b.WarnAtPct) {
				out.addWarning(c.scope, c.scopeID, "money", fmt.Sprintf("%s spend at %.0f%% of daily %s cap", c.scope, pct, b.Currency))
			}
			out.RunMaxUSD = lowerCap(out.RunMaxUSD, f.Convert(b.MaxUSD.Float64-usedUSD, b.Currency, f.Display))
		}
		if c.scope == "task" && b.MaxTokens.Valid && b.MaxTokens.Int64 > 0 {
			if usedTok >= b.MaxTokens.Int64 {
				out.OK = false
				out.Reason = fmt.Sprintf("%s/%s daily token cap reached (%d/%d)", c.scope, c.scopeID, usedTok, b.MaxTokens.Int64)
				out.BreachScope = c.scope
				out.BreachAction = b.Action
				return out, nil
			}
			if b.WarnAtPct > 0 {
				pct := float64(usedTok) / float64(b.MaxTokens.Int64) * 100
				if pct >= float64(b.WarnAtPct) {
					out.addWarning(c.scope, c.scopeID, "tokens", fmt.Sprintf("%s token spend at %.0f%% of daily token cap", c.scope, pct))
				}
			}
		}
	}
	return out, nil
}

// FindBudget returns the budget row for a scope (sql.ErrNoRows when there is none).
func (s *Service) FindBudget(ctx context.Context, scope, scopeID, period, bucket string) (Budget, error) {
	return s.findBudget(ctx, scope, scopeID, period, bucket)
}

func (s *Service) findBudget(ctx context.Context, scope, scopeID, period, bucket string) (Budget, error) {
	row := s.DB.QueryRowContext(ctx, `
SELECT id, scope, scope_id, period, max_usd, max_tokens, action, warn_at_pct, bucket, currency
FROM budgets WHERE scope=? AND scope_id=? AND period=? AND bucket=?`, scope, scopeID, period, bucket)
	var b Budget
	err := row.Scan(&b.ID, &b.Scope, &b.ScopeID, &b.Period, &b.MaxUSD, &b.MaxTokens, &b.Action, &b.WarnAtPct, &b.Bucket, &b.Currency)
	return b, err
}

// sumDay returns spend (in currency cur) and tokens for a local day.
func (s *Service) sumDay(ctx context.Context, day, scope, scopeID, bucket, cur string) (usd float64, tokens int64, err error) {
	st, en, err := s.dayRange(day)
	if err != nil {
		return 0, 0, err
	}
	if cur == "" {
		cur = pricing.USD
	}
	q := `SELECT COALESCE(SUM(` + AmountExpr(s.GetFX(), cur, "") + `),0), COALESCE(SUM(tokens),0) FROM cost_ledger WHERE (accounting_day = ? OR (accounting_day IS NULL AND created_at >= ? AND created_at < ?))`
	args := []any{day, st, en}
	if scope == "task" && scopeID != "" {
		q += ` AND task_id=?`
		args = append(args, scopeID)
	}
	if bucket != "" {
		q += ` AND bucket=?`
		args = append(args, bucket)
	}
	err = s.DB.QueryRowContext(ctx, q, args...).Scan(&usd, &tokens)
	return
}

// Record writes a USD ledger row after a run finishes (legacy callers).
func (s *Service) Record(ctx context.Context, runID, taskID, bucket string, usd float64, inTok, outTok int) error {
	return s.RecordEntry(ctx, Entry{RunID: runID, TaskID: taskID, Bucket: bucket, Amount: usd, Currency: pricing.USD,
		Source: pricing.SourceClaude, Input: int64(inTok), Output: int64(outTok)})
}

// Entry is one run's ledger row.
type Entry struct {
	AccountingAt  time.Time // optional launch timestamp; freezes daily accounting
	AccountingDay string    // optional YYYY-MM-DD in launch timezone

	RunID, TaskID, Bucket string
	Provider, Model       string
	Amount                float64
	Currency, Source      string
	Input, Output         int64
	CacheRead, CacheWrite int64
	Requests              int64
}

// EntryFromCost builds an Entry from a computed cost.
func EntryFromCost(runID, taskID, bucket, provider, model string, c pricing.Cost) Entry {
	return Entry{RunID: runID, TaskID: taskID, Bucket: bucket, Provider: provider, Model: model,
		Amount: c.Amount, Currency: c.Currency, Source: c.Source,
		Input: c.Totals.Input, Output: c.Totals.Output, CacheRead: c.Totals.CacheRead, CacheWrite: c.Totals.CacheWrite, Requests: c.Totals.Requests}
}

// RecordEntry writes (or replaces) a run's ledger row. tokens counts every
// token type, so token caps and subscription quotas see cache traffic too.
func (s *Service) RecordEntry(ctx context.Context, e Entry) error {
	s.admitMu.Lock()
	defer s.admitMu.Unlock()
	return s.recordEntry(ctx, e)
}

func (s *Service) recordEntry(ctx context.Context, e Entry) error {
	if e.Bucket == "" {
		e.Bucket = BucketProduction
	}
	if e.Currency == "" {
		e.Currency = pricing.USD
	}
	usd := s.GetFX().Convert(e.Amount, e.Currency, pricing.USD)
	tokens := e.Input + e.Output + e.CacheRead + e.CacheWrite
	now := e.AccountingAt
	if now.IsZero() {
		now = s.now()
	}
	day := now.In(s.loc()).Format("2006-01-02")
	if e.AccountingDay != "" {
		if _, err := time.Parse("2006-01-02", e.AccountingDay); err != nil {
			return fmt.Errorf("invalid accounting day: %w", err)
		}
		day = e.AccountingDay
	}
	_, err := s.DB.ExecContext(ctx, `
INSERT INTO cost_ledger(run_id, bucket, task_id, usd, tokens, input_tokens, output_tokens, day, month, created_at,
  amount, currency, source, provider, model, cache_read_tokens, cache_write_tokens, requests, accounting_day)
VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
ON CONFLICT(run_id) DO UPDATE SET usd=excluded.usd, tokens=excluded.tokens,
  input_tokens=excluded.input_tokens, output_tokens=excluded.output_tokens, amount=excluded.amount,
  currency=excluded.currency, source=excluded.source, provider=excluded.provider, model=excluded.model,
  cache_read_tokens=excluded.cache_read_tokens, cache_write_tokens=excluded.cache_write_tokens, requests=excluded.requests`,
		e.RunID, e.Bucket, nullEmpty(e.TaskID), usd, tokens, e.Input, e.Output, day,
		day[:7], now.UTC().Format(time.RFC3339),
		e.Amount, e.Currency, e.Source, e.Provider, e.Model, e.CacheRead, e.CacheWrite, e.Requests, nullEmpty(e.AccountingDay))
	return err
}

// QuotaUsage returns tokens and requests a provider used within the quota
// window ending now (5h|day|week|month; rolling for 5h, calendar otherwise).
func (s *Service) QuotaUsage(ctx context.Context, provider, window string) (tokens, requests int64, since time.Time, err error) {
	now := s.now().In(s.loc())
	switch window {
	case "5h":
		since = now.Add(-5 * time.Hour)
	case "week":
		d, _ := DayBounds(now, s.loc())
		wd := (int(d.Weekday()) + 6) % 7 // Monday start
		since = d.AddDate(0, 0, -wd)
	case "month":
		since = time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, s.loc())
	default:
		since, _ = DayBounds(now, s.loc())
	}
	err = s.DB.QueryRowContext(ctx, `SELECT COALESCE(SUM(tokens),0), COALESCE(SUM(requests),0) FROM cost_ledger WHERE provider=? AND created_at >= ?`,
		provider, since.UTC().Format(time.RFC3339)).Scan(&tokens, &requests)
	return
}

func roundMoney(v float64) float64 { return float64(int64(v*100+0.5)) / 100 }

func nullEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// LogBreach records a budget event and a notification (log channel).
func (s *Service) LogBreach(ctx context.Context, scope, scopeID, bucket, kind, detail, action string) error {
	_, err := s.DB.ExecContext(ctx, `
INSERT INTO budget_events(id, at, scope, scope_id, bucket, kind, detail, action_taken)
VALUES(?,?,?,?,?,?,?,?)`, id.New("bev"), nowUTC(), scope, scopeID, bucket, kind, detail, action)
	if err != nil {
		return err
	}
	_, err = s.DB.ExecContext(ctx, `
INSERT INTO notifications(id, event, ref, body, status, created_at)
VALUES(?,?,?,?, 'logged', ?)`, id.New("ntf"), "budget_"+kind, scope+":"+scopeID, detail, nowUTC())
	if err != nil {
		return err
	}
	s.Log.Warn("budget event", "scope", scope, "scope_id", scopeID, "kind", kind, "detail", detail, "action", action)
	return nil
}

// PauseTask marks a task paused for budget reasons and records the reason
// (pause_kind 'budget'); a task that is paused already keeps its first reason.
func (s *Service) PauseTask(ctx context.Context, taskID, reason string) error {
	if len(reason) > 300 {
		reason = strings.ToValidUTF8(reason[:300], "")
	}
	now := nowUTC()
	_, err := s.DB.ExecContext(ctx, `
UPDATE tasks SET status='paused', pause_kind='budget', pause_detail=?, paused_at=?, updated_at=?
WHERE id=? AND status <> 'paused'`, reason, now, now, taskID)
	return err
}

// SpendSummary aggregates spend for dashboards / agentctl.
type SpendSummary struct {
	Day         string             `json:"day"`
	Timezone    string             `json:"timezone"`
	ResetsAt    string             `json:"resets_at"`
	Currency    string             `json:"currency"`
	TotalUSD    float64            `json:"total_usd"` // in Currency
	TotalTokens int64              `json:"total_tokens"`
	ByBucket    map[string]float64 `json:"by_bucket_usd"`
	ByBucketTok map[string]int64   `json:"by_bucket_tokens"`
	Budgets     []BudgetView       `json:"budgets"`
}

type BudgetView struct {
	Scope     string  `json:"scope"`
	ScopeID   string  `json:"scope_id"`
	Period    string  `json:"period"`
	Bucket    string  `json:"bucket"`
	MaxUSD    float64 `json:"max_usd"` // in Currency
	Currency  string  `json:"currency"`
	MaxTokens int64   `json:"max_tokens"`
	UsedUSD   float64 `json:"used_usd"`
	// HeldUSD: unspent caps of runs going now (in Currency), HeldRuns: how many.
	HeldUSD   float64 `json:"held_usd"`
	HeldRuns  int     `json:"held_runs"`
	UsedTok   int64   `json:"used_tokens"`
	Action    string  `json:"action"`
	WarnAtPct int     `json:"warn_at_pct"`
}

// Summary returns today's spend and budget usage.
func (s *Service) Summary(ctx context.Context, day string) (SpendSummary, error) {
	if day == "" {
		day = s.Today()
	}
	f := s.GetFX()
	out := SpendSummary{Currency: f.Display, Day: day, Timezone: s.loc().String(), ResetsAt: s.ResetsAt().UTC().Format(time.RFC3339),
		ByBucket: map[string]float64{}, ByBucketTok: map[string]int64{}}
	st, en, err := s.dayRange(day)
	if err != nil {
		return out, err
	}
	rows, err := s.DB.QueryContext(ctx, `
SELECT bucket, COALESCE(SUM(`+AmountExpr(f, f.Display, "")+`),0), COALESCE(SUM(tokens),0) FROM cost_ledger WHERE (accounting_day = ? OR (accounting_day IS NULL AND created_at >= ? AND created_at < ?)) GROUP BY bucket`, day, st, en)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var b string
		var u float64
		var t int64
		if err := rows.Scan(&b, &u, &t); err != nil {
			return out, err
		}
		out.ByBucket[b] = u
		out.ByBucketTok[b] = t
		out.TotalUSD += u
		out.TotalTokens += t
	}
	brows, err := s.DB.QueryContext(ctx, `
SELECT scope, scope_id, period, bucket, COALESCE(max_usd,0), COALESCE(max_tokens,0), action, warn_at_pct, currency FROM budgets WHERE scope IN ('global','task')`)
	if err != nil {
		return out, err
	}
	defer brows.Close()
	var buds []BudgetView
	type raw struct {
		Scope, ScopeID, Period, Bucket, Action, Cur string
		MaxUSD                                      float64
		MaxTokens                                   int64
		Warn                                        int
	}
	var list []raw
	for brows.Next() {
		var r raw
		if err := brows.Scan(&r.Scope, &r.ScopeID, &r.Period, &r.Bucket, &r.MaxUSD, &r.MaxTokens, &r.Action, &r.Warn, &r.Cur); err != nil {
			return out, err
		}
		list = append(list, r)
	}
	brows.Close()
	for _, r := range list {
		if r.Scope == "global" {
			r.MaxTokens = 0
		}
		usedUSD, usedTok, _ := s.sumDay(ctx, day, r.Scope, r.ScopeID, r.Bucket, f.Display)
		var held float64
		var heldN int
		if r.Period == "day" && day == s.Today() {
			held, heldN = s.Held(r.Scope, r.ScopeID, r.Bucket, f.Display)
		}
		buds = append(buds, BudgetView{HeldUSD: held, HeldRuns: heldN,
			Scope: r.Scope, ScopeID: r.ScopeID, Period: r.Period, Bucket: r.Bucket, Currency: f.Display,
			MaxUSD: f.Convert(r.MaxUSD, r.Cur, f.Display), MaxTokens: r.MaxTokens, UsedUSD: usedUSD, UsedTok: usedTok, Action: r.Action, WarnAtPct: r.Warn,
		})
	}
	out.Budgets = buds
	return out, nil
}

// UpsertBudget creates or updates a budget row.
// MaxUSD is taken in b.Currency (default: the display currency).
func (s *Service) UpsertBudget(ctx context.Context, b Budget) error {
	if b.Scope != "global" && b.Scope != "task" {
		return fmt.Errorf("unsupported budget scope %q: use global or task", b.Scope)
	}
	if b.Scope == "global" && (b.Period != "day" || b.ScopeID != "" || b.Bucket != "" || (b.MaxTokens.Valid && b.MaxTokens.Int64 != 0)) {
		return fmt.Errorf("global budget supports only a daily monetary limit")
	}
	if b.Scope == "global" {
		b.MaxTokens = sql.NullInt64{}
	}
	mu := db.CostPolicyMutex(s.DB)
	mu.Lock()
	defer mu.Unlock()
	s.admitMu.Lock()
	defer s.admitMu.Unlock()
	now := nowUTC()
	if b.Currency == "" {
		b.Currency = s.GetFX().Display
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var existing string
	err = tx.QueryRowContext(ctx, `SELECT id FROM budgets WHERE scope=? AND scope_id=? AND period=? AND bucket=?`, b.Scope, b.ScopeID, b.Period, b.Bucket).Scan(&existing)
	if err == sql.ErrNoRows {
		_, err = tx.ExecContext(ctx, `INSERT INTO budgets(id,scope,scope_id,period,max_usd,max_tokens,action,warn_at_pct,bucket,created_at,updated_at,currency) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`, id.New("bud"), b.Scope, b.ScopeID, b.Period, b.MaxUSD, b.MaxTokens, nullDefault(b.Action, "pause_notify"), nullInt(b.WarnAtPct, 80), b.Bucket, now, now, b.Currency)
	} else if err == nil {
		_, err = tx.ExecContext(ctx, `UPDATE budgets SET max_usd=?,max_tokens=?,action=?,warn_at_pct=?,updated_at=?,currency=? WHERE id=?`, b.MaxUSD, b.MaxTokens, nullDefault(b.Action, "pause_notify"), nullInt(b.WarnAtPct, 80), now, b.Currency, existing)
	}
	if err != nil {
		return err
	}
	if b.Scope == "task" {
		if _, err = tx.ExecContext(ctx, `UPDATE tasks SET cost_policy_revision=cost_policy_revision+1 WHERE id=?`, b.ScopeID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func nullDefault(s, d string) string {
	if s == "" {
		return d
	}
	return s
}
func nullInt(v, d int) int {
	if v == 0 {
		return d
	}
	return v
}

// Location returns the timezone used for daily budget boundaries.
func (s *Service) Location() *time.Location { return s.loc() }
