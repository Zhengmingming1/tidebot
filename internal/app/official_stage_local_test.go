package app

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Zhengmingming1/tidebot/internal/plugin"
)

// An unapproved local upload with an official plugin's id (review dialog closed without
// approving) must not change the installed official plugin. Before: plugins.source
// flipped to "local" at stage time, so the builtin runtime refused to start ("builtin
// runtime unavailable"), the catalog lost the update badge and the card said "local".
func TestUnapprovedLocalStageKeepsOfficialPlugin(t *testing.T) {
	a := newTestApp(t)
	ctx := context.Background()
	defer a.PluginHost.StopAll()
	feed := `<rss version="2.0"><channel><title>F</title><item><title>hello</title><guid>1</guid></item></channel></rss>`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, feed) }))
	defer srv.Close()

	installOfficial(t, a, "rss-feed")
	before, _ := a.Plugins.Get(ctx, "rss-feed")

	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "plugin.yaml"), []byte("id: rss-feed\nname: My RSS fork\nversion: 9.0.0\nruntime: {command: run.sh}\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "run.sh"), []byte("#!/bin/sh\n"), 0o755)
	if _, err := a.Plugins.Stage(ctx, dir, ""); err != nil {
		t.Fatal(err)
	}

	in, _ := a.Plugins.Get(ctx, "rss-feed")
	if in.Source != plugin.SourceOfficial || in.Name != before.Name || in.Current.ID != before.Current.ID {
		t.Fatalf("staging changed the installed plugin: source=%q name=%q", in.Source, in.Name)
	}
	cat, err := a.CallExt(ctx, "plugins.catalog", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range cat.([]map[string]any) {
		if row["id"] == "rss-feed" && (row["source"] != plugin.SourceOfficial || row["update"] != false) {
			t.Fatalf("catalog row %v", row)
		}
	}
	// the builtin runtime still runs
	prev, err := a.CallExt(ctx, "triggers.preview", json.RawMessage(`{"plugin_id":"rss-feed","config":{"url":"`+srv.URL+`"}}`))
	if err != nil || !strings.Contains(toJSONStr(prev), `"hello"`) {
		t.Fatalf("preview %v %v", prev, err)
	}
}

// Installs damaged by the old behaviour (official content, plugin row says "local") are
// repaired at startup; a real local plugin is left alone.
func TestRepairOfficialSources(t *testing.T) {
	a := newTestApp(t)
	ctx := context.Background()
	installOfficial(t, a, "rss-feed")
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "plugin.yaml"), []byte("id: my-local\nname: Mine\nversion: 1.0.0\n"), 0o644)
	v, err := a.Plugins.Stage(ctx, dir, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Plugins.Grant(ctx, v.ID, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := a.DB.Exec(`UPDATE plugins SET source='local' WHERE id='rss-feed'`); err != nil {
		t.Fatal(err)
	}
	ids, err := a.Plugins.RepairOfficialSources(ctx)
	if err != nil || len(ids) != 1 || ids[0] != "rss-feed" {
		t.Fatalf("repaired %v %v", ids, err)
	}
	if in, _ := a.Plugins.Get(ctx, "rss-feed"); in.Source != plugin.SourceOfficial || in.Current.Source != plugin.SourceOfficial {
		t.Fatalf("rss-feed %q / %q", in.Source, in.Current.Source)
	}
	if in, _ := a.Plugins.Get(ctx, "my-local"); in.Source != plugin.SourceLocal {
		t.Fatalf("local plugin re-sourced: %q", in.Source)
	}
	if ids, _ := a.Plugins.RepairOfficialSources(ctx); len(ids) != 0 {
		t.Fatalf("second pass repaired %v", ids)
	}
}
