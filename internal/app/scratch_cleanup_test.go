package app

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/plugin/official"
)

func tempMatches(t *testing.T, patterns ...string) map[string]bool {
	t.Helper()
	out := map[string]bool{}
	for _, p := range patterns {
		m, _ := filepath.Glob(filepath.Join(os.TempDir(), p))
		for _, x := range m {
			out[x] = true
		}
	}
	return out
}

func newInTemp(before map[string]bool, patterns ...string) []string {
	var out []string
	for _, p := range patterns {
		m, _ := filepath.Glob(filepath.Join(os.TempDir(), p))
		for _, x := range m {
			if !before[x] {
				out = append(out, x)
			}
		}
	}
	return out
}

func scratchNames(a *App) []string {
	ents, _ := os.ReadDir(filepath.Join(a.Cfg.DataDir, "scratch"))
	var out []string
	for _, e := range ents {
		out = append(out, e.Name())
	}
	return out
}

func hasPrefix(names []string, prefix string) bool {
	for _, n := range names {
		if strings.HasPrefix(n, prefix) {
			return true
		}
	}
	return false
}

// Short-lived working folders (backup snapshot, dry-run copy, skill set import,
// official plugin extraction, AI builder self-check) belong to
// the data dir's scratch folder, not the system temp dir, and are gone when the
// operation ends.
func TestScratchFoldersLiveInDataDir(t *testing.T) {
	a := newTestApp(t)
	ctx := context.Background()
	patterns := []string{"tidebot-backup-*", "tidebot-dryrun-*", "tidebot-set-*", "tidebot-official-*", "tidebot-plugin-*", "plugin-check-home-*"}
	before := tempMatches(t, patterns...)

	if _, err := a.CreateBackup(ctx, BackupOptions{}); err != nil {
		t.Fatal(err)
	}
	if n := scratchNames(a); len(n) != 0 {
		t.Fatalf("backup left scratch: %v", n)
	}

	// Dry run: catch the copy while the run is going.
	tid := mkTask(t, a, "dry scratch")
	dr, err := a.StartDryRun(tid)
	if err != nil {
		t.Fatal(err)
	}
	seen := false
	for i := 0; i < 200 && !seen; i++ {
		seen = hasPrefix(scratchNames(a), "tidebot-dryrun-")
		if !seen {
			time.Sleep(10 * time.Millisecond)
		}
	}
	if !seen {
		t.Fatalf("dry-run copy not under %s: %v", filepath.Join(a.Cfg.DataDir, "scratch"), scratchNames(a))
	}
	var got *DryRun
	waitFor(t, 30*time.Second, func() bool { got, _ = a.DryRunResult(dr.ID); return got.Status != "running" })
	waitFor(t, 5*time.Second, func() bool { return !hasPrefix(scratchNames(a), "tidebot-dryrun-") })

	// Skill set import (a broken archive still extracts into the temp folder).
	_, _ = a.Skills.ImportSet(ctx, []byte("not a zip"))

	// Official plugin extraction.
	list, err := official.List()
	if err != nil || len(list) == 0 {
		t.Fatalf("official list: %v %d", err, len(list))
	}
	if _, err := official.StageIn(ctx, a.Plugins, list[0].ID, a.scratchRoot()); err != nil {
		t.Fatal(err)
	}

	// AI builder: draft + generate runs the self-check.
	if _, err := exec.LookPath("python3"); err == nil {
		r, err := a.CallExt(ctx, "plugins.ai.draft", json.RawMessage(`{"description":"watch GitHub releases for a repo"}`))
		if err != nil {
			t.Fatal(err)
		}
		job := r.(map[string]any)["id"].(string)
		aiWait(t, a, job, "spec_ready")
		if _, err := a.CallExt(ctx, "plugins.ai.generate", json.RawMessage(`{"job_id":"`+job+`"}`)); err != nil {
			t.Fatal(err)
		}
		aiWait(t, a, job, "review")
	}

	if leaked := newInTemp(before, patterns...); len(leaked) != 0 {
		t.Fatalf("left in system temp dir: %v", leaked)
	}
	if n := scratchNames(a); len(n) != 0 {
		t.Fatalf("scratch left after operations: %v", n)
	}
}

func TestPurgeScratch(t *testing.T) {
	a := newTestApp(t)
	root := filepath.Join(a.Cfg.DataDir, "scratch")
	for _, p := range []string{filepath.Join(root, "tidebot-dryrun-1", "big", "copy.txt"), filepath.Join(root, "tidebot-backup-2", "tidebot.db")} {
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	keep := filepath.Join(a.Cfg.DataDir, "skillstage")
	_ = os.MkdirAll(keep, 0o700)
	a.purgeScratch()
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatalf("scratch kept: %v", scratchNames(a))
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatal("purge touched skillstage")
	}
	a.purgeScratch() // missing root is fine
}
