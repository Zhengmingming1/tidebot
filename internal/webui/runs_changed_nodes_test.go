package webui

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

// A workflow task's node runs carry the task id but are never compared (the task's answer is
// its workflow run's), and neither are the amendment structurer's runs. The runs page's
// "Changed" filter, its count and the export's answer column used to list every succeeded
// node run as changed, and a node run's page offered "compare with last time" against
// another node's answer. Dry runs (a copy of the work folder, maybe an edit not adopted yet)
// were listed as changed too.
func TestRunsChangedSkipsNodeRuns(t *testing.T) {
	c := login(t)
	db := c.s.deps.DB
	for _, id := range []string{"tsk_s", "tsk_w"} {
		if _, err := db.Exec(`INSERT INTO tasks(id,name,created_at,updated_at) VALUES(?,?,'now','now')`, id, "Watch "+id); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now().UTC()
	at := func(m int) string { return now.Add(time.Duration(m) * time.Minute).Format(time.RFC3339) }
	ins := func(id, task, kind, answer, same, created string) {
		t.Helper()
		if _, err := db.Exec(`INSERT INTO runs(id,task_id,status,trigger_kind,prompt,created_at,finished_at,result_text,answer_same_as) VALUES(?,?,'succeeded',?,'check',?,?,?,?)`,
			id, task, kind, created, created, answer, same); err != nil {
			t.Fatal(err)
		}
	}
	ins("r01", "tsk_s", "cron", "v1", "", at(-9))    // first answer: changed
	ins("r02", "tsk_s", "cron", "v1", "r01", at(-8)) // same
	ins("a01", "tsk_s", "amend_structure", "{}", "", at(-7))
	ins("d01", "tsk_s", "dry_run", "v2 from an edit not adopted", "", at(-3)) // a dry run in a copy: not an answer
	for i, m := range []int{-6, -5, -4} {                                     // three executions of a two-step workflow, same outputs
		ins("n"+string(rune('a'+i))+"1", "tsk_w", "workflow", "fetched", "", at(m))
		ins("n"+string(rune('a'+i))+"2", "tsk_w", "workflow", "summary", "", at(m))
	}

	rr := c.do(http.MethodGet, "/api/runs?status=changed", "", nil)
	var list []struct {
		ID string `json:"id"`
	}
	if rr.Code != 200 || json.Unmarshal(rr.Body.Bytes(), &list) != nil {
		t.Fatalf("list: %d %s", rr.Code, rr.Body.String())
	}
	if len(list) != 1 || list[0].ID != "r01" {
		t.Errorf("changed list: %+v (want only r01; node / structurer / dry runs are not answers)", list)
	}
	for _, q := range []string{"", "task_id=tsk_w"} {
		rr = c.do(http.MethodGet, "/api/runs/counts?"+q, "", nil)
		var m map[string]int
		if rr.Code != 200 || json.Unmarshal(rr.Body.Bytes(), &m) != nil {
			t.Fatalf("counts: %d %s", rr.Code, rr.Body.String())
		}
		want := map[string]int{"": 1, "task_id=tsk_w": 0}[q]
		if m["changed"] != want {
			t.Errorf("counts %q: changed %d, want %d", q, m["changed"], want)
		}
	}
	// export: node runs have no answer verdict
	rr = c.do(http.MethodGet, "/api/runs/export?format=jsonl", "", nil)
	if rr.Code != 200 {
		t.Fatalf("export: %d", rr.Code)
	}
	for _, line := range strings.Split(strings.TrimSpace(rr.Body.String()), "\n") {
		var r struct {
			ID     string `json:"id"`
			Answer string `json:"answer"`
		}
		if json.Unmarshal([]byte(line), &r) != nil {
			t.Fatalf("export line %q", line)
		}
		want := map[string]string{"r01": "changed", "r02": "same"}[r.ID]
		if r.Answer != want {
			t.Errorf("export %s: answer %q, want %q", r.ID, r.Answer, want)
		}
	}
	// a node run's page: nothing to compare with (before: the other node's answer)
	for _, id := range []string{"na2", "nb1", "d01"} {
		rr = c.do(http.MethodGet, "/api/runs/"+id, "", nil)
		if rr.Code != 200 || strings.Contains(rr.Body.String(), `"answer_prev"`) {
			t.Errorf("run %s: %d answer_prev shown: %s", id, rr.Code, rr.Body.String())
		}
		rr = c.do(http.MethodGet, "/api/runs/"+id+"/answer-diff", "", nil)
		if rr.Code != 200 || !strings.Contains(rr.Body.String(), `"prev":null`) {
			t.Errorf("answer-diff %s: %d %s", id, rr.Code, rr.Body.String())
		}
	}
	// the filter, its count and the export's id set still read only the partial index
	q, _ := url.ParseQuery("status=changed")
	where, args, err := runsFilter(q, true, c.s.loc(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if p := planOf(t, c, "SELECT r.rowid FROM "+runsFrom(q)+where+" ORDER BY "+c.s.runsOrder("")+" LIMIT 50", args...); !strings.Contains(p, "idx_runs_changed") {
		t.Errorf("list plan: %s", p)
	}
	where, args, _ = runsFilter(url.Values{"task_id": {"tsk_w"}}, false, c.s.loc(), time.Now())
	if p := planOf(t, c, "SELECT COUNT(1) FROM runs r INDEXED BY idx_runs_changed "+where+runChangedTerms, args...); !strings.Contains(p, "USING COVERING INDEX idx_runs_changed") && !strings.Contains(p, "USING INDEX idx_runs_changed") {
		t.Errorf("count plan: %s", p)
	}
}
