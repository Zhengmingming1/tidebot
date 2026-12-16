package app

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/capability/managed"
	"github.com/Zhengmingming1/tidebot/internal/runner"
)

// Storage settings and usage for Settings › Data. The idea comes from Uptime Kuma's
// "Monitor History" settings (keep N days, 0 = forever; show the database size next to
// a "shrink database" button): users decide how much history to keep, see what it
// costs on disk, and can reclaim it without a terminal.

const (
	setRetention     = "retention"
	setRetentionLast = "retention.last"
	maxRetentionDays = 3650
	maxKeepPerTask   = 1000
	maxCapBytes      = int64(1000) << 30
)

// RetentionSettings is the stored policy, with DefaultRetention for anything unset.
func (a *App) RetentionSettings(ctx context.Context) RetentionPolicy {
	p := DefaultRetention
	a.loadJSONSetting(ctx, setRetention, &p)
	if validRetention(p) != nil {
		return DefaultRetention
	}
	return p
}

func validRetention(p RetentionPolicy) error {
	switch {
	case p.LogDays < 0 || p.LogDays > maxRetentionDays, p.ArtifactDays < 0 || p.ArtifactDays > maxRetentionDays, p.WorkflowRunDays < 0 || p.WorkflowRunDays > maxRetentionDays:
		return errors.New("days must be 0..3650 (0 = keep forever)")
	case p.KeepPerTask < 0 || p.KeepPerTask > maxKeepPerTask:
		return errors.New("keep_per_task must be 0..1000")
	case p.MaxTotalBytes < 0 || p.MaxTotalBytes > maxCapBytes:
		return errors.New("max_total_bytes must be 0..1000 GB (0 = no cap)")
	}
	return nil
}

// CleanupRecord is the last cleanup (automatic or from the WebUI).
type CleanupRecord struct {
	At           string `json:"at"`
	Auto         bool   `json:"auto"`
	DeletedFiles int    `json:"deleted_files"`
	FreedBytes   int64  `json:"freed_bytes"`
	DeletedRows  int64  `json:"deleted_rows,omitempty"`
}

func (a *App) runCleanup(ctx context.Context, now time.Time, auto bool) (RetentionReport, error) {
	defer a.dataSize.invalidate() // the dashboard's data folder size is out of date
	p := a.RetentionSettings(ctx)
	rep, err := a.ApplyRetention(ctx, p, now)
	if err != nil {
		return rep, err
	}
	rows, rerr := a.pruneRows(ctx, p, now)
	rep.DeletedRows += rows
	if rerr != nil && a.Log != nil {
		a.Log.Warn("prune rows", "error", rerr, "deleted", rows)
	}
	if !auto || rep.DeletedFiles > 0 || rep.DeletedRows > 0 {
		_ = a.saveJSONSetting(ctx, setRetentionLast, CleanupRecord{At: now.UTC().Format(time.RFC3339), Auto: auto, DeletedFiles: rep.DeletedFiles, FreedBytes: rep.FreedBytes, DeletedRows: rep.DeletedRows})
	}
	return rep, nil
}

func (a *App) retentionTick(ctx context.Context, now time.Time) {
	defer a.compactLogs(ctx, now) // after cleanup: don't gzip what is about to go
	if rep, err := a.runCleanup(ctx, now, true); err != nil {
		a.Log.Warn("retention", "error", err)
	} else if rep.DeletedFiles > 0 || rep.DeletedRows > 0 {
		a.Log.Info("retention", "deleted", rep.DeletedFiles, "freed_bytes", rep.FreedBytes, "deleted_rows", rep.DeletedRows)
	}
}

// UsagePart is one slice of the storage bar.
type UsagePart struct {
	Bytes int64 `json:"bytes"`
	Count int   `json:"count"`
	// Logs only: how many are gzipped, and what those take uncompressed.
	Packed    int   `json:"packed,omitempty"`
	PackedRaw int64 `json:"packed_raw,omitempty"`
	PackedOn  int64 `json:"packed_bytes,omitempty"`
	// Sessions only: folders under chat-sessions, plus Claude Code transcripts.
	Folders     int `json:"folders,omitempty"`
	Transcripts int `json:"transcripts,omitempty"`
	// Capabilities only: breakdown of managed storage (same trees as Extensions › storage).
	Tools        int64 `json:"tools,omitempty"`
	Cache        int64 `json:"cache,omitempty"`
	Environments int64 `json:"environments,omitempty"`
	Snapshots    int64 `json:"snapshots,omitempty"`
	// Other only: trees under the data folder that no other segment measures.
	Repositories int64 `json:"repositories,omitempty"` // <data>/skill-repositories
	Staging      int64 `json:"staging,omitempty"`      // <data>/skillstage
	Scratch      int64 `json:"scratch,omitempty"`      // runsnap, run-mcp, run-work, run-sandbox
	Rest         int64 `json:"rest,omitempty"`         // other top-level leftovers
}

// logQuiet: a finished run's log is gzipped once it has been left alone this long, so a
// run page still open on it (or a slow last write) never races the compression.
const logQuiet = 10 * time.Minute

// compactLogs gzips the logs of finished runs (see runner.CompressFinishedLogs).
func (a *App) compactLogs(ctx context.Context, now time.Time) runner.CompactReport {
	if a.Runner == nil {
		return runner.CompactReport{}
	}
	busy := map[string]bool{}
	rows, err := a.DB.QueryContext(ctx, `SELECT id FROM runs WHERE status IN ('queued','running')`)
	if err != nil {
		return runner.CompactReport{}
	}
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			busy[id] = true
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return runner.CompactReport{}
	}
	rep := a.Runner.CompressFinishedLogs(busy, logQuiet, now)
	if rep.Files > 0 {
		a.Log.Info("run logs compressed", "files", rep.Files, "freed_bytes", rep.FreedBytes)
	}
	return rep
}

// StorageView is what Settings › Data shows.
type StorageView struct {
	Policy      RetentionPolicy      `json:"policy"`
	Defaults    RetentionPolicy      `json:"defaults"`
	Parts       map[string]UsagePart `json:"parts"` // logs | artifacts | sessions | capabilities | database | backups | other
	TotalBytes  int64                `json:"total_bytes"`
	Reclaimable int64                `json:"db_reclaimable"` // free pages VACUUM would return
	Preview     struct {
		Files    int   `json:"files"`
		Bytes    int64 `json:"bytes"`
		Sessions int   `json:"sessions,omitempty"` // unused empty chats older than LogDays
		Rows     int64 `json:"rows,omitempty"`     // history rows pruneRows would delete under the current policy
	} `json:"preview"` // what "Clean up now" would delete under the current policy
	Last *CleanupRecord `json:"last,omitempty"`
	Disk *DiskStatus    `json:"disk,omitempty"` // volume holding the data folder; absent if unknown
	// MinFreeMB: runs don't start below this much free space (0 = no check).
	MinFreeMB        int  `json:"min_free_mb"`
	DefaultMinFreeMB int  `json:"default_min_free_mb"`
	Blocked          bool `json:"blocked"` // free space is under MinFreeMB right now
}

// StorageUsage measures the data folder. It never lists file names or paths.
func (a *App) StorageUsage(ctx context.Context, now time.Time) (StorageView, error) {
	v := StorageView{Policy: a.RetentionSettings(ctx), Defaults: DefaultRetention, Parts: map[string]UsagePart{}}
	for _, f := range a.runFiles() {
		k := "logs"
		if f.kind == "artifact" {
			k = "artifacts"
		}
		p := v.Parts[k]
		p.Bytes += f.size
		p.Count++
		if f.packed {
			if raw, ok := runner.GzipRawSize(f.path); ok {
				p.Packed++
				p.PackedRaw += raw
				p.PackedOn += f.size
			}
		}
		v.Parts[k] = p
	}
	var db UsagePart
	for _, suf := range []string{"", "-wal", "-shm"} {
		if fi, err := os.Stat(a.Cfg.DBPath + suf); err == nil {
			db.Bytes += fi.Size()
			if suf == "" {
				db.Count = 1
			}
		}
	}
	v.Parts["database"] = db
	v.Parts["sessions"] = a.sessionUsage()
	v.Parts["capabilities"] = a.capabilityUsage(ctx)
	v.Parts["other"] = a.otherUsage()
	if ents, err := os.ReadDir(a.backupDir()); err == nil {
		var b UsagePart
		for _, e := range ents {
			if fi, err := e.Info(); err == nil && fi.Mode().IsRegular() {
				b.Bytes += fi.Size()
				b.Count++
			}
		}
		v.Parts["backups"] = b
	}
	for _, p := range v.Parts {
		v.TotalBytes += p.Bytes
	}
	var free, page int64
	if a.DB.QueryRowContext(ctx, `PRAGMA freelist_count`).Scan(&free) == nil && a.DB.QueryRowContext(ctx, `PRAGMA page_size`).Scan(&page) == nil {
		v.Reclaimable = free * page
	}
	plan, err := a.planRetention(ctx, v.Policy, now)
	if err != nil {
		return v, err
	}
	v.Preview.Files, v.Preview.Bytes = len(plan.del), plan.FreeBytes
	if ids, err := a.emptyChatSessions(ctx, v.Policy, now); err != nil {
		return v, err
	} else {
		v.Preview.Sessions = len(ids)
	}
	rows, err := a.previewPruneRows(ctx, v.Policy, now)
	if err != nil {
		return v, err
	}
	v.Preview.Rows = rows
	var last CleanupRecord
	a.loadJSONSetting(ctx, setRetentionLast, &last)
	if last.At != "" {
		v.Last = &last
	}
	v.MinFreeMB, v.DefaultMinFreeMB = a.MinFreeMB(ctx), DefaultMinFreeMB
	if d, ok := a.DiskStatus(); ok {
		v.Disk = &d
		v.Blocked = v.MinFreeMB > 0 && d.Free < uint64(v.MinFreeMB)<<20
	}
	return v, nil
}

// sessionUsage sums session folders (<data>/chat-sessions/<id>, including
// leftovers of deleted sessions) and tidebot-owned Claude Code transcripts
// (<data>/claude-config/projects). These were left out of the usage bar, so
// the total looked small while the folders kept growing. The size cap still
// applies only to logs+artifacts; leftover folders, idle session scratch
// folders and idle transcripts are already in the cleanup plan
// (see planChatSessionDirRetention and planChatTranscriptRetention).
func (a *App) sessionUsage() UsagePart {
	var p UsagePart
	if ents, err := os.ReadDir(a.chatSessionsDir()); err == nil {
		root := a.chatSessionsDir()
		for _, e := range ents {
			if e.IsDir() {
				size, _ := dirSize(filepath.Join(root, e.Name()))
				p.Bytes += size
				p.Count++
				p.Folders++
				continue
			}
			if fi, err := e.Info(); err == nil && fi.Mode().IsRegular() {
				p.Bytes += fi.Size()
				p.Count++
			}
		}
	}
	for _, f := range a.chatTranscriptFiles() {
		p.Bytes += f.size
		p.Count++
		p.Transcripts++
	}
	return p
}

// capabilityUsage sums managed extension storage under the data folder: tools
// and runtimes, environments, the shared cache, and capability snapshots.
// These were left out of the Settings › Data bar, so the total looked small
// after installing an extension whose tools or environments dwarfed run logs.
// Sizes reuse CheckQuota's directory-mtime cache (and SnapshotUsage for
// snapshots) and never hold the database: a cold walk can be large, but a
// later open of Settings or the Extensions storage view does not re-walk an
// unchanged tree. Errors are logged and that slice is omitted rather than
// failing the whole usage view. Unused extension files are cleaned from the
// Extensions page, not by "Clean up now".
func (a *App) capabilityUsage(ctx context.Context) UsagePart {
	var p UsagePart
	if !filepath.IsAbs(a.Cfg.DataDir) {
		return p
	}
	installer := &managed.Installer{
		DataDir: a.Cfg.DataDir,
		Quotas:  managed.Quotas{ToolsAndRuntimes: math.MaxInt64, Environment: math.MaxInt64, Cache: math.MaxInt64},
	}
	usage, err := installer.CheckQuota(ctx)
	if err != nil {
		if a.Log != nil {
			a.Log.Warn("storage usage: capabilities", "error", err)
		}
	} else {
		var env int64
		for _, n := range usage.Environments {
			env += n
		}
		p.Tools = usage.ToolsAndRuntimes
		p.Cache = usage.Cache
		p.Environments = env
		p.Bytes += usage.ToolsAndRuntimes + usage.Cache + env
	}
	snaps, err := a.caps().SnapshotUsage(ctx)
	if err != nil {
		if a.Log != nil {
			a.Log.Warn("storage usage: capability snapshots", "error", err)
		}
	} else {
		p.Snapshots = snaps
		p.Bytes += snaps
	}
	if p.Bytes > 0 {
		p.Count = 1
	}
	return p
}

// otherUsage sums data-folder trees that no other usage-bar segment already
// measures: skill-repository clones (<data>/skill-repositories), skill
// staging (<data>/skillstage), run scratch (runsnap, run-mcp, run-work,
// run-sandbox), and any other top-level leftovers. Logs, artifacts, session
// folders, Claude Code transcripts under claude-config, extension storage
// (tools, runtimes, envs, cache, capabilities) and the database files are
// skipped so they are not double-counted. Backups live outside the data
// folder. "Clean up now" does not delete these trees: staging and run
// scratch are removed when a run ends or at startup; skill repositories
// are managed on the skill repositories page.
func (a *App) otherUsage() UsagePart {
	var p UsagePart
	if a.Cfg.DataDir == "" || !filepath.IsAbs(a.Cfg.DataDir) {
		return p
	}
	add := func(n int64) {
		p.Bytes += n
		if n > 0 {
			p.Count++
		}
	}
	sizeOf := func(name string) int64 {
		n, _ := dirSize(filepath.Join(a.Cfg.DataDir, name))
		return n
	}
	p.Repositories = sizeOf("skill-repositories")
	add(p.Repositories)
	p.Staging = sizeOf("skillstage")
	add(p.Staging)
	for _, name := range []string{"runsnap", "run-mcp", "run-work", "run-sandbox"} {
		p.Scratch += sizeOf(name)
	}
	add(p.Scratch)

	counted := map[string]bool{
		"runs": true, "artifacts": true, "chat-sessions": true, "claude-config": true,
		"tools": true, "runtimes": true, "envs": true, "cache": true, "capabilities": true,
		"skill-repositories": true, "skillstage": true,
		"runsnap": true, "run-mcp": true, "run-work": true, "run-sandbox": true,
	}
	if a.Cfg.DBPath != "" {
		base := filepath.Base(a.Cfg.DBPath)
		for _, suf := range []string{"", "-wal", "-shm", "-journal"} {
			counted[base+suf] = true
		}
	}
	ents, err := os.ReadDir(a.Cfg.DataDir)
	if err != nil {
		return p
	}
	for _, e := range ents {
		if counted[e.Name()] {
			continue
		}
		path := filepath.Join(a.Cfg.DataDir, e.Name())
		var n int64
		if e.IsDir() {
			n, _ = dirSize(path)
		} else if fi, err := e.Info(); err == nil && fi.Mode().IsRegular() {
			n = fi.Size()
		}
		if n > 0 {
			p.Rest += n
			p.Count++
		}
	}
	p.Bytes += p.Rest
	return p
}

// ShrinkDatabase runs VACUUM and truncates the WAL; returns bytes saved on disk.
func (a *App) ShrinkDatabase(ctx context.Context) (int64, error) {
	defer a.dataSize.invalidate() // the dashboard's data folder size is out of date
	size := func() int64 {
		var n int64
		for _, suf := range []string{"", "-wal"} {
			if fi, err := os.Stat(a.Cfg.DBPath + suf); err == nil {
				n += fi.Size()
			}
		}
		return n
	}
	before := size()
	if _, err := a.DB.ExecContext(ctx, `VACUUM`); err != nil {
		return 0, err
	}
	_, _ = a.DB.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`)
	saved := before - size()
	if saved < 0 {
		saved = 0
	}
	return saved, nil
}

func (a *App) storageRPC() map[string]rpcFunc {
	return map[string]rpcFunc{
		"storage.get": func(ctx context.Context, _ json.RawMessage) (any, error) { return a.StorageUsage(ctx, time.Now()) },
		// Partial update: only the fields sent change. Returns the fresh view so the
		// "clean up now" preview follows the new policy immediately.
		"storage.settings": func(ctx context.Context, raw json.RawMessage) (any, error) {
			in, err := decode[struct {
				LogDays         *int   `json:"log_days"`
				ArtifactDays    *int   `json:"artifact_days"`
				WorkflowRunDays *int   `json:"workflow_run_days"`
				KeepPerTask     *int   `json:"keep_per_task"`
				MaxTotalBytes   *int64 `json:"max_total_bytes"`
				MinFreeMB       *int   `json:"min_free_mb"`
			}](raw)
			if err != nil {
				return nil, errors.New("bad request")
			}
			if in.MinFreeMB != nil {
				if err := validMinFree(*in.MinFreeMB); err != nil {
					return nil, err
				}
				if err := a.saveJSONSetting(ctx, setDiskMinFree, *in.MinFreeMB); err != nil {
					return nil, err
				}
			}
			p := a.RetentionSettings(ctx)
			if in.LogDays != nil {
				p.LogDays = *in.LogDays
			}
			if in.ArtifactDays != nil {
				p.ArtifactDays = *in.ArtifactDays
			}
			if in.WorkflowRunDays != nil {
				p.WorkflowRunDays = *in.WorkflowRunDays
			}
			if in.KeepPerTask != nil {
				p.KeepPerTask = *in.KeepPerTask
			}
			if in.MaxTotalBytes != nil {
				p.MaxTotalBytes = *in.MaxTotalBytes
			}
			if err := validRetention(p); err != nil {
				return nil, err
			}
			if err := a.saveJSONSetting(ctx, setRetention, p); err != nil {
				return nil, err
			}
			return a.StorageUsage(ctx, time.Now())
		},
		"storage.cleanup": func(ctx context.Context, _ json.RawMessage) (any, error) {
			rep, err := a.runCleanup(ctx, time.Now(), false)
			if err != nil {
				return nil, err
			}
			v, err := a.StorageUsage(ctx, time.Now())
			return map[string]any{"report": rep, "storage": v}, err
		},
		"storage.vacuum": func(ctx context.Context, _ json.RawMessage) (any, error) {
			saved, err := a.ShrinkDatabase(ctx)
			if err != nil {
				return nil, err
			}
			v, err := a.StorageUsage(ctx, time.Now())
			return map[string]any{"saved_bytes": saved, "storage": v}, err
		},
	}
}
