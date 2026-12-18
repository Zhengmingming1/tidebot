package app

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/config"
	"github.com/Zhengmingming1/tidebot/internal/db"
	"github.com/Zhengmingming1/tidebot/internal/power"
)

var (
	appTemplateDBOnce sync.Once
	appTemplateDB     []byte
	appTemplateDBErr  error
)

// loadAppTemplateDB builds an empty, fully migrated SQLite database once per test
// binary and returns its bytes. Copying the template into each test's TempDir avoids
// re-running all 59 SQL migrations hundreds of times under -race (where checkptr
// slows pure-Go SQLite DDL by ~10x).
func loadAppTemplateDB(t testing.TB) []byte {
	t.Helper()
	appTemplateDBOnce.Do(func() {
		tmp, err := os.MkdirTemp("", "tidebot-app-tpl-*")
		if err != nil {
			appTemplateDBErr = err
			return
		}
		defer os.RemoveAll(tmp)
		p := filepath.Join(tmp, "t.db")
		sqlDB, err := db.Open(p)
		if err != nil {
			appTemplateDBErr = err
			return
		}
		// Flush WAL pages into the single database file so copying p is self-contained.
		_, _ = sqlDB.Exec("PRAGMA wal_checkpoint(TRUNCATE)")
		_, _ = sqlDB.Exec("PRAGMA journal_mode=DELETE")
		if err := sqlDB.Close(); err != nil {
			appTemplateDBErr = err
			return
		}
		appTemplateDB, appTemplateDBErr = os.ReadFile(p)
	})
	if appTemplateDBErr != nil {
		t.Fatalf("build app template db: %v", appTemplateDBErr)
	}
	return appTemplateDB
}

func mockClaude() string {
	_, f, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(f), "..", "..", "testdata", "mock-claude", "claude")
}

func newTestApp(t testing.TB) *App {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("mock claude is a shell script; app tests run on unix")
	}
	dir := t.TempDir()
	cfg := config.Default()
	cfg.HomeDir = dir
	cfg.DataDir = filepath.Join(dir, "data")
	cfg.DBPath = filepath.Join(dir, "data", "t.db")
	cfg.IPCPath = filepath.Join(dir, "a.sock")
	cfg.ClaudeBin = mockClaude()
	cfg.DefaultProvider = "kimi-coding"
	cfg.DefaultTimeout = time.Minute
	cfg.LogLevel = "error"
	cfg.LogFormat = "text"
	if err := os.MkdirAll(filepath.Dir(cfg.DBPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg.DBPath, loadAppTemplateDB(t), 0o600); err != nil {
		t.Fatal(err)
	}
	a, err := Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Close() })
	// Tests don't depend on the CI machine's battery (power saving tests set their own).
	a.power.read = func() power.State { return power.Unknown }
	if err := a.SeedBuiltinProviders(context.Background()); err != nil {
		t.Fatal(err)
	}
	_ = a.Cost.EnsureDefaults(context.Background())
	return a
}

func waitFor(t *testing.T, d time.Duration, f func() bool) {
	t.Helper()
	end := time.Now().Add(d)
	for time.Now().Before(end) {
		if f() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("timeout")
}
