package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/Zhengmingming1/tidebot/internal/capability"
)

// Imported bundles are reviewed from a copy under cache/capability-imports
// until their proposal is decided. The copy is only needed while a bundle
// proposal is pending (and not expired) or applying; installed versions keep
// their own snapshot under capabilities/. Without pruning, every import stayed
// forever and counted against the managed cache quota, which storage cleanup
// (npm/uv/oci only) could never bring back down.

func (a *App) importSnapshotDir() string {
	return filepath.Join(a.Cfg.DataDir, "cache", "capability-imports")
}

// liveImportHashes lists the snapshot hashes still referenced by an undecided
// bundle proposal. Only scalar JSON fields are read, never whole payloads.
func (a *App) liveImportHashes(ctx context.Context) (map[string]bool, error) {
	rows, err := a.DB.QueryContext(ctx, `SELECT json_extract(payload_json,'$.files_sha256') FROM capability_proposals
		WHERE json_extract(payload_json,'$.source.kind')='bundle' AND (status='applying' OR (status='pending' AND expires_at>?))`, capability.Now())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	keep := map[string]bool{}
	for rows.Next() {
		var h *string
		if err = rows.Scan(&h); err != nil {
			return nil, err
		}
		if h != nil {
			keep[*h] = true
		}
	}
	return keep, rows.Err()
}

// pruneImportedSnapshots removes import copies no undecided proposal needs and
// staging files a crash left behind. Callers must not hold importMu.
func (a *App) pruneImportedSnapshots(ctx context.Context) (removed []string, freed int64, err error) {
	a.capState.importMu.Lock()
	defer a.capState.importMu.Unlock()
	dir := a.importSnapshotDir()
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, 0, nil
	}
	if err != nil {
		return nil, 0, err
	}
	keep, err := a.liveImportHashes(ctx)
	if err != nil {
		return nil, 0, err
	}
	for _, e := range entries {
		name := e.Name()
		if !e.Type().IsRegular() {
			continue
		}
		hash, isSnap := strings.CutSuffix(name, ".json")
		// Writers hold importMu from staging until their proposal row exists,
		// so any stage file seen here was left by a crash.
		stale := strings.HasPrefix(name, ".stage-")
		if !stale && !(isSnap && capabilitySHA256.MatchString(hash) && !keep[hash]) {
			continue
		}
		info, e2 := e.Info()
		if e2 != nil {
			continue
		}
		if e2 = os.Remove(filepath.Join(dir, name)); e2 != nil && !errors.Is(e2, os.ErrNotExist) {
			err = errors.Join(err, e2)
			continue
		}
		removed = append(removed, "cache/capability-imports/"+name)
		freed += info.Size()
	}
	return removed, freed, err
}

// pruneImportedSnapshotsLogged is the best-effort form used after decisions
// and at startup; a failure only leaves files for the next pass.
func (a *App) pruneImportedSnapshotsLogged(ctx context.Context) {
	removed, freed, err := a.pruneImportedSnapshots(ctx)
	if err != nil {
		a.Log.Warn("prune imported capability snapshots", "error", err)
	}
	if len(removed) > 0 {
		a.Log.Info("pruned imported capability snapshots", "count", len(removed), "bytes", freed)
	}
}

// installedBundleFiles serves a bundle proposal whose import copy is gone
// (pruned after install, or a rescan of an installed bundle) from the
// installed version's own snapshot. The caller still checks the hash.
func (a *App) installedBundleFiles(ctx context.Context, p capability.Proposal) (map[string][]byte, error) {
	version := p.BaseVersionID
	if version == "" {
		r, err := a.caps().Get(ctx, p.Lock.ID)
		if err != nil {
			return nil, err
		}
		version = r.VersionID
	}
	raw, err := a.caps().ExportBundle(ctx, p.Lock.ID, version)
	if err != nil {
		return nil, err
	}
	_, files, err := capability.ParseBundle(raw)
	return files, err
}
