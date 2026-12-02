package capability

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// Startup recovery removes <capabilities>/<id>/ directories that are left
// empty and have no version in the database (a restore that dropped the
// extension, a first install that failed before publishing), and keeps every
// directory that still matters.
func TestRecoverStorageRemovesEmptyOrphanDirs(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	installed, err := s.Install(ctx, testLock(), testFiles())
	if err != nil {
		t.Fatal(err)
	}
	// A second installed extension whose files are gone (an old backup
	// restored): its row exists, so the empty directory is kept for reinstall.
	missing := testLock()
	missing.ID = "missing-files"
	missing.Components = []Component{{Type: "skill", Name: "missing", SkillID: "sk_missing", VersionID: "ver_missing"}}
	m, err := s.Install(ctx, missing, testFiles())
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(s.DataDir, "capabilities")
	if err = os.RemoveAll(filepath.Join(root, m.ID, m.VersionID)); err != nil {
		t.Fatal(err)
	}
	mkdir := func(parts ...string) string {
		t.Helper()
		p := filepath.Join(append([]string{root}, parts...)...)
		if err := os.MkdirAll(p, 0o700); err != nil {
			t.Fatal(err)
		}
		return p
	}
	// Restored over an install that had an extension the backup lacks.
	restored := mkdir("local-only")
	orphan := mkdir("local-only", "capver_orphan")
	if err = os.WriteFile(filepath.Join(orphan, "capability.lock.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	failed := mkdir("failed-first-install")
	// Unknown content is never deleted.
	stray := mkdir("stray")
	if err = os.WriteFile(filepath.Join(stray, "notes.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Not a capability ID: outside what recovery owns.
	hidden := mkdir(".hidden")

	n, err := s.RecoverStorage(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if n != 3 { // capver_orphan, local-only/, failed-first-install/
		t.Fatalf("recovered %d, want 3", n)
	}
	for _, p := range []string{orphan, restored, failed} {
		if _, err := os.Lstat(p); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("orphan left behind:", p)
		}
	}
	for _, p := range []string{stray, hidden, filepath.Join(root, m.ID), filepath.Join(root, installed.ID, installed.VersionID)} {
		if _, err := os.Lstat(p); err != nil {
			t.Fatal("kept directory removed:", p, err)
		}
	}
	if err = s.Verify(ctx, installed.ID, installed.VersionID); err != nil {
		t.Fatal(err)
	}
	// A second start finds nothing more to do.
	if n, err = s.RecoverStorage(ctx); err != nil || n != 0 {
		t.Fatalf("second recovery = %d, %v", n, err)
	}
	// The ID can be installed again after its directory was removed.
	again := testLock()
	again.ID = "failed-first-install"
	again.Components = []Component{{Type: "skill", Name: "again", SkillID: "sk_again", VersionID: "ver_again"}}
	r, err := s.Install(ctx, again, testFiles())
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Verify(ctx, r.ID, r.VersionID); err != nil {
		t.Fatal(err)
	}
}
