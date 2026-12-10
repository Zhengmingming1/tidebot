package webui

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/Zhengmingming1/tidebot/internal/tasksvc"
)

// A task created with only a skill id (agentctl tasks create --skill, IPC, POST
// /api/tasks with skill_id) saves no skill name. Before: the task page's Skill row
// was blank and the task list's skill filter offered an empty choice that could not
// pick those tasks. After: the list, the task page and the create / save answers
// carry the library name; a gone unnamed skill shows its id; a saved name is kept.
func TestTaskSkillNamesFilled(t *testing.T) {
	c := login(t)
	ctx := context.Background()
	mk := func(name string) string {
		t.Helper()
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("---\nname: "+name+"\ndescription: d\n---\nbody\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		sk, err := c.s.deps.Skills.ImportDir(ctx, name, dir, "user")
		if err != nil {
			t.Fatal(err)
		}
		return sk.ID
	}
	report, notes, gone := mk("daily-report"), mk("notes"), mk("gone")
	task := func(name string, bs ...tasksvc.SkillBinding) string {
		t.Helper()
		tv, err := c.s.deps.Tasks.Create(ctx, tasksvc.CreateInput{Name: name, Prompt: "work", Actor: "user", Spec: &tasksvc.Spec{SkillBindings: bs}})
		if err != nil {
			t.Fatalf("create %s: %v", name, err)
		}
		return tv.Task.ID
	}
	ids := map[string]string{
		"bare":  task("bare", tasksvc.SkillBinding{SkillID: report, Mode: "follow"}),
		"named": task("named", tasksvc.SkillBinding{SkillID: report, SkillName: "saved name", Mode: "follow"}),
		"mixed": task("mixed", tasksvc.SkillBinding{SkillID: report, Mode: "follow", Role: "primary"}, tasksvc.SkillBinding{SkillID: notes, SkillName: "notes", Mode: "follow", Role: "auxiliary"}),
		"lost":  task("lost", tasksvc.SkillBinding{SkillID: gone, Mode: "follow"}),
		"plain": task("plain"),
	}
	for _, q := range []string{`DELETE FROM pointers WHERE entity_type='skill' AND entity_id=?`, `DELETE FROM skills WHERE id=?`} {
		if _, err := c.s.deps.DB.Exec(q, gone); err != nil {
			t.Fatal(err)
		}
	}
	// POST /api/tasks with skill_id only, as a script would
	code, created := c.json(http.MethodPost, "/api/tasks", map[string]any{"name": "api", "prompt": "work", "skill_id": notes})
	if code != 201 {
		t.Fatalf("create api: %d %v", code, created)
	}
	ids["api"] = created["id"].(string)
	want := map[string][]string{
		"bare": {"daily-report"}, "named": {"saved name"}, "mixed": {"daily-report", "notes"},
		"lost": {gone}, "plain": {}, "api": {"notes"},
	}
	strs := func(v any) []string {
		out := []string{}
		for _, x := range asSlice(v) {
			out = append(out, x.(string))
		}
		return out
	}
	if got := strs(created["skills"]); !reflect.DeepEqual(got, want["api"]) {
		t.Errorf("create answer skills %q, want %q", got, want["api"])
	}
	rr := c.do(http.MethodGet, "/api/tasks", "", nil)
	if rr.Code != 200 {
		t.Fatalf("list %d", rr.Code)
	}
	var list []map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	for _, d := range list {
		name := d["name"].(string)
		if got := strs(d["skills"]); !reflect.DeepEqual(got, want[name]) {
			t.Errorf("list %s: skills %q, want %q", name, got, want[name])
		}
	}
	for name, id := range ids {
		code, one := c.json(http.MethodGet, "/api/tasks/"+id, nil)
		if code != 200 {
			t.Fatalf("get %s: %d", name, code)
		}
		if got := strs(one["skills"]); !reflect.DeepEqual(got, want[name]) {
			t.Errorf("GET %s: skills %q, want %q", name, got, want[name])
		}
	}
	// a save through the form answers with names too
	code, saved := c.json(http.MethodPut, "/api/tasks/"+ids["bare"], map[string]any{"name": "bare", "prompt": "work again", "skill_id": report})
	if code != 200 {
		t.Fatalf("save: %d %v", code, saved)
	}
	if got := strs(saved["skills"]); !reflect.DeepEqual(got, want["bare"]) {
		t.Errorf("save answer skills %q, want %q", got, want["bare"])
	}
}
