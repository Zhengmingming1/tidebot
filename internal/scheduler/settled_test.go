package scheduler

import (
	"context"
	"database/sql"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/db"
)

// TestSettledSeesRealSlots: the Settled hook gets the real fire times held by quiet
// hours (not the window's end they fold to), so a run by hand during the window can
// settle them; when it settles all of them nothing runs and the schedule moves on,
// otherwise the slots it leaves are folded and weighed by Catchup as before.
func TestSettledSeesRealSlots(t *testing.T) {
	sqlDB, err := db.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	store := db.NewStore(sqlDB)
	ctx := context.Background()
	now := time.Now().UTC()
	ts := now.Format(time.RFC3339)
	start, end := now.Add(-3*time.Hour).Truncate(time.Minute), now.Add(-time.Minute).Truncate(time.Minute)
	first := start.Add(10 * time.Minute)
	for _, id := range []string{"all", "some"} {
		if err := store.InsertTask(ctx, db.Task{ID: id, Name: id, Status: "active", Prompt: "p", CronExpr: "*/10 * * * *",
			OverlapPolicy: "skip", TimeoutMinutes: 5, NextRunAt: sql.NullString{String: first.Format(time.RFC3339), Valid: true}, CreatedAt: ts, UpdatedAt: ts}); err != nil {
			t.Fatal(err)
		}
	}
	ran := map[string]*atomic.Int32{"all": {}, "some": {}}
	s := New(store, nil, time.Hour, func(ctx context.Context, task db.Task) error { ran[task.ID].Add(1); return nil })
	s.SetLocation(time.UTC)
	s.SetQuiet(Quiet{On: true, From: start.Format("15:04"), To: end.Format("15:04")})
	seen := map[string][]time.Time{}
	weighed := map[string][]time.Time{}
	s.Settled = func(_ context.Context, task db.Task, missed []time.Time) []time.Time {
		seen[task.ID] = append([]time.Time(nil), missed...)
		if task.ID == "all" {
			return nil
		}
		return missed[1:] // the first slot was run by hand
	}
	s.Catchup = func(task db.Task, missed []time.Time, _ time.Time) int {
		weighed[task.ID] = missed
		return 1
	}
	s.poll(ctx)

	for _, id := range []string{"all", "some"} {
		if len(seen[id]) < 2 || !seen[id][0].Equal(first) {
			t.Fatalf("%s: Settled saw %v, want the real slots from %s", id, seen[id], first)
		}
		if tk, _ := store.GetTask(ctx, id); !tk.NextRunAt.Valid || tk.NextRunAt.String <= now.Format(time.RFC3339) {
			t.Fatalf("%s: schedule not moved on: %q", id, tk.NextRunAt.String)
		}
	}
	if ran["all"].Load() != 0 || weighed["all"] != nil {
		t.Fatalf("all settled: ran %d, weighed %v", ran["all"].Load(), weighed["all"])
	}
	if ran["some"].Load() != 1 || len(weighed["some"]) == 0 || !weighed["some"][0].Equal(s.deferQuiet(seen["some"][1:], time.Now().UTC())[0]) {
		t.Fatalf("some settled: ran %d, weighed %v", ran["some"].Load(), weighed["some"])
	}
}
