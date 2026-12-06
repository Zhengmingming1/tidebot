package webui

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Zhengmingming1/tidebot/internal/tasksvc"
)

// A skill button whose skill no longer exists (removed with its extension, or an id from
// an imported config) or whose pinned version is gone is marked skill_missing on every
// read, the flag is never stored, the tray leaves it out and a refused run answers 404
// skill_missing (before: it looked runnable everywhere and the run answered a 500 with
// English text). A task button is judged by its task only.
func TestButtonOfMissingSkill(t *testing.T) {
	c := login(t)
	ctx := context.Background()
	mk := func(name string) (string, string) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("---\nname: "+name+"\ndescription: d\n---\nbody\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		sk, err := c.s.deps.Skills.ImportDir(ctx, name, dir, "user")
		if err != nil {
			t.Fatal(err)
		}
		var vid string
		if err := c.s.deps.DB.QueryRow(`SELECT version_id FROM pointers WHERE entity_type='skill' AND entity_id=? AND name='current'`, sk.ID).Scan(&vid); err != nil {
			t.Fatal(err)
		}
		return sk.ID, vid
	}
	kept, keptVer := mk("kept")
	removed, _ := mk("removed")
	// what an extension uninstall does to the skills it shipped (capability.applySkillCleanup)
	for _, q := range []string{`DELETE FROM pointers WHERE entity_type='skill' AND entity_id=?`, `DELETE FROM skills WHERE id=?`} {
		if _, err := c.s.deps.DB.Exec(q, removed); err != nil {
			t.Fatal(err)
		}
	}
	gone := map[string]bool{removed: true, "skl_nope": true}
	runs := 0
	c.s.deps.RunCapabilityButton = func(id, taskID, prompt, provider, skillID, versionID string) (string, error) {
		if gone[skillID] || (versionID != "" && versionID != keptVer) {
			return "", fmt.Errorf("%w: skill %s or its selected version is unavailable", ErrUnknownSkill, skillID)
		}
		runs++
		return "run_new", nil
	}
	list := []map[string]any{
		{"id": "b-kept", "label": "Kept", "prompt": "go", "skill_id": kept},
		{"id": "b-pinned", "label": "Pinned", "prompt": "go", "skill_id": kept, "skill_version_id": keptVer},
		{"id": "b-lostver", "label": "Lost version", "prompt": "go", "skill_id": kept, "skill_version_id": "ver_nope"},
		{"id": "b-removed", "label": "Removed", "prompt": "go", "skill_id": removed},
		{"id": "b-nope", "label": "Nope", "prompt": "go", "skill_id": "skl_nope"},
		{"id": "b-prompt", "label": "Prompt", "prompt": "hi"},
	}
	if rr := c.do(http.MethodPut, "/api/buttons", "application/json", mustJSON(t, list)); rr.Code != 200 {
		t.Fatalf("put %d %s", rr.Code, rr.Body)
	}
	want := map[string]bool{"b-kept": false, "b-pinned": false, "b-lostver": true, "b-removed": true, "b-nope": true, "b-prompt": false}
	check := func(where string, got []map[string]any) {
		t.Helper()
		if len(got) != len(want) {
			t.Fatalf("%s: %d buttons", where, len(got))
		}
		for _, b := range got {
			if d, _ := b["skill_missing"].(bool); d != want[b["id"].(string)] {
				t.Errorf("%s: %v skill_missing=%v", where, b["id"], b["skill_missing"])
			}
			if _, ok := b["task_deleted"]; ok {
				t.Errorf("%s: %v task_deleted set on a skill button", where, b["id"])
			}
		}
	}
	var got []map[string]any
	if err := json.Unmarshal(c.do(http.MethodGet, "/api/buttons", "", nil).Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	check("GET /api/buttons", got)
	var ov struct {
		Buttons []map[string]any `json:"buttons"`
	}
	if err := json.Unmarshal(c.do(http.MethodGet, "/api/overview", "", nil).Body.Bytes(), &ov); err != nil {
		t.Fatal(err)
	}
	check("overview", ov.Buttons)
	rr := c.do(http.MethodPut, "/api/buttons", "application/json", mustJSON(t, got))
	if rr.Code != 200 {
		t.Fatalf("put back %d", rr.Code)
	}
	var back []map[string]any
	_ = json.Unmarshal(rr.Body.Bytes(), &back)
	check("PUT answer", back)
	if raw, _ := c.s.deps.Auth.GetSetting(ctx, "buttons"); strings.Contains(raw, "skill_missing") {
		t.Fatalf("flag stored: %s", raw)
	}
	tray := []string{}
	for _, b := range c.s.Buttons(ctx) {
		tray = append(tray, b.ID)
	}
	if strings.Join(tray, ",") != "b-kept,b-pinned,b-prompt" {
		t.Fatalf("tray buttons %v", tray)
	}
	for _, id := range []string{"b-removed", "b-nope", "b-lostver"} {
		if code, out := c.json(http.MethodPost, "/api/buttons/"+id+"/run", map[string]any{}); code != 404 || out["code"] != "skill_missing" {
			t.Fatalf("run %s: %d %v", id, code, out)
		}
	}
	if code, _ := c.json(http.MethodPost, "/api/buttons/b-kept/run", map[string]any{}); code != 202 || runs != 1 {
		t.Fatalf("kept button %d runs=%d", code, runs)
	}
	// a task wins over a skill id left on the button: judged by the task, not the skill
	tv, err := c.s.deps.Tasks.Create(ctx, tasksvc.CreateInput{Name: "t", Prompt: "work", Actor: "user"})
	if err != nil {
		t.Fatal(err)
	}
	v := c.s.buttonViews(ctx, []buttonDTO{{ID: "b-t", Label: "T", TaskID: tv.Task.ID, SkillID: "skl_nope"}})
	if v[0].SkillMissing || v[0].TaskDeleted {
		t.Fatalf("task button flags %+v", v[0])
	}
}

// The page side for a missing skill: the same muted card / home chip / palette filter as a
// deleted task, with its own wording; the editor does not silently swap in the first skill
// or fall back to "latest" for a pinned version that is gone; a refused run is told in the
// reader's language.
func TestButtonOfMissingSkillUI(t *testing.T) {
	src := strings.ReplaceAll(appJSSource(t), "\r\n", "\n")
	for _, want := range []string{
		`if (code === "skill_missing") { toast(T("err.skill_missing"), true); return; }`,
		`why = b.task_deleted ? "bt.task_deleted" : "bt.skill_missing";`,
		`var target = gone ? T(why + "_tip") :`,
		`var tName = gone ? T(why) :`,
		`esc(T(b.task_deleted ? "home.btn_deleted_tip" : "home.btn_skill_missing_tip"))`,
		`(b.skill_id && !skills.some(function (s) { return s.id === b.skill_id; }) ? '<option value="" selected disabled>' + esc(T("bt.skill_missing_opt"))`,
		`'<option value="" selected disabled data-lost>' + esc(T("bt.ver_missing_opt"))`,
		`if (mode === "skill" && $("option[data-lost]:checked", f)) { toast(T("bt.need_version"), true); return; }`,
	} {
		if !strings.Contains(src, want) {
			t.Errorf("app.js lacks %q", want)
		}
	}
	for _, f := range []string{"static/i18n/zh-CN.json", "static/i18n/en.json"} {
		raw, _ := os.ReadFile(f)
		var m map[string]string
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatal(err)
		}
		for _, k := range []string{"bt.skill_missing", "bt.skill_missing_tip", "bt.skill_missing_opt", "bt.ver_missing_opt", "bt.need_version", "home.btn_skill_missing_tip", "err.skill_missing"} {
			if m[k] == "" {
				t.Errorf("%s lacks %s", f, k)
			}
		}
	}
}
