package plugin

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func writeNamed(t *testing.T, name, version string) string {
	t.Helper()
	dir := t.TempDir()
	y := "id: demo-plugin\nname: " + name + "\nversion: " + version + "\n"
	if err := os.WriteFile(filepath.Join(dir, "plugin.yaml"), []byte(y), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

// Staging a version does not rename or re-source an installed plugin; the plugin's name
// and source follow whichever version becomes current (approve, grant or rollback).
// Before: the unapproved local stage turned an official plugin into "local" at once.
func TestStageKeepsInstalledNameAndSource(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	get := func() *Info {
		t.Helper()
		in, err := s.Get(ctx, "demo-plugin")
		if err != nil {
			t.Fatal(err)
		}
		return in
	}
	// pending (never approved): follows the latest stage
	off, err := s.StageSource(ctx, writeNamed(t, "Official", "1.0.0"), "", SourceOfficial)
	if err != nil {
		t.Fatal(err)
	}
	if off.Source != SourceOfficial {
		t.Fatalf("version source %q", off.Source)
	}
	ai, err := s.StageSource(ctx, writeNamed(t, "AI draft", "0.1.0"), "", SourceAI)
	if err != nil {
		t.Fatal(err)
	}
	if in := get(); in.Source != SourceAI || in.Name != "AI draft" || in.Current != nil {
		t.Fatalf("pending plugin should follow the latest stage: %+v", in)
	}
	if err := s.Approve(ctx, off.ID, off.Requested); err != nil {
		t.Fatal(err)
	}
	if in := get(); in.Source != SourceOfficial || in.Name != "Official" || in.Current.ID != off.ID {
		t.Fatalf("approved official: %+v", in)
	}
	// an unapproved local upload leaves the installed official plugin alone
	loc, err := s.Stage(ctx, writeNamed(t, "My fork", "9.0.0"), "")
	if err != nil {
		t.Fatal(err)
	}
	if in := get(); in.Source != SourceOfficial || in.Name != "Official" || in.Current.ID != off.ID || len(in.Versions) != 3 {
		t.Fatalf("staging changed the installed plugin: %+v", in)
	}
	// approving it switches name and source together
	if err := s.Grant(ctx, loc.ID, nil); err != nil {
		t.Fatal(err)
	}
	if in := get(); in.Source != SourceLocal || in.Name != "My fork" {
		t.Fatalf("granted local: %+v", in)
	}
	// rolling back restores the official name and source
	if err := s.SetCurrent(ctx, "demo-plugin", off.ID); err != nil {
		t.Fatal(err)
	}
	if in := get(); in.Source != SourceOfficial || in.Name != "Official" {
		t.Fatalf("rollback: %+v", in)
	}
	// a version of unknown source (staged before sources were recorded) keeps the plugin's
	if err := s.Approve(ctx, ai.ID, ai.Requested); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec(`UPDATE plugin_versions SET source='' WHERE id=?`, loc.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.SetCurrent(ctx, "demo-plugin", loc.ID); err != nil {
		t.Fatal(err)
	}
	if in := get(); in.Source != SourceAI || in.Name != "My fork" {
		t.Fatalf("unknown-source rollback: %+v", in)
	}
}
