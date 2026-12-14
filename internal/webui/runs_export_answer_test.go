package webui

import (
	"bufio"
	"encoding/csv"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

// The runs export carries the same "answer vs last time" the list shows: "same" for a run
// that repeated the task's previous answer (with that run's id in JSONL), "changed" for the
// ones the "Changed" filter lists, empty otherwise — under every filter, in both languages.
func TestRunsExportAnswer(t *testing.T) {
	c := login(t)
	db := c.s.deps.DB
	for _, id := range []string{"tsk_a", "tsk_b"} {
		if _, err := db.Exec(`INSERT INTO tasks(id,name,created_at,updated_at) VALUES(?,?,'now','now')`, id, "Watch "+id); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now().UTC()
	at := func(m int) string { return now.Add(time.Duration(m) * time.Minute).Format(time.RFC3339) }
	ins := func(id string, task any, status, answer, same, created string) {
		t.Helper()
		if _, err := db.Exec(`INSERT INTO runs(id,task_id,status,trigger_kind,prompt,created_at,finished_at,result_text,answer_same_as) VALUES(?,?,?,'cron','check',?,?,?,?)`,
			id, task, status, created, created, answer, same); err != nil {
			t.Fatal(err)
		}
	}
	ins("r01", "tsk_a", "succeeded", "v1", "", at(-9))     // first answer: changed
	ins("r02", "tsk_a", "succeeded", "v1", "r01", at(-8))  // same
	ins("r03", "tsk_a", "failed", "", "", at(-7))          // failed: n/a
	ins("r04", "tsk_a", "succeeded", "v2", "", at(-6))     // changed
	ins("r05", "tsk_b", "succeeded", "w1", "", at(-5))     // first answer of b: changed
	ins("r06", "tsk_b", "succeeded", "", "", at(-4))       // no answer: n/a
	ins("r07", nil, "succeeded", "quick", "", at(-3))      // quick run: n/a
	ins("r08", "tsk_b", "canceled", "partial", "", at(-2)) // stopped: n/a
	ins("r09", "tsk_b", "succeeded", "w1", "r05", at(-1))  // same

	csvCol := func(q string) map[string]string {
		t.Helper()
		rr := c.do(http.MethodGet, "/api/runs/export?"+q, "", nil)
		if rr.Code != 200 {
			t.Fatalf("%s: %d %s", q, rr.Code, rr.Body.String())
		}
		recs, err := csv.NewReader(strings.NewReader(strings.TrimPrefix(rr.Body.String(), "\xEF\xBB\xBF"))).ReadAll()
		if err != nil {
			t.Fatal(err)
		}
		head := map[bool]string{true: "回答", false: "Answer"}[strings.Contains(q, "lang=zh")]
		if recs[0][6] != head || recs[0][5] == head {
			t.Fatalf("%s: head %v", q, recs[0])
		}
		out := map[string]string{}
		for _, r := range recs[1:] {
			out[r[4]] = r[6]
		}
		return out
	}
	want := func(q string, got map[string]string, exp map[string]string) {
		t.Helper()
		if len(got) != len(exp) {
			t.Fatalf("%s: rows %v want %v", q, got, exp)
		}
		for id, v := range exp {
			if got[id] != v {
				t.Errorf("%s: %s = %q, want %q", q, id, got[id], v)
			}
		}
	}
	zhAll := map[string]string{"r01": "有变化", "r02": "与上次相同", "r03": "", "r04": "有变化", "r05": "有变化", "r06": "", "r07": "", "r08": "", "r09": "与上次相同"}
	want("zh", csvCol("lang=zh-CN"), zhAll)
	want("en succeeded", csvCol("lang=en&status=succeeded"), map[string]string{"r01": "Changed", "r02": "Same as last", "r04": "Changed", "r05": "Changed", "r06": "", "r07": "", "r09": "Same as last"})
	want("changed", csvCol("lang=zh&status=changed"), map[string]string{"r01": "有变化", "r04": "有变化", "r05": "有变化"})
	want("failed", csvCol("lang=zh&status=failed"), map[string]string{"r03": ""})
	want("task", csvCol("lang=zh&task_id=tsk_b"), map[string]string{"r05": "有变化", "r06": "", "r08": "", "r09": "与上次相同"})
	want("search", csvCol("lang=zh&q=Watch+tsk_a"), map[string]string{"r01": "有变化", "r02": "与上次相同", "r03": "", "r04": "有变化"})
	// a range of today holds all nine, unless the test straddles midnight
	if day := now.In(c.s.loc()).Format("2006-01-02"); now.Add(-9*time.Minute).In(c.s.loc()).Format("2006-01-02") == day {
		want("range", csvCol("lang=zh&from="+day+"&to="+day), zhAll)
	}

	// JSONL: stable English values and the earlier run's id
	rr := c.do(http.MethodGet, "/api/runs/export?format=jsonl", "", nil)
	sc := bufio.NewScanner(strings.NewReader(rr.Body.String()))
	got := map[string]exportRun{}
	for sc.Scan() {
		var e exportRun
		if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
			t.Fatal(err)
		}
		got[e.ID] = e
	}
	if g := got["r02"]; g.Answer != "same" || g.AnswerSameAs != "r01" {
		t.Errorf("r02 %+v", g)
	}
	if g := got["r04"]; g.Answer != "changed" || g.AnswerSameAs != "" {
		t.Errorf("r04 %+v", g)
	}
	if g := got["r07"]; g.Answer != "" {
		t.Errorf("r07 %+v", g)
	}
	if !strings.Contains(rr.Body.String(), `"answer":"same","answer_same_as":"r01"`) || strings.Count(rr.Body.String(), `"answer"`) != 5 {
		t.Errorf("jsonl body %s", rr.Body.String())
	}

	// the changed set reads only the partial index, never the runs rows with answers
	for _, raw := range []string{"", "task_id=tsk_a", "q=Watch"} {
		q, _ := url.ParseQuery(raw)
		where, args, err := runsFilter(q, false, c.s.loc(), now)
		if err != nil {
			t.Fatal(err)
		}
		join := ""
		if q.Get("q") != "" {
			join = "LEFT JOIN tasks t ON t.id = r.task_id "
		}
		if p := planOf(t, c, `SELECT r.id FROM runs r INDEXED BY idx_runs_changed `+join+where+runChangedTerms, args...); !strings.Contains(p, "idx_runs_changed") || strings.Contains(p, "idx_runs_status") {
			t.Errorf("%q: plan %s", raw, p)
		}
	}
}
