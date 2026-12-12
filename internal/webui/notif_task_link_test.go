package webui

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

// TestNotifCenterTaskLink: structured task notices carry the task id (their ref) so the
// bell can open the task page; a deleted task, a malformed ref and the budget log's own
// unkeyed rows ("task:<id>") carry none. A paused task sits with the failures.
func TestNotifCenterTaskLink(t *testing.T) {
	c := login(t)
	db := c.s.deps.DB
	mk := func(name string) string {
		_, tk := c.json(http.MethodPost, "/api/tasks", map[string]any{"name": name, "prompt": "p", "provider": "anthropic", "cron": "0 9 * * *", "enabled": true})
		return tk["id"].(string)
	}
	live, gone := mk("live"), mk("gone")
	if _, err := db.Exec(`UPDATE tasks SET status='archived' WHERE id=?`, gone); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Format(time.RFC3339)
	_, err := db.Exec(`INSERT INTO notifications(id,event,ref,body,created_at,msg_key,msg_params) VALUES
		('b1','breaker_tripped',?,'x',?,'breaker_tripped','{"detail":"rate_limit"}'),
		('b2','breaker_tripped',?,'x',?,'skill_paused','{}'),
		('b3','breaker_tripped',?,'x',?,'breaker_tripped','{"detail":"unknown"}'),
		('b4','approval_needed',?,'x',?,'approval_needed','{"count":"2"}'),
		('b5','breaker_tripped','x'' OR 1=1','x',?,'breaker_tripped','{}'),
		('b6','disk_low',?,'x',?,'disk_low','{}'),
		('b7','breaker_tripped','nope_123','x',?,'breaker_tripped','{}')`,
		live, now, live, now, gone, now, live, now, now, live, now, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO notifications(id,event,ref,body,status,created_at) VALUES('l1','budget_cap',?,'cap','logged',?)`, "task:"+live, now); err != nil {
		t.Fatal(err)
	}
	code, out := c.json(http.MethodGet, "/api/notifications/center", nil)
	if code != 200 {
		t.Fatalf("center %d", code)
	}
	got := map[string]map[string]any{}
	for _, x := range out["items"].([]any) {
		m := x.(map[string]any)
		got[m["id"].(string)] = m
	}
	want := map[string]string{"b1": live, "b2": live, "b3": "", "b4": live, "b5": "", "b6": "", "b7": "", "l1": ""}
	for id, w := range want {
		if v, _ := got[id]["task_id"].(string); v != w {
			t.Errorf("%s task_id %q, want %q", id, v, w)
		}
	}
	for _, id := range []string{"b1", "b2"} {
		if got[id]["group"] != "failed" {
			t.Errorf("%s group %v, want failed", id, got[id]["group"])
		}
	}
}

// TestNotifHrefUI runs the bell's link choice under node: a run notice opens its run (a workflow task's its execution page), a
// paused / budget task notice the task page, amendments the task thread, and a row
// without a usable id stays a plain row.
func TestNotifHrefUI(t *testing.T) {
	src := appJSSource(t)
	a := strings.Index(src, "  function notifHref(")
	b := strings.Index(src[a+1:], "\n  }\n")
	if a < 0 || b < 0 {
		t.Fatal("notifHref not found")
	}
	if !strings.Contains(src, "var to = notifHref(n);") {
		t.Error("bell rows don't use notifHref")
	}
	fn := src[a : a+1+b+4]
	runNode(t, `function enc(s) { return encodeURIComponent(s); }
`+fn+`
var cases = [
  [{ key: "breaker_tripped", task_id: "tsk_1" }, "#/tasks/tsk_1"],
  [{ key: "skill_paused", task_id: "tsk_1" }, "#/tasks/tsk_1"],
  [{ key: "budget_breached", task_id: "tsk_1" }, "#/tasks/tsk_1"],
  [{ key: "approval_needed", task_id: "tsk_1" }, "#/tasks/tsk_1/thread"],
  [{ key: "run_failed", task_id: "tsk_1", params: { run: "run_9" } }, "#/runs/run_9"],
  [{ key: "run_failed", task_id: "tsk_1", params: {} }, "#/tasks/tsk_1"],
  [{ key: "agent_config_changed", params: { run: "run_9" } }, "#/runs/run_9"],
  [{ key: "run_failed", task_id: "tsk_1", params: { run: "wfr_9" } }, "#/workflow-runs/wfr_9"],
  [{ key: "run_finished", task_id: "tsk_1", params: { run: "wfr_9" } }, "#/workflow-runs/wfr_9"],
  [{ key: "breaker_tripped" }, ""],
  [{ key: "breaker_tripped", task_id: "a\"><img src=x>" }, ""],
  [{ key: "run_failed", params: { run: "../x" } }, ""],
  [{ key: "disk_low" }, "#/settings/data/storage"],
  [{ key: "channel_down" }, "#/settings/notifications"],
  [{ key: "update_available" }, "#/settings/about/update"],
  [{ event: "budget_cap", body: "x" }, ""],
];
cases.forEach(function (c) {
  var got = notifHref(c[0]);
  if (got !== c[1]) { console.error(JSON.stringify(c[0]), "→", got, "want", c[1]); process.exitCode = 1; }
});
`, nil)
}
