package webui

import (
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// TestSchedHoldAPI: a scheduled run held at its slot by "pause all" or quiet hours
// reaches the task list / detail (sched_held_since, sched_held_why,
// sched_held_until) and Home's "next 24 hours" (kind "sched"), and /api/rev moves
// when the hold appears or its end changes.
func TestSchedHoldAPI(t *testing.T) {
	c := login(t)
	_, created := c.json(http.MethodPost, "/api/tasks", map[string]any{"name": "Held", "prompt": "check", "provider": "anthropic", "cron": "0 4 1 1 *", "enabled": true})
	id := created["id"].(string)

	since := time.Now().Add(-20 * time.Minute).UTC().Truncate(time.Second)
	until := time.Now().Add(2 * time.Hour).UTC().Truncate(time.Second)
	var hold *TaskHold
	c.s.deps.TaskHolds = func() map[string]TaskHold {
		if hold == nil {
			return nil
		}
		return map[string]TaskHold{id: *hold}
	}
	utc := func(t time.Time) string { return t.UTC().Format(time.RFC3339) }
	_, idle := c.json(http.MethodGet, "/api/rev", nil)

	h := TaskHold{SchedSince: since, SchedUntil: until, SchedWhy: "paused"}
	hold = &h
	_, d := c.json(http.MethodGet, "/api/tasks/"+id, nil)
	if d["sched_held_since"] != utc(since) || d["sched_held_why"] != "paused" || d["sched_held_until"] != utc(until) {
		t.Fatalf("detail %v", d)
	}
	_, held := c.json(http.MethodGet, "/api/rev", nil)
	if held["rev"] == idle["rev"] {
		t.Fatalf("rev did not move when the hold appeared")
	}
	var list []map[string]any
	rec := c.do(http.MethodGet, "/api/tasks", "", nil)
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, r := range list {
		if r["id"] == id && r["sched_held_since"] == utc(since) {
			found = true
		}
	}
	if !found {
		t.Fatalf("list lacks the hold: %s", rec.Body.String())
	}

	next := func() []scheduleItem {
		var dd struct {
			Next []scheduleItem `json:"next"`
		}
		rec := c.do(http.MethodGet, "/api/dashboard", "", nil)
		if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &dd) != nil {
			t.Fatalf("dashboard %d %s", rec.Code, rec.Body.String())
		}
		var out []scheduleItem
		for _, it := range dd.Next {
			if it.Kind == "sched" {
				out = append(out, it)
			}
		}
		return out
	}
	if rows := next(); len(rows) != 1 || rows[0].TaskID != id || rows[0].At != utc(until) || rows[0].Until != utc(until) || rows[0].Why != "paused" || rows[0].Since != utc(since) {
		t.Fatalf("timed pause row %+v", rows)
	}

	// manual pause: no end known, listed at now
	h = TaskHold{SchedSince: since, SchedWhy: "paused"}
	_, manual := c.json(http.MethodGet, "/api/rev", nil)
	if manual["rev"] == held["rev"] {
		t.Fatalf("rev did not move when the hold's end changed")
	}
	_, d = c.json(http.MethodGet, "/api/tasks/"+id, nil)
	if d["sched_held_until"] != nil || d["sched_held_why"] != "paused" {
		t.Fatalf("manual detail %v", d)
	}
	if rows := next(); len(rows) != 1 || rows[0].Until != "" || rows[0].Why != "paused" {
		t.Fatalf("manual pause row %+v", rows)
	}

	// a paused task's catch-up does not run: not shown
	if rec := c.do(http.MethodPost, "/api/tasks/"+id+"/pause", "", nil); rec.Code/100 != 2 {
		t.Fatalf("pause %d %s", rec.Code, rec.Body.String())
	}
	_, d = c.json(http.MethodGet, "/api/tasks/"+id, nil)
	if d["status"] != "paused" || d["sched_held_since"] != nil {
		t.Fatalf("paused detail %v", d)
	}
	if rows := next(); len(rows) != 0 {
		t.Fatalf("paused task listed %+v", rows)
	}
}

func TestSchedHoldUI(t *testing.T) {
	src := strings.ReplaceAll(appJSSource(t), "\r\n", "\n")
	for _, k := range []string{"td.hold_sched_quiet", "td.hold_sched_paused", "td.hold_sched_manual", "td.hold_sched_soon"} {
		for _, lang := range []string{"zh-CN", "en"} {
			raw, err := os.ReadFile("static/i18n/" + lang + ".json")
			if err != nil {
				t.Fatal(err)
			}
			var m map[string]string
			if err := json.Unmarshal(raw, &m); err != nil {
				t.Fatal(err)
			}
			if m[k] == "" || m[k+"_tip"] == "" || !strings.Contains(m[k+"_tip"], "{s}") {
				t.Errorf("%s: %s / tip missing", lang, k)
			}
			if (k == "td.hold_sched_quiet" || k == "td.hold_sched_paused") && !strings.Contains(m[k], "{t}") {
				t.Errorf("%s: %s = %q lacks {t}", lang, k, m[k])
			}
		}
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	pills := cut(t, src, "  function schedHoldText(", "  function wfOf(")
	rows := cut(t, src, "  function next24Promised(s) {", "  function wireNext24(list) {")
	for _, bad := range []string{"confirm(", "alert(", "prompt(", "innerHTML"} {
		if strings.Contains(pills+rows, bad) {
			t.Errorf("hold UI uses %s", bad)
		}
	}
	script := `
function T(k, p){ p = p || {}; return k + "[" + (p.t || "") + "|" + (p.s || "") + "|" + (p.e || "") + "]"; }
function clock(iso){ return "C" + iso.slice(11, 16); }
function when(iso){ return "W" + iso.slice(11, 16); }
function relDay(iso){ return "D"; }
function cronHuman(c){ return "H(" + c + ")"; }
function ic(n){ return "<i:" + n + ">"; }
function enc(s){ return encodeURIComponent(s); }
function homeSkillPill(){ return ""; }
function esc(s){ return String(s).replace(/[&<>"]/g, function(c){ return ({"&":"&amp;","<":"&lt;",">":"&gt;",'"':"&quot;"})[c]; }); }
` + pills + rows + `
var bad = [];
function has(x, w, name){ if (x.indexOf(w) < 0) bad.push(name + ": " + x); }
if (taskHoldPills({status:"active"}) !== "") bad.push("idle");
if (taskHoldPills({status:"paused", sched_held_since:"2026-12-15T18:00:00Z"}) !== "") bad.push("paused task");
has(taskHoldPills({status:"active", sched_held_since:"2026-12-15T18:00:00Z", sched_held_why:"quiet", sched_held_until:"2026-12-15T20:00:00Z"}), "td.hold_sched_quiet[C20:00|W18:00|W20:00]", "quiet pill");
has(taskHoldPills({status:"active", sched_held_since:"2026-12-15T18:00:00Z", sched_held_why:"paused", sched_held_until:"2026-12-15T19:00:00Z"}), "td.hold_sched_paused[C19:00|W18:00|W19:00]", "paused pill");
has(taskHoldPills({status:"active", sched_held_since:"2026-12-15T18:00:00Z", sched_held_why:"paused"}), "td.hold_sched_manual[|W18:00|]", "manual pill");
has(taskHoldPills({status:"active", sched_held_since:"2026-12-15T18:00:00Z"}), "td.hold_sched_soon[|W18:00|]", "soon pill");
var both = taskHoldPills({status:"active", power_held_since:"2026-12-15T18:00:00Z", sched_held_since:"2026-12-15T18:00:00Z", sched_held_why:"quiet", sched_held_until:"2026-12-15T20:00:00Z"});
if ((both.match(/pw-pill/g) || []).length !== 2) bad.push("both: " + both);
var base = {kind:"sched", task_id:"a", task_name:"<x>", at:"2026-12-15T20:00:00Z", since:"2026-12-15T18:00:00Z"};
var q = next24Promised(Object.assign({}, base, {why:"quiet", until:"2026-12-15T20:00:00Z"}));
has(q, "td.hold_sched_quiet[C20:00||]", "quiet row"); has(q, "td.hold_sched_quiet_tip[|W18:00|W20:00]", "quiet row tip"); has(q, ">C20:00<", "quiet row time"); has(q, "&lt;x&gt;", "escaped");
var m = next24Promised(Object.assign({}, base, {why:"paused"}));
has(m, "td.hold_sched_manual[", "manual row"); has(m, "<i:pause>", "manual row icon");
if (m.indexOf("C20:00") >= 0 || m.indexOf("D · ") >= 0) bad.push("manual row shows a time: " + m);
if (m.indexOf("tl-skip\"") >= 0) bad.push("skip button on promised row");
var p = next24Promised({kind:"power", task_id:"b", task_name:"B", at:"2026-12-15T19:00:00Z", since:"2026-12-15T18:00:00Z"});
if (p.indexOf("D · ") >= 0) bad.push("power row changed: " + p);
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
