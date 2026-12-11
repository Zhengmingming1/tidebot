//go:build !windows

package app

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestRestoreInterruptHelper is the child process of TestRestoreSurvivesSignal:
// it runs the real RestoreBackup and sends itself a signal at one checkpoint,
// the way Ctrl+C or a closed terminal would reach `agentd restore`.
func TestRestoreInterruptHelper(t *testing.T) {
	step := os.Getenv("TIDEBOT_RESTORE_SIGNAL_STEP")
	if step == "" {
		t.Skip("helper process only")
	}
	sig := syscall.SIGINT
	if os.Getenv("TIDEBOT_RESTORE_SIGNAL") == "TERM" {
		sig = syscall.SIGTERM
	}
	sent := false
	restoreStepHook = func(ctx context.Context, s string) {
		if s != step || sent {
			return
		}
		sent = true
		_ = syscall.Kill(os.Getpid(), sig)
		select { // give the signal time to land (or kill us)
		case <-ctx.Done():
		case <-time.After(5 * time.Second):
		}
	}
	_, err := RestoreBackup(os.Getenv("TIDEBOT_RESTORE_SIGNAL_FILE"), os.Getenv("TIDEBOT_RESTORE_SIGNAL_HOME"), "")
	if err == nil {
		os.Stdout.WriteString("RESULT ok\n")
	} else {
		os.Stdout.WriteString("RESULT err " + err.Error() + "\n")
	}
}

// Ctrl+C (SIGINT) or a closed terminal / kill (SIGTERM) during `agentd restore`
// used to kill the process on the spot, skipping the rollback: the install was
// left half restored and the old database sat in an unlabeled journal folder.
func TestRestoreSurvivesSignal(t *testing.T) {
	if testing.Short() {
		t.Skip("spawns helper processes")
	}
	a := newTestApp(t)
	archive, err := a.CreateBackup(context.Background(), BackupOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ step, sig string }{
		{"extract", "INT"}, {"replaced", "INT"}, {"database", "INT"}, {"replaced", "TERM"},
	} {
		t.Run(tc.step+"-"+tc.sig, func(t *testing.T) {
			home := t.TempDir()
			dataDir := filepath.Join(home, "data")
			if err := os.MkdirAll(dataDir, 0o700); err != nil {
				t.Fatal(err)
			}
			originals := map[string][]byte{
				filepath.Join(dataDir, "tidebot.db"): []byte("original database"),
				filepath.Join(home, "config.yaml"):   []byte("original config\n"),
			}
			for p, b := range originals {
				if err := os.WriteFile(p, b, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			cmd := exec.Command(os.Args[0], "-test.run=^TestRestoreInterruptHelper$", "-test.count=1")
			cmd.Env = append(os.Environ(),
				"TIDEBOT_RESTORE_SIGNAL_STEP="+tc.step,
				"TIDEBOT_RESTORE_SIGNAL="+tc.sig,
				"TIDEBOT_RESTORE_SIGNAL_FILE="+archive,
				"TIDEBOT_RESTORE_SIGNAL_HOME="+home)
			out, runErr := cmd.CombinedOutput()
			if !strings.Contains(string(out), "RESULT err ") || !strings.Contains(string(out), "interrupted") {
				t.Errorf("restore did not stop cleanly on SIG%s at %s: %v\n%s", tc.sig, tc.step, runErr, out)
			}
			changed := 0
			for p, want := range originals {
				got, err := os.ReadFile(p)
				if err != nil || !bytes.Equal(got, want) {
					changed++
				}
			}
			if changed > 0 {
				t.Errorf("%d/%d original files changed after interrupted restore", changed, len(originals))
			}
			if _, err := os.Stat(filepath.Join(dataDir, "tidebot.db.pre-restore")); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("interrupted restore left a pre-restore database: %v", err)
			}
			if js, _ := filepath.Glob(filepath.Join(home, ".tidebot-restore-*")); len(js) != 0 {
				t.Errorf("interrupted restore left journal folders: %v", js)
			}
		})
	}
}
