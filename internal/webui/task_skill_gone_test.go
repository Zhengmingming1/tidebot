package webui

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Zhengmingming1/tidebot/internal/tasksvc"
	"github.com/Zhengmingming1/tidebot/internal/workflow"
)

// The task list and the task page name what the next run would find gone — the bound
// skills (or pinned versions) of a skill task, the skill steps of a workflow task's
// workflow version — so an active task says "Skill missing" before Run now is refused or
// the schedule pauses it (before: no mark until it was paused). A task already paused for
// it, healthy tasks and plain prompt tasks carry nothing.
func TestTaskListSkillMissing(t *testing.T) {
	c := login(t)
	ctx := context.Background()
	svc := workflow.New(c.s.deps.DB, func(context.Context, workflow.Node, string, string, func(string)) (string, error) {
		return "", nil
	})
	c.s.deps.Workflows = svc
	mk := func(name string) (string, string) {
		t.Helper()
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
	follow := func(id, name string) tasksvc.SkillBinding {
		return tasksvc.SkillBinding{SkillID: id, SkillName: name, Mode: "follow"}
	}
	task := func(name string, spec *tasksvc.Spec, wid string, ver int) string {
		t.Helper()
		tv, err := c.s.deps.Tasks.Create(ctx, tasksvc.CreateInput{Name: name, Prompt: "work", Actor: "user", Spec: spec, WorkflowID: wid, WorkflowVersion: ver})
		if err != nil {
			t.Fatalf("create %s: %v", name, err)
		}
		return tv.Task.ID
	}
	step := func(id, name string, b tasksvc.SkillBinding) workflow.Node {
		return workflow.Node{ID: id, Name: name, Kind: "skill", Prompt: "{{input}}", SkillBindings: []tasksvc.SkillBinding{b}}
	}
	broken, err := svc.Save(ctx, "", 0, workflow.Definition{Name: "Broken", Nodes: []workflow.Node{step("a", "Collect", follow(kept, "kept")), step("b", "Summarize", follow(removed, "removed")), step("c", "", follow("skl_nope", ""))}})
	if err != nil {
		t.Fatal(err)
	}
	fineWf, err := svc.Save(ctx, "", 0, workflow.Definition{Name: "Fine", Nodes: []workflow.Node{step("a", "Collect", follow(kept, "kept"))}})
	if err != nil {
		t.Fatal(err)
	}
	// version 2 of Broken has every skill; a task pinned to v1 still runs the broken one
	if _, err := svc.Save(ctx, broken.ID, broken.Version, workflow.Definition{Name: "Broken", Nodes: []workflow.Node{step("a", "Collect", follow(kept, "kept"))}}); err != nil {
		t.Fatal(err)
	}
	ids := map[string]string{
		"ok":         task("ok", &tasksvc.Spec{SkillBindings: []tasksvc.SkillBinding{follow(kept, "kept")}}, "", 0),
		"pinned ok":  task("pinned ok", &tasksvc.Spec{SkillBindings: []tasksvc.SkillBinding{{SkillID: kept, SkillName: "kept", Mode: "pinned", VersionID: keptVer}}}, "", 0),
		"lost":       task("lost", &tasksvc.Spec{SkillBindings: []tasksvc.SkillBinding{follow(removed, "removed")}}, "", 0),
		"aux lost":   task("aux lost", &tasksvc.Spec{SkillBindings: []tasksvc.SkillBinding{{SkillID: kept, SkillName: "kept", Role: "primary"}, {SkillID: removed, SkillName: "removed", Role: "auxiliary"}}}, "", 0),
		"lost ver":   task("lost ver", &tasksvc.Spec{SkillBindings: []tasksvc.SkillBinding{{SkillID: kept, SkillName: "kept", Mode: "pinned", VersionID: "ver_nope"}}}, "", 0),
		"paused":     task("paused", &tasksvc.Spec{SkillBindings: []tasksvc.SkillBinding{follow(removed, "removed")}}, "", 0),
		"plain":      task("plain", nil, "", 0),
		"wf v1":      task("wf v1", nil, broken.ID, 1),
		"wf current": task("wf current", nil, broken.ID, 0),
		"wf fine":    task("wf fine", nil, fineWf.ID, 0),
	}
	// what an extension uninstall does to the skills it shipped (capability.applySkillCleanup)
	for _, q := range []string{`DELETE FROM pointers WHERE entity_type='skill' AND entity_id=?`, `DELETE FROM skills WHERE id=?`} {
		if _, err := c.s.deps.DB.Exec(q, removed); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.s.deps.Tasks.Pause(ctx, ids["paused"], tasksvc.PauseSkill, ""); err != nil {
		t.Fatal(err)
	}
	want := map[string][]string{
		"lost": {"removed"}, "aux lost": {"removed"}, "lost ver": {"kept"},
		"wf v1": {"Summarize", "c"},
	}
	names := func(v any) []string {
		var out []string
		for _, x := range asSlice(v) {
			out = append(out, x.(string))
		}
		return out
	}
	rr := c.do(http.MethodGet, "/api/tasks", "", nil)
	if rr.Code != 200 {
		t.Fatalf("list %d %s", rr.Code, rr.Body.String())
	}
	var list []map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list) != len(ids) {
		t.Fatalf("listed %d, want %d", len(list), len(ids))
	}
	for _, d := range list {
		name := d["name"].(string)
		if _, has := d["skill_missing"]; want[name] == nil && has {
			t.Errorf("list %s: unexpected skill_missing %v", name, d["skill_missing"])
		}
		if got := names(d["skill_missing"]); !reflect.DeepEqual(got, want[name]) {
			t.Errorf("list %s: skill_missing %v, want %v", name, got, want[name])
		}
	}
	for name, id := range ids {
		code, one := c.json(http.MethodGet, "/api/tasks/"+id, nil)
		if code != 200 {
			t.Fatalf("get %s: %d", name, code)
		}
		if got := names(one["skill_missing"]); !reflect.DeepEqual(got, want[name]) {
			t.Errorf("GET %s: skill_missing %v, want %v", name, got, want[name])
		}
	}
}

// The list row and the task page show an escaped red pill whose tooltip names the skills
// (or the workflow steps) and says what happens; on the task page a workflow task's pill
// opens the workflow. No native dialogs; both languages have the texts.
func TestTaskSkillGoneUI(t *testing.T) {
	src := liveSrc(t)
	for _, want := range []string{
		`taskPill(t.status, t) + policyWaitPill(t, true) + taskHoldPills(t, true) + taskSkillPill(t) + '</td>`,
		`T("tf.wf_follow")) + "</span>" + taskSkillPill(tk, true) :`,
		`tk.skills.map(esc).join(", ") + taskSkillPill(tk) :`,
	} {
		if !strings.Contains(src, want) {
			t.Errorf("missing wiring %q", want)
		}
	}
	pill := regexpFunc(t, src, "  function taskSkillPill(t, link) {")
	if regexpNative.MatchString(pill) {
		t.Error("no native dialogs")
	}
	css, err := os.ReadFile("src/styles.css")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"td > .tl-skill-pill { display: flex; width: max-content; margin-top: 4px; white-space: nowrap; }", ".kv dd .tl-skill-pill { margin-left: 8px;"} {
		if !strings.Contains(string(css), want) {
			t.Errorf("css lacks %q", want)
		}
	}
	for _, lang := range []string{"zh-CN", "en"} {
		raw, err := os.ReadFile("static/i18n/" + lang + ".json")
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]string
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatal(err)
		}
		for _, k := range []string{"tl.skill_gone_tip", "tl.skill_gone_wf_tip"} {
			if !strings.Contains(m[k], "{l}") {
				t.Errorf("%s: %s lacks {l}", lang, k)
			}
		}
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed; static checks only")
	}
	script := `function T(k, v) { return k + (v ? "[" + Object.keys(v).map(function (n) { return n + "=" + v[n]; }).join("|") + "]" : ""); }
function enc(v) { return encodeURIComponent(String(v)); }
` + regexpFunc(t, src, "  function esc(v) {") + pill + `
const assert = require('node:assert/strict');
assert.equal(taskSkillPill({}), '');
assert.equal(taskSkillPill({ skill_missing: [] }, true), '');
const hostile = '"><img src=x onerror=attack()>';
let s = taskSkillPill({ skill_missing: ['Daily', hostile] }, true);
assert.ok(s.startsWith('<span class="pill bad sm tl-skill-pill" data-tip="tl.skill_gone_tip[l=Daily\n'), s);
assert.ok(s.endsWith('>wf.skill_gone</span>') && !s.includes('<img') && s.includes('&lt;img'), s);
const wf = { workflow: { id: 'wf/1' }, skill_missing: ['Collect'] };
let row = taskSkillPill(wf);
assert.ok(row.startsWith('<span ') && row.includes('tl.skill_gone_wf_tip[l=Collect]'), row);
let page = taskSkillPill(wf, true);
assert.ok(page.startsWith('<a class="pill bad sm tl-skill-pill" href="#/workflows/wf%2F1"') && page.endsWith('>wf.skill_gone</a>'), page);
`
	if out, err := exec.Command(node, "-e", script).CombinedOutput(); err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
}
