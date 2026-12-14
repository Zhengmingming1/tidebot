package webui

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

// seedRunsBench fills the runs table like a long-lived install: 20 scheduled tasks, n runs
// over the last 60 days, most succeeded with a ~2 KB answer and many repeating the previous
// one (answer_same_as set), plus failures, stops and a few quick runs without a task.
func seedRunsBench(tb testing.TB, c *client, n int) {
	tb.Helper()
	db := c.s.deps.DB
	tx, err := db.Begin()
	if err != nil {
		tb.Fatal(err)
	}
	for i := 0; i < 20; i++ {
		if _, err := tx.Exec(`INSERT INTO tasks(id,name,created_at,updated_at) VALUES(?,?,'now','now')`, fmt.Sprintf("tb%02d", i), fmt.Sprintf("Task %d", i)); err != nil {
			tb.Fatal(err)
		}
	}
	st, err := tx.Prepare(`INSERT INTO runs(id,task_id,status,trigger_kind,prompt,created_at,finished_at,result_text,answer_same_as) VALUES(?,?,?,?,?,?,?,?,?)`)
	if err != nil {
		tb.Fatal(err)
	}
	answer := strings.Repeat("今日要点：价格不变，库存充足。 ", 60)
	t0 := time.Now().UTC().Add(-60 * 24 * time.Hour)
	for i := 0; i < n; i++ {
		var task any = fmt.Sprintf("tb%02d", i%20)
		status, text, same, kind := "succeeded", answer, "", "schedule"
		switch {
		case i%50 == 0:
			task, kind = nil, "quick"
		case i%10 == 1:
			status, text = "failed", ""
		case i%25 == 2:
			status, text = "canceled", ""
		case i%3 != 0:
			same = fmt.Sprintf("r%07d", i-20)
		}
		at := t0.Add(time.Duration(i) * 100 * time.Second).Format(time.RFC3339)
		if _, err := st.Exec(fmt.Sprintf("r%07d", i), task, status, kind, "check the price page", at, at, text, same); err != nil {
			tb.Fatal(err)
		}
	}
	st.Close()
	if err := tx.Commit(); err != nil {
		tb.Fatal(err)
	}
	if _, err := db.Exec(`ANALYZE`); err != nil {
		tb.Fatal(err)
	}
}

// go test ./internal/webui -run '^$' -bench RunsChanged -benchtime 30x
func BenchmarkRunsChanged(b *testing.B) {
	c := login(&testing.T{})
	seedRunsBench(b, c, 50000)
	for _, u := range []string{"/api/runs/counts", "/api/runs/counts?task_id=tb03", "/api/runs?limit=100&status=changed", "/api/runs?limit=100&status=succeeded", "/api/runs?limit=100&status=changed&task_id=tb03"} {
		b.Run(strings.TrimPrefix(u, "/api/runs"), func(b *testing.B) {
			for i := 0; i < b.N; i++ {
				if rr := c.do(http.MethodGet, u, "", nil); rr.Code != 200 {
					b.Fatalf("%s: %d %s", u, rr.Code, rr.Body.String())
				}
			}
		})
	}
}
