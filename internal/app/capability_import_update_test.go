package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/Zhengmingming1/tidebot/internal/capability"
	"github.com/Zhengmingming1/tidebot/internal/webui"
)

// bundleInstalled imports the fixture bundle and confirms it, so the installed
// extension's source is "bundle" (nothing to fetch again).
func bundleInstalled(t *testing.T) (*App, string, json.RawMessage, capability.Record) {
	t.Helper()
	a, sid, raw := exportedBundle(t)
	p := importBundle(t, a, sid, raw)
	v, err := a.CapabilityRequest(context.Background(), "confirm", webui.CapabilityRequest{ProposalID: p.ID, SessionID: sid, Reviewed: true, SecondaryConfirm: true})
	if err != nil {
		t.Fatal(err)
	}
	return a, sid, raw, v.(capability.Record)
}

// editedBundle returns raw with SKILL.md replaced and the lock hash updated.
func editedBundle(t *testing.T, raw json.RawMessage, skill string) json.RawMessage {
	t.Helper()
	var b capability.Bundle
	if err := json.Unmarshal(raw, &b); err != nil {
		t.Fatal(err)
	}
	b.Files["SKILL.md"] = []byte(skill)
	_, hash, err := capability.HashFiles(b.Files)
	if err != nil {
		t.Fatal(err)
	}
	b.Lock.FilesSHA256 = hash
	out, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func capErrCode(err error) string {
	var ce *webui.CapabilityError
	if errors.As(err, &ce) {
		return ce.Code
	}
	return ""
}

type importUpdateView struct {
	capabilityProposalView
	Diff capability.Diff `json:"diff"`
}

func importUpdate(t *testing.T, a *App, sid string, raw json.RawMessage) importUpdateView {
	t.Helper()
	v, err := a.CapabilityRequest(context.Background(), "import", webui.CapabilityRequest{SessionID: sid, Bundle: raw})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(v)
	var out importUpdateView
	if err = json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func readSkill(t *testing.T, a *App, r capability.Record) string {
	t.Helper()
	raw, err := a.caps().ExportBundle(context.Background(), r.ID, r.VersionID)
	if err != nil {
		t.Fatal(err)
	}
	_, files, err := capability.ParseBundle(raw)
	if err != nil {
		t.Fatal(err)
	}
	return string(files["SKILL.md"])
}

// Before: importing a newer bundle of an installed bundle extension answered
// 409 already_installed, and "update" answered manual_update, so the only way
// to get the new version was to remove every binding and uninstall.
func TestImportBundleUpdatesInstalledBundleThroughReview(t *testing.T) {
	a, sid, raw, rec := bundleInstalled(t)
	ctx := context.Background()
	if err := a.caps().Bind(ctx, capability.Binding{OwnerKind: "task", OwnerID: "task_keep", CapabilityID: rec.ID}); err != nil {
		t.Fatal(err)
	}

	// The same snapshot again changes nothing.
	if _, err := a.CapabilityRequest(ctx, "import", webui.CapabilityRequest{SessionID: sid, Bundle: raw}); capErrCode(err) != "same_version" {
		t.Fatalf("identical bundle: %v", err)
	}

	next := "---\nname: pdf\ndescription: Test document skill\n---\nRead the document twice.\n"
	p := importUpdate(t, a, sid, editedBundle(t, raw, next))
	if p.Kind != "update" || p.BaseVersionID != rec.VersionID || p.Lock.Source.Kind != "bundle" {
		t.Fatalf("proposal kind=%q base=%q source=%q", p.Kind, p.BaseVersionID, p.Lock.Source.Kind)
	}
	if len(p.Diff.Changed) != 1 || p.Diff.Changed[0] != "SKILL.md" {
		t.Fatalf("diff %+v", p.Diff)
	}
	// Nothing changes before the owner confirms.
	if cur, err := a.caps().Get(ctx, rec.ID); err != nil || cur.VersionID != rec.VersionID {
		t.Fatalf("installed before review: %v %v", cur.VersionID, err)
	}
	if got := importSnapshots(t, a); len(got) != 1 {
		t.Fatalf("review copy %v", got)
	}
	file, err := a.CapabilityRequest(ctx, "file", webui.CapabilityRequest{ProposalID: p.ID, SessionID: sid, Path: "SKILL.md"})
	if err != nil || file.(map[string]any)["text"] != next {
		t.Fatalf("review file %v %v", file, err)
	}
	v, err := a.CapabilityRequest(ctx, "confirm", webui.CapabilityRequest{ProposalID: p.ID, SessionID: sid, Reviewed: true, SecondaryConfirm: true})
	if err != nil {
		t.Fatal(err)
	}
	up := v.(capability.Record)
	if up.ID != rec.ID || up.VersionID == rec.VersionID {
		t.Fatalf("updated %+v", up)
	}
	if err = a.caps().Verify(ctx, up.ID, up.VersionID); err != nil {
		t.Fatal(err)
	}
	if got := readSkill(t, a, up); got != next {
		t.Fatalf("new SKILL.md %q", got)
	}
	if got := importSnapshots(t, a); len(got) != 0 {
		t.Fatalf("review copy left after update: %v", got)
	}
	var bound int
	if err = a.DB.QueryRow(`SELECT count(*) FROM capability_bindings WHERE capability_id=? AND owner_id='task_keep'`, rec.ID).Scan(&bound); err != nil || bound != 1 {
		t.Fatalf("binding kept %d %v", bound, err)
	}
	// The old version stays for rollback.
	if _, err = a.caps().Rollback(ctx, rec.ID, rec.VersionID, "ui"); err != nil {
		t.Fatal(err)
	}
}

// A backup restored without extension files: re-importing the same bundle is
// the repair (before: 409, "uninstall and import again").
func TestImportBundleRepairsMissingFiles(t *testing.T) {
	a, sid, raw, rec := bundleInstalled(t)
	ctx := context.Background()
	if err := os.RemoveAll(filepath.Join(a.Cfg.DataDir, "capabilities", rec.ID)); err != nil {
		t.Fatal(err)
	}
	if !a.caps().SnapshotMissing(rec.ID, rec.VersionID) {
		t.Fatal("snapshot still present")
	}
	p := importUpdate(t, a, sid, raw)
	if p.Kind != "update" || p.BaseVersionID != rec.VersionID {
		t.Fatalf("proposal %+v", p.Proposal)
	}
	v, err := a.CapabilityRequest(ctx, "confirm", webui.CapabilityRequest{ProposalID: p.ID, SessionID: sid, Reviewed: true, SecondaryConfirm: true})
	if err != nil {
		t.Fatal(err)
	}
	up := v.(capability.Record)
	if err = a.caps().Verify(ctx, up.ID, up.VersionID); err != nil {
		t.Fatalf("repaired extension: %v", err)
	}
	list, err := a.missingCapabilitySnapshots(ctx)
	if err != nil || len(list) != 0 {
		t.Fatalf("still missing %+v %v", list, err)
	}
}

// An extension installed from a source keeps updating from it while its
// files are present; its exported bundle does not silently replace it.
func TestImportBundleKeepsSourceInstalledExtension(t *testing.T) {
	a, r := installedCap(t)
	ctx := context.Background()
	raw, err := a.caps().ExportBundle(ctx, r.ID, r.VersionID)
	if err != nil {
		t.Fatal(err)
	}
	s, err := a.CreateChatSession(ctx, webui.ChatSessionCreate{Origin: "chat"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = a.CapabilityRequest(ctx, "import", webui.CapabilityRequest{SessionID: s.ID, Bundle: raw}); capErrCode(err) != "already_installed" {
		t.Fatalf("source-installed: %v", err)
	}
	if got := importSnapshots(t, a); len(got) != 0 {
		t.Fatalf("rejected import left %v", got)
	}
	// With its files gone (old backup), the bundle is accepted as a repair.
	if err = os.RemoveAll(filepath.Join(a.Cfg.DataDir, "capabilities", r.ID, r.VersionID)); err != nil {
		t.Fatal(err)
	}
	p := importUpdate(t, a, s.ID, raw)
	if p.Kind != "update" || p.Lock.Source.Kind != "bundle" {
		t.Fatalf("repair proposal %+v", p.Proposal)
	}
}
