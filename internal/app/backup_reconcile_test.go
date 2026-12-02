package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func backupIDs(t *testing.T, a *App) (ids []string, missing int) {
	t.Helper()
	l, err := a.ListBackups(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range l {
		ids = append(ids, x["id"].(string))
		if x["missing"] == true {
			missing++
		}
	}
	return ids, missing
}

func idOf(p string) string { return backupNameRe.FindStringSubmatch(filepath.Base(p))[2] }

// Restoring an older backup into the same home: backups made since are adopted
// (listed and pruned again), rows whose files were deleted since are forgotten,
// an interrupted backup's .part is removed. A manual backup saved elsewhere is
// kept and marked missing.
func TestReconcileBackupsAfterRestore(t *testing.T) {
	a := newTestApp(t)
	ctx := context.Background()
	home := a.Cfg.HomeDir
	a0, err := a.CreateBackup(ctx, BackupOptions{Kind: "auto"})
	if err != nil {
		t.Fatal(err)
	}
	away := filepath.Join(t.TempDir(), "usb", "mine.agentbak")
	_ = os.MkdirAll(filepath.Dir(away), 0o700)
	if _, err := a.CreateBackup(ctx, BackupOptions{Out: away}); err != nil {
		t.Fatal(err)
	}
	b0, err := a.CreateBackup(ctx, BackupOptions{}) // snapshot holds a0 and away
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(a0); err != nil { // pruned / deleted after b0
		t.Fatal(err)
	}
	if err := os.Remove(away); err != nil { // drive unplugged
		t.Fatal(err)
	}
	var later []string
	for i := 0; i < 3; i++ {
		p, err := a.CreateBackup(ctx, BackupOptions{Kind: "auto"})
		if err != nil {
			t.Fatal(err)
		}
		later = append(later, p)
	}
	part := filepath.Join(a.backupDir(), "tidebot-manual-20261202-101010-bak_19ad0000000aa.agentbak.part")
	if err := os.WriteFile(part, make([]byte, 4096), 0o600); err != nil {
		t.Fatal(err)
	}
	stray := filepath.Join(a.backupDir(), "notes.txt")
	fake := filepath.Join(a.backupDir(), "tidebot-auto-20261202-101010-bak_19ad0000000bb.agentbak")
	_ = os.WriteFile(stray, []byte("x"), 0o600)
	_ = os.WriteFile(fake, []byte("not a zip"), 0o600)
	a.Close()
	if _, err := RestoreBackup(b0, home, ""); err != nil {
		t.Fatal(err)
	}
	b := openRestoredApp(t, home)

	// what the restored install sees before reconciling (the old behaviour)
	ids, missing := backupIDs(t, b)
	if len(ids) != 2 || missing != 2 {
		t.Fatalf("restored rows %v missing %d, want a0 + away both missing", ids, missing)
	}

	rep, err := b.reconcileBackups(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Adopted != 4 || rep.Forgotten != 1 || rep.Parts != 1 || rep.PartBytes != 4096 {
		t.Fatalf("reconcile %+v", rep)
	}
	ids, missing = backupIDs(t, b)
	want := []string{idOf(later[2]), idOf(later[1]), idOf(later[0]), idOf(b0)}
	if missing != 1 || len(ids) != 5 || strings.Join(ids[:4], ",") != strings.Join(want, ",") {
		t.Fatalf("after reconcile %v (missing %d), want %v then the away backup", ids, missing, want)
	}
	for _, p := range []string{stray, fake} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("reconcile touched %s: %v", p, err)
		}
	}
	if _, err := os.Stat(part); !os.IsNotExist(err) {
		t.Fatalf(".part kept: %v", err)
	}
	var kind, created string
	_ = b.DB.QueryRow(`SELECT kind, created_at FROM backups WHERE id=?`, idOf(b0)).Scan(&kind, &created)
	if kind != "manual" || !strings.HasSuffix(created, "Z") {
		t.Fatalf("adopted b0 kind %q created %q", kind, created)
	}
	// second run changes nothing
	if rep, err := b.reconcileBackups(ctx); err != nil || rep != (BackupReconcile{}) {
		t.Fatalf("second reconcile %+v %v", rep, err)
	}
}

// Adopted automatic backups count toward AutoBackupKeep again, and the newest
// are kept even when several share a created_at second.
func TestReconcileBackupsPrunesAdoptedAuto(t *testing.T) {
	a := newTestApp(t)
	ctx := context.Background()
	var all []string
	for i := 0; i < AutoBackupKeep+2; i++ {
		if i == AutoBackupKeep {
			// as after restoring an old database: the first ones lose their rows
			if _, err := a.DB.Exec(`DELETE FROM backups`); err != nil {
				t.Fatal(err)
			}
		}
		p, err := a.CreateBackup(ctx, BackupOptions{Kind: "auto"})
		if err != nil {
			t.Fatal(err)
		}
		all = append(all, p)
	}
	rep, err := a.reconcileBackups(ctx)
	if err != nil || rep.Adopted != AutoBackupKeep {
		t.Fatalf("reconcile %+v %v", rep, err)
	}
	ids, _ := backupIDs(t, a)
	if len(ids) != AutoBackupKeep {
		t.Fatalf("kept %d auto backups", len(ids))
	}
	for i, p := range all {
		_, err := os.Stat(p)
		if old := i < 2; old != os.IsNotExist(err) {
			t.Fatalf("backup %d removed=%v, want %v", i, os.IsNotExist(err), old)
		}
	}
	if ids[0] != idOf(all[len(all)-1]) {
		t.Fatalf("newest not first: %v", ids)
	}
}

func TestInDir(t *testing.T) {
	d := filepath.Join(t.TempDir(), "backups")
	for p, want := range map[string]bool{
		filepath.Join(d, "x.agentbak"): true,
		d:                              false,
		d + "-old" + string(filepath.Separator) + "x": false,
		filepath.Join(filepath.Dir(d), "x"):           false,
	} {
		if got := inDir(p, d); got != want {
			t.Errorf("inDir(%q) = %v", p, got)
		}
	}
}
