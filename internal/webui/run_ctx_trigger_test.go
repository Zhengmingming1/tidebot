package webui

import (
	"encoding/json"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
)

// TestRunStatusCardShowsTrigger: the run page's status card used runCtxText in
// its short mode, which dropped the trigger whenever the run had a folder and a
// permission level, so the card did not say what started the run. The card now
// shows the same "trigger · folder · level" text as the runs list, and its
// tooltip repeats that text (plus the full folder path when there is one).
func TestRunStatusCardShowsTrigger(t *testing.T) {
	src := liveSrc(t)
	if strings.Contains(src, "runCtxText(r, true)") || strings.Contains(src, "runCtxText(r,short)") {
		t.Error("status card still asks runCtxText for the short text without the trigger")
	}
	// The card lays the text out over two lines (runCtxCardHtml); its tooltip still
	// carries the full runCtxText(r) plus the folder path.
	if !strings.Contains(src, `"</strong>" + runCtxCardHtml(r) + "</div>"`) {
		t.Error("status card does not render runCtxCardHtml(r)")
	}
	if !strings.Contains(src, `var tip = ' data-tip="' + esc(r.workspace ? runCtxText(r) + "\n" + r.workspace : runCtxText(r)) + '"';`) {
		t.Error("status card tooltip does not carry the full runCtxText(r) and folder path")
	}
	bundle := func() string {
		b, err := os.ReadFile("static/app.js")
		if err != nil {
			t.Fatal(err)
		}
		return strings.ReplaceAll(string(b), "\r\n", "\n")
	}()
	if strings.Contains(bundle, "runCtxText(r,true)") {
		t.Error("static/app.js still uses the short status card text; regenerate it")
	}

	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	keys := regexp.MustCompile(`(?s)  var TRIGGER_KEYS = \{\n.*?\n  \}\n`).FindString(src)
	fn := regexp.MustCompile(`(?s)  function triggerText\(tr\) \{\n.*?\n  \}\n`).FindString(src)
	ctx := regexp.MustCompile(`(?s)  function runCtxText\(r\) \{\n.*?\n  \}\n`).FindString(src)
	if keys == "" || fn == "" || ctx == "" {
		t.Fatal("triggerText / runCtxText not found")
	}
	dicts := map[string]map[string]string{}
	for _, lang := range []string{"zh-CN", "en"} {
		raw, err := os.ReadFile("static/i18n/" + lang + ".json")
		if err != nil {
			t.Fatal(err)
		}
		var d map[string]string
		if err := json.Unmarshal(raw, &d); err != nil {
			t.Fatal(err)
		}
		small := map[string]string{}
		for k, v := range d {
			if strings.HasPrefix(k, "trig.") || strings.HasPrefix(k, "rn.") {
				small[k] = v
			}
		}
		dicts[lang] = small
	}
	dictsJSON, _ := json.Marshal(dicts)
	script := `
var dict = {};
function T(k, v) { var s = dict[k] !== undefined ? dict[k] : "<" + k + ">"; if (v) for (var p in v) s = s.split("{" + p + "}").join(v[p]); return s; }
` + keys + fn + ctx + `
var dicts = ` + string(dictsJSON) + `;
var bad = [];
["zh-CN", "en"].forEach(function (lang) {
  dict = dicts[lang];
  var cases = [
    [{ trigger: "cron", workspace: "/home/u/tidebot/", run_mode: "exec" }, dict["trig.cron"] + " · tidebot · " + dict["rn.exec"]],
    [{ trigger: "manual", workspace: "C:\\work\\reports", run_mode: "read" }, dict["trig.manual"] + " · reports · " + dict["rn.read"]],
    [{ trigger: "retry", workspace: "/srv/app", run_mode: "edit" }, dict["trig.retry"] + " · app · " + dict["rn.edit"]],
    [{ trigger: "webhook", workspace: "", run_mode: "" }, dict["trig.webhook"]],
    [{ trigger: "quick" }, dict["trig.quick"]]
  ];
  cases.forEach(function (c) {
    var got = runCtxText(c[0]);
    if (got !== c[1]) bad.push(lang + " " + JSON.stringify(c[0]) + ": " + got + " != " + c[1]);
    // the old short mode argument, if a caller still passes it, changes nothing
    if (runCtxText(c[0], true) !== got) bad.push(lang + " short differs: " + runCtxText(c[0], true));
  });
});
if (bad.length) { console.log(bad.join("\n")); process.exit(1); }
`
	cmd := exec.Command(node, "-e", script)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
}
