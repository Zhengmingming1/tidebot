package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// backupSnapshotID matches capability and version directory names (same rule
// as the capability store); anything else under data/capabilities is skipped.
var backupSnapshotID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$`)

// capabilitySnapshotFiles lists the files of every extension version recorded
// in the database snapshot at snapPath, as archive names relative to the data
// directory. Installed extensions are hash-verified against these files before
// every use, so a backup without them restores extensions that can never run.
// Staging / GC leftovers, unknown directories and symlinks are not included; a
// version removed after the database snapshot was taken is skipped.
func capabilitySnapshotFiles(ctx context.Context, snapPath, dataDir string) ([][2]string, error) {
	snap, err := sql.Open("sqlite", snapPath) // a private temporary copy; opened read-only by use
	if err != nil {
		return nil, err
	}
	defer snap.Close()
	rows, err := snap.QueryContext(ctx, `SELECT capability_id, id FROM capability_versions ORDER BY capability_id, id`)
	if err != nil {
		return nil, fmt.Errorf("list extension versions: %w", err)
	}
	var versions [][2]string
	for rows.Next() {
		var v [2]string
		if err := rows.Scan(&v[0], &v[1]); err != nil {
			rows.Close()
			return nil, err
		}
		versions = append(versions, v)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	root := filepath.Join(dataDir, "capabilities")
	var out [][2]string
	for _, v := range versions {
		if !backupSnapshotID.MatchString(v[0]) || !backupSnapshotID.MatchString(v[1]) {
			continue
		}
		base := filepath.Join(root, v[0], v[1])
		if info, err := os.Lstat(base); errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			return nil, err
		} else if !info.IsDir() {
			continue
		}
		err := filepath.WalkDir(base, func(p string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if !d.Type().IsRegular() {
				return nil
			}
			rel, err := filepath.Rel(dataDir, p)
			if err != nil {
				return err
			}
			out = append(out, [2]string{"data/" + filepath.ToSlash(rel), p})
			return nil
		})
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("backup extension %s: %w", v[0], err)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i][0] < out[j][0] })
	return out, nil
}

// restoredFileMode keeps extension snapshot files read-only after a restore,
// as the capability store writes them.
func restoredFileMode(name string) os.FileMode {
	if strings.HasPrefix(name, "data/capabilities/") {
		return 0o444
	}
	return 0o600
}
