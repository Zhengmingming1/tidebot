package webui

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/Zhengmingming1/tidebot/internal/tasksvc"
)

// A button whose task was deleted (or no longer exists) is marked task_deleted on every
// read (buttons page, home overview), the flag is never stored, the desktop tray leaves
// it out, and running it answers 404 task_deleted (before: the button looked runnable
// everywhere and the run answered 500 with English text, or ran the deleted task).
func TestButtonOfDeletedTask(t *testing.T) {
	c := login(t)
	ctx := context.Background()
	mk := func(name string) string {
		tv, err := c.s.deps.Tasks.Create(ctx, tasksvc.CreateInput{Name: name, Prompt: "work", Actor: "user"})
		if err != nil {
			t.Fatal(err)
		}
		return tv.Task.ID
	}
	live, gone := mk("kept"), mk("gone")
	started := []string{}
	c.s.deps.RunCapabilityButton = nil
	c.s.deps.RunTask = func(taskID, bucket string) (string, error) {
		if taskID != live {
			return "", tasksvc.ErrTaskArchived
		}
		started = append(started, taskID)
		return "run_new", nil
	}
	list := []map[string]any{
		{"id": "b-live", "label": "Live", "task_id": live},
		{"id": "b-gone", "label": "Gone", "task_id": gone},
		{"id": "b-nope", "label": "Nope", "task_id": "task_nope"},
		{"id": "b-prompt", "label": "Prompt", "prompt": "hi"},
	}
	if rr := c.do(http.MethodPut, "/api/buttons", "application/json", mustJSON(t, list)); rr.Code != 200 {
		t.Fatalf("put %d %s", rr.Code, rr.Body)
	}
	if code, _ := c.json(http.MethodDelete, "/api/tasks/"+gone, nil); code != 200 {
		t.Fatalf("delete %d", code)
	}
	want := map[string]bool{"b-live": false, "b-gone": true, "b-nope": true, "b-prompt": false}
	check := func(where string, got []map[string]any) {
		t.Helper()
		if len(got) != len(want) {
			t.Fatalf("%s: %d buttons", where, len(got))
		}
		for _, b := range got {
			if d, _ := b["task_deleted"].(bool); d != want[b["id"].(string)] {
				t.Errorf("%s: %v task_deleted=%v", where, b["id"], b["task_deleted"])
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
	// the page sends the list back as it got it: the computed flag is not stored
	rr := c.do(http.MethodPut, "/api/buttons", "application/json", mustJSON(t, got))
	if rr.Code != 200 {
		t.Fatalf("put back %d", rr.Code)
	}
	var back []map[string]any
	_ = json.Unmarshal(rr.Body.Bytes(), &back)
	check("PUT answer", back)
	if raw, _ := c.s.deps.Auth.GetSetting(ctx, "buttons"); strings.Contains(raw, "task_deleted") {
		t.Fatalf("flag stored: %s", raw)
	}
	tray := c.s.Buttons(ctx)
	if len(tray) != 2 || tray[0].ID != "b-live" || tray[1].ID != "b-prompt" {
		t.Fatalf("tray buttons %+v", tray)
	}
	if code, out := c.json(http.MethodPost, "/api/buttons/b-gone/run", map[string]any{}); code != 404 || out["code"] != "task_deleted" {
		t.Fatalf("run deleted button: %d %v", code, out)
	}
	if code, _ := c.json(http.MethodPost, "/api/buttons/b-missing/run", map[string]any{}); code != 404 {
		t.Fatalf("unknown button %d", code)
	}
	if code, _ := c.json(http.MethodPost, "/api/buttons/b-live/run", map[string]any{}); code != 202 || len(started) != 1 {
		t.Fatalf("live button %d started=%v", code, started)
	}
}

// Ctrl+K search no longer lists a deleted task (with a "Run task" next to it that could
// only fail); live tasks still match by name.
func TestSearchSkipsDeletedTasks(t *testing.T) {
	c := login(t)
	ctx := context.Background()
	for _, n := range []string{"Clean logs", "Clean cache"} {
		if _, err := c.s.deps.Tasks.Create(ctx, tasksvc.CreateInput{Name: n, Prompt: "work", Actor: "user"}); err != nil {
			t.Fatal(err)
		}
	}
	var gone string
	_ = c.s.deps.DB.QueryRow(`SELECT id FROM tasks WHERE name='Clean logs'`).Scan(&gone)
	if code, _ := c.json(http.MethodDelete, "/api/tasks/"+gone, nil); code != 200 {
		t.Fatalf("delete %d", code)
	}
	var hits []map[string]any
	if err := json.Unmarshal(c.do(http.MethodGet, "/api/search?q=Clean", "", nil).Body.Bytes(), &hits); err != nil {
		t.Fatal(err)
	}
	names := []string{}
	for _, h := range hits {
		if h["kind"] == "task" {
			names = append(names, h["name"].(string))
		}
	}
	if len(names) != 1 || names[0] != "Clean cache" {
		t.Fatalf("task hits %v", names)
	}
	// the id still finds nothing: a deleted task is not offered at all
	_ = json.Unmarshal(c.do(http.MethodGet, "/api/search?q="+gone, "", nil).Body.Bytes(), &hits)
	for _, h := range hits {
		if h["kind"] == "task" {
			t.Fatalf("deleted task found by id: %v", h)
		}
	}
}

// The page side: the palette leaves such buttons out; the buttons page and the home bar
// show them as not runnable (a click edits / goes to the Buttons page); the editor does not
// silently swap in the first task; a refused button run is told in the reader's language.
// Every palette row kind has a label in both languages (before: "pal.kind.run_skill"
// showed as the raw key next to "Run skill: …").
func TestButtonOfDeletedTaskUI(t *testing.T) {
	src := strings.ReplaceAll(appJSSource(t), "\r\n", "\n")
	for _, want := range []string{
		`return !b.task_deleted && !b.skill_missing && palMatch(b.label, q);`,
		`.catch(function (e) { startFail(e); var c = e && e.data && e.data.code; if (c === "task_deleted" || c === "skill_missing") re(); })`,
		`var gone = !!(b.task_deleted || b.skill_missing)`,
		`(gone ? " gone" : "")`,
		`if (list[k] && (list[k].task_deleted || list[k].skill_missing)) buttonModal(list, k, tasks, skills, save); else runButton(`,
		`e.preventDefault(); press(c); return;`,
		`if (b.task_deleted || b.skill_missing) return '<button class="qb gone" data-color="'`,
		`$$("[data-btn-gone]").forEach(function (b) { b.addEventListener("click", function () { location.hash = "#/buttons"; }); });`,
		`'<option value="" selected disabled>' + esc(T("bt.task_deleted_opt"))`,
	} {
		if !strings.Contains(src, want) {
			t.Errorf("app.js lacks %q", want)
		}
	}
	css, _ := os.ReadFile("src/styles.css")
	if !strings.Contains(string(css), ".bt-card.gone .qa-ico, .qb.gone .qb-ico") {
		t.Error("styles.css lacks the deleted-task button style")
	}
	pal, err := os.ReadFile("src/palette-navigation.js")
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[string]bool{}
	for _, m := range regexp.MustCompile(`kind: "([a-z_]+)"`).FindAllStringSubmatch(string(pal), -1) {
		kinds[m[1]] = true
	}
	if !kinds["run_skill"] || !kinds["task"] {
		t.Fatalf("palette kinds not found: %v", kinds)
	}
	keys := []string{"bt.task_deleted", "bt.task_deleted_tip", "bt.task_deleted_opt", "home.btn_deleted_tip"}
	for k := range kinds {
		keys = append(keys, "pal.kind."+k)
	}
	for _, f := range []string{"static/i18n/zh-CN.json", "static/i18n/en.json"} {
		raw, _ := os.ReadFile(f)
		var m map[string]string
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatal(err)
		}
		for _, k := range keys {
			if m[k] == "" {
				t.Errorf("%s lacks %s", f, k)
			}
		}
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
