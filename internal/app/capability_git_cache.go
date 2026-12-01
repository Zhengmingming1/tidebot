package app

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/capability"
	"github.com/Zhengmingming1/tidebot/internal/skillrepo"
)

// Git sources are inspected from bare repositories under cache/capability-git.
// Every scan pins its commit under refs/tidebot/snapshots/, so a repository
// that was checked for updates N times kept N trees forever: the folder only
// grew, counted against the managed cache quota, was never reclaimed by
// storage cleanup, and once it passed skillrepo.MaxCacheBytes every later scan
// of that source failed with cache_limit for good. Installed versions keep
// their own snapshot under capabilities/, so a repository is only needed while
// an undecided proposal points at it (or a scan just used it).

// capabilityGitGrace keeps repositories a scan touched recently, covering the
// gap between inspecting a source and creating its proposal row. A copy pruned
// anyway is fetched again by commit (readCapabilitySnapshot).
const capabilityGitGrace = 15 * time.Minute

var capabilityGitDir = regexp.MustCompile(`^cap_[0-9a-f]{24}$`)

func (a *App) capabilityGitDir() string {
	return filepath.Join(a.Cfg.DataDir, "cache", "capability-git")
}

// liveCapabilityGitRepos lists the cache keys still referenced by an undecided
// Git-sourced proposal. Only scalar JSON fields are read.
func (a *App) liveCapabilityGitRepos(ctx context.Context) (map[string]bool, error) {
	rows, err := a.DB.QueryContext(ctx, `SELECT json_extract(payload_json,'$.source.url') FROM capability_proposals
		WHERE json_extract(payload_json,'$.source.kind')='git' AND (status='applying' OR (status='pending' AND expires_at>?))`, capability.Now())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	keep := map[string]bool{}
	for rows.Next() {
		var u *string
		if err = rows.Scan(&u); err != nil {
			return nil, err
		}
		if u != nil && *u != "" {
			keep[capKey(*u)] = true
		}
	}
	return keep, rows.Err()
}

func treeBytes(dir string) int64 {
	var n int64
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if info, e := d.Info(); e == nil {
				n += info.Size()
			}
		}
		return nil
	})
	return n
}

// lastScan is the newest of the repository folder and its FETCH_HEAD, which
// every scan rewrites.
func lastScan(dir string) time.Time {
	var t time.Time
	for _, p := range []string{dir, filepath.Join(dir, "FETCH_HEAD")} {
		if info, err := os.Stat(p); err == nil && info.ModTime().After(t) {
			t = info.ModTime()
		}
	}
	return t
}

// pruneCapabilityGitCache removes cached repositories no undecided proposal
// needs and no scan used within grace (repositories in decided skip the grace:
// their proposal was just confirmed or dismissed). Removal takes the same per-repository
// lock as Scan / ReadSnapshot, so it never deletes under a running Git command.
func (a *App) pruneCapabilityGitCache(ctx context.Context, now time.Time, grace time.Duration, decided ...string) (removed []string, freed int64, err error) {
	dir := a.capabilityGitDir()
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, 0, nil
	}
	if err != nil {
		return nil, 0, err
	}
	keep, err := a.liveCapabilityGitRepos(ctx)
	if err != nil {
		return nil, 0, err
	}
	done := map[string]bool{}
	for _, u := range decided {
		done[capKey(u)] = true
	}
	client := skillrepo.New(dir)
	for _, e := range entries {
		name := e.Name()
		// .locks and anything not named like a cache key stay.
		if !e.IsDir() || !capabilityGitDir.MatchString(name) || keep[name] {
			continue
		}
		p := filepath.Join(dir, name)
		if !done[name] && now.Sub(lastScan(p)) < grace {
			continue
		}
		size := treeBytes(p)
		if e2 := client.RemoveCache(ctx, name); e2 != nil {
			err = errors.Join(err, e2)
			continue
		}
		removed = append(removed, "cache/capability-git/"+name)
		freed += size
	}
	return removed, freed, err
}

// pruneCapabilityGitCacheLogged is the best-effort form used after decisions
// and at startup.
func (a *App) pruneCapabilityGitCacheLogged(ctx context.Context, decided ...string) {
	removed, freed, err := a.pruneCapabilityGitCache(ctx, time.Now(), capabilityGitGrace, decided...)
	if err != nil {
		a.Log.Warn("prune capability Git cache", "error", err)
	}
	if len(removed) > 0 {
		a.Log.Info("pruned capability Git cache", "count", len(removed), "bytes", freed)
	}
}

func skillrepoCode(err error) string {
	var issue *skillrepo.Error
	if errors.As(err, &issue) {
		return issue.Code
	}
	return ""
}

// scanCapabilityGit scans a Git source. A repository whose cache outgrew
// skillrepo.MaxCacheBytes is cleared and scanned once more instead of failing
// on every later scan; proposals still pinned to an older commit fetch it
// again by commit when they are read.
func (a *App) scanCapabilityGit(ctx context.Context, rawURL, ref, root string) (skillrepo.Snapshot, error) {
	key := capKey(rawURL)
	snap, err := a.capGit().Scan(ctx, key, rawURL, ref, root)
	if skillrepoCode(err) != "cache_limit" {
		return snap, err
	}
	if e := skillrepo.New(a.capabilityGitDir()).RemoveCache(ctx, key); e != nil {
		return snap, err
	}
	a.Log.Info("cleared oversized capability Git cache", "repository", key)
	return a.capGit().Scan(ctx, key, rawURL, ref, root)
}
