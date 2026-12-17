package webui

import (
	"os/exec"
	"strings"
	"testing"
)

// TestPowerWaitList: the waiting notice in Settings › General › Power names the
// held tasks (each a link to its task, since when in the tooltip), escapes names,
// lists a deleted task without a link, folds past five into "+N" with the rest in
// its tooltip, and renders nothing for an empty or missing list.
func TestPowerWaitList(t *testing.T) {
	src := appJSSource(t)
	if !strings.Contains(src, `tip(T("pwr.waiting_tip")) + powerWaitList(v.waiting_tasks)`) {
		t.Fatal("powerPaint does not render the list")
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	script := `
const assert = require("node:assert/strict");
const src = (function(){const fs=require("node:fs");const names=JSON.parse(fs.readFileSync("src/bundle.json","utf8"));return names.map(n=>fs.readFileSync("src/"+n,"utf8").replace(/\r\n/g,"\n")).join("");})();
function grab(name) {
  const m=src.match(new RegExp("  function " + name + "\\([^]*?\\n  \\}"));
  assert.ok(m, "missing helper " + name); return m[0];
}
function esc(v) { return String(v == null ? "" : v).replace(/[&<>"']/g, c => ({"&":"&amp;","<":"&lt;",">":"&gt;",'"':"&quot;","'":"&#39;"}[c])); }
function enc(v) { return encodeURIComponent(v); }
function when(iso) { return "W(" + iso + ")"; }
function T(k, d) { return d ? k + JSON.stringify(d) : k; }
var PWR_LIST = 5;
eval(grab("powerWaitList"));
assert.equal(powerWaitList(undefined), "");
assert.equal(powerWaitList([]), "");
let h = powerWaitList([{id:"task a/1", name:"<img src=x onerror=1>", since:"2026-12-16T18:00:00Z"}, {id:"task_gone", name:"", since:"2026-12-16T19:00:00Z"}]);
assert.ok(h.startsWith('<span class="pwr-tasks">'));
assert.ok(h.includes('<a href="#/tasks/task%20a%2F1" data-tip="pwr.waiting_since{&quot;t&quot;:&quot;W(2026-12-16T18:00:00Z)&quot;}">&lt;img src=x onerror=1&gt;</a>'), h);
assert.ok(!h.includes("<img"), "name not escaped");
assert.ok(h.includes('<span class="pwr-gone" tabindex="0" data-tip="pwr.waiting_gone_tip">pwr.waiting_gone</span>'), h);
assert.ok(!h.includes("task_gone"), "deleted task linked");
assert.equal((h.match(/class="pwr-sep"/g)||[]).length, 1);
const many = [];
for (let i = 0; i < 8; i++) many.push({id:"t"+i, name:i === 6 ? "" : "n"+i, since:"2026-12-16T18:00:00Z"});
h = powerWaitList(many);
assert.equal((h.match(/<a /g)||[]).length, 5);
assert.ok(!h.includes("#/tasks/t5"));
assert.ok(h.includes('<span class="pwr-more" tabindex="0" data-tip="n5\npwr.waiting_gone\nn7">pwr.waiting_more{&quot;n&quot;:3}</span>'), h);
console.log("ok");
`
	cmd := exec.Command(node, "-e", script)
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "ok") {
		t.Fatalf("%v\n%s", err, out)
	}
	en, zh := loadDict(t, "en"), loadDict(t, "zh-CN")
	for _, k := range []string{"pwr.waiting_since", "pwr.waiting_gone", "pwr.waiting_gone_tip", "pwr.waiting_more", "pwr.waiting_sep"} {
		if en[k] == "" || zh[k] == "" {
			t.Errorf("missing i18n %s", k)
		}
	}
	for _, k := range []string{"pwr.waiting_since"} {
		if !strings.Contains(en[k], "{t}") || !strings.Contains(zh[k], "{t}") {
			t.Errorf("%s lacks {t}", k)
		}
	}
	if !strings.Contains(en["pwr.waiting_more"], "{n}") || !strings.Contains(zh["pwr.waiting_more"], "{n}") {
		t.Error("pwr.waiting_more lacks {n}")
	}
	if !strings.Contains(cssSource(t), "#set-power .pwr-tasks {") {
		t.Error("styles.css lacks .pwr-tasks")
	}
}
