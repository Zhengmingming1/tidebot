package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// The desktop shell must not put its own power gate on the scheduler: battery
// holds belong to the core's power saving (Settings › General › Power, task
// priority, skipped record and catch-up), the same in the desktop app and the
// server on every OS. An old Linux-only gate here held every due task, urgent
// ones and "off" included, before the core ever saw it.
func TestDesktopLeavesSchedulerGateToCore(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), "Sched.Gate") {
			t.Errorf("%s sets Sched.Gate; power holds are the core's job", f)
		}
	}
}

func TestAutostartLinux(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("XDG autostart is Linux-only")
	}
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if err := setAutostart(true, true); err != nil {
		t.Fatal(err)
	}
	dir, _ := os.UserConfigDir()
	b, err := os.ReadFile(filepath.Join(dir, "autostart", "tidebot.desktop"))
	if err != nil || len(b) == 0 {
		t.Fatal(err)
	}
	if err := setAutostart(false, false); err != nil {
		t.Fatal(err)
	}
}
