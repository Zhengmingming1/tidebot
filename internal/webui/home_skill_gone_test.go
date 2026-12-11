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

// The home page lists upcoming runs and task health. A task whose skill (or a
// workflow step's skill) is gone was listed there like any other, while the task
// list already marked it: /api/dashboard now carries skill_missing on those rows
// (and workflow for the tooltip wording), and the page draws the same pill.
func TestHomeSkillMissing(t *testing.T) {
	c := login(t)
	ctx := context.Background()
	svc := workflow.New(c.s.deps.DB, func(context.Context, workflow.Node, string, string, func(string)) (string, error) {
		return "", nil
	})
	c.s.deps.Workflows = svc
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
	kept, removed := mk("kept"), mk("removed")
	follow := func(id, name string) tasksvc.SkillBinding {
		return tasksvc.SkillBinding{SkillID: id, SkillName: name, Mode: "follow"}
	}
	task := func(name, cron string, spec *tasksvc.Spec, wid string) string {
		t.Helper()
		tv, err := c.s.deps.Tasks.Create(ctx, tasksvc.CreateInput{Name: name, Prompt: "work", Actor: "user", Spec: spec, WorkflowID: wid, CronExpr: cron})
		if err != nil {
			t.Fatalf("create %s: %v", name, err)
		}
		return tv.Task.ID
	}
	broken, err := svc.Save(ctx, "", 0, workflow.Definition{Name: "Broken", Nodes: []workflow.Node{
		{ID: "a", Name: "Collect", Kind: "skill", Prompt: "{{input}}", SkillBindings: []tasksvc.SkillBinding{follow(kept, "kept")}},
		{ID: "b", Name: "Summarize", Kind: "skill", Prompt: "{{input}}", SkillBindings: []tasksvc.SkillBinding{follow(removed, "removed")}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]string{
		"ok":       task("ok", "*/5 * * * *", &tasksvc.Spec{SkillBindings: []tasksvc.SkillBinding{follow(kept, "kept")}}, ""),
		"lost":     task("lost", "*/5 * * * *", &tasksvc.Spec{SkillBindings: []tasksvc.SkillBinding{follow(removed, "removed")}}, ""),
		"lost man": task("lost man", "", &tasksvc.Spec{SkillBindings: []tasksvc.SkillBinding{follow(removed, "removed")}}, ""),
		"wf lost":  task("wf lost", "*/5 * * * *", nil, broken.ID),
		"paused":   task("paused", "*/5 * * * *", &tasksvc.Spec{SkillBindings: []tasksvc.SkillBinding{follow(removed, "removed")}}, ""),
	}
	for _, q := range []string{`DELETE FROM pointers WHERE entity_type='skill' AND entity_id=?`, `DELETE FROM skills WHERE id=?`} {
		if _, err := c.s.deps.DB.Exec(q, removed); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.s.deps.Tasks.Pause(ctx, ids["paused"], tasksvc.PauseSkill, ""); err != nil {
		t.Fatal(err)
	}
	names := func(v any) []string {
		var out []string
		for _, x := range asSlice(v) {
			out = append(out, x.(string))
		}
		return out
	}
	rr := c.do(http.MethodGet, "/api/dashboard", "", nil)
	if rr.Code != 200 {
		t.Fatalf("dashboard %d %s", rr.Code, rr.Body.String())
	}
	var dash map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &dash); err != nil {
		t.Fatal(err)
	}
	wantNext := map[string][]string{"lost": {"removed"}, "wf lost": {"Summarize"}}
	nextSeen := map[string]int{}
	for _, x := range asSlice(dash["next"]) {
		it := x.(map[string]any)
		name := it["task_name"].(string)
		nextSeen[name]++
		if got := names(it["skill_missing"]); !reflect.DeepEqual(got, wantNext[name]) {
			t.Errorf("next %s: skill_missing %v, want %v", name, got, wantNext[name])
		}
		if wf, _ := it["workflow"].(bool); wf != (name == "wf lost") {
			t.Errorf("next %s: workflow %v", name, wf)
		}
	}
	for _, n := range []string{"ok", "lost", "wf lost"} {
		if nextSeen[n] == 0 {
			t.Errorf("next: %s not listed (%v)", n, nextSeen)
		}
	}
	if nextSeen["paused"] != 0 {
		t.Errorf("paused task listed in next 24 hours")
	}
	wantTasks := map[string][]string{"lost": {"removed"}, "lost man": {"removed"}, "wf lost": {"Summarize"}}
	taskSeen := map[string]bool{}
	for _, x := range asSlice(dash["tasks"]) {
		it := x.(map[string]any)
		name := it["name"].(string)
		taskSeen[name] = true
		if _, has := it["skill_missing"]; wantTasks[name] == nil && has {
			t.Errorf("tasks %s: unexpected skill_missing %v", name, it["skill_missing"])
		}
		if got := names(it["skill_missing"]); !reflect.DeepEqual(got, wantTasks[name]) {
			t.Errorf("tasks %s: skill_missing %v, want %v", name, got, wantTasks[name])
		}
		if wf, _ := it["workflow"].(bool); wf != (name == "wf lost") {
			t.Errorf("tasks %s: workflow %v", name, wf)
		}
	}
	for n := range ids {
		if !taskSeen[n] {
			t.Errorf("tasks: %s not listed", n)
		}
	}
}

// The home page draws the pill on upcoming rows and health rows, reusing the task
// list's pill (tooltips, escaping, wording).
func TestHomeSkillMissingUI(t *testing.T) {
	src, err := os.ReadFile("static/app.js")
	if err != nil {
		t.Fatal(err)
	}
	js := string(src)
	for _, want := range []string{
		`function homeSkillPill(x)`,
		`+homeSkillPill(s)+"</small></div>"`,
		`(t.status==="paused"?taskPill("paused",t,true):homeSkillPill(t))`,
	} {
		if !strings.Contains(js, want) {
			t.Errorf("app.js lacks %s", want)
		}
	}
	css, _ := os.ReadFile("static/styles.css")
	if !strings.Contains(string(css), ".timeline .tl-name small .tl-skill-pill") {
		t.Error("styles.css lacks the home pill rule")
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	fn := func(name string) string {
		i := strings.Index(js, "function "+name+"(")
		if i < 0 {
			t.Fatalf("no %s", name)
		}
		j := strings.Index(js[i:], "\nfunction ")
		if j < 0 {
			j = len(js) - i
		}
		return js[i : i+j]
	}
	script := `
var dict = {"wf.skill_gone": "Skill missing", "tl.skill_gone_tip": "skill {l}", "tl.skill_gone_wf_tip": "wf {l}"};
function T(k, a) { var s = dict[k] || k; if (a && a.l != null) s = s.replace("{l}", a.l); return s; }
function esc(s) { return String(s).replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;").replace(/"/g, "&quot;"); }
` + fn("taskSkillPill") + "\n" + fn("homeSkillPill") + `
var assert = require("assert");
assert.equal(homeSkillPill({}), "");
assert.equal(homeSkillPill({ skill_missing: [] }), "");
var p = homeSkillPill({ skill_missing: ["<b>x</b>"] });
assert.ok(p.indexOf('data-tip="skill &lt;b&gt;x&lt;/b&gt;"') >= 0, p);
assert.ok(p.indexOf("<a") < 0 && p.indexOf("Skill missing") >= 0, p);
var w = homeSkillPill({ skill_missing: ["Summarize"], workflow: true });
assert.ok(w.indexOf('data-tip="wf Summarize"') >= 0 && w.indexOf("<a") < 0, w);
console.log("ok");
`
	cmd := exec.Command(node, "-")
	cmd.Stdin = strings.NewReader(script)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
}

// pillFns is the "Skill missing" pill code next24Row uses, for node scripts that run
// next24Row on its own.
func pillFns(t *testing.T, src string) string {
	t.Helper()
	return regexpFunc(t, src, "  function taskSkillPill(t, link) {") + regexpFunc(t, src, "  function homeSkillPill(x) {")
}
