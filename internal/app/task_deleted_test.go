package app

import (
	"context"
	"encoding/json"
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
		if _, err := a.startTaskAsync(target, cost.BucketProduction); err == nil {
			t.Fatalf("%s: started", target)
		}
	}
	if tk, _ := a.Store.GetTask(ctx, id); tk.Status != "archived" {
		t.Fatalf("deleted task now %q", tk.Status)
	}
	if n := runs(); n != 0 {
		t.Fatalf("deleted task ran %d times", n)
	}
}
