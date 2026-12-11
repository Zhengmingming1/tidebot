package webui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Plugin upload extraction folders go to <data>/scratch (emptied at startup),
// not the system temp dir.
func TestScratchTempUsesDataDir(t *testing.T) {
	s, _ := testServer(t)
	s.deps.Cfg.DataDir = t.TempDir()
	dir, err := s.scratchTemp("tidebot-plugin-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	if filepath.Dir(dir) != filepath.Join(s.deps.Cfg.DataDir, "scratch") || !strings.HasPrefix(filepath.Base(dir), "tidebot-plugin-") {
		t.Fatalf("got %s", dir)
	}
	// No data dir configured: still works, in the system temp dir.
	s.deps.Cfg.DataDir = ""
	dir2, err := s.scratchTemp("tidebot-plugin-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir2)
	if filepath.Dir(dir2) != filepath.Clean(os.TempDir()) {
		t.Fatalf("fallback got %s", dir2)
	}
}
