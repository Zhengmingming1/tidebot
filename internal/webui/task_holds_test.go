package webui

import (
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestTaskHoldsAPI: GET /api/tasks and GET /api/tasks/:id carry a pending
// automatic retry (retry_at, retry_attempt) and a run held back for power
// (power_held_since) of an active task, omit them otherwise, and /api/rev moves
// when they change (they are in memory, no database write).
func TestTaskHoldsAPI(t *testing.T) {
	c := login(t)
	_, created := c.json(http.MethodPost, "/api/tasks", map[string]any{"name": "Nightly", "prompt": "check", "provider": "anthropic", "cron": "0 2 * * *", "enabled": true})
	id := created["id"].(string)
	_, other := c.json(http.MethodPost, "/api/tasks", map[string]any{"name": "Other", "prompt": "check", "provider": "anthropic", "cron": "0 3 * * *", "enabled": true})
	oid := other["id"].(string)

	retry := time.Date(2026, 12, 15, 19, 47, 0, 0, time.UTC)
	since := time.Date(2026, 12, 15, 18, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	holds := map[string]TaskHold{}
	c.s.deps.TaskHolds = func() map[string]TaskHold {
		mu.Lock()
		defer mu.Unlock()
		out := map[string]TaskHold{}
		for k, v := range holds {
			out[k] = v
		}
		return out
	}
	_, idle := c.json(http.MethodGet, "/api/rev", nil)
	_, d := c.json(http.MethodGet, "/api/tasks/"+id, nil)
	if d["retry_at"] != nil || d["retry_attempt"] != nil || d["power_held_since"] != nil {
		t.Fatalf("idle detail %v", d)
	}

	mu.Lock()
	holds[id] = TaskHold{RetryAt: retry, RetryAttempt: 2}
	holds[oid] = TaskHold{PowerSince: since}
	mu.Unlock()
	_, d = c.json(http.MethodGet, "/api/tasks/"+id, nil)
	if d["retry_at"] != "2026-12-15T19:47:00Z" || d["retry_attempt"] != float64(2) || d["power_held_since"] != nil {
		t.Fatalf("retry detail %v", d)
	}
	_, held := c.json(http.MethodGet, "/api/rev", nil)
	if held["rev"] == idle["rev"] {
		t.Fatalf("rev did not move: %v", held["rev"])
	}

	var list []struct {
		ID         string `json:"id"`
		RetryAt    string `json:"retry_at"`
		PowerSince string `json:"power_held_since"`
	}
	rec := c.do(http.MethodGet, "/api/tasks", "", nil)
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	got := map[string][2]string{}
	for _, r := range list {
		got[r.ID] = [2]string{r.RetryAt, r.PowerSince}
	}
	if got[id] != [2]string{"2026-12-15T19:47:00Z", ""} || got[oid] != [2]string{"", "2026-12-15T18:00:00Z"} {
		t.Fatalf("list %v", got)
	}

	// a paused task's retry / catch-up does not run: not shown
	if rec := c.do(http.MethodPost, "/api/tasks/"+oid+"/pause", "", nil); rec.Code/100 != 2 {
		t.Fatalf("pause %d %s", rec.Code, rec.Body.String())
	}
	_, d = c.json(http.MethodGet, "/api/tasks/"+oid, nil)
	if d["status"] != "paused" || d["power_held_since"] != nil {
		t.Fatalf("paused detail %v", d)
	}
}

func TestTaskHoldsUI(t *testing.T) {
	src := strings.ReplaceAll(appJSSource(t), "\r\n", "\n")
	for _, want := range []string{
		`function taskHoldPills(t, small) {`,
		`policyWaitPill(t) + taskHoldPills(t) + idChip(`,
		`taskPill(t.status, t) + policyWaitPill(t, true) + taskHoldPills(t, true) + taskSkillPill(t)`,
		`taskPill(t.status, t, true) + policyWaitPill(t, true) + taskHoldPills(t, true)`,
	} {
		if !strings.Contains(src, want) {
			t.Errorf("app.js lacks %q", want)
		}
	}
	i := strings.Index(src, "function taskHoldPills(")
	j := strings.Index(src, "function wfOf(")
	if i < 0 || j < i {
		t.Fatal("task hold block not found")
	}
	block := src[i:j]
	for _, bad := range []string{"confirm(", "alert(", "prompt(", "innerHTML"} {
		if strings.Contains(block, bad) {
			t.Errorf("task hold block uses %s", bad)
		}
	}
	keys := []string{"td.hold_retry", "td.hold_retry_tip", "td.hold_power", "td.hold_power_tip"}
	for _, lang := range []string{"zh-CN", "en"} {
		raw, err := os.ReadFile("static/i18n/" + lang + ".json")
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]string
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatal(err)
		}
		for _, k := range keys {
			if m[k] == "" || (k != "td.hold_power" && !strings.Contains(m[k], "{t}")) {
				t.Errorf("%s: %s = %q", lang, k, m[k])
			}
		}
	}

	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	script := `
function T(k, p){ p = p || {}; return k + "[" + (p.t || "") + "|" + (p.n || "") + "]<b>"; }
function clock(iso){ return "C" + iso.slice(11, 16); }
function when(iso){ return "W" + iso.slice(11, 16); }
function esc(s){ return String(s).replace(/[&<>"]/g, function(c){ return ({"&":"&amp;","<":"&lt;",">":"&gt;",'"':"&quot;"})[c]; }); }
` + block + `
var bad = [];
if (taskHoldPills({status:"active"}) !== "") bad.push("idle");
if (taskHoldPills(null) !== "") bad.push("null");
if (taskHoldPills({status:"paused", retry_at:"2026-12-15T19:47:00Z"}) !== "") bad.push("paused");
var r = taskHoldPills({status:"active", retry_at:"2026-12-15T19:47:00Z", retry_attempt:2}, true);
if (r.indexOf("td.hold_retry[C19:47|]") < 0 || r.indexOf("td.hold_retry_tip[W19:47|2]") < 0 || r.indexOf(" sm") < 0 || r.indexOf("pw-pill") < 0 || r.indexOf("<b>") >= 0) bad.push("retry: " + r);
var p = taskHoldPills({status:"active", power_held_since:"2026-12-15T18:00:00Z"});
if (p.indexOf("td.hold_power[") < 0 || p.indexOf("td.hold_power_tip[W18:00|]") < 0 || p.indexOf(" sm") >= 0 || p.indexOf("warn") < 0) bad.push("power: " + p);
var both = taskHoldPills({status:"active", retry_at:"2026-12-15T19:47:00Z", power_held_since:"2026-12-15T18:00:00Z"});
if ((both.match(/pw-pill/g) || []).length !== 2) bad.push("both: " + both);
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
