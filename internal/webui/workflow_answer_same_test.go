package webui

import (
	"net/http"
	"strings"
	"testing"

	"github.com/Zhengmingming1/tidebot/internal/workflow"
)

// The execution page of a workflow task run says when the answer repeated the task's
// previous successful run (stored by the app when the run ended), linking that run.
func TestWorkflowRunAnswerSameAPI(t *testing.T) {
	c := login(t)
	c.s.deps.Workflows = workflow.New(c.s.deps.DB, nil)
	if _, err := c.s.deps.DB.Exec(`INSERT INTO workflows(id,name,version,created_at,updated_at) VALUES('wf_x','W',1,'2026-12-12T20:00:00Z','2026-12-12T20:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	ins := func(id, same, finished string) {
		t.Helper()
		if _, err := c.s.deps.DB.Exec(`INSERT INTO workflow_runs(id,workflow_id,workflow_version,status,input,provider,snapshot_json,error,created_at,started_at,finished_at,task_id,answer_same_as) VALUES(?,'wf_x',1,'succeeded','','kimi-coding','{"name":"W","nodes":[]}','',?,?,?,'tsk_x',?)`,
			id, "2026-12-12T20:00:00.000000000Z", "2026-12-12T20:00:01.000000000Z", finished, same); err != nil {
			t.Fatal(err)
		}
	}
	ins("wfr_a", "", "2026-12-12T20:00:09.000000000Z")
	ins("wfr_b", "wfr_a", "2026-12-12T21:00:09.000000000Z")
	ins("wfr_c", "wfr_gone", "2026-12-12T22:00:09.000000000Z")
	_, b := c.json(http.MethodGet, "/api/workflow-runs/wfr_b", nil)
	same, _ := b["answer_same"].(map[string]any)
	if same == nil || same["run_id"] != "wfr_a" || same["at"] != "2026-12-12T20:00:09.000000000Z" {
		t.Fatalf("answer_same: %v", b["answer_same"])
	}
	for _, id := range []string{"wfr_a", "wfr_c"} { // first run; the earlier run was deleted
		if _, out := c.json(http.MethodGet, "/api/workflow-runs/"+id, nil); out["answer_same"] != nil {
			t.Fatalf("%s answer_same: %v", id, out["answer_same"])
		}
	}
}

// The chip renders (escaped, safe ids only), and a run that finishes while the page
// watches gets one late look, since the comparison is stored just after the run ends.
func TestWorkflowRunAnswerSamePage(t *testing.T) {
	js := appJS(t)
	chip := strings.Index(js, "\n  function wfAnswerSame(r) {")
	chipEnd := strings.Index(js, "\n  function wfLevels(nodes) {")
	start := strings.Index(js, "\n  function wfRunKeep(box) {")
	end := strings.Index(js, "\n  function dependencyFindingHTML(")
	if chip < 0 || chipEnd < chip || start < 0 || end < start {
		t.Fatal("workflow run page functions not found")
	}
	runNode(t, `
var hash = "#/workflow-runs/wr1", location = { get hash() { return hash; } };
var window = { scrollY: 0, scrollTo: function () {} };
var pg = { scrollTop: 0 }, html = "", mounts = 0, pollFn = null, server = null, timers = [];
function page() { return pg; }
function mount(h) { mounts++; html = h; }
function $$() { return []; }
function $() { return { onclick: null }; }
function api() { return Promise.resolve(JSON.parse(JSON.stringify(server))); }
function livePoll(fn) { pollFn = fn; }
function stopPoll() { pollFn = null; }
function liveQuiet() { return true; }
function setTimeout(fn) { timers.push(fn); }
function enc(s) { return encodeURIComponent(s); } function esc(s) { return String(s).replace(/"/g, "&quot;").replace(/</g, "&lt;"); }
function T(k, p) { return k + (p ? JSON.stringify(p) : ""); }
function ic() { return ""; } function fmtTime(s) { return "@" + s; } function wfStatus(s) { return s; } function wfRunTask() { return ""; } function wfRunTrigger() { return ""; }
function errInfoText(i, e) { return e; } function wfDiagram() { return ""; } function fail() {}
function runAnswerHtml() { return ""; } function ansMode() { return "preview"; } function bindRunAnswer() {}
eval(CHIP); eval(SECTION);
var bad = [];
var c = wfAnswerSame({ answer_same: { run_id: "wfr_a", at: "t1" } });
if (c.indexOf('href="#/workflow-runs/wfr_a"') < 0 || c.indexOf("rd.ans_same") < 0 || c.indexOf("wf.ans_same_tip") < 0 || c.indexOf("@t1") < 0) bad.push("chip: " + c);
if (wfAnswerSame({ answer_same: { run_id: 'x"><img', at: "t" } }) !== "") bad.push("unsafe id rendered");
if (wfAnswerSame({}) !== "") bad.push("chip without answer_same");
function run(status, extra) { var r = { id: "wr1", workflow_id: "wf1", workflow_version: 1, status: status, created_at: "t", provider: "p", input: "", snapshot: { name: "W", nodes: [] }, nodes: [], task_id: "tsk_1" }; for (var k in extra) r[k] = extra[k]; return r; }
(async function () {
  server = run("running");
  await renderWorkflowRun("wr1");
  server = run("succeeded");
  await pollFn();
  if (timers.length !== 1) bad.push("no late look after finishing live: " + timers.length);
  server = run("succeeded", { answer_same: { run_id: "wfr_a", at: "t1" } });
  var m = mounts;
  timers.shift()(); await new Promise(function (r) { process.nextTick(r); }); await null;
  if (mounts !== m + 1 || html.indexOf("#/workflow-runs/wfr_a") < 0) bad.push("late answer_same not painted");
  if (timers.length) bad.push("looked again: " + timers.length);
  // opened after the run ended, or not a task run: no extra request
  server = run("succeeded");
  await renderWorkflowRun("wr1");
  server = run("running", { task_id: "" }); await renderWorkflowRun("wr1");
  server = run("succeeded", { task_id: "" }); await pollFn();
  if (timers.length) bad.push("late look without need: " + timers.length);
  if (bad.length) { console.error(bad.join("\n")); process.exitCode = 1; }
})();
`, map[string]string{"CHIP": js[chip:chipEnd], "SECTION": js[start:end]})
}
