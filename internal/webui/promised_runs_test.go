package webui

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// TestPromisedRunsHome: Home's "next 24 hours" (GET /api/dashboard) lists a pending
// automatic retry, a run held back until power is back and a slot held by the quiet
// hours in effect now, next to the regular slots. The held quiet slot stands for the
// task's later slots in the same window (they fold into that one run); paused tasks
// and retries beyond the horizon are left out.
func TestPromisedRunsHome(t *testing.T) {
	c := login(t)
	mk := func(name, cron string) string {
		_, v := c.json(http.MethodPost, "/api/tasks", map[string]any{"name": name, "prompt": "p", "provider": "anthropic", "cron": cron, "enabled": true})
		id, _ := v["id"].(string)
		if id == "" {
			t.Fatalf("create %s: %v", name, v)
		}
		return id
	}
	hourly := mk("Hourly", "0 * * * *")
	retry := mk("Retry me", "0 3 1 1 *")
	power := mk("On power", "0 4 1 1 *")
	paused := mk("Paused", "0 5 1 1 *")
	far := mk("Far retry", "0 6 1 1 *")
	if rec := c.do(http.MethodPost, "/api/tasks/"+paused+"/pause", "", nil); rec.Code/100 != 2 {
		t.Fatalf("pause %d", rec.Code)
	}

	now := time.Now().UTC().Truncate(time.Minute)
	end := now.Add(150 * time.Minute)
	retryAt := now.Add(5 * time.Minute)
	since := now.Add(-40 * time.Minute)
	slot := now.Add(-30 * time.Minute)
	c.s.deps.TaskHolds = func() map[string]TaskHold {
		return map[string]TaskHold{
			retry:  {RetryAt: retryAt, RetryAttempt: 2},
			power:  {PowerSince: since},
			paused: {RetryAt: retryAt, RetryAttempt: 1, PowerSince: since},
			far:    {RetryAt: now.Add(30 * time.Hour), RetryAttempt: 1},
		}
	}
	c.s.deps.QuietAt = func(at time.Time) (bool, time.Time) { return at.Before(end), end }
	c.s.deps.QuietHeld = func(_ context.Context, _ time.Time) map[string]time.Time {
		return map[string]time.Time{hourly: slot, paused: slot}
	}

	var d struct {
		Next []scheduleItem `json:"next"`
	}
	rec := c.do(http.MethodGet, "/api/dashboard", "", nil)
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &d) != nil {
		t.Fatalf("dashboard %d %s", rec.Code, rec.Body.String())
	}
	utc := func(t time.Time) string { return t.UTC().Format(time.RFC3339) }
	kinds := map[string]scheduleItem{}
	for _, it := range d.Next {
		if it.TaskID == paused || it.TaskID == far {
			t.Fatalf("listed %+v", it)
		}
		if it.Kind != "" {
			if _, dup := kinds[it.Kind]; dup {
				t.Fatalf("two %s rows: %+v", it.Kind, d.Next)
			}
			kinds[it.Kind] = it
		}
		if it.TaskID == hourly && it.Kind == "" && it.QuietUntil == utc(end) {
			t.Fatalf("hourly slot in the held window still listed: %+v", it)
		}
	}
	if len(d.Next) < 4 || d.Next[0].Kind != "power" || d.Next[1].Kind != "retry" {
		t.Fatalf("order %+v", d.Next)
	}
	if p := kinds["power"]; p.TaskID != power || p.Since != utc(since) || p.TaskName != "On power" {
		t.Fatalf("power %+v", p)
	}
	if r := kinds["retry"]; r.TaskID != retry || r.At != utc(retryAt) || r.Attempt != 2 {
		t.Fatalf("retry %+v", r)
	}
	q := kinds["catchup"]
	if q.TaskID != hourly || q.At != utc(end) || q.QuietUntil != utc(end) || q.Since != utc(slot) || q.Cron != "0 * * * *" {
		t.Fatalf("catchup %+v", q)
	}
	free := 0
	for _, it := range d.Next {
		if it.TaskID == hourly && it.Kind == "" {
			if at, _ := time.Parse(time.RFC3339, it.At); at.Before(end) {
				t.Fatalf("hourly slot before the window ends: %+v", it)
			}
			free++
		}
	}

	// Exact-hour boundary (e.g. when now is :30 and end = now + 150m lands on :00):
	// quiet hours are half-open [start, end), so the slot at end is outside the window
	// and must appear as a regular free slot while slots strictly before end stay folded.
	exactEnd := now.Truncate(time.Hour).Add(2 * time.Hour)
	c.s.deps.QuietAt = func(at time.Time) (bool, time.Time) { return at.Before(exactEnd), exactEnd }
	rec = c.do(http.MethodGet, "/api/dashboard", "", nil)
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &d) != nil {
		t.Fatalf("dashboard exact boundary %d %s", rec.Code, rec.Body.String())
	}
	sawBoundary := false
	for _, it := range d.Next {
		if it.TaskID == hourly && it.Kind == "" {
			at, _ := time.Parse(time.RFC3339, it.At)
			if at.Before(exactEnd) {
				t.Fatalf("exact boundary: hourly slot before window ends: %+v", it)
			}
			if at.Equal(exactEnd) {
				sawBoundary = true
			}
		}
	}
	if !sawBoundary {
		t.Fatalf("exact boundary: slot at %s missing from %+v", utc(exactEnd), d.Next)
	}
	if free == 0 {
		t.Fatalf("hourly slots after quiet hours dropped: %+v", d.Next)
	}

	// none promised: the list is just the schedule (no kind on any row)
	c.s.deps.TaskHolds = nil
	c.s.deps.QuietHeld = nil
	rec = c.do(http.MethodGet, "/api/dashboard", "", nil)
	if json.Unmarshal(rec.Body.Bytes(), &d) != nil || strings.Contains(rec.Body.String(), `"kind"`) {
		t.Fatalf("plain schedule carries kind: %s", rec.Body.String())
	}
}

func TestPromisedRunsUI(t *testing.T) {
	src := strings.ReplaceAll(appJSSource(t), "\r\n", "\n")
	for _, want := range []string{
		`if (s.kind) return next24Promised(s);`,
		`$$("#next24 .timeline li[data-at]:not([data-kind])").forEach(`,
		`$$("#next24 li[data-at]:not([data-kind])").forEach(`,
	} {
		if !strings.Contains(src, want) {
			t.Errorf("app.js lacks %q", want)
		}
	}
	block := cut(t, src, "  function next24Promised(s) {", "  function wireNext24(list) {")
	for _, bad := range []string{"confirm(", "alert(", "prompt(", "innerHTML", "tl-skip\""} {
		if strings.Contains(block, bad) {
			t.Errorf("promised row uses %s", bad)
		}
	}
	for _, lang := range []string{"zh-CN", "en"} {
		raw, err := os.ReadFile("static/i18n/" + lang + ".json")
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]string
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatal(err)
		}
		for k, p := range map[string]string{"home.row_retry": "{n}", "home.row_catchup": "{t}", "home.row_catchup_tip": "{e}"} {
			if !strings.Contains(m[k], p) {
				t.Errorf("%s: %s = %q", lang, k, m[k])
			}
		}
	}

	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	script := `
function T(k, p){ p = p || {}; return k + "[" + (p.t || "") + "|" + (p.n || "") + "|" + (p.e || "") + "]<b>"; }
function clock(iso){ return "C" + iso.slice(11, 16); }
function when(iso){ return "W" + iso.slice(11, 16); }
function relDay(iso){ return "D"; }
function cronHuman(c){ return "H(" + c + ")"; }
function ic(n){ return "<i:" + n + ">"; }
function enc(s){ return encodeURIComponent(s); }
function homeSkillPill(){ return ""; }
function esc(s){ return String(s).replace(/[&<>"]/g, function(c){ return ({"&":"&amp;","<":"&lt;",">":"&gt;",'"':"&quot;"})[c]; }); }
` + block + `
var bad = [];
var r = next24Promised({kind:"retry", task_id:"a", task_name:"<x>", at:"2026-12-15T19:47:00Z", attempt:2, cron:"0 * * * *"});
if (r.indexOf("home.row_retry[||]") >= 0 || r.indexOf("home.row_retry[|2|]") < 0 || r.indexOf("td.hold_retry_tip[W19:47|2|]") < 0 || r.indexOf(">C19:47<") < 0 || r.indexOf("pr-retry") < 0 || r.indexOf("<x>") >= 0 || r.indexOf("<b>") >= 0 || r.indexOf('data-kind="retry"') < 0) bad.push("retry: " + r);
var p = next24Promised({kind:"power", task_id:"b", task_name:"B", at:"2026-12-15T19:00:00Z", since:"2026-12-15T18:00:00Z"});
if (p.indexOf("td.hold_power_tip[W18:00||]") < 0 || p.indexOf("C19:00") >= 0 || p.indexOf("D · ") >= 0 || p.indexOf("pr-power") < 0) bad.push("power: " + p);
var q = next24Promised({kind:"catchup", task_id:"c", task_name:"C", at:"2026-12-15T18:00:00Z", since:"2026-12-15T09:00:00Z", quiet_until:"2026-12-15T18:00:00Z"});
if (q.indexOf("home.row_catchup[C09:00||]") < 0 || q.indexOf("home.row_catchup_tip[W09:00||W18:00]") < 0 || q.indexOf(">C18:00<") < 0 || q.indexOf("tl-skip ") >= 0) bad.push("catchup: " + q);
console.log(JSON.stringify(bad));
`
	out, err := exec.Command(node, "-e", script).CombinedOutput()
	if err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
	var fails []string
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(out))), &fails); err != nil {
		t.Fatalf("node output %s", out)
	}
	for _, f := range fails {
		t.Error(f)
	}
}
