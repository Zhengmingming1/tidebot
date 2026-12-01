package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"testing"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/capability"
	"github.com/Zhengmingming1/tidebot/internal/capability/managed"
	"github.com/Zhengmingming1/tidebot/internal/webui"
)

// exportedBundle installs the fixture capability, exports it and uninstalls
// it again, so the bundle can be imported as a fresh install.
func exportedBundle(t *testing.T) (*App, string, json.RawMessage) {
	t.Helper()
	a, r := installedCap(t)
	ctx := context.Background()
	raw, err := a.caps().ExportBundle(ctx, r.ID, r.VersionID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = a.DB.Exec(`DELETE FROM capability_bindings WHERE capability_id=?`, r.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = a.DB.Exec(`UPDATE chat_sessions SET bindings_json='[]'`); err != nil {
		t.Fatal(err)
	}
	if _, err = a.caps().UninstallWithReport(ctx, r.ID, "ui"); err != nil {
		t.Fatal(err)
	}
	s, err := a.CreateChatSession(ctx, webui.ChatSessionCreate{Origin: "chat"})
	if err != nil {
		t.Fatal(err)
	}
	return a, s.ID, raw
}

func importSnapshots(t *testing.T, a *App) []string {
	t.Helper()
	entries, err := os.ReadDir(a.importSnapshotDir())
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	out := []string{}
	for _, e := range entries {
		out = append(out, e.Name())
	}
	sort.Strings(out)
	return out
}

func importBundle(t *testing.T, a *App, sid string, raw json.RawMessage) capabilityProposalView {
	t.Helper()
	v, err := a.CapabilityRequest(context.Background(), "import", webui.CapabilityRequest{SessionID: sid, Bundle: raw})
	if err != nil {
		t.Fatal(err)
	}
	return v.(capabilityProposalView)
}

func TestImportedSnapshotKeptWhilePendingAndPrunedAfterDecision(t *testing.T) {
	a, sid, raw := exportedBundle(t)
	ctx := context.Background()

	// Dismissed import: the review copy is no longer needed.
	p := importBundle(t, a, sid, raw)
	want := []string{p.Lock.FilesSHA256 + ".json"}
	if got := importSnapshots(t, a); len(got) != 1 || got[0] != want[0] {
		t.Fatalf("pending import copy %v, want %v", got, want)
	}
	if removed, _, err := a.pruneImportedSnapshots(ctx); err != nil || len(removed) != 0 {
		t.Fatalf("pending copy pruned: %v %v", removed, err)
	}
	if _, err := a.CapabilityRequest(ctx, "dismiss", webui.CapabilityRequest{ProposalID: p.ID, SessionID: sid}); err != nil {
		t.Fatal(err)
	}
	if got := importSnapshots(t, a); len(got) != 0 {
		t.Fatalf("dismissed import left %v", got)
	}

	// Installed import: the version keeps its own snapshot.
	p = importBundle(t, a, sid, raw)
	files, err := a.CapabilityRequest(ctx, "files", webui.CapabilityRequest{ProposalID: p.ID, SessionID: sid})
	if err != nil || len(files.(map[string]any)["files"].([]string)) == 0 {
		t.Fatal(files, err)
	}
	v, err := a.CapabilityRequest(ctx, "confirm", webui.CapabilityRequest{ProposalID: p.ID, SessionID: sid, Reviewed: true, SecondaryConfirm: true})
	if err != nil {
		t.Fatal(err)
	}
	rec := v.(capability.Record)
	if got := importSnapshots(t, a); len(got) != 0 {
		t.Fatalf("installed import left %v", got)
	}

	// Rescanning the installed bundle still reviews and applies without the copy.
	value, err := a.proposeCapabilityRescan(ctx, webui.CapabilityRequest{CapabilityID: rec.ID, SessionID: sid})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(value)
	var rescan capabilityProposalView
	if err = json.Unmarshal(b, &rescan); err != nil {
		t.Fatal(err)
	}
	if rescan.Lock.Source.Kind != "bundle" {
		t.Fatalf("rescan source %q", rescan.Lock.Source.Kind)
	}
	file, err := a.CapabilityRequest(ctx, "file", webui.CapabilityRequest{ProposalID: rescan.ID, SessionID: sid, Path: "SKILL.md"})
	if err != nil || file.(map[string]any)["text"] == "" {
		t.Fatal(file, err)
	}
	if _, err = a.CapabilityRequest(ctx, "confirm", webui.CapabilityRequest{ProposalID: rescan.ID, SessionID: sid, Reviewed: true, SecondaryConfirm: true}); err != nil {
		t.Fatalf("rescan of installed bundle: %v", err)
	}
}

func TestImportedSnapshotPruneExpiredAndCrashLeftovers(t *testing.T) {
	a, sid, raw := exportedBundle(t)
	ctx := context.Background()
	p := importBundle(t, a, sid, raw)
	dir := a.importSnapshotDir()
	stage := filepath.Join(dir, ".stage-123")
	other := filepath.Join(dir, "notes.txt")
	for _, f := range []string{stage, other} {
		if err := os.WriteFile(f, []byte("x"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	// Still pending: only the crash leftover goes.
	removed, _, err := a.pruneImportedSnapshots(ctx)
	if err != nil || len(removed) != 1 || removed[0] != "cache/capability-imports/.stage-123" {
		t.Fatalf("removed %v %v", removed, err)
	}
	// An expired proposal can never be confirmed, so its copy goes too.
	if _, err = a.DB.Exec(`UPDATE capability_proposals SET expires_at=? WHERE id=?`, capability.Stamp(time.Now().Add(-time.Minute)), p.ID); err != nil {
		t.Fatal(err)
	}
	removed, freed, err := a.pruneImportedSnapshots(ctx)
	if err != nil || len(removed) != 1 || freed <= 0 {
		t.Fatalf("expired copy: %v %d %v", removed, freed, err)
	}
	if got := importSnapshots(t, a); len(got) != 1 || got[0] != "notes.txt" {
		t.Fatalf("unknown files must stay: %v", got)
	}
}

func TestStorageGCReclaimsAbandonedImports(t *testing.T) {
	a, sid, raw := exportedBundle(t)
	ctx := context.Background()
	p := importBundle(t, a, sid, raw)
	// Simulate an older build that never pruned: the proposal is long decided.
	if _, err := a.DB.Exec(`UPDATE capability_proposals SET status='dismissed' WHERE id=?`, p.ID); err != nil {
		t.Fatal(err)
	}
	v, err := a.CapabilityRequest(ctx, "storage_gc", webui.CapabilityRequest{Reviewed: true})
	if err != nil {
		t.Fatal(err)
	}
	report := v.(managed.GCReport)
	if len(report.CacheFiles) != 1 || report.CacheFiles[0] != "cache/capability-imports/"+p.Lock.FilesSHA256+".json" || report.FreedBytes <= 0 {
		t.Fatalf("report %+v", report)
	}
	if got := importSnapshots(t, a); len(got) != 0 {
		t.Fatalf("left %v", got)
	}
}

func TestStartupPrunesDecidedImports(t *testing.T) {
	a, sid, raw := exportedBundle(t)
	p := importBundle(t, a, sid, raw)
	if _, err := a.DB.Exec(`UPDATE capability_proposals SET status='failed' WHERE id=?`, p.ID); err != nil {
		t.Fatal(err)
	}
	a.recoverCapabilityProposals(context.Background())
	if got := importSnapshots(t, a); len(got) != 0 {
		t.Fatalf("left %v", got)
	}
}
