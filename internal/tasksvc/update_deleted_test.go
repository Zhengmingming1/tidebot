package tasksvc

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/Zhengmingming1/tidebot/internal/db"
	"github.com/Zhengmingming1/tidebot/internal/version"
)

// Saving a spec on a deleted task (skills pin, consolidation, composition upgrade) is
// refused: no new version, prompt row unchanged; an unknown id is ErrTaskNotFound.
func TestUpdateSpecDeletedOrMissing(t *testing.T) {
	sqlDB, err := db.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	svc, ctx := New(db.NewStore(sqlDB), version.New(sqlDB), nil), context.Background()
	tv, err := svc.Create(ctx, CreateInput{Name: "gone", Prompt: "old", Actor: "user"})
	if err != nil {
		t.Fatal(err)
	}
	id := tv.Task.ID
	if _, err := svc.UpdateSpec(ctx, "task_nope", Spec{Prompt: "x"}, "user", "edit"); !errors.Is(err, ErrTaskNotFound) {
		t.Fatalf("unknown id: %v", err)
	}
	if _, err := svc.UpdateSpec(ctx, id, Spec{Prompt: "live edit"}, "user", "edit"); err != nil {
		t.Fatal(err)
	}
	if err := svc.SetStatus(ctx, id, "archived", "deleted"); err != nil {
		t.Fatal(err)
	}
	before, _ := svc.Ver.CurrentVersion(ctx, version.EntityTask, id)
	if _, err := svc.UpdateSpec(ctx, id, Spec{Prompt: "zombie"}, "user", "pin skill"); !errors.Is(err, ErrTaskArchived) {
		t.Fatalf("deleted task: %v", err)
	}
	after, _ := svc.Ver.CurrentVersion(ctx, version.EntityTask, id)
	tk, _ := svc.Store.GetTask(ctx, id)
	if after.ID != before.ID || tk.Prompt != "live edit" || tk.Status != "archived" {
		t.Fatalf("deleted task rewritten: ver %s→%s prompt %q status %q", before.ID, after.ID, tk.Prompt, tk.Status)
	}
}
