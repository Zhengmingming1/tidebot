package webui

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/Zhengmingming1/tidebot/internal/workflow"
)

// The run lists (workflow page history, a task's workflow executions) carry answer_same
// too, from one joined query, so each row can show the check mark; a deleted earlier run
// and a changed answer leave the row unmarked.
func TestWorkflowRunListAnswerSame(t *testing.T) {
	c := login(t)
	c.s.deps.Workflows = workflow.New(c.s.deps.DB, nil)
	if _, err := c.s.deps.DB.Exec(`INSERT INTO workflows(id,name,version,created_at,updated_at) VALUES('wf_x','W',1,'2026-12-12T20:00:00Z','2026-12-12T20:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	ins := func(id, same, created, finished string) {
		t.Helper()
		if _, err := c.s.deps.DB.Exec(`INSERT INTO workflow_runs(id,workflow_id,workflow_version,status,input,provider,snapshot_json,error,created_at,started_at,finished_at,task_id,answer_same_as) VALUES(?,'wf_x',1,'succeeded','','kimi-coding','{"name":"W","nodes":[]}','',?,?,?,'tsk_x',?)`,
			id, created, created, finished, same); err != nil {
			t.Fatal(err)
		}
	}
	ins("wfr_a", "", "2026-12-12T20:00:00.000000000Z", "2026-12-12T20:00:09.000000000Z")
	ins("wfr_b", "wfr_a", "2026-12-12T21:00:00.000000000Z", "2026-12-12T21:00:09.000000000Z")
	ins("wfr_c", "wfr_gone", "2026-12-12T22:00:00.000000000Z", "2026-12-12T22:00:09.000000000Z")
	ins("wfr_d", "", "2026-12-12T23:00:00.000000000Z", "2026-12-12T23:00:09.000000000Z")
	check := func(path string) {
		t.Helper()
		rr := c.do(http.MethodGet, path, "", nil)
		if rr.Code != 200 {
			t.Fatalf("%s: %d %s", path, rr.Code, rr.Body.String())
		}
		var list []map[string]any
		if err := json.Unmarshal(rr.Body.Bytes(), &list); err != nil {
			t.Fatal(err)
		}
		got := map[string]any{}
		for _, r := range list {
			got[r["id"].(string)] = r["answer_same"]
		}
		if len(got) != 4 {
			t.Fatalf("%s: %d runs", path, len(got))
		}
		same, _ := got["wfr_b"].(map[string]any)
		if same == nil || same["run_id"] != "wfr_a" || same["at"] != "2026-12-12T20:00:09.000000000Z" {
			t.Fatalf("%s wfr_b answer_same: %v", path, got["wfr_b"])
		}
		for _, id := range []string{"wfr_a", "wfr_c", "wfr_d"} {
			if got[id] != nil {
				t.Fatalf("%s %s answer_same: %v", path, id, got[id])
			}
		}
	}
	check("/api/workflow-runs?workflow_id=wf_x")
	runs, err := c.s.deps.Workflows.ListRunsByTask(t.Context(), "tsk_x", 10)
	if err != nil || len(runs) != 4 || runs[2].AnswerSameAs != "wfr_a" || runs[2].AnswerSameAt != "2026-12-12T20:00:09.000000000Z" {
		t.Fatalf("by task: %v %+v", err, runs)
	}
	// the internal fields never reach JSON under their own names
	if b, _ := json.Marshal(runs[2]); strings.Contains(string(b), "AnswerSame") {
		t.Fatalf("leaked: %s", b)
	}
}

// The check mark renders in all three lists (escaped, safe ids only), as a tooltip-only
// mark rather than a link, since the rows already open the run.
func TestWorkflowRunListSameMark(t *testing.T) {
	js := appJS(t)
	mark := strings.Index(js, "\n  function wfSameMark(r) {")
	markEnd := strings.Index(js, "\n  function wfAnswerView(r) {")
	mini := strings.Index(js, "\n  function wfRunName(r) {")
	miniEnd := strings.Index(js, "\n  function taskTab(")
	if mark < 0 || markEnd < mark || mini < 0 || miniEnd < mini {
		t.Fatal("list functions not found")
	}
	if !strings.Contains(js, "wfStatus(x.status)+wfSameMark(x)+'</li>'") {
		t.Fatal("workflow page history has no check mark")
	}
	runNode(t, `
function esc(s) { return String(s).replace(/&/g, "&amp;").replace(/"/g, "&quot;").replace(/</g, "&lt;"); }
function enc(s) { return encodeURIComponent(s); }
function T(k, p) { return k + (p ? JSON.stringify(p) : ""); }
function ic(n) { return "<svg " + n + ">"; } function fmtTime(s) { return "@" + s; } function when(s) { return s; }
function wfStatus(s) { return "[" + s + "]"; } function wfRunDuration() { return "1s"; } function emptyState() { return "empty"; }
function iconHue() { return 1; } function wfRunDot() { return ""; }
eval(MARK); eval(MINI);
var bad = [];
var m = wfSameMark({ answer_same: { run_id: "wfr_a", at: "t1" } });
if (m.indexOf("wf-same-mark") < 0 || m.indexOf("<svg check>") < 0 || m.indexOf("wf.ans_same_list_tip") < 0 || m.indexOf("@t1") < 0 || m.indexOf('aria-label="rd.ans_same"') < 0) bad.push("mark: " + m);
if (m.indexOf("<a") >= 0) bad.push("mark is a link inside a clickable row: " + m);
if (wfSameMark({ answer_same: { run_id: 'x"><img', at: "t" } }) !== "") bad.push("unsafe id rendered");
if (wfSameMark({}) !== "" || wfSameMark({ answer_same: null }) !== "") bad.push("mark without answer_same");
var runs = [{ id: "r1", status: "succeeded", workflow_version: 1, created_at: "c", answer_same: { run_id: "r0", at: "t0" } }, { id: "r2", status: "failed", workflow_version: 1, created_at: "c" }];
[["mini", taskWfMini(runs)], ["table", taskWfTable(runs)]].forEach(function (p) {
  var n = p[1].split("wf-same-mark").length - 1;
  if (n !== 1) bad.push(p[0] + ": " + n + " marks");
  if (p[1].indexOf('<span class="wf-status-cell">[succeeded]<span class="wf-same-mark"') < 0) bad.push(p[0] + ": mark not beside status: " + p[1]);
});
if (bad.length) { console.error(bad.join("\n")); process.exitCode = 1; }
`, map[string]string{"MARK": js[mark:markEnd], "MINI": js[mini:miniEnd]})
}
