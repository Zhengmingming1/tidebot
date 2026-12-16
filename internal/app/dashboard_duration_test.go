package app

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"
)

// Run counts and duration percentiles match a plain GROUP BY / full sort, and
// read only indexes (no scan of every run, no table rows for durations).
func TestDashboardRunCountsAndDurations(t *testing.T) {
	a := newTestApp(t)
	ctx := context.Background()
	now := time.Now()
	statuses := []string{"succeeded", "failed", "skipped", "canceled", "queued", "running"}
	var week []int64
	for i := 0; i < 400; i++ {
		at := now.Add(-time.Duration(i*31) * time.Minute) // spans ~8.6 days
		var dur any
		if i%7 != 3 {
			v := int64((i * 7919) % 90000)
			dur = v
			if now.Sub(at) <= 7*24*time.Hour-time.Minute {
				week = append(week, v)
			}
		}
		if _, err := a.DB.Exec(`INSERT INTO runs(id, status, duration_ms, created_at) VALUES(?,?,?,?)`,
			fmt.Sprintf("run_d%d", i), statuses[i%len(statuses)], dur, at.UTC().Format(time.RFC3339)); err != nil {
			t.Fatal(err)
		}
	}
	ref := func(since time.Time) map[string]int {
		out := map[string]int{}
		rows, err := a.DB.Query(`SELECT status, COUNT(*) FROM runs WHERE created_at >= ? GROUP BY status`, since.UTC().Format(time.RFC3339))
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		for rows.Next() {
			var s string
			var n int
			_ = rows.Scan(&s, &n)
			out[s] = n
		}
		return out
	}
	d := a.BuildDashboard(ctx)
	if want := ref(now.Add(-24 * time.Hour)); !maps.Equal(d.Runs24h, want) || len(want) == 0 {
		t.Fatalf("24h %v want %v", d.Runs24h, want)
	}
	if want := ref(now.Add(-7 * 24 * time.Hour)); !maps.Equal(d.Runs7d, want) || len(want) != len(statuses) {
		t.Fatalf("7d %v want %v", d.Runs7d, want)
	}
	slices.Sort(week)
	if d.DurationP50MS != week[len(week)/2] || d.DurationP95MS != week[len(week)*95/100] {
		t.Fatalf("p50 %d p95 %d want %d %d", d.DurationP50MS, d.DurationP95MS, week[len(week)/2], week[len(week)*95/100])
	}

	// a window with no runs: empty maps, zero percentiles
	if day, wk := a.countRuns(ctx, now.Add(time.Hour), now.Add(time.Hour)); len(day) != 0 || len(wk) != 0 {
		t.Fatalf("future window %v %v", day, wk)
	}
	if p50, p95 := a.durationPercentiles(ctx, now.Add(time.Hour)); p50 != 0 || p95 != 0 {
		t.Fatalf("future percentiles %d %d", p50, p95)
	}
	// one run: both percentiles are that run
	if _, err := a.DB.Exec(`INSERT INTO runs(id, status, duration_ms, created_at) VALUES('run_future','succeeded',1234,?)`, now.Add(2*time.Hour).UTC().Format(time.RFC3339)); err != nil {
		t.Fatal(err)
	}
	if p50, p95 := a.durationPercentiles(ctx, now.Add(time.Hour)); p50 != 1234 || p95 != 1234 {
		t.Fatalf("single percentiles %d %d", p50, p95)
	}

	plan := func(q string, args ...any) string {
		rows, err := a.DB.Query(`EXPLAIN QUERY PLAN `+q, args...)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var b strings.Builder
		for rows.Next() {
			var id, parent, notused int
			var detail string
			_ = rows.Scan(&id, &parent, &notused, &detail)
			b.WriteString(detail + "\n")
		}
		return b.String()
	}
	since := now.Add(-7 * 24 * time.Hour).UTC().Format(time.RFC3339)
	if p := plan(`SELECT duration_ms FROM runs WHERE duration_ms IS NOT NULL AND created_at >= ?`, since); !strings.Contains(p, "COVERING INDEX idx_runs_created_id") {
		t.Fatalf("durations plan:\n%s", p)
	}
	if p := plan(runCountsSQL, since, since); strings.Contains(p, "SCAN runs") || !strings.Contains(p, "idx_runs_status_created") {
		t.Fatalf("counts plan:\n%s", p)
	}
}
