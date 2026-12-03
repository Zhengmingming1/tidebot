package tasksvc

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Zhengmingming1/tidebot/internal/db"
	"github.com/Zhengmingming1/tidebot/internal/version"
)

// Rollback and Tag only accept this task's own versions and refuse an unknown or deleted
// task; before, a deleted task's prompt and current pointer were rewritten by rollback,
// and a tag could point at another task's version.
func TestRollbackTagChecks(t *testing.T) {
	sqlDB, err := db.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	svc, ctx := New(db.NewStore(sqlDB), version.New(sqlDB), nil), context.Background()
	a, err := svc.Create(ctx, CreateInput{Name: "a", Prompt: "pa", CronExpr: "0 9 * * *", Actor: "user"})
	if err != nil {
		t.Fatal(err)
	}
	b, err := svc.Create(ctx, CreateInput{Name: "b", Prompt: "pb", CronExpr: "0 9 * * *", Actor: "user"})
	if err != nil {
		t.Fatal(err)
	}
	aID, aVer, bVer := a.Task.ID, a.CurrentVersion.ID, b.CurrentVersion.ID
	tags := func() int {
		var n int
		_ = sqlDB.QueryRowContext(ctx, `SELECT COUNT(1) FROM version_tags`).Scan(&n)
		return n
	}

	// own version: fine
	if err := svc.Rollback(ctx, aID, aVer, "user", ""); err != nil {
		t.Fatal(err)
	}
	if err := svc.Tag(ctx, aID, " prod ", aVer, "user"); err != nil {
		t.Fatal(err)
	}
	var tag string
	_ = sqlDB.QueryRowContext(ctx, `SELECT tag FROM version_tags WHERE entity_id=?`, aID).Scan(&tag)
	if tag != "prod" {
		t.Fatalf("tag %q", tag)
	}

	for _, c := range []struct {
		name string
		err  error
		want error
	}{
		{"tag foreign", svc.Tag(ctx, aID, "x", bVer, "user"), ErrVersionNotOfTask},
		{"tag unknown version", svc.Tag(ctx, aID, "x", "ver_nope", "user"), ErrVersionNotFound},
		{"tag unknown task", svc.Tag(ctx, "task_nope", "x", aVer, "user"), ErrTaskNotFound},
		{"tag empty", svc.Tag(ctx, aID, "  ", aVer, "user"), ErrBadTag},
		{"tag long", svc.Tag(ctx, aID, strings.Repeat("t", 65), aVer, "user"), ErrBadTag},
		{"tag control", svc.Tag(ctx, aID, "a\nb", aVer, "user"), ErrBadTag},
		{"rollback foreign", svc.Rollback(ctx, aID, bVer, "user", ""), ErrVersionNotOfTask},
		{"rollback unknown version", svc.Rollback(ctx, aID, "ver_nope", "user", ""), ErrVersionNotFound},
		{"rollback unknown task", svc.Rollback(ctx, "task_nope", aVer, "user", ""), ErrTaskNotFound},
	} {
		if !errors.Is(c.err, c.want) {
			t.Fatalf("%s: %v, want %v", c.name, c.err, c.want)
		}
	}
	if n := tags(); n != 1 {
		t.Fatalf("%d tags", n)
	}

	// deleted: rollback / tag refused, row untouched
	if err := svc.SetStatus(ctx, aID, "archived", "x"); err != nil {
		t.Fatal(err)
	}
	before, _ := svc.Store.GetTask(ctx, aID)
	if err := svc.Rollback(ctx, aID, aVer, "user", ""); !errors.Is(err, ErrTaskArchived) {
		t.Fatalf("rollback deleted: %v", err)
	}
	if err := svc.Tag(ctx, aID, "y", aVer, "user"); !errors.Is(err, ErrTaskArchived) {
		t.Fatalf("tag deleted: %v", err)
	}
	after, _ := svc.Store.GetTask(ctx, aID)
	if after.Status != "archived" || after.UpdatedAt != before.UpdatedAt {
		t.Fatalf("deleted task touched: %+v", after)
	}
	if n := tags(); n != 1 {
		t.Fatalf("%d tags", n)
	}
}
