package app

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

// seedDashboardRuns inserts n runs inside the last 7 days and old runs before
// it, each with a realistic answer / prompt so table rows are not tiny.
func seedDashboardRuns(t testing.TB, a *App, recent, old int) {
	t.Helper()
	tx, err := a.DB.Begin()
	if err != nil {
		t.Fatal(err)
	}
	stmt, err := tx.Prepare(`INSERT INTO runs(id, status, prompt, result_text, duration_ms, created_at) VALUES(?,?,?,?,?,?)`)
	if err != nil {
		t.Fatal(err)
	}
	body := strings.Repeat("answer text ", 150)
	now := time.Now().UTC()
	for i := 0; i < recent+old; i++ {
		at := now.Add(-time.Duration(i%(6*24*60)) * time.Minute)
		if i >= recent {
			at = now.Add(-8*24*time.Hour - time.Duration(i)*time.Minute)
		}
		if _, err := stmt.Exec(fmt.Sprintf("run_perf_%d", i), "succeeded", "prompt", body, int64((i*7919)%600000), at.Format(time.RFC3339)); err != nil {
			t.Fatal(err)
		}
	}
	_ = stmt.Close()
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

// TIDEBOT_PERF=1 go test ./internal/app -run TestDashboardDurationPerf -v
func TestDashboardDurationPerf(t *testing.T) {
	if os.Getenv("TIDEBOT_PERF") == "" {
		t.Skip("set TIDEBOT_PERF=1")
	}
	a := newTestApp(t)
	seedDashboardRuns(t, a, 50000, 150000)
	ctx := context.Background()
	a.BuildDashboard(ctx) // warm page cache and data size cache
	const n = 10
	start := time.Now()
	var d Dashboard
	for i := 0; i < n; i++ {
		d = a.BuildDashboard(ctx)
	}
	var idxBytes int64
	_ = a.DB.QueryRow(`SELECT COALESCE(SUM(pgsize),0) FROM dbstat WHERE name = 'idx_runs_created_id'`).Scan(&idxBytes)
	t.Logf("idx_runs_created_id %d bytes", idxBytes)
	t.Logf("BuildDashboard avg %v p50=%d p95=%d", time.Since(start)/n, d.DurationP50MS, d.DurationP95MS)
}
