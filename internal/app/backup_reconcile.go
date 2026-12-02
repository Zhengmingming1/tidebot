package app

import (
	"archive/zip"
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// The backups table and <home>/backups drift apart whenever the database is
// replaced: a restore brings back the rows of the day the backup was taken, so
// backups made since then are on disk but untracked (never listed, never pruned,
// still counted by Settings › Data), while rows for files pruned since then are
// listed but gone. On another computer every restored row points at a file that
// was never copied over. Like restic's index repair (restic
// internal/repository/repair_index.go: packs on disk but not in the index are
// added by reading their header, index entries without a pack are forgotten),
// the folder is the source of truth for the backups tidebot wrote into it.

// backupNameRe matches the archives CreateBackup writes into backupDir.
var backupNameRe = regexp.MustCompile(`^tidebot-(auto|manual)-[0-9]{8}-[0-9]{6}-(bak_[0-9a-f]+)\.agentbak$`)

// BackupReconcile is what reconcileBackups changed.
type BackupReconcile struct {
	Adopted   int   // archives in backupDir that had no row
	Forgotten int   // rows whose file in backupDir (or automatic backup anywhere) is gone
	Parts     int   // unfinished .part files an interrupted backup left
	PartBytes int64 // their size
}

// inDir reports whether p is inside dir (not dir itself).
func inDir(p, dir string) bool {
	rel, err := filepath.Rel(filepath.Clean(dir), filepath.Clean(p))
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

// readBackupManifest returns the manifest of a tidebot archive, or an error if p
// is not one.
func readBackupManifest(p string) (BackupManifest, error) {
	var m BackupManifest
	zr, err := zip.OpenReader(p)
	if err != nil {
		return m, err
	}
	defer zr.Close()
	for _, f := range zr.File {
		if f.Name == "manifest.json" {
			if err := readJSON(f, &m); err != nil {
				return m, err
			}
			if m.Format != BackupFormat {
				return m, errors.New("not a tidebot backup")
			}
			return m, nil
		}
	}
	return m, errors.New("not a tidebot backup")
}

// reconcileBackups runs at startup, when no backup can be in progress (the
// daemon writes every backup and owns the instance). Manual backups saved
// elsewhere (agentctl backup create --out, e.g. on a removable drive) are never
// forgotten: the list marks them missing instead.
func (a *App) reconcileBackups(ctx context.Context) (BackupReconcile, error) {
	var rep BackupReconcile
	dir := a.backupDir()
	type row struct{ id, path, kind string }
	var rows []row
	q, err := a.DB.QueryContext(ctx, `SELECT id, path, kind FROM backups`)
	if err != nil {
		return rep, err
	}
	for q.Next() {
		var r row
		if err := q.Scan(&r.id, &r.path, &r.kind); err != nil {
			q.Close()
			return rep, err
		}
		rows = append(rows, r)
	}
	err = q.Err()
	q.Close()
	if err != nil {
		return rep, err
	}
	ids, paths := map[string]bool{}, map[string]bool{}
	for _, r := range rows {
		if r.kind == "auto" || inDir(r.path, dir) {
			if _, err := os.Stat(r.path); errors.Is(err, os.ErrNotExist) {
				if _, err := a.DB.ExecContext(ctx, `DELETE FROM backups WHERE id=?`, r.id); err != nil {
					return rep, err
				}
				rep.Forgotten++
				continue
			}
		}
		ids[r.id] = true
		paths[filepath.Clean(r.path)] = true
	}
	ents, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return rep, nil
	} else if err != nil {
		return rep, err
	}
	adoptedAuto := false
	for _, e := range ents {
		if !e.Type().IsRegular() {
			continue
		}
		name := e.Name()
		p := filepath.Join(dir, name)
		if base, ok := strings.CutSuffix(name, ".part"); ok {
			if backupNameRe.MatchString(base) {
				fi, err := e.Info()
				if err == nil && os.Remove(p) == nil {
					rep.Parts++
					rep.PartBytes += fi.Size()
				}
			}
			continue
		}
		m := backupNameRe.FindStringSubmatch(name)
		if m == nil || paths[filepath.Clean(p)] || ids[m[2]] {
			continue
		}
		fi, err := e.Info()
		if err != nil {
			continue
		}
		man, err := readBackupManifest(p)
		if err != nil {
			continue // not ours or truncated: leave it alone
		}
		created := fi.ModTime().UTC().Format(time.RFC3339)
		if t, err := time.Parse(time.RFC3339, man.CreatedAt); err == nil {
			created = t.UTC().Format(time.RFC3339)
		}
		if _, err := a.DB.ExecContext(ctx, `INSERT INTO backups(id, path, size_bytes, kind, created_at) VALUES(?,?,?,?,?)`,
			m[2], p, fi.Size(), m[1], created); err != nil {
			return rep, err
		}
		ids[m[2]] = true
		rep.Adopted++
		adoptedAuto = adoptedAuto || m[1] == "auto"
	}
	if adoptedAuto {
		a.pruneAutoBackups(ctx)
	}
	return rep, nil
}

func (a *App) recoverBackups(ctx context.Context) {
	rep, err := a.reconcileBackups(ctx)
	if err != nil {
		a.Log.Warn("reconcile backups", "error", err)
		return
	}
	if rep != (BackupReconcile{}) {
		a.Log.Info("reconciled backups", "adopted", rep.Adopted, "forgotten", rep.Forgotten, "unfinished_removed", rep.Parts, "unfinished_bytes", rep.PartBytes)
	}
}

// backupMissing reports whether a listed backup's file is not there right now
// (other errors, e.g. permissions, count as present). The row is kept: a
// removable drive may come back.
func backupMissing(p string) bool {
	_, err := os.Stat(p)
	return errors.Is(err, os.ErrNotExist)
}
