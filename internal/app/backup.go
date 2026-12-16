package app

import (
	"archive/zip"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/buildinfo"
	"github.com/Zhengmingming1/tidebot/internal/id"
)

// BackupFormat identifies .agentbak archives (zip).
const BackupFormat = "tidebot-backup/1"

// AutoBackupKeep is how many automatic daily backups are kept.
const AutoBackupKeep = 7

// BackupManifest is manifest.json inside an .agentbak.
type BackupManifest struct {
	Format            string `json:"format"`
	AppVersion        string `json:"app_version"`
	CreatedAt         string `json:"created_at"`
	HomeDir           string `json:"home_dir"`
	DataDir           string `json:"data_dir,omitempty"` // when not <home>/data; restored into <home>/data
	IncludesSecrets   bool   `json:"includes_secrets"`
	IncludesArtifacts bool   `json:"includes_artifacts"`
}

// BackupOptions control what goes in.
type BackupOptions struct {
	Out              string `json:"out"`
	IncludeArtifacts bool   `json:"include_artifacts"`
	// Passphrase, when set, includes the encrypted secret store re-encrypted with a key
	// derived from it (PBKDF2-SHA256, AES-GCM). Without it secrets are left out.
	Passphrase string `json:"passphrase"`
	Kind       string `json:"kind"` // auto | manual
}

// errOutExists: backup.create / packs.export refuse to overwrite their out path.
var errOutExists = capError(409, "out_exists", "a file already exists at the out path; choose another name or remove it first")

func (a *App) backupDir() string { return filepath.Join(a.Cfg.HomeDir, "backups") }

// CreateBackup writes an .agentbak with a consistent DB snapshot (VACUUM INTO).
func (a *App) CreateBackup(ctx context.Context, o BackupOptions) (string, error) {
	defer a.dataSize.invalidate() // the dashboard's data folder size is out of date
	backupID := id.New("bak")
	if o.Kind == "" {
		o.Kind = "manual"
	}
	if o.Out != "" && !filepath.IsAbs(o.Out) {
		// Relative to the daemon's working directory is never what the caller
		// meant, and a relative row could not be checked or deleted later.
		return "", capError(400, "invalid_out", "backup out path must be absolute")
	}
	if o.Out != "" {
		// Never replace what is already there: the path is the caller's and
		// may name any file (before, an existing file was silently overwritten
		// and a second row pointed at it, so deleting either removed both).
		if exists, err := outExists(o.Out); err != nil {
			return "", err
		} else if exists {
			return "", errOutExists
		}
	}
	if o.Out == "" {
		if err := os.MkdirAll(a.backupDir(), 0o700); err != nil {
			return "", err
		}
		o.Out = filepath.Join(a.backupDir(), fmt.Sprintf("tidebot-%s-%s-%s.agentbak", o.Kind, time.Now().Format("20060102-150405"), backupID))
	}
	tmp, err := a.mkdirScratch("tidebot-backup-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	snap := filepath.Join(tmp, "tidebot.db")
	if _, err := a.DB.ExecContext(ctx, `VACUUM INTO ?`, snap); err != nil {
		return "", fmt.Errorf("snapshot: %w", err)
	}
	f, err := os.OpenFile(o.Out+".part", os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	zw := zip.NewWriter(f)
	m := BackupManifest{Format: BackupFormat, AppVersion: buildinfo.Version, CreatedAt: time.Now().UTC().Format(time.RFC3339),
		HomeDir: a.Cfg.HomeDir, DataDir: a.Cfg.DataDir, IncludesSecrets: o.Passphrase != "", IncludesArtifacts: o.IncludeArtifacts}
	addFile := func(name, src string) error {
		in, err := os.Open(src)
		if err != nil {
			return err
		}
		defer in.Close()
		w, err := zw.Create(name)
		if err != nil {
			return err
		}
		_, err = io.Copy(w, in)
		return err
	}
	fail := func(err error) (string, error) {
		zw.Close()
		f.Close()
		os.Remove(o.Out + ".part")
		return "", err
	}
	if err := addFile("data/tidebot.db", snap); err != nil {
		return fail(err)
	}
	for _, n := range []string{"config.yaml", "config.yml", "config.json", "providers.yaml"} {
		p := filepath.Join(a.Cfg.HomeDir, n)
		if _, err := os.Stat(p); err == nil {
			if err := addFile("config/"+n, p); err != nil {
				return fail(err)
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return fail(err)
		}
	}
	capFiles, err := capabilitySnapshotFiles(ctx, snap, a.Cfg.DataDir)
	if err != nil {
		return fail(err)
	}
	for _, cf := range capFiles {
		if err := addFile(cf[0], cf[1]); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue // removed by extension GC after the database snapshot
			}
			return fail(err)
		}
	}
	if o.IncludeArtifacts {
		for _, sub := range []string{"runs", "artifacts"} {
			root := filepath.Join(a.Cfg.DataDir, sub)
			err := filepath.Walk(root, func(p string, fi os.FileInfo, walkErr error) error {
				if walkErr != nil {
					return walkErr
				}
				if !fi.Mode().IsRegular() {
					return nil
				}
				rel, err := filepath.Rel(a.Cfg.DataDir, p)
				if err != nil {
					return err
				}
				return addFile("data/"+filepath.ToSlash(rel), p)
			})
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				return fail(fmt.Errorf("backup %s: %w", sub, err))
			}
		}
	}
	if o.Passphrase != "" {
		blob := map[string][]byte{}
		for _, n := range []string{"secrets.enc", "secrets.key"} {
			b, err := os.ReadFile(filepath.Join(a.Cfg.HomeDir, n))
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return fail(fmt.Errorf("read %s: %w", n, err))
			}
			blob[n] = b
		}
		plain, err := json.Marshal(blob)
		if err != nil {
			return fail(err)
		}
		enc, err := sealWithPassphrase(plain, o.Passphrase)
		if err != nil {
			return fail(err)
		}
		w, err := zw.Create("secrets.sealed")
		if err != nil {
			return fail(err)
		}
		if _, err := w.Write(enc); err != nil {
			return fail(err)
		}
	}
	mj, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return fail(err)
	}
	w, err := zw.Create("manifest.json")
	if err != nil {
		return fail(err)
	}
	if _, err := w.Write(mj); err != nil {
		return fail(err)
	}
	if err := zw.Close(); err != nil {
		return fail(err)
	}
	if err := f.Sync(); err != nil {
		return fail(err)
	}
	if err := f.Close(); err != nil {
		return fail(err)
	}
	if err := publishNoReplace(o.Out+".part", o.Out); err != nil {
		os.Remove(o.Out + ".part")
		if errors.Is(err, os.ErrExist) {
			return "", errOutExists // created by someone else while we wrote
		}
		return "", err
	}
	fi, err := os.Stat(o.Out)
	if err != nil {
		return "", err
	}
	if _, err := a.DB.ExecContext(ctx, `INSERT INTO backups(id, path, size_bytes, kind, created_at) VALUES(?,?,?,?,?)`,
		backupID, o.Out, fi.Size(), o.Kind, time.Now().UTC().Format(time.RFC3339)); err != nil {
		removeErr := os.Remove(o.Out)
		if errors.Is(removeErr, os.ErrNotExist) {
			removeErr = nil
		}
		return "", errors.Join(fmt.Errorf("record backup: %w", err), removeErr)
	}
	// Rows left for a file that was gone (shown as "file missing") would now
	// point at this new backup: forget them so one file has one row.
	_, _ = a.DB.ExecContext(ctx, `DELETE FROM backups WHERE path=? AND id<>?`, o.Out, backupID)
	if o.Kind == "auto" {
		a.pruneAutoBackups(ctx)
	}
	return o.Out, nil
}

func (a *App) pruneAutoBackups(ctx context.Context) {
	// id breaks ties: backups made within the same second keep the newest
	// (ids start with the creation time in milliseconds).
	rows, err := a.DB.QueryContext(ctx, `SELECT id, path FROM backups WHERE kind='auto' ORDER BY created_at DESC, id DESC`)
	if err != nil {
		return
	}
	type row struct{ id, path string }
	var all []row
	for rows.Next() {
		var r row
		if rows.Scan(&r.id, &r.path) != nil {
			continue
		}
		all = append(all, r)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return
	}
	for i, r := range all {
		if i < AutoBackupKeep {
			continue
		}
		// Keep the row if the file could not be removed (e.g. open on Windows),
		// so the next prune tries again instead of leaving an untracked archive.
		if err := os.Remove(r.path); err != nil && !errors.Is(err, os.ErrNotExist) {
			a.Log.Warn("remove old auto backup", "error", err)
			continue
		}
		_, _ = a.DB.ExecContext(ctx, `DELETE FROM backups WHERE id=?`, r.id)
	}
}

// ListBackups returns known backups, newest first. missing marks a backup whose
// file is not there (e.g. saved to a drive that is not plugged in).
func (a *App) ListBackups(ctx context.Context) ([]map[string]any, error) {
	rows, err := a.DB.QueryContext(ctx, `SELECT id, path, size_bytes, kind, created_at FROM backups ORDER BY created_at DESC, id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var i, p, k, c string
		var s int64
		if err := rows.Scan(&i, &p, &s, &k, &c); err != nil {
			return nil, err
		}
		x := map[string]any{"id": i, "path": p, "size_bytes": s, "kind": k, "created_at": c}
		if backupMissing(p) {
			x["missing"] = true
		}
		if a.ownsBackupFile(p) {
			x["in_folder"] = true // deleting it removes the file; otherwise only the row goes
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// ownsBackupFile reports whether p is an archive CreateBackup wrote into the
// backups folder (by name). Only those files are ever deleted from the WebUI; a
// backup saved elsewhere (agentctl backup create --out, e.g. a removable drive)
// is the owner's file, so deleting it only drops it from the list.
func (a *App) ownsBackupFile(p string) bool {
	return filepath.Dir(filepath.Clean(p)) == filepath.Clean(a.backupDir()) && backupNameRe.MatchString(filepath.Base(p))
}

// BackupDeleted is what DeleteBackup did.
type BackupDeleted struct {
	FileRemoved bool `json:"file_removed"` // the archive in the backups folder was deleted
	FileKept    bool `json:"file_kept"`    // saved elsewhere: only the list entry went
}

// DeleteBackup deletes one listed backup. An archive tidebot wrote into the
// backups folder is removed first and the row only after (a file that can't be
// removed, e.g. open on Windows, keeps its row; a row deleted without its file
// would be adopted again at the next start). Anything else (a backup saved
// elsewhere, a symlink or folder under a backup's name) only loses its row.
func (a *App) DeleteBackup(ctx context.Context, backupID string) (BackupDeleted, error) {
	defer a.dataSize.invalidate() // the dashboard's data folder size is out of date
	var out BackupDeleted
	if strings.TrimSpace(backupID) == "" {
		return out, capError(400, "invalid_id", "backup id required")
	}
	var p string
	err := a.DB.QueryRowContext(ctx, `SELECT path FROM backups WHERE id=?`, backupID).Scan(&p)
	if errors.Is(err, sql.ErrNoRows) {
		return out, capError(404, "not_found", "backup not found")
	} else if err != nil {
		return out, err
	}
	if a.ownsBackupFile(p) {
		fi, err := os.Lstat(p)
		switch {
		case err == nil && fi.Mode().IsRegular():
			if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
				a.Log.Warn("delete backup", "id", backupID, "error", err)
				return out, capError(409, "remove_failed", "the backup file could not be deleted")
			}
			out.FileRemoved = true
		case err == nil:
			out.FileKept = true // not a plain file: leave it alone
		case !errors.Is(err, os.ErrNotExist):
			return out, capError(409, "remove_failed", "the backup file could not be read")
		}
	} else if !backupMissing(p) {
		out.FileKept = true
	}
	if _, err := a.DB.ExecContext(ctx, `DELETE FROM backups WHERE id=?`, backupID); err != nil {
		return out, err
	}
	a.Log.Info("backup deleted", "id", backupID, "file_removed", out.FileRemoved, "file_kept", out.FileKept)
	return out, nil
}

// runAutoBackup makes one automatic backup per day (secrets excluded).
func (a *App) runAutoBackup(ctx context.Context) {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		var last string
		_ = a.DB.QueryRowContext(ctx, `SELECT COALESCE(MAX(created_at),'') FROM backups WHERE kind='auto'`).Scan(&last)
		lt, _ := time.Parse(time.RFC3339, last)
		if time.Since(lt) > 24*time.Hour {
			if p, err := a.CreateBackup(ctx, BackupOptions{Kind: "auto"}); err != nil {
				a.Log.Warn("auto backup", "error", err)
			} else {
				a.Log.Info("auto backup", "path", p)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// RestoreBackup restores an .agentbak into home. It must run with the daemon stopped
// (agentd restore). Paths under the old home dir are rewritten to the new one; an
// existing database is kept as tidebot.db.pre-restore.
//
// Ctrl+C, a closed terminal or SIGTERM no longer kill it mid-way: the signal
// is caught, the restore stops at its next checkpoint and rolls back.
func RestoreBackup(file, home, passphrase string) (*BackupManifest, error) {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	return restoreBackup(ctx, file, home, passphrase)
}

func readJSON(f *zip.File, v any) error {
	rc, err := f.Open()
	if err != nil {
		return err
	}
	defer rc.Close()
	return json.NewDecoder(io.LimitReader(rc, 1<<20)).Decode(v)
}

func extract(f *zip.File, dst string, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	rc, err := f.Open()
	if err != nil {
		return err
	}
	defer rc.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, io.LimitReader(rc, 8<<30)); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

const pbkdfIter = 600000

func passKey(pass string, salt []byte) ([]byte, error) {
	return pbkdf2.Key(sha256.New, pass, salt, pbkdfIter, 32)
}

func sealWithPassphrase(plain []byte, pass string) ([]byte, error) {
	salt := make([]byte, 16)
	_, _ = rand.Read(salt)
	key, err := passKey(pass, salt)
	if err != nil {
		return nil, err
	}
	blk, _ := aes.NewCipher(key)
	g, _ := cipher.NewGCM(blk)
	nonce := make([]byte, g.NonceSize())
	_, _ = rand.Read(nonce)
	return append(append(salt, nonce...), g.Seal(nil, nonce, plain, nil)...), nil
}

func openWithPassphrase(enc []byte, pass string) ([]byte, error) {
	if len(enc) < 16+12 {
		return nil, errors.New("short")
	}
	key, err := passKey(pass, enc[:16])
	if err != nil {
		return nil, err
	}
	blk, _ := aes.NewCipher(key)
	g, _ := cipher.NewGCM(blk)
	return g.Open(nil, enc[16:16+g.NonceSize()], enc[16+g.NonceSize():], nil)
}
