package app

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func aiWorkDirs(t *testing.T, a *App) []string {
	t.Helper()
	ents, err := os.ReadDir(a.aiWorkRoot())
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	var out []string
	for _, e := range ents {
		out = append(out, e.Name())
	}
	return out
}

func aiWaitNewWS(t *testing.T, a *App, job, prev string) {
	t.Helper()
	aiWait(t, a, job, "generating", "checking", "review")
	waitFor(t, 30*time.Second, func() bool { return aiJobWS(t, job) != prev })
	aiWait(t, a, job, "review")
}

func aiJobWS(t *testing.T, job string) string {
	t.Helper()
	j, err := (&App{}).aiJob(job)
	if err != nil {
		t.Fatal(err)
	}
	aiState.mu.Lock()
	defer aiState.mu.Unlock()
	return j.ws
}

// Regenerating / retrying a build and installing must not leave the previous
// workspace behind, and builder folders live in the data dir, not the system temp dir.
func TestAIPluginWorkspacesCleaned(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 needed for the generated demo plugin")
	}
	a := newTestApp(t)
	ctx := context.Background()
	r, err := a.CallExt(ctx, "plugins.ai.draft", json.RawMessage(`{"description":"watch GitHub releases for a repo"}`))
	if err != nil {
		t.Fatal(err)
	}
	job := r.(map[string]any)["id"].(string)
	aiWait(t, a, job, "spec_ready")
	if _, err := os.Stat(filepath.Join(a.aiWorkRoot())); err == nil {
		if d := aiWorkDirs(t, a); len(d) != 0 {
			t.Fatalf("draft left scratch folders: %v", d)
		}
	}
	if _, err := a.CallExt(ctx, "plugins.ai.generate", json.RawMessage(`{"job_id":"`+job+`"}`)); err != nil {
		t.Fatal(err)
	}
	aiWait(t, a, job, "review")
	first := aiJobWS(t, job)
	if filepath.Dir(filepath.Dir(first)) != a.aiWorkRoot() {
		t.Fatalf("workspace %s not under %s", first, a.aiWorkRoot())
	}
	if d := aiWorkDirs(t, a); len(d) != 1 {
		t.Fatalf("after generate: %v", d)
	}
	// Regenerate twice: only the newest workspace stays.
	for i := 0; i < 2; i++ {
		if _, err := a.CallExt(ctx, "plugins.ai.generate", json.RawMessage(`{"job_id":"`+job+`"}`)); err != nil {
			t.Fatal(err)
		}
		// generate answers before its goroutine marks the job "generating", so
		// also wait for the workspace to change (a slow start otherwise sees the
		// previous "review" and its workspace).
		aiWaitNewWS(t, a, job, first)
		if _, err := os.Stat(filepath.Dir(first)); !os.IsNotExist(err) {
			t.Fatalf("previous workspace %s left after regenerate", filepath.Dir(first))
		}
		if d := aiWorkDirs(t, a); len(d) != 1 {
			t.Fatalf("after regenerate %d: %v", i, d)
		}
		first = aiJobWS(t, job)
	}
	if _, err := a.CallExt(ctx, "plugins.ai.install", json.RawMessage(`{"job_id":"`+job+`","permissions":[]}`)); err != nil {
		t.Fatal(err)
	}
	if d := aiWorkDirs(t, a); len(d) != 0 {
		t.Fatalf("after install: %v", d)
	}
	in, _ := a.Plugins.Get(ctx, "github-release-watch")
	if in == nil || in.Current == nil {
		t.Fatal("plugin not installed")
	}
}

func TestPurgeAIWork(t *testing.T) {
	a := newTestApp(t)
	root := a.aiWorkRoot()
	for _, p := range []string{filepath.Join(root, "tidebot-ai-plugin-1", "plugin"), filepath.Join(root, "tidebot-ai-draft-2")} {
		if err := os.MkdirAll(p, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	keep := filepath.Join(a.Cfg.DataDir, "skillstage")
	_ = os.MkdirAll(keep, 0o700)
	a.purgeAIWork()
	if _, err := os.Stat(root); !os.IsNotExist(err) && len(aiWorkDirs(t, a)) != 0 {
		t.Fatalf("leftovers kept: %v", aiWorkDirs(t, a))
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatal("purge touched skillstage")
	}
	a.purgeAIWork() // missing root is fine
}
