package app

import (
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// storageScanFixture is a data folder after a few months of use: run logs
// (most already gzipped), artifact folders, chat session folders with a
// scratch work/ tree, and Claude Code transcripts with sidecar folders.
func storageScanFixture(t testing.TB, a *App, logs, arts, sessions int) {
	t.Helper()
	mk := func(p string, b []byte, age time.Duration) {
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, b, 0o600); err != nil {
			t.Fatal(err)
		}
		ts := time.Now().Add(-age)
		_ = os.Chtimes(p, ts, ts)
	}
	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	_, _ = zw.Write(bytes.Repeat([]byte("log line\n"), 400))
	_ = zw.Close()
	plain := bytes.Repeat([]byte("x"), 512)
	runs := filepath.Join(a.Cfg.DataDir, "runs")
	for i := 0; i < logs; i++ {
		age := time.Duration(i%60) * 24 * time.Hour
		if i%5 == 0 {
			mk(filepath.Join(runs, fmt.Sprintf("r%05d.log", i)), plain, age)
		} else {
			mk(filepath.Join(runs, fmt.Sprintf("r%05d.log.gz", i)), gz.Bytes(), age)
		}
	}
	for i := 0; i < arts; i++ {
		for j := 0; j < 5; j++ {
			mk(filepath.Join(a.Cfg.DataDir, "artifacts", fmt.Sprintf("r%05d", i), fmt.Sprintf("f%d.txt", j)), plain, time.Duration(i%60)*24*time.Hour)
		}
	}
	now := time.Now()
	for i := 0; i < sessions; i++ {
		sid := fmt.Sprintf("chat_p%04d", i)
		age := time.Duration(i%60) * 24 * time.Hour
		dir := filepath.Join(a.chatSessionsDir(), sid)
		for j := 0; j < 20; j++ {
			mk(filepath.Join(dir, "work", fmt.Sprintf("d%d", j%4), fmt.Sprintf("f%d", j)), plain, age)
		}
		for j := 0; j < 4; j++ {
			mk(filepath.Join(dir, "draft", fmt.Sprintf("s%d.md", j)), plain, age)
		}
		if i%10 == 9 {
			continue // orphan folder: no session row
		}
		csid := fmt.Sprintf("aaaaaaaa-bbbb-4ccc-8ddd-%012d", i)
		ts := now.Add(-age).UTC().Format(time.RFC3339Nano)
		if _, err := a.DB.Exec(`INSERT INTO chat_sessions(id, status, claude_session_id, created_at, updated_at) VALUES(?,?,?,?,?)`, sid, "idle", csid, ts, ts); err != nil {
			t.Fatal(err)
		}
		proj := filepath.Join(a.claudeConfigDir(), "projects", fmt.Sprintf("p%02d", i%20))
		mk(filepath.Join(proj, csid+".jsonl"), plain, age)
		for j := 0; j < 5; j++ {
			mk(filepath.Join(proj, csid, "subagents", fmt.Sprintf("a%d.jsonl", j)), plain, age)
		}
	}
}

// TestStorageUsagePerf times Settings › Data on a large data folder. Run with
// TIDEBOT_PERF=1 to print numbers (backlog); otherwise a small fixture just checks
// it works.
func TestStorageUsagePerf(t *testing.T) {
	a := newTestApp(t)
	ctx := context.Background()
	logs, arts, sessions := 200, 50, 20
	if os.Getenv("TIDEBOT_PERF") != "" {
		logs, arts, sessions = 20000, 3000, 600
	}
	storageScanFixture(t, a, logs, arts, sessions)
	if err := a.saveJSONSetting(ctx, setRetention, RetentionPolicy{LogDays: 30, ArtifactDays: 30, KeepPerTask: 0}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.StorageUsage(ctx, time.Now()); err != nil { // warm page cache
		t.Fatal(err)
	}
	const n = 5
	start := time.Now()
	var v StorageView
	for i := 0; i < n; i++ {
		var err error
		if v, err = a.StorageUsage(ctx, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("StorageUsage: %v per call (logs=%d artifacts=%d sessions=%d; total=%d preview=%d files)", time.Since(start)/n, logs, arts, sessions, v.TotalBytes, v.Preview.Files)
}
