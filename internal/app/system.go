package app

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"github.com/Zhengmingming1/tidebot/internal/contextplan"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/buildinfo"
	"github.com/Zhengmingming1/tidebot/internal/cost"
	"github.com/Zhengmingming1/tidebot/internal/db"
	"github.com/Zhengmingming1/tidebot/internal/guard"
	"github.com/Zhengmingming1/tidebot/internal/runner"
	"github.com/Zhengmingming1/tidebot/internal/workflow"
)

// --- retention ---------------------------------------------------------------

// RetentionPolicy: run logs 30 d, artifacts 90 d, finished workflow execution
// history 90 d (0 = keep forever; see pruneRows), idle chat transcripts,
// session scratch folders, and unused empty chats follow log days (orphan
// transcripts and leftover folders are always removed), always keep the newest
// 20 runs per task, never touch runs flagged important, and cap
// logs+artifacts at 10 GB.
type RetentionPolicy struct {
	LogDays         int   `json:"log_days"`
	ArtifactDays    int   `json:"artifact_days"`
	WorkflowRunDays int   `json:"workflow_run_days"`
	KeepPerTask     int   `json:"keep_per_task"`
	MaxTotalBytes   int64 `json:"max_total_bytes"`
}

// DefaultRetention is the suggested policy.
var DefaultRetention = RetentionPolicy{LogDays: 30, ArtifactDays: 90, WorkflowRunDays: 90, KeepPerTask: 20, MaxTotalBytes: 10 << 30}

// RetentionReport says what was deleted.
type RetentionReport struct {
	DeletedFiles int   `json:"deleted_files"`
	FreedBytes   int64 `json:"freed_bytes"`
	TotalBytes   int64 `json:"total_bytes"`
	DeletedRows  int64 `json:"deleted_rows"` // old log rows trimmed from the database (see rowprune.go)
}

type runFile struct {
	runID string
	path  string
	size  int64
	mod   time.Time
	kind  string // log | artifact | chat
	// packed: a gzipped run log (<run_id>.log.gz)
	packed bool
}

// ApplyRetention deletes old run logs/artifacts, idle/orphan chat transcripts,
// leftover folders of deleted sessions, the scratch folder (work/) of sessions
// idle longer than LogDays, and unused empty chats (origin "chat", no turns,
// title, bindings, proposals, draft or workspace) older than LogDays. Named
// chats, chats continued from a run, and anything the user started or bound
// stay. A zero LogDays/ArtifactDays keeps that kind forever (orphan chat
// transcripts and leftover session folders are still removed); a zero
// MaxTotalBytes means no cap on logs+artifacts.
func (a *App) ApplyRetention(ctx context.Context, p RetentionPolicy, now time.Time) (RetentionReport, error) {
	plan, err := a.planRetention(ctx, p, now)
	if err != nil {
		return RetentionReport{}, err
	}
	rep := RetentionReport{TotalBytes: plan.TotalBytes}
	// Re-check just before deleting scratch folders: a turn may have started
	// after the plan was built. Mid-turn deletion would surprise the user.
	busy := a.runningChatIDs(ctx)
	for _, f := range plan.del {
		if f.kind == "session-work" && (busy == nil || busy[f.runID]) {
			continue
		}
		ok := os.RemoveAll(f.path) == nil
		if f.kind == "chat" {
			// Subagent transcripts / tool results sit beside the .jsonl.
			_ = os.RemoveAll(strings.TrimSuffix(f.path, ".jsonl"))
		}
		if ok {
			rep.DeletedFiles++
			rep.FreedBytes += f.size
		} else if f.kind == "log" || f.kind == "artifact" {
			rep.TotalBytes += f.size
		}
	}
	a.removeEmptyChatProjectDirs()
	// After file deletes so an empty session's already-planned scratch folder
	// is counted once. The row is removed only if it is still unused.
	n, err := a.pruneEmptyChatSessions(ctx, p, now)
	if err != nil {
		return rep, err
	}
	rep.DeletedRows += n
	return rep, nil
}

type retentionPlan struct {
	del        []runFile
	FreeBytes  int64
	TotalBytes int64 // logs+artifacts left after the plan runs
}

// planRetention decides what ApplyRetention would delete, without touching anything.
// Important runs, the newest KeepPerTask runs of each task and runs still queued or
// running are never selected. Chat transcripts and session scratch folders for
// answering sessions are kept; orphans and long-idle ones follow LogDays
// (see planChatTranscriptRetention and planChatSessionDirRetention).
func (a *App) planRetention(ctx context.Context, p RetentionPolicy, now time.Time) (retentionPlan, error) {
	return a.planRetentionScan(ctx, p, now, a.scanStorage())
}

// planRetentionScan plans from an existing scan (StorageUsage shares its own).
func (a *App) planRetentionScan(ctx context.Context, p RetentionPolicy, now time.Time, scan *storageScan) (retentionPlan, error) {
	var plan retentionPlan
	protected := map[string]bool{}
	addIDs := func(q string, args ...any) error {
		rows, err := a.DB.QueryContext(ctx, q, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r string
			if rows.Scan(&r) == nil {
				protected[r] = true
			}
		}
		return rows.Err()
	}
	if err := addIDs(`SELECT run_id FROM run_flags WHERE important=1`); err != nil {
		return plan, err
	}
	if err := addIDs(`SELECT id FROM runs WHERE status IN ('queued','running')`); err != nil {
		return plan, err
	}
	if p.KeepPerTask > 0 {
		if err := addIDs(`SELECT id FROM (SELECT id, ROW_NUMBER() OVER (PARTITION BY COALESCE(task_id,'') ORDER BY created_at DESC) AS rn FROM runs) WHERE rn <= ?`, p.KeepPerTask); err != nil {
			return plan, err
		}
	}
	files := scan.runs
	var kept []runFile
	for _, f := range files {
		days := p.LogDays
		if f.kind == "artifact" {
			days = p.ArtifactDays
		}
		if !protected[f.runID] && days > 0 && now.Sub(f.mod) > time.Duration(days)*24*time.Hour {
			plan.del = append(plan.del, f)
			plan.FreeBytes += f.size
			continue
		}
		kept = append(kept, f)
		plan.TotalBytes += f.size
	}
	if p.MaxTotalBytes > 0 && plan.TotalBytes > p.MaxTotalBytes {
		sort.Slice(kept, func(i, j int) bool { return kept[i].mod.Before(kept[j].mod) })
		for _, f := range kept {
			if plan.TotalBytes <= p.MaxTotalBytes {
				break
			}
			if protected[f.runID] {
				continue
			}
			plan.del = append(plan.del, f)
			plan.FreeBytes += f.size
			plan.TotalBytes -= f.size
		}
	}
	if err := a.planChatTranscriptRetention(ctx, p, now, scan.transcripts, &plan); err != nil {
		return plan, err
	}
	if err := a.planChatSessionDirRetention(ctx, p, now, scan, &plan); err != nil {
		return plan, err
	}
	return plan, nil
}

// planChatSessionDirRetention adds session folders under <data>/chat-sessions.
// Folders whose session row is gone are removed whole (scratch + skill draft):
// DeleteChatSession already tries to remove them, but a file still held open
// (Windows, a process a command left running) or a crash in between left them
// on disk. Live sessions idle longer than LogDays (0 = keep) have only their
// scratch folder (work/) cleared; the session row, turn history and draft stay.
// Sessions still answering a turn are left alone. Folders are listed before
// the rows are read: a session created meanwhile inserts its row before its
// folder exists, so it is never taken for an orphan.
func (a *App) planChatSessionDirRetention(ctx context.Context, p RetentionPolicy, now time.Time, scan *storageScan, plan *retentionPlan) error {
	if !scan.sessionsOK || len(scan.sessions) == 0 {
		return nil
	}
	live := map[string]chatSessionRef{}
	rows, err := a.DB.QueryContext(ctx, `SELECT id, status, updated_at FROM chat_sessions`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var id, status, updated string
		if err = rows.Scan(&id, &status, &updated); err != nil {
			rows.Close()
			return err
		}
		live[safeChatID(id)] = chatSessionRef{status: status, updatedAt: parseRetentionTime(updated, now)}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	root := a.chatSessionsDir()
	for _, e := range scan.sessions {
		name := e.name
		if !e.dir || safeChatID(name) != name {
			continue
		}
		dir := filepath.Join(root, name)
		ref, ok := live[name]
		if !ok {
			e.measure(root)
			size, mod := e.size, e.mod
			plan.del = append(plan.del, runFile{runID: name, path: dir, size: size, mod: mod, kind: "session"})
			plan.FreeBytes += size
			continue
		}
		if ref.status == "running" || p.LogDays <= 0 {
			continue
		}
		if now.Sub(ref.updatedAt) <= time.Duration(p.LogDays)*24*time.Hour {
			continue
		}
		work := a.chatScratchDir(name)
		var size int64
		var mod time.Time
		if e.measured { // StorageUsage already walked this folder
			if !e.work {
				continue
			}
			size, mod = e.workSize, e.workMod
		} else {
			fi, err := os.Lstat(work)
			if err != nil || !fi.IsDir() {
				continue
			}
			size, mod = dirSize(work)
		}
		if size <= 0 {
			continue
		}
		plan.del = append(plan.del, runFile{runID: name, path: work, size: size, mod: mod, kind: "session-work"})
		plan.FreeBytes += size
	}
	return nil
}

// runningChatIDs is the set of sessions currently answering a turn. A nil map
// means the status could not be read, so scratch-folder cleanup should wait.
func (a *App) runningChatIDs(ctx context.Context) map[string]bool {
	rows, err := a.DB.QueryContext(ctx, `SELECT id FROM chat_sessions WHERE status='running'`)
	if err != nil {
		return nil
	}
	out := map[string]bool{}
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			out[safeChatID(id)] = true
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil
	}
	return out
}

// parseRetentionTime reads a session's updated_at. An unparseable stamp is
// treated as now so age-based cleanup leaves that session alone.
func parseRetentionTime(s string, now time.Time) time.Time {
	ts, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		ts, err = time.Parse(time.RFC3339, s)
	}
	if err != nil {
		return now
	}
	return ts
}

// chatSessionRef is a live session's status and idle clock.
type chatSessionRef struct {
	status    string
	updatedAt time.Time
}

// planChatTranscriptRetention adds orphan and long-idle Claude Code transcripts
// under <data>/claude-config/projects to the plan. Orphans (no chat_sessions row)
// always go; idle sessions follow LogDays (0 = keep). Sessions still answering a
// turn keep their transcript. Losing a transcript only forces the next turn to
// reseed (--session-id); the chat_sessions row and turn history stay.
func (a *App) planChatTranscriptRetention(ctx context.Context, p RetentionPolicy, now time.Time, files []runFile, plan *retentionPlan) error {
	live := map[string]chatSessionRef{}
	rows, err := a.DB.QueryContext(ctx, `SELECT claude_session_id, status, updated_at FROM chat_sessions WHERE claude_session_id <> ''`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var csid, status, updated string
		if err = rows.Scan(&csid, &status, &updated); err != nil {
			rows.Close()
			return err
		}
		if !isUUID(csid) {
			continue
		}
		live[csid] = chatSessionRef{status: status, updatedAt: parseRetentionTime(updated, now)}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, f := range files {
		ref, ok := live[f.runID]
		if ok && ref.status == "running" {
			continue
		}
		drop := !ok // orphan: session row gone (or never linked)
		if !drop && p.LogDays > 0 && now.Sub(ref.updatedAt) > time.Duration(p.LogDays)*24*time.Hour {
			drop = true
		}
		if drop {
			plan.del = append(plan.del, f)
			plan.FreeBytes += f.size
		}
	}
	return nil
}

// chatTranscriptFiles lists Claude Code session transcripts tidebot owns
// (<data>/claude-config/projects/<folder>/<uuid>.jsonl) and sizes each with its
// companion directory (subagent / tool-result sidecars).
func (a *App) chatTranscriptFiles() []runFile {
	root := filepath.Join(a.claudeConfigDir(), "projects")
	ents, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	var files []runFile
	for _, e := range ents {
		if !e.IsDir() {
			continue
		}
		dir := filepath.Join(root, e.Name())
		kids, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, k := range kids {
			name := k.Name()
			if k.IsDir() || !strings.HasSuffix(name, ".jsonl") {
				continue
			}
			csid := strings.TrimSuffix(name, ".jsonl")
			if !isUUID(csid) {
				continue
			}
			p := filepath.Join(dir, name)
			fi, err := k.Info()
			if err != nil || !fi.Mode().IsRegular() {
				continue
			}
			size := fi.Size()
			mod := fi.ModTime()
			if side := strings.TrimSuffix(p, ".jsonl"); side != p {
				if s, m := dirSize(side); s > 0 {
					size += s
					if m.After(mod) {
						mod = m
					}
				}
			}
			files = append(files, runFile{runID: csid, path: p, size: size, mod: mod, kind: "chat"})
		}
	}
	return files
}

// removeEmptyChatProjectDirs drops empty folders left under projects/ after
// transcript cleanup (Claude Code keys folders by workspace path encoding).
func (a *App) removeEmptyChatProjectDirs() {
	root := filepath.Join(a.claudeConfigDir(), "projects")
	ents, err := os.ReadDir(root)
	if err != nil {
		return
	}
	for _, e := range ents {
		if !e.IsDir() {
			continue
		}
		dir := filepath.Join(root, e.Name())
		kids, err := os.ReadDir(dir)
		if err == nil && len(kids) == 0 {
			_ = os.Remove(dir)
		}
	}
}

// runFiles lists run transcripts (<data>/runs/<id>.log) and artifact folders
// (<data>/artifacts/<id>/) with their size and newest modification time.
func (a *App) runFiles() []runFile {
	var files []runFile
	logDir := filepath.Join(a.Cfg.DataDir, "runs")
	if ents, err := os.ReadDir(logDir); err == nil {
		for _, e := range ents {
			if fi, err := e.Info(); err == nil && fi.Mode().IsRegular() {
				id, ok := runner.LogRunID(e.Name())
				if !ok {
					id = e.Name()
				}
				files = append(files, runFile{runID: id, path: filepath.Join(logDir, e.Name()), size: fi.Size(), mod: fi.ModTime(), kind: "log", packed: strings.HasSuffix(e.Name(), runner.GzSuffix)})
			}
		}
	}
	artDir := filepath.Join(a.Cfg.DataDir, "artifacts")
	if ents, err := os.ReadDir(artDir); err == nil {
		for _, e := range ents {
			size, mod := dirSize(filepath.Join(artDir, e.Name()))
			files = append(files, runFile{runID: e.Name(), path: filepath.Join(artDir, e.Name()), size: size, mod: mod, kind: "artifact"})
		}
	}
	return files
}

// dirSize sums regular files under root without following symlinks. WalkDir
// stats only files (directory types come from the listing), unlike Walk.
func dirSize(root string) (size int64, mod time.Time) {
	_ = filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return nil
		}
		if fi, err := d.Info(); err == nil {
			size += fi.Size()
			if fi.ModTime().After(mod) {
				mod = fi.ModTime()
			}
		}
		return nil
	})
	return size, mod
}

func (a *App) runRetention(ctx context.Context) {
	t := time.NewTicker(6 * time.Hour)
	defer t.Stop()
	for {
		a.retentionTick(ctx, time.Now())
		_ = db.Optimize(ctx, a.DB)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// --- dashboard & metrics -----------------------------------------------------

// Dashboard is a compact health summary.
type Dashboard struct {
	Execution        runner.Metrics      `json:"execution"`
	Workflow         workflow.Metrics    `json:"workflow"`
	Version          string              `json:"version"`
	ClaudeVersion    string              `json:"claude_version"`
	Runs24h          map[string]int      `json:"runs_24h"`
	Runs7d           map[string]int      `json:"runs_7d"`
	SuccessRate7d    float64             `json:"success_rate_7d"`
	CostTodayUSD     float64             `json:"cost_today_usd"`
	Cost7dUSD        float64             `json:"cost_7d_usd"`
	DurationP50MS    int64               `json:"duration_p50_ms"`
	DurationP95MS    int64               `json:"duration_p95_ms"`
	TasksActive      int                 `json:"tasks_active"`
	TasksPaused      int                 `json:"tasks_paused"`
	Sandbox          guard.SandboxStatus `json:"sandbox"` // can command runs be sandboxed here
	PluginsInstalled int                 `json:"plugins_installed"`
	LastBackup       string              `json:"last_backup"`
	DiskBytes        int64               `json:"disk_bytes"`
}

// runCountsSQL counts runs per status since two cut-offs (24 hours, 7 days).
// GROUP BY status over a time range would scan every run's entry in
// idx_runs_status_created; instead the distinct statuses are walked with one
// index seek each (a loose index scan) and each count is a range of the same
// index, so the cost follows the week's runs, not the whole history.
const runCountsSQL = `WITH RECURSIVE st(s) AS (
  SELECT MIN(status) FROM runs
  UNION ALL
  SELECT (SELECT MIN(status) FROM runs WHERE status > st.s) FROM st WHERE st.s IS NOT NULL
)
SELECT s,
  (SELECT COUNT(*) FROM runs WHERE status = st.s AND created_at >= ?),
  (SELECT COUNT(*) FROM runs WHERE status = st.s AND created_at >= ?)
FROM st WHERE s IS NOT NULL`

// countRuns returns the runs per status created since since24h and since7d;
// statuses with no run in a window are left out of that window's map.
func (a *App) countRuns(ctx context.Context, since24h, since7d time.Time) (map[string]int, map[string]int) {
	day, week := map[string]int{}, map[string]int{}
	rows, err := a.DB.QueryContext(ctx, runCountsSQL, since24h.UTC().Format(time.RFC3339), since7d.UTC().Format(time.RFC3339))
	if err != nil {
		return day, week
	}
	defer rows.Close()
	for rows.Next() {
		var s string
		var n24, n7 int
		if rows.Scan(&s, &n24, &n7) != nil {
			continue
		}
		if n24 > 0 {
			day[s] = n24
		}
		if n7 > 0 {
			week[s] = n7
		}
	}
	return day, week
}

// durationPercentiles returns the p50 / p95 run duration (ms) of runs created
// since since; it reads only idx_runs_created_id (no table rows).
// Taking the n-th row in SQL (ORDER BY … LIMIT 1 OFFSET n) was measured slower:
// SQLite sorts the whole window for each percentile.
func (a *App) durationPercentiles(ctx context.Context, since time.Time) (p50, p95 int64) {
	rows, err := a.DB.QueryContext(ctx, `SELECT duration_ms FROM runs WHERE duration_ms IS NOT NULL AND created_at >= ?`, since.UTC().Format(time.RFC3339))
	if err != nil {
		return 0, 0
	}
	var durs []int64
	for rows.Next() {
		var v int64
		if rows.Scan(&v) == nil {
			durs = append(durs, v)
		}
	}
	rows.Close()
	if len(durs) == 0 {
		return 0, 0
	}
	slices.Sort(durs)
	return durs[len(durs)/2], durs[min((len(durs)*95)/100, len(durs)-1)]
}

// BuildDashboard computes the dashboard.
func (a *App) BuildDashboard(ctx context.Context) Dashboard {
	now := time.Now()
	d := Dashboard{Version: buildinfo.Version, ClaudeVersion: a.claudeVersion()}
	d.Runs24h, d.Runs7d = a.countRuns(ctx, now.Add(-24*time.Hour), now.Add(-7*24*time.Hour))
	if a.Runner != nil {
		d.Execution = a.Runner.Metrics()
	}
	if a.Workflows != nil {
		d.Workflow = a.Workflows.Metrics()
	}
	total, ok := 0, d.Runs7d["succeeded"]
	for _, n := range d.Runs7d {
		total += n
	}
	if total > 0 {
		d.SuccessRate7d = float64(ok) / float64(total)
	}
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, a.Loc())
	_ = a.DB.QueryRowContext(ctx, `SELECT COALESCE(SUM(`+cost.AmountExpr(a.cachedFX(), a.cachedFX().Display, "")+`),0) FROM cost_ledger WHERE created_at >= ?`, day.UTC().Format(time.RFC3339)).Scan(&d.CostTodayUSD)
	_ = a.DB.QueryRowContext(ctx, `SELECT COALESCE(SUM(`+cost.AmountExpr(a.cachedFX(), a.cachedFX().Display, "")+`),0) FROM cost_ledger WHERE created_at >= ?`, now.Add(-7*24*time.Hour).UTC().Format(time.RFC3339)).Scan(&d.Cost7dUSD)
	d.DurationP50MS, d.DurationP95MS = a.durationPercentiles(ctx, now.Add(-7*24*time.Hour))
	_ = a.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM tasks WHERE status='active'`).Scan(&d.TasksActive)
	_ = a.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM tasks WHERE status='paused'`).Scan(&d.TasksPaused)
	d.Sandbox = a.SandboxStatus()
	_ = a.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM plugins`).Scan(&d.PluginsInstalled)
	_ = a.DB.QueryRowContext(ctx, `SELECT COALESCE(MAX(created_at),'') FROM backups`).Scan(&d.LastBackup)
	d.DiskBytes = a.dataDirBytes()
	return d
}

// MetricsHandler serves Prometheus text format at /metrics. It requires
// "Authorization: Bearer <token>" where the token is created with metrics.token.
func (a *App) MetricsHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tok, err := a.Secrets.Get("metrics.token")
		got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if err != nil || tok == "" || subtle.ConstantTimeCompare([]byte(got), []byte(tok)) != 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		d := a.BuildDashboard(r.Context())
		w.Header().Set("Content-Type", "text/plain; version=0.0.4")
		var b strings.Builder
		fmt.Fprintf(&b, "# HELP tidebot_build_info Build information.\n# TYPE tidebot_build_info gauge\ntidebot_build_info{version=%q} 1\n", d.Version)
		b.WriteString("# HELP tidebot_runs_24h Runs in the last 24 hours by status.\n# TYPE tidebot_runs_24h gauge\n")
		keys := make([]string, 0, len(d.Runs24h))
		for k := range d.Runs24h {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			fmt.Fprintf(&b, "tidebot_runs_24h{status=%q} %d\n", k, d.Runs24h[k])
		}
		gauges := []struct {
			n, h string
			v    float64
		}{
			{"tidebot_success_rate_7d", "Share of succeeded runs over 7 days.", d.SuccessRate7d},
			{"tidebot_cost_today_usd", "Spend today (local day).", d.CostTodayUSD},
			{"tidebot_cost_7d_usd", "Spend over 7 days.", d.Cost7dUSD},
			{"tidebot_run_duration_p50_ms", "Median run duration over 7 days.", float64(d.DurationP50MS)},
			{"tidebot_run_duration_p95_ms", "p95 run duration over 7 days.", float64(d.DurationP95MS)},
			{"tidebot_tasks_active", "Active tasks.", float64(d.TasksActive)},
			{"tidebot_tasks_paused", "Paused tasks.", float64(d.TasksPaused)},
			{"tidebot_disk_bytes", "Bytes used under the data dir.", float64(d.DiskBytes)},
		}
		for _, g := range gauges {
			fmt.Fprintf(&b, "# HELP %s %s\n# TYPE %s gauge\n%s %g\n", g.n, g.h, g.n, g.n, g.v)
		}
		writeExecutionMetrics(&b, d.Execution, d.Workflow)
		_, _ = w.Write([]byte(b.String()))
	})
}

// --- Claude Code version tracking -------------------------------------------

// MinClaudeVersion is the oldest Claude Code we test against (stream-json + --settings hooks).
const MinClaudeVersion = "2.0.0"

var claudeVer struct {
	sync.Mutex
	v  string
	at time.Time
}

// claudeVersion runs `claude --version` (cached 10 min).
func (a *App) claudeVersion() string {
	claudeVer.Lock()
	defer claudeVer.Unlock()
	if time.Since(claudeVer.at) < 10*time.Minute {
		return claudeVer.v
	}
	claudeVer.at = time.Now()
	claudeVer.v = ""
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if r := a.ResolveClaude(ctx, false); r.Version != "" {
		claudeVer.v = r.Version
	} else if bin, env := a.claudeExec(ctx); bin != "" {
		if out, err := execOutputEnv(ctx, env, bin, "--version"); err == nil {
			claudeVer.v = parseClaudeVersion(out)
		}
	}
	return claudeVer.v
}

// parseClaudeVersion extracts "2.1.3" from "2.1.3 (Claude Code)".
func parseClaudeVersion(s string) string {
	for _, f := range strings.Fields(s) {
		if len(f) > 0 && f[0] >= '0' && f[0] <= '9' && strings.Count(f, ".") >= 1 {
			return strings.TrimRight(f, ",")
		}
	}
	return ""
}

// ClaudeCompatible reports whether v is at least MinClaudeVersion ("" = unknown → true).
func ClaudeCompatible(v string) bool {
	if v == "" {
		return true
	}
	return compareSemver(v, MinClaudeVersion) >= 0
}

func compareSemver(x, y string) int {
	px, py := strings.Split(strings.SplitN(strings.TrimPrefix(x, "v"), "-", 2)[0], "."), strings.Split(strings.SplitN(strings.TrimPrefix(y, "v"), "-", 2)[0], ".")
	for i := 0; i < 3; i++ {
		var a, b int
		if i < len(px) {
			fmt.Sscanf(px[i], "%d", &a)
		}
		if i < len(py) {
			fmt.Sscanf(py[i], "%d", &b)
		}
		if a != b {
			if a < b {
				return -1
			}
			return 1
		}
	}
	return 0
}

// recordRunMeta stores the Claude Code version that executed a run.
// The caller's context may already be canceled (quit, user stop); a busy
// database is retried. The upsert is safe to repeat.
func (a *App) recordRunMeta(_ context.Context, runID string) {
	if runID == "" {
		return
	}
	ver := a.claudeVersion()
	_ = a.retryWrite("run meta: claude version", runID, func(wctx context.Context) error {
		_, err := a.DB.ExecContext(wctx, `INSERT INTO run_flags(run_id, claude_version) VALUES(?,?) ON CONFLICT(run_id) DO UPDATE SET claude_version=excluded.claude_version`, runID, ver)
		return err
	})
}

// --- RPC ---------------------------------------------------------------------

func (a *App) systemRPC() map[string]rpcFunc {
	return map[string]rpcFunc{
		"context.policy.get": func(ctx context.Context, _ json.RawMessage) (any, error) {
			b, err := a.contextBudget(ctx)
			if err != nil {
				return nil, err
			}
			resolved, _, err := b.Resolve()
			return resolved, err
		},
		"context.policy.set": func(ctx context.Context, raw json.RawMessage) (any, error) {
			b, err := decode[contextplan.Budget](raw)
			if err != nil {
				return nil, err
			}
			if _, _, err = b.Resolve(); err != nil {
				return nil, err
			}
			return b, a.saveJSONSetting(ctx, "context.policy", b)
		},

		"backup.create": func(ctx context.Context, raw json.RawMessage) (any, error) {
			o, _ := decode[BackupOptions](raw)
			o.Kind = "manual"
			p, err := a.CreateBackup(ctx, o)
			return map[string]string{"path": p}, err
		},
		"backup.list": func(ctx context.Context, _ json.RawMessage) (any, error) { return a.ListBackups(ctx) },
		"retention.run": func(ctx context.Context, _ json.RawMessage) (any, error) {
			return a.ApplyRetention(ctx, a.RetentionSettings(ctx), time.Now())
		},
		"runs.mark_important": func(ctx context.Context, raw json.RawMessage) (any, error) {
			p, _ := decode[struct {
				RunID     string `json:"run_id"`
				Important bool   `json:"important"`
			}](raw)
			v := 0
			if p.Important {
				v = 1
			}
			_, err := a.DB.ExecContext(ctx, `INSERT INTO run_flags(run_id, important) VALUES(?,?) ON CONFLICT(run_id) DO UPDATE SET important=excluded.important`, p.RunID, v)
			return nil, err
		},
		"dashboard": func(ctx context.Context, _ json.RawMessage) (any, error) { return a.BuildDashboard(ctx), nil },
		"metrics.token": func(ctx context.Context, _ json.RawMessage) (any, error) {
			tok := randomToken()
			if err := a.Secrets.Set("metrics.token", tok); err != nil {
				return nil, err
			}
			return map[string]string{"token": tok, "note": "shown once; send as Authorization: Bearer"}, nil
		},
		"claude.version": func(ctx context.Context, _ json.RawMessage) (any, error) {
			v := a.claudeVersion()
			return map[string]any{"version": v, "min_supported": MinClaudeVersion, "compatible": ClaudeCompatible(v)}, nil
		},
		"update.check": func(ctx context.Context, raw json.RawMessage) (any, error) {
			if p, _ := decode[struct {
				Async bool `json:"async"`
			}](raw); p.Async { // WebUI: answer at once, then poll update.status
				a.StartUpdateCheck()
				return a.UpdateStatus(ctx), nil
			}
			if _, err := a.CheckForUpdate(ctx); err != nil {
				return nil, err
			}
			return a.UpdateStatus(ctx), nil
		},
		"claude.set_path": a.rpcSetClaudePath,
		"update.status":   func(ctx context.Context, _ json.RawMessage) (any, error) { return a.UpdateStatus(ctx), nil },
		"update.settings": a.rpcUpdateSettings,
		"update.apply": func(ctx context.Context, raw json.RawMessage) (any, error) {
			if p, _ := decode[struct {
				Async bool `json:"async"`
			}](raw); p.Async {
				if err := a.StartUpdateApply(); err != nil {
					return nil, err
				}
				return a.UpdateStatus(ctx), nil
			}
			return a.ApplyUpdateNow(ctx)
		},
		"sandbox.run": func(ctx context.Context, raw json.RawMessage) (any, error) {
			p, _ := decode[struct {
				TaskID string `json:"task_id"`
			}](raw)
			return a.StartDryRun(p.TaskID)
		},
		"sandbox.result": func(ctx context.Context, raw json.RawMessage) (any, error) {
			p, _ := decode[struct{ ID string }](raw)
			return a.DryRunResult(p.ID)
		},
	}
}
