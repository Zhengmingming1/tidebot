package webui

import (
	"net/http"
	"strings"
	"testing"

	"github.com/Zhengmingming1/tidebot/internal/workflow"
)

// A finished workflow execution carries its final answer (its ends' output) and, for a
// task's run, the earlier answer it is compared with; /answer-diff diffs the two, as a
// skill task's run page does. Before, the page had neither: no answer card, no compare.
func TestWorkflowRunAnswerDiffAPI(t *testing.T) {
	c := login(t)
	c.s.deps.Workflows = workflow.New(c.s.deps.DB, nil)
	db := c.s.deps.DB
	if _, err := db.Exec(`INSERT INTO workflows(id,name,version,created_at,updated_at) VALUES('wf_x','W',1,'2026-12-12T20:00:00Z','2026-12-12T20:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	snap := `{"name":"W","nodes":[{"id":"a","kind":"skill"},{"id":"b","kind":"skill","needs":[{"node_id":"a"}]}]}`
	ins := func(id, status, task, hour, out string) {
		t.Helper()
		at := "2026-12-12T" + hour + ":00:00.000000000Z"
		fin := ""
		if status != "running" {
			fin = "2026-12-12T" + hour + ":00:09.000000000Z"
		}
		if _, err := db.Exec(`INSERT INTO workflow_runs(id,workflow_id,workflow_version,status,input,provider,snapshot_json,error,created_at,started_at,finished_at,task_id) VALUES(?,'wf_x',1,?,'','kimi-coding',?,'',?,?,?,?)`,
			id, status, snap, at, at, fin, task); err != nil {
			t.Fatal(err)
		}
		st := "succeeded"
		if status == "running" {
			st = "running"
		}
		for _, n := range [][2]string{{"a", "draft " + id}, {"b", out}} {
			if _, err := db.Exec(`INSERT INTO workflow_run_nodes(workflow_run_id,node_id,status,output) VALUES(?,?,?,?)`, id, n[0], st, n[1]); err != nil {
				t.Fatal(err)
			}
		}
	}
	ins("wfr_1", "succeeded", "tsk_x", "20", "BTC 63\nETH 3\n")
	ins("wfr_2", "succeeded", "tsk_x", "21", "BTC 66\nETH 3\n")
	ins("wfr_h", "succeeded", "", "22", "by hand")
	ins("wfr_r", "running", "tsk_x", "23", "partial")

	_, b := c.json(http.MethodGet, "/api/workflow-runs/wfr_2", nil)
	if b["result"] != "BTC 66\nETH 3" {
		t.Fatalf("result %q", b["result"])
	}
	if p, _ := b["answer_prev"].(map[string]any); p == nil || p["run_id"] != "wfr_1" || p["at"] != "2026-12-12T20:00:09.000000000Z" {
		t.Fatalf("answer_prev %v", b["answer_prev"])
	}
	for id, want := range map[string]string{"wfr_1": "BTC 63\nETH 3", "wfr_h": "by hand", "wfr_r": ""} {
		_, out := c.json(http.MethodGet, "/api/workflow-runs/"+id, nil)
		if got, _ := out["result"].(string); got != want || out["answer_prev"] != nil {
			t.Fatalf("%s: result %q answer_prev %v", id, got, out["answer_prev"])
		}
	}

	_, d := c.json(http.MethodGet, "/api/workflow-runs/wfr_2/answer-diff", nil)
	if p, _ := d["prev"].(map[string]any); p == nil || p["run_id"] != "wfr_1" || d["added"] != 1.0 || d["removed"] != 1.0 || d["same"] != false {
		t.Fatalf("diff %v", d)
	}
	lines, _ := d["lines"].([]any)
	if len(lines) != 3 || lines[0].(map[string]any)["op"] != "-" || lines[1].(map[string]any)["text"] != "BTC 66" {
		t.Fatalf("lines %v", lines)
	}
	for _, id := range []string{"wfr_1", "wfr_h"} { // nothing earlier; not a task's run
		if _, d := c.json(http.MethodGet, "/api/workflow-runs/"+id+"/answer-diff", nil); d["prev"] != nil || len(d["lines"].([]any)) != 0 {
			t.Fatalf("%s diff %v", id, d)
		}
	}
	if rec := c.do(http.MethodGet, "/api/workflow-runs/nope/answer-diff", "", nil); rec.Code != 404 {
		t.Fatalf("missing run: %d", rec.Code)
	}
	if rec := c.do(http.MethodPost, "/api/workflow-runs/wfr_2/answer-diff", "", nil); rec.Code == 200 {
		t.Fatal("POST answer-diff accepted")
	}
}

// The execution page shows the answer card only once there is an answer, and compares
// through the workflow endpoint, linking the earlier execution (not a skill run).
func TestWorkflowRunAnswerCardPage(t *testing.T) {
	js := appJS(t)
	view := strings.Index(js, "\n  function wfAnswerView(r) {")
	viewEnd := strings.Index(js, "\n  function wfLevels(nodes) {")
	if view < 0 || viewEnd < view {
		t.Fatal("wfAnswerView not found")
	}
	src := appJSSource(t)
	for _, want := range []string{
		`api((r._wf ? "/api/workflow-runs/" : "/api/runs/") + enc(r.id) + "/answer-diff")`,
		`'<a href="' + (r._wf ? "#/workflow-runs/" : "#/runs/") + enc(d.prev.run_id)`,
		`+'</section>'+runAnswerHtml(wfAnswerView(r),ansMode(wfAnswerView(r)))+'<div class="wf-execution">'`,
		`var ansCard=$('#rd-ans',page());if(ansCard)bindRunAnswer(ansCard,wfAnswerView(r));`,
	} {
		if !strings.Contains(src, want) {
			t.Fatalf("app.js lacks %s", want)
		}
	}
	runNode(t, `
eval(VIEW);
var bad = [];
var r = { id: "wr2", result: "x", answer_prev: { run_id: "wr1", at: "t" }, answer_same: { run_id: "wr1" }, status: "succeeded" };
var v = wfAnswerView(r);
if (v !== wfAnswerView(r)) bad.push("view not kept");
if (!v._wf || v.id !== "wr2" || v.result !== "x" || v.answer_prev.run_id !== "wr1" || v.answer_same) bad.push("view " + JSON.stringify(v));
if (JSON.stringify(r).indexOf("_ans") >= 0) bad.push("view changes the poll signature");
if (wfAnswerView({ id: "wr3", status: "running" }).result !== "") bad.push("running run has a result");
if (bad.length) { console.error(bad.join("\n")); process.exitCode = 1; }
`, map[string]string{"VIEW": js[view:viewEnd]})
}
