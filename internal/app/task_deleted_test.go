package app

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/Zhengmingming1/tidebot/internal/cost"
	"github.com/Zhengmingming1/tidebot/internal/tasksvc"
)

// agentctl tasks pause / resume / run on an unknown or deleted task: 404 not_found instead
// of "done" (and, for resume / pause, instead of bringing the deleted task back).
func TestTaskRPCDeletedOrMissing(t *testing.T) {
	a := newTestApp(t)
	ctx := context.Background()
	tv, err := a.Tasks.Create(ctx, tasksvc.CreateInput{Name: "gone", Prompt: "say hi", CronExpr: "0 9 * * *", Actor: "user"})
	if err != nil {
		t.Fatal(err)
	}
	id := tv.Task.ID
	if err := a.Tasks.SetStatus(ctx, id, "archived", "deleted in WebUI"); err != nil {
		t.Fatal(err)
	}
	runs := func() int {
		var n int
		_ = a.DB.QueryRowContext(ctx, `SELECT COUNT(1) FROM runs WHERE task_id=?`, id).Scan(&n)
		return n
	}
	for _, target := range []string{"task_nope", id} {
		raw, _ := json.Marshal(map[string]any{"id": target})
		_, err := a.rpcTasksPause(ctx, raw)
		wantCode(t, err, 404, "not_found")
		rawFor, _ := json.Marshal(map[string]any{"id": target, "for": "1h"})
		_, err = a.rpcTasksPause(ctx, rawFor)
		wantCode(t, err, 404, "not_found")
		_, err = a.rpcTasksResume(ctx, raw)
		wantCode(t, err, 404, "not_found")
		_, err = a.rpcTasksRun(ctx, raw)
		wantCode(t, err, 404, "not_found")
		// typed, so the WebUI answers 404 task_deleted / not_found instead of 400 / 500
		want := tasksvc.ErrTaskArchived
		if target == "task_nope" {
			want = tasksvc.ErrTaskNotFound
		}
		if _, err := a.startTaskAsync(target, cost.BucketProduction); !errors.Is(err, want) {
			t.Fatalf("%s: startTaskAsync %v, want %v", target, err, want)
		}
	}
	if tk, _ := a.Store.GetTask(ctx, id); tk.Status != "archived" {
		t.Fatalf("deleted task now %q", tk.Status)
	}
	if n := runs(); n != 0 {
		t.Fatalf("deleted task ran %d times", n)
	}
}

// agentctl tasks rollback / tag / versions: unknown or deleted task 404, a version of
// another task 400 version_mismatch, an unknown version 404 (before: tagged anyway /
// 500 foreign-key error / empty version list for a typo'd id).
func TestTaskVersionRPCChecks(t *testing.T) {
	a := newTestApp(t)
	ctx := context.Background()
	mk := func(name string) tasksvc.TaskView {
		tv, err := a.Tasks.Create(ctx, tasksvc.CreateInput{Name: name, Prompt: "say hi", CronExpr: "0 9 * * *", Actor: "user"})
		if err != nil {
			t.Fatal(err)
		}
		return tv
	}
	ta, tb := mk("a"), mk("b")
	call := func(f func(context.Context, json.RawMessage) (any, error), m map[string]any) error {
		raw, _ := json.Marshal(m)
		_, err := f(ctx, raw)
		return err
	}
	if err := call(a.rpcTasksTag, map[string]any{"id": ta.Task.ID, "tag": "prod", "version_id": ta.CurrentVersion.ID}); err != nil {
		t.Fatal(err)
	}
	wantCode(t, call(a.rpcTasksTag, map[string]any{"id": ta.Task.ID, "tag": "prod", "version_id": tb.CurrentVersion.ID}), 400, "version_mismatch")
	wantCode(t, call(a.rpcTasksTag, map[string]any{"id": ta.Task.ID, "tag": "prod", "version_id": "ver_nope"}), 404, "version_not_found")
	wantCode(t, call(a.rpcTasksRollback, map[string]any{"id": ta.Task.ID, "version_id": tb.CurrentVersion.ID}), 400, "version_mismatch")
	wantCode(t, call(a.rpcTasksVersions, map[string]any{"id": "task_nope"}), 404, "not_found")
	if err := a.Tasks.SetStatus(ctx, ta.Task.ID, "archived", "deleted"); err != nil {
		t.Fatal(err)
	}
	wantCode(t, call(a.rpcTasksRollback, map[string]any{"id": ta.Task.ID, "version_id": ta.CurrentVersion.ID}), 404, "not_found")
	wantCode(t, call(a.rpcTasksTag, map[string]any{"id": ta.Task.ID, "tag": "x", "version_id": ta.CurrentVersion.ID}), 404, "not_found")
	// a deleted task's history stays readable, like tasks.get
	if err := call(a.rpcTasksVersions, map[string]any{"id": ta.Task.ID}); err != nil {
		t.Fatal(err)
	}
}
