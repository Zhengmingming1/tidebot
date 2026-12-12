package webui

import (
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
)

// TestNotifRetriedUI: a scheduled run's failure notice now comes once, after its automatic
// retries, and carries params.retries; the bell says how many in the viewer's language
// before the provider's words. Notices without it (older rows, runs that were not
// retried, junk values) read as before.
func TestNotifRetriedUI(t *testing.T) {
	src := appJSSource(t)
	a, b := strings.Index(src, "  function notifText("), strings.Index(src, "  // Where a bell row leads")
	if a < 0 || b < a {
		t.Fatal("notifText not found")
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	for _, lang := range []string{"zh-CN", "en"} {
		d := readDict(t, lang)
		if !strings.Contains(d["ntf.retried"], "{n}") {
			t.Fatalf("%s: ntf.retried = %q", lang, d["ntf.retried"])
		}
		dict, _ := json.Marshal(d)
		script := `var D = ` + string(dict) + `;
function T(k, v) { var s = D[k] === undefined ? k : D[k]; Object.keys(v || {}).forEach(function (n) { s = s.split("{" + n + "}").join(v[n]); }); return s; }
function notifTitle() { return ""; } function budgetWhy(s) { return s; } function pauseClass(s) { return s; }
` + src[a:b] + `
var out = [
  notifText({ key: "run_failed", params: { name: "daily", detail: "API Error: overloaded_error", retries: "2", run: "r1" } }).b,
  notifText({ key: "run_failed", params: { name: "daily", detail: "API Error: overloaded_error", run: "r1" } }).b,
  notifText({ key: "run_failed", params: { name: "daily", detail: "x", retries: "<b>" } }).b,
  notifText({ key: "run_finished", params: { name: "daily", cost: "0.1", retries: "2" } }).b === notifText({ key: "run_finished", params: { name: "daily", cost: "0.1" } }).b
];
console.log(JSON.stringify(out));`
		cmd := exec.Command(node)
		cmd.Stdin = strings.NewReader(script)
		raw, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v\n%s", lang, err, raw)
		}
		var got []any
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatalf("%s: %s", lang, raw)
		}
		want := strings.ReplaceAll(d["ntf.retried"], "{n}", "2") + " API Error: overloaded_error"
		if got[0] != want || got[1] != "API Error: overloaded_error" || got[2] != "x" || got[3] != true {
			t.Fatalf("%s: %q, want first %q", lang, got, want)
		}
	}
}
