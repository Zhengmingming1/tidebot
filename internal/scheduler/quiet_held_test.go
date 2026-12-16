package scheduler

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/db"
)

// TestQuietHeld: during quiet hours, the tasks whose slot already came due and will run
// when the window ends are listed with that slot (Settled and Catchup weigh them as the
// poll will); settled / skipped / not yet due ones are not. Read-only: nothing runs and
// next_run_at stays. Nil outside quiet hours and while schedules are paused.
func TestQuietHeld(t *testing.T) {
	sqlDB, err := db.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	store := db.NewStore(sqlDB)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Minute)
	ts := now.Format(time.RFC3339)
	slot := now.Add(-time.Hour)
	next := map[string]time.Time{"held": slot, "settled": slot, "skipped": slot, "later": now.Add(time.Hour)}
	for id, at := range next {
		if err := store.InsertTask(ctx, db.Task{ID: id, Name: id, Status: "active", Prompt: "p", CronExpr: at.Format("4 15") + " * * *",
			OverlapPolicy: "skip", TimeoutMinutes: 5, NextRunAt: sql.NullString{String: at.Format(time.RFC3339), Valid: true}, CreatedAt: ts, UpdatedAt: ts}); err != nil {
			t.Fatal(err)
		}
	}
	ran := 0
	s := New(store, nil, time.Hour, func(context.Context, db.Task) error { ran++; return nil })
	s.SetLocation(time.UTC)
	s.Settled = func(_ context.Context, task db.Task, missed []time.Time) []time.Time {
		if task.ID == "settled" {
			return nil
		}
		return missed
	}
	var weighedAt time.Time
	s.Catchup = func(task db.Task, missed []time.Time, at time.Time) int {
		if task.ID == "skipped" {
			return 0
		}
		weighedAt = at
		return 1
	}
	if got := s.QuietHeld(ctx, now); got != nil {
		t.Fatalf("quiet hours off: %v", got)
	}
	end := now.Add(2 * time.Hour)
	s.SetQuiet(Quiet{On: true, From: now.Add(-2 * time.Hour).Format("15:04"), To: end.Format("15:04")})
	got := s.QuietHeld(ctx, now)
	if len(got) != 1 || !got["held"].Equal(slot) {
		t.Fatalf("held = %v, want only held → %s", got, slot)
	}
	if !weighedAt.Equal(end) {
		t.Fatalf("Catchup weighed at %s, want the window's end %s", weighedAt, end)
	}
	if ran != 0 {
		t.Fatalf("ran %d", ran)
	}
	for id, at := range next {
		if tk, _ := store.GetTask(ctx, id); tk.NextRunAt.String != at.Format(time.RFC3339) {
			t.Fatalf("%s: next_run_at moved to %q", id, tk.NextRunAt.String)
		}
	}
	s.SetPaused(true)
	if got := s.QuietHeld(ctx, now); got != nil {
		t.Fatalf("paused: %v", got)
	}
}
