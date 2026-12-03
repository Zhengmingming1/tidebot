package webui

import (
	"context"
	"net/http"
	"testing"
)

// Pausing, resuming or saving a deleted task by id (an old tab, a bookmarked link, a
// script) answers 404 and leaves it deleted; an unknown id is 404 too, not {"ok":true}.
func TestTaskDeletedOrMissingAPI(t *testing.T) {
	c := login(t)
	_, a := c.json(http.MethodPost, "/api/tasks", map[string]any{"name": "Gone", "prompt": "check", "provider": "anthropic", "cron": "0 2 * * *", "enabled": true})
	id := a["id"].(string)
	_, form := c.json(http.MethodGet, "/api/tasks/"+id+"/form", nil)
	if code, _ := c.json(http.MethodDelete, "/api/tasks/"+id, nil); code != 200 {
		t.Fatalf("delete %d", code)
	}
	for _, p := range []string{"/api/tasks/task_nope/pause", "/api/tasks/task_nope/resume", "/api/tasks/" + id + "/pause", "/api/tasks/" + id + "/resume"} {
		if code, body := c.json(http.MethodPost, p, nil); code != 404 {
			t.Fatalf("%s: %d %v", p, code, body)
		}
	}
	form["enabled"] = true
	if code, body := c.json(http.MethodPut, "/api/tasks/"+id, form); code != 404 {
		t.Fatalf("save deleted: %d %v", code, body)
	}
	tv, err := c.s.deps.Tasks.Get(context.Background(), id)
	if err != nil || tv.Task.Status != "archived" {
		t.Fatalf("deleted task now %+v %v", tv, err)
	}
}

// Rolling back from the task page: another task's version is 400, an unknown version
// 404, a deleted task 404 (before: all 500, and the deleted task's prompt was rewritten).
func TestTaskRollbackAPIChecks(t *testing.T) {
	c := login(t)
	ctx := context.Background()
	_, a := c.json(http.MethodPost, "/api/tasks", map[string]any{"name": "A", "prompt": "a", "provider": "anthropic", "cron": "0 2 * * *", "enabled": true})
	_, b := c.json(http.MethodPost, "/api/tasks", map[string]any{"name": "B", "prompt": "b", "provider": "anthropic", "cron": "0 2 * * *", "enabled": true})
	aID, bID := a["id"].(string), b["id"].(string)
	av, _ := c.s.deps.Tasks.Get(ctx, aID)
	bv, _ := c.s.deps.Tasks.Get(ctx, bID)
	rb := func(id, ver string) int {
		code, _ := c.json(http.MethodPost, "/api/tasks/"+id+"/rollback", map[string]any{"version_id": ver})
		return code
	}
	if code := rb(aID, av.CurrentVersion.ID); code != 200 {
		t.Fatalf("own version %d", code)
	}
	if code := rb(aID, bv.CurrentVersion.ID); code != 400 {
		t.Fatalf("foreign version %d", code)
	}
	if code := rb(aID, "ver_nope"); code != 404 {
		t.Fatalf("unknown version %d", code)
	}
	if code, _ := c.json(http.MethodDelete, "/api/tasks/"+aID, nil); code != 200 {
		t.Fatalf("delete %d", code)
	}
	if code := rb(aID, av.CurrentVersion.ID); code != 404 {
		t.Fatalf("deleted task %d", code)
	}
}
