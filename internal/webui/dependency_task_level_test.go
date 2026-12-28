package webui

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// The dependency drawer's runtime block names the permission level of a prompt
// task ("task policy · run commands") and leaves other profiles as they were.
func TestDependencyTaskLevelInPage(t *testing.T) {
	js := appJS(t)
	start := strings.Index(js, "function depModeText(")
	if start < 0 {
		t.Fatal("depModeText() not found")
	}
	end := strings.Index(js[start:], "function dependencyCheck(")
	if end < 0 {
		t.Fatal("preflightHTML() not followed by dependencyCheck")
	}
	dict := map[string]map[string]string{}
	for _, lang := range []string{"zh-CN", "en"} {
		raw, err := os.ReadFile("static/i18n/" + lang + ".json")
		if err != nil {
			t.Fatal(err)
		}
		all := map[string]string{}
		if err := json.Unmarshal(raw, &all); err != nil {
			t.Fatal(err)
		}
		dict[lang] = all
	}
	zh, _ := json.Marshal(dict["zh-CN"])
	en, _ := json.Marshal(dict["en"])
	script := `
function esc(s) { return String(s == null ? "" : s).replace(/[&<>"']/g, function (c) { return { "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]; }); }
function depNotesText(i, s) { return s; }
function depText(i, s) { return s; }
function dependencyFindingHTML() { return ""; }
var state = { dict: {} };
function T(key) { var s = state.dict[key]; return s == null ? key : s; }
eval(SECTION);
var bad = [];
function dd(p) { var h = preflightHTML({ runtime_profile: p }); var i = h.indexOf("<dd>") + 4; return h.slice(i, h.indexOf("</dd>", i)); }
function eq(got, want) { if (got !== want) bad.push(JSON.stringify(got) + " != " + JSON.stringify(want)); }
state.dict = JSON.parse(ZH);
eq(dd({ mode: "task", task_level: "exec", workspace_kind: "task_scratch" }), "定时任务策略 · 可执行命令");
eq(dd({ mode: "task", task_level: "read", workspace_kind: "task_scratch" }), "定时任务策略 · 只读");
eq(dd({ mode: "task", task_level: "edit", workspace_kind: "task_scratch" }), "定时任务策略 · 可修改");
eq(dd({ mode: "task", workspace_kind: "task_scratch" }), "定时任务策略");
eq(dd({ mode: "task", task_level: "<b>", workspace_kind: "task_scratch" }), "定时任务策略");
eq(dd({ mode: "exec", task_level: "read", workspace_kind: "scratch" }), state.dict["dep.mode_exec"]);
eq(dd({ mode: "read", workspace_kind: "scratch" }), state.dict["dep.mode_read"]);
state.dict = JSON.parse(EN);
eq(dd({ mode: "task", task_level: "exec", workspace_kind: "task_scratch" }), "Task policy · Run commands");
eq(dd({ mode: "task", task_level: "edit", workspace_kind: "task_scratch" }), "Task policy · Can edit");
if (bad.length) { console.error(bad.join(" | ")); process.exitCode = 1; }
`
	runNode(t, script, map[string]string{"SECTION": js[start : start+end], "ZH": string(zh), "EN": string(en)})
}
