package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/Zhengmingming1/tidebot/internal/webui"
)

func backupRows(t *testing.T, a *App) map[string]map[string]any {
	t.Helper()
	l, err := a.ListBackups(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	m := map[string]map[string]any{}
	for _, x := range l {
		m[x["id"].(string)] = x
	}
	return m
}

func wantCode(t *testing.T, err error, status int, code string) {
	t.Helper()
	var ce *webui.CapabilityError
	if !errors.As(err, &ce) || ce.Status != status || ce.Code != code {
		t.Fatalf("want %d %s, got %v", status, code, err)
	}
}

// Deleting a backup from Settings › Data: an archive in the backups folder is
// deleted with its row (and not adopted again at the next start); one saved
// elsewhere, or already gone, only loses its row and the file is not touched.
func TestDeleteBackup(t *testing.T) {
	a := newTestApp(t)
	ctx := context.Background()
	in, err := a.CreateBackup(ctx, BackupOptions{})
	if err != nil {
		t.Fatal(err)
	}
	auto, err := a.CreateBackup(ctx, BackupOptions{Kind: "auto"})
	if err != nil {
		t.Fatal(err)
	}
	away := filepath.Join(t.TempDir(), "usb", "mine.agentbak")
	_ = os.MkdirAll(filepath.Dir(away), 0o700)
	if _, err := a.CreateBackup(ctx, BackupOptions{Out: away}); err != nil {
		t.Fatal(err)
	}
	gone, err := a.CreateBackup(ctx, BackupOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}
	rows := backupRows(t, a)
	if len(rows) != 4 {
		t.Fatalf("rows %d", len(rows))
	}
	var awayID string
	for id, x := range rows {
		if x["path"] == away {
			awayID = id
			if x["in_folder"] != nil {
				t.Fatal("a backup saved elsewhere is not in the folder")
			}
		} else if x["in_folder"] != true {
			t.Fatalf("%v should be in the folder", x["path"])
		}
	}

	r, err := a.DeleteBackup(ctx, idOf(in))
	if err != nil || !r.FileRemoved || r.FileKept {
		t.Fatalf("in folder: %+v %v", r, err)
	}
	if _, err := os.Stat(in); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("file still there")
	}
	r, err = a.DeleteBackup(ctx, awayID)
	if err != nil || r.FileRemoved || !r.FileKept {
		t.Fatalf("elsewhere: %+v %v", r, err)
	}
	if _, err := os.Stat(away); err != nil {
		t.Fatal("a backup saved elsewhere must stay on disk")
	}
	r, err = a.DeleteBackup(ctx, idOf(gone))
	if err != nil || r.FileRemoved || r.FileKept {
		t.Fatalf("already gone: %+v %v", r, err)
	}
	rows = backupRows(t, a)
	if len(rows) != 1 || rows[idOf(auto)] == nil {
		t.Fatalf("left %v", rows)
	}
	rep, err := a.reconcileBackups(ctx)
	if err != nil || rep.Adopted != 0 {
		t.Fatalf("deleted backups came back: %+v %v", rep, err)
	}

	_, err = a.DeleteBackup(ctx, idOf(in))
	wantCode(t, err, 404, "not_found")
	_, err = a.DeleteBackup(ctx, " ")
	wantCode(t, err, 400, "invalid_id")
}

// Only plain archives named like ours, directly in the backups folder, are
// deleted: a folder under a backup's name, or a path in a subfolder, keeps its
// files and loses only the row.
func TestDeleteBackupLeavesOtherFiles(t *testing.T) {
	a := newTestApp(t)
	ctx := context.Background()
	dir := a.backupDir()
	odd := filepath.Join(dir, "tidebot-manual-20260101-000000-bak_0abc.agentbak")
	if err := os.MkdirAll(filepath.Join(odd, "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(dir, "old", "tidebot-manual-20260101-000000-bak_0def.agentbak")
	_ = os.MkdirAll(filepath.Dir(sub), 0o700)
	if err := os.WriteFile(sub, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, r := range [][2]string{{"bak_0abc", odd}, {"bak_0def", sub}} {
		if _, err := a.DB.ExecContext(ctx, `INSERT INTO backups(id, path, size_bytes, kind, created_at) VALUES(?,?,1,'manual','2026-01-01T00:00:00Z')`, r[0], r[1]); err != nil {
			t.Fatal(err)
		}
	}
	if backupRows(t, a)["bak_0def"]["in_folder"] != nil {
		t.Fatal("a subfolder is not the backups folder")
	}
	for _, id := range []string{"bak_0abc", "bak_0def"} {
		r, err := a.DeleteBackup(ctx, id)
		if err != nil || r.FileRemoved || !r.FileKept {
			t.Fatalf("%s: %+v %v", id, r, err)
		}
	}
	if _, err := os.Stat(filepath.Join(odd, "x")); err != nil {
		t.Fatal("folder touched")
	}
	if _, err := os.Stat(sub); err != nil {
		t.Fatal("subfolder file touched")
	}
}

// A file that can't be deleted keeps its row, so the list and the folder agree
// and the owner can try again.
func TestDeleteBackupRemoveFails(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs POSIX permissions as a normal user")
	}
	a := newTestApp(t)
	ctx := context.Background()
	p, err := a.CreateBackup(ctx, BackupOptions{})
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Dir(p)
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	_, err = a.DeleteBackup(ctx, idOf(p))
	wantCode(t, err, 409, "remove_failed")
	if backupRows(t, a)[idOf(p)] == nil {
		t.Fatal("row dropped although the file is still there")
	}
	_ = os.Chmod(dir, 0o700)
	if r, err := a.DeleteBackup(ctx, idOf(p)); err != nil || !r.FileRemoved {
		t.Fatalf("retry: %+v %v", r, err)
	}
}
