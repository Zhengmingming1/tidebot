package webui

import (
	"strings"
	"testing"
)

// Autofill hints wait for a press to finish: leaving a field fires "change" on
// pointerdown, and a hint inserted then pushed the button under the pointer down
// 18.5px, so pointerup landed outside and the click (试一下 / 创建 / 保存) was lost
// (Playwright: 4/12 clicks registered before, 12/12 after). Keyboard and idle
// updates still apply at once, queued ones keep their order, and links / chips in a
// deferred hint are wired to the node that was actually drawn.
func TestAutofillWaitsForPress(t *testing.T) {
	js := appJS(t)
	i := strings.Index(js, "  var pressQ = [], pressHeld = false;")
	if i < 0 {
		t.Fatal("no press queue")
	}
	j := strings.Index(js[i:], "  function afterPress(")
	k := strings.Index(js[i+j:], "\n  }\n")
	if j < 0 || k < 0 {
		t.Fatal("no afterPress")
	}
	src := js[i : i+j+k+4]
	note := fnSrc(t, js, "wirePluginAutofill")
	for _, want := range []string{
		`var note = function (k, html, tone, wire) {`,
		`afterPress(function () {`,
		`if (wire) wire(n);`,
		`var b = $("[data-af-allow]", n); if (b)`,
		`$$("[data-feed]", n).forEach(`,
		`afterPress(function () { mailNote.className = "af-note on";`,
	} {
		if !strings.Contains(note, want) {
			t.Errorf("wirePluginAutofill lost %q", want)
		}
	}
	if strings.Contains(note, `$$("[data-feed]", root)`) || strings.Contains(note, `'[data-af-allow="' + field + '"]', root)`) {
		t.Error("hint controls still looked up in the form before the hint is drawn")
	}
	runNode(t, `
var L = {}, timers = [];
var document = { addEventListener: function (ev, fn) { (L[ev] = L[ev] || []).push(fn); } };
var window = { addEventListener: function (ev, fn) { (L["w" + ev] = L["w" + ev] || []).push(fn); } };
function setTimeout(fn) { timers.push(fn); }
function fire(ev) { (L[ev] || []).forEach(function (f) { f({}); }); }
function tick() { var t = timers; timers = []; t.forEach(function (f) { f(); }); }
eval(SRC);
var bad = [], log = [];
function ok(c, m) { if (!c) bad.push(m); }
afterPress(function () { log.push("idle"); });
ok(log.join() === "idle", "idle update deferred");
fire("pointerdown");
afterPress(function () { log.push("a"); });
afterPress(function () { log.push("b"); });
ok(log.join() === "idle", "update applied during press: " + log);
fire("pointerup");
afterPress(function () { log.push("c"); });
ok(log.join() === "idle", "applied before the click was dispatched");
tick();
ok(log.join() === "idle,a,b,c", "order " + log);
afterPress(function () { log.push("d"); });
ok(log.join() === "idle,a,b,c,d", "queue not drained");
fire("pointerdown"); afterPress(function () { log.push("e"); }); fire("pointerup");
fire("pointerdown"); tick();
ok(log.join() === "idle,a,b,c,d", "flushed while a second press is held");
fire("pointercancel"); tick();
ok(log.join() === "idle,a,b,c,d,e", "cancelled press keeps the update " + log);
fire("pointerdown"); afterPress(function () { log.push("f"); }); fire("wblur"); tick();
ok(log.join() === "idle,a,b,c,d,e,f", "release outside the window drops the update");
console.error = function () {};
fire("pointerdown"); afterPress(function () { throw new Error("y"); }); afterPress(function () { log.push("g"); }); fire("pointerup"); tick();
ok(log[log.length - 1] === "g", "one bad update stops the rest");
if (bad.length) { process.stderr.write(bad.join("\n")); process.exitCode = 1; }
`, map[string]string{"SRC": src})
}
