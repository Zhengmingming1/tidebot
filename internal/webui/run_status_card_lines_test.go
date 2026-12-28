package webui

import (
	"encoding/json"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
)

// TestRunStatusCardTwoLines: at 1024 px the run page's status card is one of four
// columns, and the single "trigger · folder · level" line was cut before the
// permission level. The card now puts the trigger on the first line and
// "level · folder" on the second, where only the folder is ellipsized; runs
// without a folder or a level keep the single line, and the tooltip keeps the
// full text plus the folder path.
func TestRunStatusCardTwoLines(t *testing.T) {
	src := strings.ReplaceAll(liveSrc(t), "\r\n", "\n")
	css, err := os.ReadFile("static/styles.css")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		".rw-stats .stat>span.rw-ctx{display:flex;flex-direction:column;",
		".rw-stats .rw-ctx-level{flex:none;white-space:nowrap;}",
		".rw-stats .rw-ctx-sub>.ell{flex:1 1 auto;min-width:0;}",
	} {
		if !strings.Contains(string(css), want) {
			t.Errorf("static/styles.css lacks %s", want)
		}
	}

	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	var parts []string
	for _, re := range []string{
		`(?s)  var TRIGGER_KEYS = \{\n.*?\n  \}\n`,
		`(?s)  function triggerText\(tr\) \{\n.*?\n  \}\n`,
		`(?s)  function runCtxText\(r\) \{\n.*?\n  \}\n`,
		`(?s)  function runCtxCardHtml\(r\) \{\n.*?\n  \}\n`,
	} {
		m := regexp.MustCompile(re).FindString(src)
		if m == "" {
			t.Fatalf("source for %s not found", re)
		}
		parts = append(parts, m)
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
function esc(v) { return String(v == null ? "" : v).replace(/[&<>"'\x60]/g, function (c) { return { "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;", "\x60": "&#96;" }[c]; }); }
` + strings.Join(parts, "") + `
var dicts = ` + string(dictsJSON) + `;
var bad = [];
function tipOf(h) { var m = /data-tip="([^"]*)"/.exec(h); return m ? m[1] : null; }
["zh-CN", "en"].forEach(function (lang) {
  dict = dicts[lang];
  var two = [
    [{ trigger: "manual", workspace: "/home/u/backup-sync-workspace", run_mode: "edit" }, dict["trig.manual"], dict["rn.edit"], "backup-sync-workspace"],
    [{ trigger: "web_monitor", workspace: "C:\\work\\reports\\", run_mode: "exec" }, dict["trig.web_monitor"], dict["rn.exec"], "reports"],
    [{ trigger: "cron", workspace: "/srv/app", run_mode: "read" }, dict["trig.cron"], dict["rn.read"], "app"],
    [{ trigger: "cron", workspace: "/srv/app", run_mode: "legacy" }, dict["trig.cron"], dict["rn.read"], "app"]
  ];
  two.forEach(function (c) {
    var h = runCtxCardHtml(c[0]);
    var want = '<span class="rw-ctx" data-tip="' + esc(runCtxText(c[0]) + "\n" + c[0].workspace) + '"><span class="ell">' + esc(c[1]) + '</span><span class="rw-ctx-sub"><span class="rw-ctx-level">' + esc(c[2]) + '</span><span class="ell"> · ' + esc(c[3]) + "</span></span></span>";
    if (h !== want) bad.push(lang + " " + JSON.stringify(c[0]) + ": " + h + " != " + want);
  });
  [{ trigger: "quick" }, { trigger: "webhook", workspace: "", run_mode: "" }, { trigger: "manual", workspace: "/srv/app" }].forEach(function (r) {
    var h = runCtxCardHtml(r);
    var want = '<span class="ell" data-tip="' + esc(r.workspace ? runCtxText(r) + "\n" + r.workspace : runCtxText(r)) + '">' + esc(runCtxText(r)) + "</span>";
    if (h !== want) bad.push(lang + " one line " + JSON.stringify(r) + ": " + h + " != " + want);
  });
  // a folder name is data: it is escaped in the text and in the tooltip
  var evil = runCtxCardHtml({ trigger: "manual", workspace: "/srv/<img src=x onerror=alert(1)>", run_mode: "edit" });
  if (/<img/.test(evil) || evil.indexOf("&lt;img src=x onerror=alert(1)&gt;") < 0) bad.push(lang + " folder not escaped: " + evil);
  if (tipOf(evil) === null) bad.push(lang + " tooltip missing");
});
if (bad.length) { console.log(bad.join("\n")); process.exit(1); }
`
	cmd := exec.Command(node, "-e", script)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
}
