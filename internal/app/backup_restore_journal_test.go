package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func restoreFixture(t *testing.T) (home string, originals map[string][]byte, archive string) {
	t.Helper()
	home = t.TempDir()
	dataDir := filepath.Join(home, "data")
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		t.Fatal(err)
	}
	originals = map[string][]byte{
		filepath.Join(dataDir, "tidebot.db"): []byte("original database"),
		filepath.Join(home, "config.yaml"):   []byte("original config\n"),
	}
	for p, b := range originals {
		if err := os.WriteFile(p, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	archive = filepath.Join(t.TempDir(), "x.agentbak")
	writeBackupTransactionArchive(t, archive, BackupManifest{Format: BackupFormat, HomeDir: home, DataDir: dataDir},
		map[string][]byte{"data/tidebot.db": []byte("replacement db"), "config/config.yaml": []byte("replacement config\n")})
	return home, originals, archive
}

// A canceled restore (what Ctrl+C / SIGTERM now turn into) stops at the next
// checkpoint and rolls back, at every stage.
func TestRestoreCanceledRollsBack(t *testing.T) {
	defer func() { restoreStepHook = nil }()
	for _, step := range []string{"start", "extract", "replaced"} {
		t.Run(step, func(t *testing.T) {
			home, originals, archive := restoreFixture(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var journal restoreJournalRecord
			restoreStepHook = func(_ context.Context, s string) {
				if s != step {
					return
				}
				if s == "replaced" { // live files are moved: the journal says where they belong
					ds, _ := filepath.Glob(filepath.Join(home, restoreJournalPattern))
					if len(ds) == 1 {
						b, _ := os.ReadFile(filepath.Join(ds[0], restoreJournalFile))
						_ = json.Unmarshal(b, &journal)
					}
				}
				cancel()
			}
			_, err := restoreBackup(ctx, archive, home, "")
			if !errors.Is(err, errRestoreInterrupted) {
				t.Fatalf("err = %v, want interrupted", err)
			}
			for p, want := range originals {
				if got, err := os.ReadFile(p); err != nil || !bytes.Equal(got, want) {
					t.Errorf("%s changed: %q %v", p, got, err)
				}
			}
			if ds, _ := filepath.Glob(filepath.Join(home, restoreJournalPattern)); len(ds) != 0 {
				t.Errorf("journal left: %v", ds)
			}
			if step == "replaced" {
				if journal.Phase != restorePhaseReplacing || len(journal.Entries) < 2 {
					t.Fatalf("journal during replace = %+v", journal)
				}
				found := false
				for _, e := range journal.Entries {
					found = found || (e.Target == filepath.Join(home, "data", "tidebot.db") && e.Old != "")
				}
				if !found {
					t.Errorf("journal does not map the database: %+v", journal.Entries)
				}
			}
		})
	}
}

// Startup and the next restore drop journal folders a killed restore left
// while staging; ones that may hold replaced files are kept.
func TestPurgeRestoreJournals(t *testing.T) {
	home := t.TempDir()
	mk := func(name, journal string) string {
		d := filepath.Join(home, name)
		if err := os.MkdirAll(filepath.Join(d, "new"), 0o700); err != nil {
			t.Fatal(err)
		}
		_ = os.WriteFile(filepath.Join(d, "new", "000000"), []byte("staged copy"), 0o600)
		if journal != "" {
			_ = os.WriteFile(filepath.Join(d, restoreJournalFile), []byte(journal), 0o600)
		}
		return d
	}
	staging := mk(".tidebot-restore-1", `{"phase":"staging"}`)
	replacing := mk(".tidebot-restore-2", `{"phase":"replacing","entries":[{"target":"x","old":"y"}]}`)
	legacy := mk(".tidebot-restore-3", "")
	broken := mk(".tidebot-restore-4", "{")
	other := mk("keep-me", `{"phase":"staging"}`)
	if err := os.WriteFile(filepath.Join(home, ".tidebot-restore-file"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	kept := purgeRestoreJournals(home)
	if _, err := os.Stat(staging); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("staging journal not removed: %v", err)
	}
	for _, d := range []string{replacing, legacy, broken, other, filepath.Join(home, ".tidebot-restore-file")} {
		if _, err := os.Stat(d); err != nil {
			t.Errorf("%s removed: %v", d, err)
		}
	}
	if len(kept) != 3 {
		t.Errorf("kept = %v, want the replacing, legacy and unreadable journals", kept)
	}
}
