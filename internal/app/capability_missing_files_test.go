package app

import (
	"archive/zip"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Zhengmingming1/tidebot/internal/capability"
	"github.com/Zhengmingming1/tidebot/internal/webui"
)

// stripCapabilityFiles rewrites a backup without data/capabilities/, the shape
// of every backup made before extension snapshots were included.
func stripCapabilityFiles(t *testing.T, src string) string {
	t.Helper()
	zr, err := zip.OpenReader(src)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	dst := filepath.Join(t.TempDir(), "old.agentbak")
	out, err := os.Create(dst)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(out)
	for _, f := range zr.File {
		if strings.HasPrefix(f.Name, "data/capabilities/") {
			continue
		}
		w, err := zw.CreateHeader(&f.FileHeader)
		if err != nil {
			t.Fatal(err)
		}
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		if _, err = io.Copy(w, rc); err != nil {
			t.Fatal(err)
		}
		rc.Close()
	}
	if err = zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err = out.Close(); err != nil {
		t.Fatal(err)
	}
	return dst
}

// Restoring an older backup (no extension files) leaves installed extensions
// that fail Verify on every use. The list marks them, the restore notice names
// them, and a git-sourced one is reinstalled through the reviewed update flow.
func TestRestoredCapabilityWithoutFilesIsListedAndReinstallable(t *testing.T) {
	a, g, sid := capFixture(t)
	ctx := context.Background()
	v, err := a.CapabilityRequest(ctx, "propose", webui.CapabilityRequest{Source: "pdf", SessionID: sid})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = a.CapabilityRequest(ctx, "confirm", webui.CapabilityRequest{ProposalID: v.(capabilityProposalView).ID, SessionID: sid}); err != nil {
		t.Fatal(err)
	}
	local := capability.Lock{Format: capability.LockFormat, ID: "local-cap", Title: "Local", Components: []capability.Component{{Type: "agent", Name: "local", Path: "SKILL.md"}}, Source: capability.Source{Kind: "local", Trust: "unknown"}}
	if _, err = a.caps().Install(ctx, local, map[string][]byte{"SKILL.md": []byte("x")}); err != nil {
		t.Fatal(err)
	}
	if got, err := a.CapabilityRequest(ctx, "missing_files", webui.CapabilityRequest{}); err != nil || len(got.([]webui.MissingCapability)) != 0 {
		t.Fatalf("fresh install reported missing: %v %v", got, err)
	}
	full, err := a.CreateBackup(ctx, BackupOptions{})
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	if _, err = RestoreBackup(stripCapabilityFiles(t, full), home, ""); err != nil {
		t.Fatal(err)
	}
	b := openRestoredApp(t, home)
	b.capState.git = g

	rows, err := b.caps().List(ctx)
	if err != nil || len(rows) != 2 {
		t.Fatalf("restored list %v %v", rows, err)
	}
	var gitCap capability.Record
	for _, r := range rows {
		if !r.FilesMissing {
			t.Fatalf("%s not marked files_missing", r.ID)
		}
		if b.caps().Verify(ctx, r.ID, r.VersionID) == nil {
			t.Fatalf("%s verifies without files", r.ID)
		}
		if r.Lock.Source.Kind == "git" {
			gitCap = r
		}
	}
	raw, _ := json.Marshal(rows[0])
	if !strings.Contains(string(raw), `"files_missing":true`) {
		t.Fatalf("list JSON lacks files_missing: %s", raw)
	}
	got, err := b.CapabilityRequest(ctx, "missing_files", webui.CapabilityRequest{})
	if err != nil {
		t.Fatal(err)
	}
	missing := map[string]webui.MissingCapability{}
	for _, m := range got.([]webui.MissingCapability) {
		missing[m.ID] = m
	}
	if len(missing) != 2 || !missing[gitCap.ID].Refetchable || missing["local-cap"].Refetchable || missing["local-cap"].Title != "Local" {
		t.Fatalf("missing_files %+v", missing)
	}
	var notice string
	if err = b.DB.QueryRow(`SELECT value_json FROM settings WHERE user_id='owner' AND key='restore.missing_workspaces'`).Scan(&notice); err != nil || !strings.Contains(notice, "pending") {
		t.Fatalf("restore notice not pending: %q %v", notice, err)
	}

	// Reinstall = the owner-confirmed update card, fetched from the source.
	s2, err := b.CreateChatSession(ctx, webui.ChatSessionCreate{Origin: "chat"})
	if err != nil {
		t.Fatal(err)
	}
	pv, err := b.CapabilityRequest(ctx, "update", webui.CapabilityRequest{CapabilityID: gitCap.ID, SessionID: s2.ID})
	if err != nil {
		t.Fatalf("update with missing files: %v", err)
	}
	praw, _ := json.Marshal(pv)
	var p capability.Proposal
	if err = json.Unmarshal(praw, &p); err != nil {
		t.Fatal(err)
	}
	if still, _ := b.caps().Get(ctx, gitCap.ID); still.VersionID != gitCap.VersionID {
		t.Fatal("update installed before confirmation")
	}
	cv, err := b.CapabilityRequest(ctx, "confirm", webui.CapabilityRequest{SessionID: s2.ID, ProposalID: p.ID})
	if err != nil {
		t.Fatalf("confirm reinstall: %v", err)
	}
	next := cv.(capability.Record)
	if err = b.caps().Verify(ctx, next.ID, next.VersionID); err != nil {
		t.Fatalf("reinstalled version does not verify: %v", err)
	}
	if skills := b.capabilitySkills(ctx, next.ID); len(skills) != 1 {
		t.Fatalf("reinstalled extension skills %v", skills)
	}
	got, _ = b.CapabilityRequest(ctx, "missing_files", webui.CapabilityRequest{})
	if left := got.([]webui.MissingCapability); len(left) != 1 || left[0].ID != "local-cap" {
		t.Fatalf("after reinstall %+v", left)
	}
	if _, err = b.CapabilityRequest(ctx, "update", webui.CapabilityRequest{CapabilityID: "local-cap", SessionID: s2.ID}); err == nil {
		t.Fatal("local source offered a refetch")
	}
}
