package webui

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/workflow"
)

// A queued run that waits without a place in line (a parallel workflow node
// waiting for its sibling's daily budget hold) carries queue_wait, on the run
// detail, the run lists, the dashboard and the workflow execution's step.
func TestQueuedRunWaitingForBudgetReason(t *testing.T) {
	c := login(t)
	now := time.Now()
	seedRun(t, c, "run_b", "sibling wait", "succeeded", 0, now)
	seedRun(t, c, "run_q", "slot wait", "succeeded", 0, now)
	if _, err := c.s.deps.DB.Exec(`UPDATE runs SET status='queued', started_at=NULL, finished_at=NULL WHERE id IN ('run_b','run_q')`); err != nil {
		t.Fatal(err)
	}
	c.s.deps.QueueWait = func(id string) string {
		if id == "run_b" {
			return "budget"
		}
		return ""
	}
	c.s.deps.QueuePos = func(id string) int {
		if id == "run_q" {
			return 1
		}
		return 0
	}

	if code, out := c.json(http.MethodGet, "/api/runs/run_b", nil); code != 200 || out["queue_wait"] != "budget" || out["queue_pos"] != nil {
		t.Fatalf("detail %d queue_wait=%v queue_pos=%v", code, out["queue_wait"], out["queue_pos"])
	}
	if _, out := c.json(http.MethodGet, "/api/runs/run_q", nil); out["queue_wait"] != nil || out["queue_pos"] != float64(1) {
		t.Fatalf("slot wait: queue_wait=%v queue_pos=%v", out["queue_wait"], out["queue_pos"])
	}
	for _, r := range listRuns(t, c, "status=running") {
		want := any(nil)
		if r["id"] == "run_b" {
			want = "budget"
		}
		if r["queue_wait"] != want {
			t.Errorf("list %v: queue_wait=%v, want %v", r["id"], r["queue_wait"], want)
		}
	}
	if _, out := c.json(http.MethodGet, "/api/dashboard", nil); out != nil {
		found := false
		for _, x := range out["running"].([]any) {
			m := x.(map[string]any)
			if m["id"] == "run_b" && m["queue_wait"] == "budget" {
				found = true
			}
		}
		if !found {
			t.Errorf("dashboard does not carry queue_wait for run_b: %v", out["running"])
		}
	}

	db := c.s.deps.DB
	c.s.deps.Workflows = workflow.New(db, nil)
	if _, err := db.Exec(`INSERT INTO workflows(id,name,version,created_at,updated_at) VALUES('wf_b','B',1,'2026-12-25T20:00:00Z','2026-12-25T20:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	snap := `{"name":"B","nodes":[{"id":"a","kind":"skill"},{"id":"b","kind":"skill"}]}`
	if _, err := db.Exec(`INSERT INTO workflow_runs(id,workflow_id,workflow_version,status,input,provider,snapshot_json,created_at,started_at) VALUES('wfr_b','wf_b',1,'running','','kimi-coding',?,'2026-12-25T20:00:00Z','2026-12-25T20:00:00Z')`, snap); err != nil {
		t.Fatal(err)
	}
	for _, n := range [][3]string{{"a", "running", "run_q"}, {"b", "running", "run_b"}} {
		if _, err := db.Exec(`INSERT INTO workflow_run_nodes(workflow_run_id,node_id,status,child_run_id) VALUES('wfr_b',?,?,?)`, n[0], n[1], n[2]); err != nil {
			t.Fatal(err)
		}
	}
	code, out := c.json(http.MethodGet, "/api/workflow-runs/wfr_b", nil)
	if code != 200 {
		t.Fatalf("workflow run %d %v", code, out)
	}
	for _, x := range out["nodes"].([]any) {
		n := x.(map[string]any)
		switch n["node_id"] {
		case "b":
			if n["status"] != "queued" || n["queue_wait"] != "budget" {
				t.Errorf("node b: status=%v queue_wait=%v", n["status"], n["queue_wait"])
			}
		case "a":
			if n["queue_wait"] != nil {
				t.Errorf("node a: queue_wait=%v", n["queue_wait"])
			}
		}
	}

	js := strings.ReplaceAll(appJSSource(t), "\r\n", "\n")
	for _, want := range []string{
		`statusPill(r.status, r.queue_pos, r.error, r.queue_wait)`,
		`x.queue_wait === "budget" ? T("st.wait_budget")`,
		`wfStatus(n.status,n.queue_wait)`,
		`T("st.wait_budget_tip")`,
	} {
		if !strings.Contains(js, want) {
			t.Errorf("app.js missing %s", want)
		}
	}
}
