package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// stageApproved installs a minimal plugin "echo-ai" at version ver and returns its version id.
func stageApproved(t *testing.T, a *App, ver string) string {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	y := "id: echo-ai\nname: Echo AI\nversion: " + ver + "\n"
	if err := os.WriteFile(filepath.Join(dir, "plugin.yaml"), []byte(y), 0o644); err != nil {
		t.Fatal(err)
	}
	v, err := a.Plugins.Stage(ctx, dir, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Plugins.Approve(ctx, v.ID, v.Requested); err != nil {
		t.Fatal(err)
	}
	return v.ID
}

func aiMsgCount(t *testing.T, a *App, q string, args ...any) int {
	t.Helper()
	var n int
	if err := a.DB.QueryRow(q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// Uninstalling a plugin drops its AI build / iterate conversation. Before: the rows
// stayed, and the "AI 迭代" drawer of the next plugin that reused the id listed
// the old plugin's requests (2 of 2 shown, with no version).
func TestPluginUninstallDropsAIConversation(t *testing.T) {
	a := newTestApp(t)
	ctx := context.Background()
	vid := stageApproved(t, a, "0.1.0")
	now := time.Now().UTC().Format(time.RFC3339)
	for i, role := range []string{"user", "assistant"} {
		if _, err := a.DB.Exec(`INSERT INTO plugin_ai_messages(id, plugin_id, role, body, version_id, created_at) VALUES(?,?,?,?,?,?)`,
			"pam_"+role, "echo-ai", role, []string{"每天提醒我喝水", "v0.1.0"}[i], vid, now); err != nil {
			t.Fatal(err)
		}
	}
	msgs := func() []map[string]string {
		t.Helper()
		r, err := a.CallExt(ctx, "plugins.ai.messages", json.RawMessage(`{"id":"echo-ai"}`))
		if err != nil {
			t.Fatal(err)
		}
		return r.([]map[string]string)
	}
	if m := msgs(); len(m) != 2 || m[0]["version"] != "0.1.0" {
		t.Fatalf("installed: %v", m)
	}
	if _, err := a.CallExt(ctx, "plugins.uninstall", json.RawMessage(`{"id":"echo-ai"}`)); err != nil {
		t.Fatal(err)
	}
	if n := aiMsgCount(t, a, `SELECT COUNT(*) FROM plugin_ai_messages WHERE plugin_id='echo-ai'`); n != 0 {
		t.Fatalf("%d AI messages left after uninstall", n)
	}
	stageApproved(t, a, "1.0.0") // a new plugin reusing the id
	if m := msgs(); len(m) != 0 {
		t.Fatalf("new plugin shows the old conversation: %v", m)
	}
}

// Rows left by an uninstall from an older build are hidden at once and pruned
// after a day; a live plugin's conversation is never touched.
func TestPluginAIOrphanMessagesPruned(t *testing.T) {
	a := newTestApp(t)
	ctx := context.Background()
	vid := stageApproved(t, a, "0.1.0")
	now := time.Now()
	ago := func(h int) string { return now.Add(-time.Duration(h) * time.Hour).UTC().Format(time.RFC3339) }
	ins := func(id, plugin, ver, at string) {
		t.Helper()
		if _, err := a.DB.Exec(`INSERT INTO plugin_ai_messages(id, plugin_id, role, body, version_id, created_at) VALUES(?,?,?,?,?,?)`, id, plugin, "user", "x", ver, at); err != nil {
			t.Fatal(err)
		}
	}
	ins("pam_live_old", "echo-ai", vid, ago(24*400))     // live plugin, old: stays
	ins("pam_gone_old", "gone-plugin", "plv_x", ago(48)) // uninstalled, past a day: goes
	ins("pam_gone_new", "gone-plugin", "plv_x", ago(1))  // uninstalled, within a day: stays this pass
	ins("pam_stale_ver", "echo-ai", "plv_from_old_install", ago(24*30))

	r, err := a.CallExt(ctx, "plugins.ai.messages", json.RawMessage(`{"id":"echo-ai"}`))
	if err != nil {
		t.Fatal(err)
	}
	if m := r.([]map[string]string); len(m) != 1 {
		t.Fatalf("messages of versions that no longer exist are listed: %v", m)
	}
	if n, err := a.previewPruneRows(ctx, DefaultRetention, now); err != nil || n != 1 {
		t.Fatalf("preview %d %v, want 1", n, err)
	}
	if n, err := a.pruneRows(ctx, DefaultRetention, now); err != nil || n != 1 {
		t.Fatalf("pruned %d %v, want 1", n, err)
	}
	if n := aiMsgCount(t, a, `SELECT COUNT(*) FROM plugin_ai_messages WHERE id='pam_gone_old'`); n != 0 {
		t.Fatal("orphan past a day kept")
	}
	if n := aiMsgCount(t, a, `SELECT COUNT(*) FROM plugin_ai_messages`); n != 3 {
		t.Fatalf("%d rows left, want 3", n)
	}
}
