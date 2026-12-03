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
