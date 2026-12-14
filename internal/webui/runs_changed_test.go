package webui

import (
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

// The runs page's "Changed" filter lists the succeeded task runs whose answer was not
// the same as the task's previous one (first answers included); its chip carries the count
// for the same task / search / range, and the export takes the filter too. The list and the
// count read idx_runs_changed, not every succeeded row with its answer.
func TestRunsChangedFilter(t *testing.T) {
	c := login(t)
	db := c.s.deps.DB
	for _, id := range []string{"tsk_a", "tsk_b"} {
		if _, err := db.Exec(`INSERT INTO tasks(id,name,created_at,updated_at) VALUES(?,?,'now','now')`, id, "Watch "+id); err != nil {
			t.Fatal(err)
		}
	}
	today := time.Now().In(c.s.loc())
	day := func(d int) string { return today.AddDate(0, 0, d).UTC().Format(time.RFC3339) }
	ins := func(id string, task any, status, answer, same, created string) {
		t.Helper()
		if _, err := db.Exec(`INSERT INTO runs(id,task_id,status,trigger_kind,prompt,created_at,finished_at,result_text,answer_same_as) VALUES(?,?,?,'schedule','check',?,?,?,?)`,
			id, task, status, created, created, answer, same); err != nil {
			t.Fatal(err)
		}
	}
	ins("r01", "tsk_a", "succeeded", "v1", "", day(-3))    // first answer: new
	ins("r02", "tsk_a", "succeeded", "v1", "r01", day(-2)) // same: not new
	ins("r03", "tsk_a", "failed", "", "", day(-2))         // failed
	ins("r04", "tsk_a", "succeeded", "v2", "", day(0))     // changed: new
	ins("r05", "tsk_b", "succeeded", "w1", "", day(0))     // first answer of b: new
	ins("r06", "tsk_b", "succeeded", "", "", day(0))       // no answer
	ins("r07", nil, "succeeded", "quick", "", day(0))      // quick run, no task
	ins("r08", "tsk_b", "canceled", "partial", "", day(0)) // stopped
	ins("r09", "tsk_b", "succeeded", "w1", "r05", day(0))  // same
	ids := func(q string) string {
		t.Helper()
		rr := c.do(http.MethodGet, "/api/runs?"+q, "", nil)
		var list []struct {
			ID string `json:"id"`
		}
		if rr.Code != 200 || json.Unmarshal(rr.Body.Bytes(), &list) != nil {
			t.Fatalf("%s: %d %s", q, rr.Code, rr.Body.String())
		}
		var out []string
		for _, r := range list {
			out = append(out, r.ID)
		}
		return strings.Join(out, ",")
	}
	counts := func(q string) map[string]int {
		t.Helper()
		rr := c.do(http.MethodGet, "/api/runs/counts?"+q, "", nil)
		var m map[string]int
		if rr.Code != 200 || json.Unmarshal(rr.Body.Bytes(), &m) != nil {
			t.Fatalf("counts %s: %d %s", q, rr.Code, rr.Body.String())
		}
		return m
	}
	for _, tc := range []struct {
		q, want string
		n       int
	}{
		{"status=changed", "r05,r04,r01", 3},
		{"status=changed&sort=old", "r01,r04,r05", 3},
		{"status=changed&task_id=tsk_a", "r04,r01", 2},
		{"status=changed&range=today", "r05,r04", 2},
		{"status=changed&q=" + url.QueryEscape("Watch tsk_b"), "r05", 1},
		{"status=changed&sort=duration", "r05,r04,r01", 3},
	} {
		if got := ids(tc.q); got != tc.want {
			t.Errorf("%s: got %s, want %s", tc.q, got, tc.want)
		}
		cq := strings.ReplaceAll(strings.ReplaceAll(strings.ReplaceAll(tc.q, "status=changed", ""), "&sort=old", ""), "&sort=duration", "")
		if m := counts(strings.TrimPrefix(cq, "&")); m["changed"] != tc.n {
			t.Errorf("counts %s: changed %d, want %d (%v)", cq, m["changed"], tc.n, m)
		}
	}
	// paging with the keyset cursor stays inside the filter
	if got := ids("status=changed&limit=2&before=r04"); got != "r01" {
		t.Errorf("cursor page: %s", got)
	}
	// the other chips are unchanged
	if m := counts(""); m["all"] != 9 || m["succeeded"] != 7 || m["failed"] != 1 || m["stopped"] != 1 {
		t.Errorf("counts: %v", m)
	}
	// the export takes the filter
	rr := c.do(http.MethodGet, "/api/runs/export?format=jsonl&status=changed", "", nil)
	if rr.Code != 200 {
		t.Fatalf("export %d %s", rr.Code, rr.Body.String())
	}
	var got []string
	for _, line := range strings.Split(strings.TrimSpace(rr.Body.String()), "\n") {
		var r struct {
			ID string `json:"id"`
		}
		if json.Unmarshal([]byte(line), &r) != nil {
			t.Fatalf("export line %q", line)
		}
		got = append(got, r.ID)
	}
	if strings.Join(got, ",") != "r05,r04,r01" {
		t.Errorf("export: %v", got)
	}
	// the filter and its count read the partial index, never the runs rows with answers
	q, _ := url.ParseQuery("status=changed")
	where, args, err := runsFilter(q, true, c.s.loc(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	inner := "SELECT r.rowid FROM " + runsFrom(q) + where + " ORDER BY " + c.s.runsOrder("") + " LIMIT 50"
	if p := planOf(t, c, inner, args...); !strings.Contains(p, "idx_runs_changed") || strings.Contains(p, "TEMP B-TREE") {
		t.Errorf("list plan: %s", p)
	}
	where, args, _ = runsFilter(url.Values{"task_id": {"tsk_a"}}, false, c.s.loc(), time.Now())
	if p := planOf(t, c, "SELECT COUNT(1) FROM runs r INDEXED BY idx_runs_changed "+where+runChangedTerms, args...); !strings.Contains(p, "USING INDEX idx_runs_changed") || strings.Contains(p, "idx_runs_status") {
		t.Errorf("count plan: %s", p)
	}
}

// The chip sits with the status chips, between "Succeeded" and "Failed", with its tooltip
// in both languages.
func TestRunsChangedChip(t *testing.T) {
	src := strings.ReplaceAll(appJSSource(t), "\r\n", "\n")
	if !strings.Contains(src, `["succeeded", "st.succeeded", "succeeded"], ["changed", "runs.f_changed", "changed", "runs.f_changed_tip"], ["failed"`) {
		t.Fatal("runs filters lack the Changed chip")
	}
	for _, f := range []string{"static/i18n/zh-CN.json", "static/i18n/en.json"} {
		raw, _ := os.ReadFile(f)
		var m map[string]string
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		if m["runs.f_changed"] == "" || !strings.Contains(m["runs.f_changed_tip"], "✓") {
			t.Errorf("%s: %q %q", f, m["runs.f_changed"], m["runs.f_changed_tip"])
		}
	}
}
