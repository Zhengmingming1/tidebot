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

// The workflow library and a single workflow list the skill steps whose skill (or pinned
// version) no longer exists — the bindings a run's Prepare would fail to resolve — so a
// card says "Skill missing" before Run is clicked or a scheduled task pauses (before: no
// mark anywhere; the first sign was a refused run or a paused task). Computed on every
// read, never stored; condition steps and workflows whose skills are all there carry none.
func TestWorkflowListSkillMissing(t *testing.T) {
	c := login(t)
	ctx := context.Background()
	svc := workflow.New(c.s.deps.DB, func(context.Context, workflow.Node, string, string, func(string)) (string, error) {
		return "", nil
	})
	c.s.deps.Workflows = svc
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
	other, _ := mk("other")
	removed, _ := mk("removed")
	step := func(id string, bs ...tasksvc.SkillBinding) workflow.Node {
		return workflow.Node{ID: id, Name: "Step " + id, Kind: "skill", Prompt: "{{input}}", SkillBindings: bs}
	}
	follow := func(id string) tasksvc.SkillBinding { return tasksvc.SkillBinding{SkillID: id, Mode: "follow"} }
	pin := func(id, v string) tasksvc.SkillBinding {
		return tasksvc.SkillBinding{SkillID: id, Mode: "pinned", VersionID: v}
	}
	save := func(name string, nodes ...workflow.Node) string {
		t.Helper()
		w, err := svc.Save(ctx, "", 0, workflow.Definition{Name: name, Nodes: nodes})
		if err != nil {
			t.Fatalf("save %s: %v", name, err)
		}
		return w.ID
	}
	gate := workflow.Node{ID: "gate", Kind: "condition", Join: "all", Condition: &workflow.Condition{Source: "{{input}}", Operator: "contains", Value: "x"}}
	mixed := save("Mixed",
		step("ok", follow(kept)),
		step("pinned", pin(kept, keptVer)),
		step("lost", follow(removed)),
		step("aux", tasksvc.SkillBinding{SkillID: kept, Role: "primary", Mode: "follow"}, tasksvc.SkillBinding{SkillID: removed, Role: "auxiliary", Mode: "follow"}),
		step("lostver", pin(kept, "ver_nope")),
		step("nope", follow("skl_nope")),
		gate,
	)
	fine := save("Fine", step("a", follow(kept)), step("b", follow(other)))
	// what an extension uninstall does to the skills it shipped (capability.applySkillCleanup)
	for _, q := range []string{`DELETE FROM pointers WHERE entity_type='skill' AND entity_id=?`, `DELETE FROM skills WHERE id=?`} {
		if _, err := c.s.deps.DB.Exec(q, removed); err != nil {
			t.Fatal(err)
		}
	}
	want := map[string][]string{mixed: {"lost", "aux", "lostver", "nope"}, fine: nil}

	rr := c.do(http.MethodGet, "/api/workflows", "", nil)
	if rr.Code != 200 {
		t.Fatalf("list %d %s", rr.Code, rr.Body.String())
	}
	var list []map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	ids := func(v any) []string {
		var out []string
		for _, x := range asSlice(v) {
			out = append(out, x.(string))
		}
		return out
	}
	if len(list) != 2 {
		t.Fatalf("listed %d", len(list))
	}
	for _, w := range list {
		id := w["id"].(string)
		if _, has := w["skill_missing"]; want[id] == nil && has {
			t.Errorf("%s: unexpected skill_missing %v", w["name"], w["skill_missing"])
		}
		if got := ids(w["skill_missing"]); !reflect.DeepEqual(got, want[id]) {
			t.Errorf("list %s: skill_missing %v, want %v", w["name"], got, want[id])
		}
	}
	for id, wantIDs := range want {
		code, one := c.json(http.MethodGet, "/api/workflows/"+id, nil)
		if code != 200 {
			t.Fatalf("get %d", code)
		}
		if got := ids(one["skill_missing"]); !reflect.DeepEqual(got, wantIDs) {
			t.Errorf("GET %s: %v, want %v", one["name"], got, wantIDs)
		}
	}
	// never stored: the saved definition is unchanged
	w, err := svc.Get(ctx, mixed)
	if err != nil {
		t.Fatal(err)
	}
	if w.Version != 1 || len(w.Definition.Nodes) != 7 {
		t.Errorf("definition rewritten: v%d, %d nodes", w.Version, len(w.Definition.Nodes))
	}
}

func asSlice(v any) []any {
	s, _ := v.([]any)
	return s
}

// The card shows an escaped in-app pill linking to the editor (tooltip names the steps), the
// canvas draws a gone step with a dashed red frame and a red "Skill missing" line (a run's
// state wins), the editor recomputes it as bindings change and the Run dialog says so up front.
func TestWorkflowSkillGoneUI(t *testing.T) {
	src := liveSrc(t)
	for _, want := range []string{
		`<span class="grow"></span>'+wfSkillPill(w)+wfWsPill(w)+wfTasksPill(w)+`,
		`function canvas(refit){var scene=wfScene(def,selected,null,wfGone());`,
		`var first=wfScene(def,selected,null,wfGone()),`,
		`function(bs,source){n.skill_bindings=bs;n.skill_set_source=source;canvas();}`,
		`(saved&&saved.skill_missing)`,
		`if(bs.some(function(b){return !skillIds[b.skill_id];})||savedGone[n.id]===JSON.stringify(bs))g[n.id]=true;`,
		`((w.skill_missing||[]).length?'<p class="notice bad" id="wf-run-gone">'+esc(T('wf.run_skill_missing'))+'</p>':'')`,
	} {
		if !strings.Contains(src, want) {
			t.Errorf("missing wiring %q", want)
		}
	}
	// the run diagram passes no gone set: a finished run shows its own states
	if !strings.Contains(src, `var scene=wfScene(copy,'',states,null,waits);`) {
		t.Error("run diagram changed")
	}
	pill := regexpFunc(t, src, "  function wfSkillPill(w) {")
	if regexpNative.MatchString(pill) {
		t.Error("no native dialogs")
	}
	css, err := os.ReadFile("src/styles.css")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{".wf-node.skill-gone .wf-node-bg { stroke: var(--danger); stroke-dasharray: 6 4; }", ".wf-node-sub.wf-node-bad { fill: var(--danger);"} {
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
		for _, k := range []string{"wf.skill_gone", "wf.node_skill_gone", "wf.node_skill_gone_tip", "wf.run_skill_missing"} {
			if m[k] == "" {
				t.Errorf("%s: no %s", lang, k)
			}
		}
		if !strings.Contains(m["wf.skill_gone_tip"], "{l}") || !strings.Contains(m["wf.skill_gone_n"], "{n}") {
			t.Errorf("%s: wf.skill_gone_tip / _n lack placeholders", lang)
		}
	}

	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed; static checks only")
	}
	script := `function T(k, v) { return k + (v ? "[" + Object.keys(v).map(function (n) { return n + "=" + v[n]; }).join("|") + "]" : ""); }
function enc(v) { return encodeURIComponent(String(v)); }
function ic() { return ""; }
` + regexpFunc(t, src, "  function esc(v) {") + regexpFunc(t, src, "  function wfClip(text, units) {") + regexpFunc(t, src, "  function wfScene(def, selected, states, gone, waits) {") + pill + `
const assert = require('node:assert/strict');
const hostile = '"><img src=x onerror=attack()>';
const w = { id: 'wf/1', definition: { nodes: [{ id: 'a', name: hostile }, { id: 'b', name: 'Collect' }, { id: 'c' }] } };
assert.equal(wfSkillPill(Object.assign({}, w, { skill_missing: [] })), '');
assert.equal(wfSkillPill(w), '');
let one = wfSkillPill(Object.assign({}, w, { skill_missing: ['b'] }));
assert.ok(one.includes('class="pill bad sm wf-skill-pill"') && one.includes('href="#/workflows/wf%2F1"'), one);
assert.ok(one.includes('wf.skill_gone_tip[l=Collect]') && one.endsWith('>wf.skill_gone</a>'), one);
let two = wfSkillPill(Object.assign({}, w, { skill_missing: ['a', 'zz'] }));
assert.ok(two.includes('wf.skill_gone_n[n=2]'), two);
assert.ok(!two.includes('<img') && two.includes('&lt;img') && two.includes('\nzz'), two);
const def = { nodes: [{ id: 'a', name: 'A', kind: 'skill', needs: [], position: { x: 1, y: 2 } }, { id: 'b', name: 'B', kind: 'skill', needs: [], position: { x: 300, y: 2 } }] };
const plain = wfScene(def, '', null).html;
assert.ok(!plain.includes('skill-gone') && !plain.includes('wf-node-bad'), plain);
assert.equal(wfScene(def, '', null, {}).html, plain, 'no gone steps: same drawing');
const marked = wfScene(def, 'b', null, { b: true }).html;
const gB = marked.slice(marked.indexOf('data-node="b"') - 60);
assert.ok(marked.includes('class="wf-node selected skill-gone "'), marked);
assert.ok(gB.includes('aria-label="B · wf.node_skill_gone"') && gB.includes('data-tip="wf.node_skill_gone_tip"'), gB);
assert.ok(gB.includes('class="wf-node-sub wf-node-bad">wf.node_skill_gone</text>'), gB);
assert.equal((marked.match(/skill-gone/g) || []).length, 1, 'only b is marked');
const ran = wfScene(def, '', { b: 'failed' }, { b: true }).html;
assert.ok(!ran.includes('skill-gone') && ran.includes('wf.status_failed'), 'a run state wins');
const long = { nodes: [{ id: 'step_with_a_really_long_identifier_here', name: 'A name that is far too long for the box', kind: 'skill', needs: [], position: { x: 1, y: 2 } }] };
const lt = wfScene(long, '', null, { step_with_a_really_long_identifier_here: true }).html;
assert.ok(/data-tip="A name that is far too long for the box · step_with_a_really_long_identifier_here\nwf.node_skill_gone_tip"/.test(lt), lt);
`
	if out, err := exec.Command(node, "-e", script).CombinedOutput(); err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
}
