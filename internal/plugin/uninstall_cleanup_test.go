package plugin

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// Uninstall with keepData keeps only the data folder: the version folders belong to
// version rows that are deleted, so nothing could reach or reclaim them later.
// Before: every version folder stayed on disk (2 of 2 here).
func TestUninstallKeepDataDropsVersionFolders(t *testing.T) {
	ctx := context.Background()
	for _, keep := range []bool{true, false} {
		s := newStore(t)
		var dirs []string
		for _, ver := range []string{"1.0.0", "1.1.0"} {
			v, err := s.Stage(ctx, writeNamed(t, "Demo", ver), "")
			if err != nil {
				t.Fatal(err)
			}
			if err := s.Approve(ctx, v.ID, v.Requested); err != nil {
				t.Fatal(err)
			}
			dirs = append(dirs, v.Dir)
		}
		data := filepath.Join(s.Root, "demo-plugin", "data")
		if err := os.MkdirAll(data, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(data, "state.json"), []byte("{}"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := s.DB.Exec(`INSERT INTO plugin_ai_messages(id, plugin_id, role, body, version_id, created_at) VALUES('pam1','demo-plugin','user','x','v','2026-01-01T00:00:00Z')`); err != nil {
			t.Fatal(err)
		}
		if err := s.Uninstall(ctx, "demo-plugin", keep); err != nil {
			t.Fatal(err)
		}
		for _, d := range dirs {
			if _, err := os.Stat(d); !os.IsNotExist(err) {
				t.Fatalf("keep=%v: version folder %s left (%v)", keep, d, err)
			}
		}
		_, err := os.Stat(filepath.Join(data, "state.json"))
		if keep && err != nil {
			t.Fatalf("keepData lost the data folder: %v", err)
		}
		if !keep && !os.IsNotExist(err) {
			t.Fatalf("data folder kept without keepData: %v", err)
		}
		var n int
		_ = s.DB.QueryRow(`SELECT COUNT(*) FROM plugin_ai_messages`).Scan(&n)
		if n != 0 {
			t.Fatalf("keep=%v: %d AI messages left", keep, n)
		}
	}
}
