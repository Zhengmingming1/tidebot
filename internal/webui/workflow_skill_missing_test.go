package webui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/tasksvc"
	"github.com/Zhengmingming1/tidebot/internal/workflow"
)

// Running a workflow whose node's skill is gone answers 404 skill_missing (before: a 400
// with English text), with error_info kept; other refusals keep their codes.
func TestWorkflowRunSkillMissingAPI(t *testing.T) {
	c := login(t)
	c.s.deps.Workflows = workflow.New(c.s.deps.DB, func(context.Context, workflow.Node, string, string, func(string)) (string, error) {
		return "ok", nil
	})
	gone := false
	c.s.deps.Workflows.Prepare = func(_ context.Context, d workflow.Definition) (workflow.Definition, error) {
		if gone {
			return d, fmt.Errorf("node a: %w: skill skl_x or its selected version is unavailable", ErrUnknownSkill)
		}
		return d, nil
	}
	t.Cleanup(func() {
		c.s.deps.Workflows.BeginShutdown()
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = c.s.deps.Workflows.Wait(ctx)
	})
	bind := []tasksvc.SkillBinding{{SkillID: "skl_x", Mode: "follow"}}
	code, out := c.json(http.MethodPost, "/api/workflows", workflow.Definition{Name: "g", Nodes: []workflow.Node{{ID: "a", Kind: "skill", Prompt: "{{input}}", SkillBindings: bind}}})
	if code != 201 {
		t.Fatalf("create %d %v", code, out)
	}
	wid := out["id"].(string)
	gone = true
	code, out = c.json(http.MethodPost, "/api/workflows/"+wid+"/run", map[string]string{"input": "x", "provider": "kimi-coding"})
	if code != 404 || out["code"] != "skill_missing" || !strings.Contains(fmt.Sprint(out["error"]), "node a") {
		t.Fatalf("missing skill: %d %v", code, out)
	}
	// saving keeps its 400 (the editor shows the node's error)
	if code, out = c.json(http.MethodPut, "/api/workflows/"+wid, map[string]any{"expected_version": 1, "definition": workflow.Definition{Name: "g2", Nodes: []workflow.Node{{ID: "a", Kind: "skill", Prompt: "{{input}}", SkillBindings: bind}}}}); code != 400 {
		t.Fatalf("save: %d %v", code, out)
	}
	gone = false
	if code, out = c.json(http.MethodPost, "/api/workflows/"+wid+"/run", map[string]string{"input": "x", "provider": "kimi-coding"}); code != 202 {
		t.Fatalf("present skill: %d %v", code, out)
	}
	if code, out = c.json(http.MethodPost, "/api/workflows/wf_nope/run", map[string]string{"input": "x", "provider": "kimi-coding"}); code != 404 || out["code"] == "skill_missing" {
		t.Fatalf("unknown workflow: %d %v", code, out)
	}
	if errors.Is(workflow.ErrNotFound, ErrUnknownSkill) {
		t.Fatal("sentinels overlap")
	}
}

// A workflow task paused because a node's skill is gone points to the workflow (where
// the skill is picked), not to the task form (which has no skill to change); a skill
// task keeps "Edit task". The workflow page's Run dialog says the skill is gone.
func TestWorkflowSkillMissingUI(t *testing.T) {
	b, err := os.ReadFile("src/shell-status.js")
	if err != nil {
		t.Fatal(err)
	}
	src := strings.ReplaceAll(string(b), "\r\n", "\n")
	i, j := strings.Index(src, "  function wfOf(t)"), strings.Index(src, "  function triggerText(")
	if i < 0 || j < i {
		t.Fatal("pauseNotice block not found")
	}
	app := appJSSource(t)
	for _, want := range []string{
		`sk=e.status===404&&e.data&&e.data.code==='skill_missing'`,
		`T('wf.run_skill_missing')`,
	} {
		if !strings.Contains(app, want) {
			t.Errorf("app.js lacks %q", want)
		}
	}
	for _, f := range []string{"static/i18n/zh-CN.json", "static/i18n/en.json"} {
		var d map[string]string
		raw, _ := os.ReadFile(f)
		if err := json.Unmarshal(raw, &d); err != nil {
			t.Fatal(err)
		}
		for _, k := range []string{"pz.note_skill_wf", "pz.edit_wf", "wf.run_skill_missing"} {
			if d[k] == "" {
				t.Errorf("%s: no %s", f, k)
			}
		}
	}
	runNode(t, `
function esc(s) { return String(s == null ? "" : s).replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;").replace(/"/g, "&quot;").replace(/'/g, "&#39;"); }
function enc(s) { return encodeURIComponent(s); }
function T(k) { return k; }
function ic(n) { return "<i:" + n + ">"; }
function pauseKind(t) { return t.pause_kind; }
function pauseWhy() { return "why"; }
function pauseClass(c) { return c; }
`+src[i:j]+`
var bad = [];
function ok(c, m) { if (!c) bad.push(m); }
var wf = pauseNotice({ id: "t1", status: "paused", pause_kind: "skill", workflow: { id: "wf_a b", name: "Flow" } });
ok(wf.indexOf(">pz.note_skill_wf<") > 0 && wf.indexOf('href="#/workflows/wf_a%20b"') > 0 && wf.indexOf(">pz.edit_wf<") > 0 && wf.indexOf("pz-edit") < 0, "workflow task: " + wf);
var sk = pauseNotice({ id: "t2", status: "paused", pause_kind: "skill" });
ok(sk.indexOf(">pz.note_skill<") > 0 && sk.indexOf('id="pz-edit"') > 0 && sk.indexOf("#/workflows/") < 0, "skill task: " + sk);
var gone = pauseNotice({ id: "t3", status: "paused", pause_kind: "skill", workflow: { name: "" } });
ok(gone.indexOf('id="pz-edit"') > 0, "workflow without id: " + gone);
var br = pauseNotice({ id: "t4", status: "paused", pause_kind: "breaker", pause_detail: "network", workflow: { id: "wf_a" } });
ok(br.indexOf("#/workflows/") < 0 && br.indexOf("status=failed") > 0, "breaker unchanged: " + br);
if (bad.length) { console.error(bad.join("\n")); process.exitCode = 1; }
`, nil)
}
