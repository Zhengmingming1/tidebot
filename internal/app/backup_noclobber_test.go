package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func rowsAt(t *testing.T, a *App, p string) int {
	t.Helper()
	n := 0
	for _, r := range backupRows(t, a) {
		if r["path"] == p {
			n++
		}
	}
	return n
}

// Before: backup.create with an out that already existed renamed over it (any
// file the caller named was lost) and a second row pointed at the same file.
func TestCreateBackupNeverOverwrites(t *testing.T) {
	a := newTestApp(t)
	ctx := context.Background()
	dir := t.TempDir()

	mine := filepath.Join(dir, "thesis.docx")
	if err := os.WriteFile(mine, []byte("my only copy"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := a.CreateBackup(ctx, BackupOptions{Out: mine})
	wantCode(t, err, 409, "out_exists")
	if b, _ := os.ReadFile(mine); string(b) != "my only copy" {
		t.Fatalf("file was changed: %q", b)
	}
	if _, err := os.Stat(mine + ".part"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("no .part may be left")
	}

	sub := filepath.Join(dir, "a-folder")
	if err := os.Mkdir(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	_, err = a.CreateBackup(ctx, BackupOptions{Out: sub})
	wantCode(t, err, 409, "out_exists")

	out := filepath.Join(dir, "usb.agentbak")
	if _, err := a.CreateBackup(ctx, BackupOptions{Out: out}); err != nil {
		t.Fatal(err)
	}
	first, _ := os.ReadFile(out)
	_, err = a.CreateBackup(ctx, BackupOptions{Out: out})
	wantCode(t, err, 409, "out_exists")
	if again, _ := os.ReadFile(out); string(again) != string(first) {
		t.Fatal("second backup replaced the first")
	}
	if n := rowsAt(t, a, out); n != 1 {
		t.Fatalf("rows at %s: %d", out, n)
	}
	if n := len(backupRows(t, a)); n != 1 {
		t.Fatalf("refused backups must not add rows: %d", n)
	}
}

// A row whose file is gone ("file missing") must not end up as a second row
// for the new backup written to the same path.
func TestCreateBackupReplacesMissingRow(t *testing.T) {
	a := newTestApp(t)
	ctx := context.Background()
	out := filepath.Join(t.TempDir(), "usb.agentbak")
	if _, err := a.CreateBackup(ctx, BackupOptions{Out: out}); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(out); err != nil {
		t.Fatal(err)
	}
	if _, err := a.CreateBackup(ctx, BackupOptions{Out: out}); err != nil {
		t.Fatal(err)
	}
	if n := rowsAt(t, a, out); n != 1 {
		t.Fatalf("rows at %s: %d", out, n)
	}
	for _, r := range backupRows(t, a) {
		if r["missing"] == true {
			t.Fatalf("stale row kept: %v", r)
		}
	}
}

// The final step must not replace a file that appeared while the archive was
// being written (the up-front check alone would race).
func TestPublishNoReplace(t *testing.T) {
	dir := t.TempDir()
	tmp, dst := filepath.Join(dir, "x.part"), filepath.Join(dir, "x")
	os.WriteFile(tmp, []byte("new"), 0o600)
	os.WriteFile(dst, []byte("theirs"), 0o600)
	if err := publishNoReplace(tmp, dst); !errors.Is(err, os.ErrExist) {
		t.Fatalf("want ErrExist, got %v", err)
	}
	if b, _ := os.ReadFile(dst); string(b) != "theirs" {
		t.Fatalf("dst replaced: %q", b)
	}
	os.Remove(dst)
	if err := publishNoReplace(tmp, dst); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(dst); string(b) != "new" {
		t.Fatalf("dst %q", b)
	}
	if _, err := os.Stat(tmp); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("tmp must be gone")
	}
}

// packs.export resolved a relative out against agentd's working directory.
func TestExportPackRejectsRelativeOut(t *testing.T) {
	a := newTestApp(t)
	wd := t.TempDir()
	old, _ := os.Getwd()
	if err := os.Chdir(wd); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(old) })
	_, err := a.ExportPack(context.Background(), "p", []string{"t"}, "rel.zip")
	wantCode(t, err, 400, "invalid_out")
	if ents, _ := os.ReadDir(wd); len(ents) != 0 {
		t.Fatalf("nothing should be written: %v", ents)
	}
	dst := filepath.Join(t.TempDir(), "w.zip")
	for _, s := range []string{"one", "two"} {
		if err := writeReplace(dst, []byte(s)); err != nil {
			t.Fatal(err)
		}
	}
	if b, _ := os.ReadFile(dst); string(b) != "two" {
		t.Fatalf("dst %q", b)
	}
	if _, err := os.Stat(dst + ".part"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("no .part may be left")
	}
}
