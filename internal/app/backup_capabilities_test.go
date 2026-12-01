package app

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Zhengmingming1/tidebot/internal/capability"
)

// Installed extensions are verified against their on-disk snapshot before every
// use, so a backup without data/capabilities restores rows that can never run.
func TestBackupRestoresInstalledCapabilitySnapshots(t *testing.T) {
	a := newTestApp(t)
	ctx := context.Background()
	lock := capability.Lock{Format: capability.LockFormat, ID: "backup-cap", Title: "Backup", Components: []capability.Component{{Type: "agent", Name: "backup", Path: "SKILL.md"}}, Source: capability.Source{Kind: "local", Trust: "unknown"}}
	old, err := a.caps().Install(ctx, lock, map[string][]byte{"SKILL.md": []byte("old"), "lib/a.txt": []byte("a\r\nb")})
	if err != nil {
		t.Fatal(err)
	}
	cur, err := a.caps().Install(ctx, lock, map[string][]byte{"SKILL.md": []byte("current"), "lib/a.txt": []byte("a\nb")})
	if err != nil {
		t.Fatal(err)
	}
	capRoot := filepath.Join(a.Cfg.DataDir, "capabilities")
	// Leftovers that are not published versions must not be carried along.
	for _, junk := range []string{filepath.Join(capRoot, "backup-cap", ".stage-x", "src", "f"), filepath.Join(capRoot, "orphan", "capver_x", "f")} {
		if err := os.MkdirAll(filepath.Dir(junk), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(junk, []byte("junk"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if runtime.GOOS != "windows" {
		if err := os.Symlink(filepath.Join(a.Cfg.HomeDir, "config.yaml"), filepath.Join(capRoot, "backup-cap", cur.VersionID, "src", "link")); err != nil {
			t.Fatal(err)
		}
	}
	out, err := a.CreateBackup(ctx, BackupOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		_ = os.Remove(filepath.Join(capRoot, "backup-cap", cur.VersionID, "src", "link"))
	}
	zr, err := zip.OpenReader(out)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, f := range zr.File {
		if strings.HasPrefix(f.Name, "data/capabilities/") {
			names = append(names, f.Name)
		}
	}
	zr.Close()
	want := map[string]bool{}
	for _, v := range []string{old.VersionID, cur.VersionID} {
		for _, f := range []string{"capability.lock.json", "src/SKILL.md", "src/lib/a.txt"} {
			want["data/capabilities/backup-cap/"+v+"/"+f] = true
		}
	}
	if len(names) != len(want) {
		t.Fatalf("backup capability entries = %v, want %d", names, len(want))
	}
	for _, n := range names {
		if !want[n] {
			t.Fatalf("unexpected capability entry %s", n)
		}
	}

	home := t.TempDir()
	if _, err := RestoreBackup(out, home, ""); err != nil {
		t.Fatal(err)
	}
	b := openRestoredApp(t, home)
	for _, v := range []string{old.VersionID, cur.VersionID} {
		if err := b.caps().Verify(ctx, "backup-cap", v); err != nil {
			t.Fatalf("restored version %s does not verify: %v", v, err)
		}
	}
	got, err := os.ReadFile(filepath.Join(b.Cfg.DataDir, "capabilities", "backup-cap", cur.VersionID, "src", "lib", "a.txt"))
	if err != nil || string(got) != "a\nb" {
		t.Fatalf("restored file %q %v", got, err)
	}
	info, err := os.Stat(filepath.Join(b.Cfg.DataDir, "capabilities", "backup-cap", cur.VersionID, "src", "SKILL.md"))
	if err != nil || info.Mode().Perm()&0o222 != 0 {
		t.Fatalf("restored snapshot file is writable: %v %v", info, err)
	}
	if _, err := b.caps().ExportBundle(ctx, "backup-cap", cur.VersionID); err != nil {
		t.Fatalf("export after restore: %v", err)
	}
	for _, p := range []string{filepath.Join(b.Cfg.DataDir, "capabilities", "orphan"), filepath.Join(b.Cfg.DataDir, "capabilities", "backup-cap", ".stage-x")} {
		if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("restore created %s: %v", p, err)
		}
	}
}

// A version garbage-collected between the database snapshot and the file walk
// is skipped instead of failing the whole backup.
func TestBackupSkipsCapabilityVersionRemovedDuringBackup(t *testing.T) {
	a := newTestApp(t)
	ctx := context.Background()
	lock := capability.Lock{Format: capability.LockFormat, ID: "gone-cap", Title: "Gone", Components: []capability.Component{{Type: "agent", Name: "gone", Path: "SKILL.md"}}, Source: capability.Source{Kind: "local", Trust: "unknown"}}
	r, err := a.caps().Install(ctx, lock, map[string][]byte{"SKILL.md": []byte("x")})
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(a.Cfg.DataDir, "capabilities", "gone-cap", r.VersionID)
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := a.CreateBackup(ctx, BackupOptions{}); err != nil {
		t.Fatalf("backup failed on a vanished snapshot: %v", err)
	}
}

func openRestoredApp(t *testing.T, home string) *App {
	t.Helper()
	b := newTestApp(t)
	b.Close()
	cfg := b.Cfg
	cfg.HomeDir = home
	cfg.DataDir = filepath.Join(home, "data")
	cfg.DBPath = filepath.Join(home, "data", "tidebot.db")
	cfg.IPCPath = filepath.Join(t.TempDir(), "b.sock")
	r, err := Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	return r
}

// Restoring over an install that already has read-only snapshot files, and
// rolling back, works the same on every platform (Windows read-only attribute).
func TestRestoreCapabilitySnapshotsReadOnlyAndRollback(t *testing.T) {
	home := t.TempDir()
	dataDir := filepath.Join(home, "data")
	existing := filepath.Join(dataDir, "capabilities", "c1", "capver_1", "src", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(existing), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(existing, []byte("local"), 0o444); err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{
		"data/capabilities/c1/capver_1/src/SKILL.md":         []byte("from backup"),
		"data/capabilities/c1/capver_1/capability.lock.json": []byte("{}"),
		"data/capabilities/c2/capver_2/src/nested/tool.py":   []byte("print(1)\r\n"),
		"data/capabilities/c2/capver_2/capability.lock.json": []byte("{}"),
	}
	bad := map[string][]byte{"data/tidebot.db": []byte("not a SQLite database")}
	for k, v := range files {
		bad[k] = v
	}
	archive := filepath.Join(t.TempDir(), "bad.agentbak")
	writeBackupTransactionArchive(t, archive, BackupManifest{Format: BackupFormat, HomeDir: home, DataDir: dataDir}, bad)
	if _, err := RestoreBackup(archive, home, ""); err == nil {
		t.Fatal("restore accepted an invalid database")
	}
	if got, err := os.ReadFile(existing); err != nil || string(got) != "local" {
		t.Fatalf("rollback lost the existing snapshot file: %q %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(dataDir, "capabilities", "c2", "capver_2", "src", "nested", "tool.py")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("rollback left a restored snapshot file: %v", err)
	}
	if journals, _ := filepath.Glob(filepath.Join(home, ".tidebot-restore-*")); len(journals) != 0 {
		t.Fatalf("rollback left journals %v", journals)
	}

	good := map[string][]byte{"data/tidebot.db": nil}
	for k, v := range files {
		good[k] = v
	}
	archive = filepath.Join(t.TempDir(), "good.agentbak")
	writeBackupTransactionArchive(t, archive, BackupManifest{Format: BackupFormat, HomeDir: home, DataDir: dataDir}, good)
	if _, err := RestoreBackup(archive, home, ""); err != nil {
		t.Fatal(err)
	}
	for name, want := range files {
		p := filepath.Join(home, filepath.FromSlash(name))
		got, err := os.ReadFile(p)
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("%s = %q %v", name, got, err)
		}
		info, err := os.Stat(p)
		if err != nil || info.Mode().Perm()&0o222 != 0 {
			t.Fatalf("%s is writable after restore: %v %v", name, info, err)
		}
	}
	if journals, _ := filepath.Glob(filepath.Join(home, ".tidebot-restore-*")); len(journals) != 0 {
		t.Fatalf("restore left journals %v", journals)
	}
}
