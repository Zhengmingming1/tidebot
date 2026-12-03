package tasksvc

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/Zhengmingming1/tidebot/internal/db"
	"github.com/Zhengmingming1/tidebot/internal/version"
)

// A deleted (archived) task stays deleted: pausing or resuming it by id, a breaker trip
// from a run that was still going, or a removed plugin's pause no longer bring it back;
// an unknown id is reported instead of "done".
func TestSetStatusDeletedAndMissing(t *testing.T) {
	sqlDB, err := db.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	svc, ctx := New(db.NewStore(sqlDB), version.New(sqlDB), nil), context.Background()
	tv, err := svc.Create(ctx, CreateInput{Name: "gone", Prompt: "p", CronExpr: "0 9 * * *", Actor: "user"})
	if err != nil {
		t.Fatal(err)
	}
	id := tv.Task.ID
	if err := svc.SetStatus(ctx, "task_nope", "paused", "user"); !errors.Is(err, ErrTaskNotFound) {
		t.Fatalf("unknown id pause: %v", err)
	}
	if err := svc.SetStatus(ctx, "task_nope", "active", "user"); !errors.Is(err, ErrTaskNotFound) {
		t.Fatalf("unknown id resume: %v", err)
	}
	if err := svc.SetStatus(ctx, id, "archived", "x"); err != nil {
		t.Fatal(err)
	}
	for _, try := range []func() error{
		func() error { return svc.SetStatus(ctx, id, "active", "user") },
		func() error { return svc.SetStatus(ctx, id, "paused", "user") },
		func() error { return svc.Pause(ctx, id, PauseBreaker, "network") },
		func() error { return svc.Pause(ctx, id, PausePlugin, "plug") },
	} {
		if err := try(); !errors.Is(err, ErrTaskArchived) {
			t.Fatalf("archived task changed: %v", err)
		}
		if tk, _ := svc.Store.GetTask(ctx, id); tk.Status != "archived" || tk.PauseKind != "" {
			t.Fatalf("archived task now %q/%q", tk.Status, tk.PauseKind)
		}
	}
	// deleting again stays a no-op success (WebUI delete is idempotent)
	if err := svc.SetStatus(ctx, id, "archived", "x"); err != nil {
		t.Fatal(err)
	}
}
