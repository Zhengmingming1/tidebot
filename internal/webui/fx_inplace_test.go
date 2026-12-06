package webui

import (
	"strings"
	"testing"
)

// Saving the display currency / rate refreshed the whole settings page 400 ms later. That
// wiped what you had started typing into the daily cap (change the rate, click the cap,
// type: 0/4 kept, focus dropped) and repainted any page you had moved to meanwhile (go to
// 运行 and type into its search box: 0/4). Only the cap's symbol and amount depend on the
// currency, so fxRepaint updates them in place and leaves a cap being edited alone.
func TestFxRepaintInPlace(t *testing.T) {
	js := appJS(t)
	src := cutBlock(t, js, "  function fxRepaint(bud, st) {", "\n  }\n")
	runNode(t, `
function El(v) { this.value = v; this.defaultValue = v; this.textContent = ""; }
var lab = new El(""), inp = new El("10"), other = new El("");
var bud = {}, onPage = true;
var document = { activeElement: other, contains: function (n) { return n === bud && onPage; } };
function $(sel, root) { if (root !== bud) throw new Error("not scoped to the budgets box: " + sel); return sel === "#set-g_usd > span" ? lab : sel === '[data-bud="g_usd"]' ? inp : null; }
function T(k) { return k === "set.g_usd" ? "Daily cap" : k; }
function curSym(c) { return c === "CNY" ? "¥" : "$"; }
eval(SRC);
var bad = [];
var cny = { fx: { display: "CNY" }, budgets: [{ scope: "task", period: "day", max_usd: 3 }, { scope: "global", period: "day", max_usd: 71 }] };
fxRepaint(bud, cny);
if (lab.textContent !== "Daily cap (¥)") bad.push("label: " + lab.textContent);
if (inp.value !== "71" || inp.defaultValue !== "71") bad.push("cap not converted: " + inp.value);
document.activeElement = inp; fxRepaint(bud, { fx: { display: "USD" }, budgets: [{ scope: "global", period: "day", max_usd: 10 }] });
if (inp.value !== "10") bad.push("focused but untouched cap not updated: " + inp.value);
inp.value = "5"; fxRepaint(bud, cny);
if (inp.value !== "5") bad.push("overwrote the cap being typed: " + inp.value);
if (lab.textContent !== "Daily cap (¥)") bad.push("label not updated while typing");
document.activeElement = other; inp.value = inp.defaultValue = "10"; fxRepaint(bud, { fx: { display: "USD" }, budgets: [] });
if (inp.value !== "") bad.push("no cap should show empty: " + inp.value);
onPage = false; lab.textContent = "x"; fxRepaint(bud, cny);
if (lab.textContent !== "x") bad.push("touched a page no longer shown");
fxRepaint(null, cny); fxRepaint(bud, null);
if (bad.length) { process.stderr.write(bad.join("\n")); process.exitCode = 1; }
`, map[string]string{"SRC": src})
}

// The currency save no longer schedules a whole-page refresh; the cap remembers what was
// saved so a later currency change can tell an edit from a stale value.
func TestFxSaveNoPageRefresh(t *testing.T) {
	js := appJS(t)
	if strings.Contains(js, "setTimeout(refresh, 400)") {
		t.Error("currency save still refreshes whatever page is shown 400 ms later")
	}
	for _, want := range []string{`api("/api/settings", { fresh: true }).then(function (s2) { fxRepaint(bud, s2); }`, `inp.defaultValue = v; savedMark(inp);`} {
		if !strings.Contains(js, want) {
			t.Errorf("app.js missing %s", want)
		}
	}
}

// In a stacked field the saved mark goes into the label line; appended under the input it
// was a row of its own and pushed the daily cap down 25px right after a currency save.
func TestSavedMarkInLabelLine(t *testing.T) {
	js := appJS(t)
	src := cutBlock(t, js, "  function savedMark(el) {", "\n  }\n")
	runNode(t, `
function N(tag, cls) { this.tagName = tag; this.cls = cls || ""; this.kids = []; this.classList = { contains: (c) => this.cls.split(" ").indexOf(c) >= 0, add: function () {}, remove: function () {} }; }
N.prototype.setAttribute = function () {};
N.prototype.appendChild = function (k) { this.kids.push(k); k.parentNode = this; return k; };
Object.defineProperty(N.prototype, "firstElementChild", { get: function () { return this.kids[0] || null; } });
var document = { createElement: function (t) { return new N(t.toUpperCase()); } };
function $(sel, root) { return root.kids.filter(function (k) { return k.className === "saved-mark"; })[0] || null; }
function T(k) { return k; }
eval(SRC);
var bad = [];
var field = new N("LABEL", "field"), lab = field.appendChild(new N("SPAN")), sel = field.appendChild(new N("SELECT"));
sel.closest = function () { return field; };
savedMark(sel); savedMark(sel);
if (field.kids.length !== 2) bad.push("mark added as a row under the input");
if (lab.kids.length !== 1 || lab.kids[0].textContent !== "set.saved") bad.push("mark not in the label line (once)");
var row = new N("DIV", "set-row"), btn = row.appendChild(new N("BUTTON"));
btn.closest = function () { return row; };
savedMark(btn);
if (row.kids.length !== 2) bad.push("settings row lost its mark");
if (bad.length) { process.stderr.write(bad.join("\n")); process.exitCode = 1; }
`, map[string]string{"SRC": src})
}
