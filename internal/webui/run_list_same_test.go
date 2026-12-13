package webui

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// The single-skill run lists (runs page, a task's runs, the home page's recent runs) carry
// answer_same from the same query that reads the rows, like the workflow run lists: the run
// that repeated the previous answer is marked, a changed answer or a deleted earlier run is
// not. The run page reads the same field.
func TestRunListAnswerSame(t *testing.T) {
	c := login(t)
	ins := func(id, same, created, finished string) {
		t.Helper()
		if _, err := c.s.deps.DB.Exec(`INSERT INTO runs(id,task_id,status,trigger_kind,prompt,created_at,started_at,finished_at,answer_same_as) VALUES(?,NULL,'succeeded','manual','p',?,?,?,?)`,
			id, created, created, finished, same); err != nil {
			t.Fatal(err)
		}
	}
	ins("run_a", "", "2026-12-12T20:00:00Z", "2026-12-12T20:00:09Z")
	ins("run_b", "run_a", "2026-12-12T21:00:00Z", "2026-12-12T21:00:09Z")
	ins("run_c", "run_gone", "2026-12-12T22:00:00Z", "2026-12-12T22:00:09Z")
	ins("run_d", "", "2026-12-12T23:00:00Z", "2026-12-12T23:00:09Z")
	rr := c.do(http.MethodGet, "/api/runs", "", nil)
	var list []map[string]any
	if rr.Code != 200 || json.Unmarshal(rr.Body.Bytes(), &list) != nil {
		t.Fatalf("%d %s", rr.Code, rr.Body.String())
	}
	got := map[string]any{}
	for _, r := range list {
		got[r["id"].(string)] = r["answer_same"]
	}
	if len(got) != 4 {
		t.Fatalf("%d runs: %v", len(got), got)
	}
	if s, _ := got["run_b"].(map[string]any); s == nil || s["run_id"] != "run_a" || s["at"] != "2026-12-12T20:00:09Z" {
		t.Fatalf("run_b answer_same: %v", got["run_b"])
	}
	for _, id := range []string{"run_a", "run_c", "run_d"} {
		if got[id] != nil {
			t.Fatalf("%s answer_same: %v", id, got[id])
		}
	}
	// the run page: same field, same value
	rr = c.do(http.MethodGet, "/api/runs/run_b", "", nil)
	var one struct {
		AnswerSame *answerSameDTO `json:"answer_same"`
	}
	if rr.Code != 200 || json.Unmarshal(rr.Body.Bytes(), &one) != nil || one.AnswerSame == nil || one.AnswerSame.RunID != "run_a" || one.AnswerSame.At != "2026-12-12T20:00:09Z" {
		t.Fatalf("detail: %d %s", rr.Code, rr.Body.String())
	}
	rr = c.do(http.MethodGet, "/api/runs/run_c", "", nil)
	if rr.Code != 200 || strings.Contains(rr.Body.String(), `"answer_same"`) {
		t.Fatalf("detail of a run whose earlier run is gone: %d %s", rr.Code, rr.Body.String())
	}
}

// The runs table and the task overview's recent runs show the same check mark as the
// workflow lists: beside the status pill in the table, after the version in the mini list;
// only on the run that repeated the answer.
func TestRunListSameMark(t *testing.T) {
	js := appJS(t)
	mark := strings.Index(js, "\n  function wfSameMark(r) {")
	markEnd := strings.Index(js, "\n  function wfAnswerView(r) {")
	cell := strings.Index(js, "\n  function runStatusCell(r) {")
	cellEnd := strings.Index(js, "\n  function runsTable(")
	if mark < 0 || markEnd < mark || cell < 0 || cellEnd < cell {
		t.Fatal("functions not found")
	}
	flat := strings.ReplaceAll(js, " ", "")
	if !strings.Contains(flat, `"<td>"+runStatusCell(r)+'</td>`) {
		t.Fatal("runs table does not use runStatusCell")
	}
	if !strings.Contains(flat, `"#"+esc(shortId(x.id)))+wfSameMark(x)+"</strong>`) {
		t.Fatal("task overview's recent runs have no check mark")
	}
	runNode(t, `
function esc(s) { return String(s).replace(/&/g, "&amp;").replace(/"/g, "&quot;").replace(/</g, "&lt;"); }
function enc(s) { return encodeURIComponent(s); }
function T(k, p) { return k + (p ? JSON.stringify(p) : ""); }
function ic(n) { return "<svg " + n + ">"; } function fmtTime(s) { return "@" + s; }
function statusPill(s) { return "[" + s + "]"; }
eval(MARK); eval(CELL);
var bad = [];
var a = runStatusCell({ status: "succeeded", answer_same: { run_id: "run_a", at: "t1" } });
if (a.indexOf('<span class="wf-status-cell">[succeeded]<span class="wf-same-mark"') !== 0 || a.indexOf("@t1") < 0) bad.push("marked: " + a);
if (runStatusCell({ status: "failed" }) !== "[failed]") bad.push("unmarked row changed: " + runStatusCell({ status: "failed" }));
if (runStatusCell({ status: "succeeded", answer_same: { run_id: '"><img', at: "t" } }) !== "[succeeded]") bad.push("unsafe id rendered");
if (bad.length) { console.error(bad.join("\n")); process.exitCode = 1; }
`, map[string]string{"MARK": js[mark:markEnd], "CELL": js[cell:cellEnd]})
}
