package webui

import (
	"strings"
	"testing"
)

// Rename a task inline and press Enter: the Enter also bubbled to the title, which opened
// the editor again at once, and the save's soft refresh then repainted the page and left the
// focus on <body>, so Enter / Tab did nothing (Playwright at 1024×655: name 0/4, prompt with
// Ctrl+Enter 0/4 kept the focus; after the fix 4/4 each, and leaving by a click elsewhere
// still leaves the focus off the title 4/4). softFocus() puts the focus back after a soft
// repaint when the repaint dropped it.
func TestSoftFocusBack(t *testing.T) {
	js := appJS(t)
	src := cutBlock(t, js, "  function softFocus() {", "\n  }\n")
	runNode(t, `
function El(attrs, tag) {
  this.attrs = attrs || {}; this.id = this.attrs.id || ""; this.tagName = tag || "H1";
  this.isConnected = true; this.ls = {}; this.focused = 0;
}
El.prototype.getAttribute = function (n) { return n === "id" ? (this.id || null) : (n in this.attrs ? this.attrs[n] : null); };
El.prototype.addEventListener = function (n, f) { this.ls[n] = f; };
El.prototype.removeEventListener = function (n) { delete this.ls[n]; };
El.prototype.focus = function () { this.focused++; document.activeElement = this; };
El.prototype.blur = function () { if (this.ls.blur) this.ls.blur(); document.activeElement = document.body; };
var body = new El({}, "BODY");
var pg = { kids: [], contains: function (x) { return this.kids.indexOf(x) >= 0; } };
var document = { body: body, activeElement: body, contains: function (x) { return x === body || pg.contains(x); } };
function page() { return pg; }
function $$(sel, root) { return root.kids.slice(); }
eval(SRC);
// repaint: the old nodes go (Chrome blurs the focused one while it is still connected).
function repaint(fresh) { var old = pg.kids; old.forEach(function (x) { if (document.activeElement === x) x.blur(); }); old.forEach(function (x) { x.isConnected = false; }); pg.kids = fresh; }
var bad = [], tick = function () { return Promise.resolve().then(function () {}); };
(async function () {
  var a = new El({ id: "ie-name" }); pg.kids = [a]; a.focus();
  var back = softFocus(); var b = new El({ id: "ie-name" }); repaint([new El({ id: "x" }), b]); await tick(); back();
  if (document.activeElement !== b) bad.push("focus not given back by id");

  var r = new El({ "data-href": "#/runs/r1" }, "A"); pg.kids = [r]; r.focus();
  back = softFocus(); var r2 = new El({ "data-href": "#/runs/r1" }, "A"); repaint([new El({ "data-href": "#/runs/r12" }, "A"), r2]); await tick(); back();
  if (document.activeElement !== r2) bad.push("row focus not given back");

  // left on purpose (blurred while still on the page): stays off
  a = new El({ id: "ie-name" }); pg.kids = [a]; a.focus();
  back = softFocus(); a.blur(); await tick(); b = new El({ id: "ie-name" }); repaint([b]); await tick(); back();
  if (b.focused) bad.push("focus pulled back after leaving on purpose");

  // focus moved to another control meanwhile: stays there
  a = new El({ id: "ie-name" }); var other = new El({ id: "t-run" }, "BUTTON"); pg.kids = [a, other]; a.focus();
  back = softFocus(); other.focus(); var other2 = new El({ id: "t-run" }, "BUTTON"); b = new El({ id: "ie-name" }); repaint([b, other2]); document.activeElement = other2; await tick(); back();
  if (b.focused) bad.push("focus stolen from another control");

  // not repainted (node still there): nothing to do
  a = new El({ id: "ie-name" }); pg.kids = [a]; a.focus(); back = softFocus(); await tick(); back();
  if (a.focused !== 1) bad.push("refocused a node that was never replaced");

  // focus outside the page, or on a node without a key: no-op
  document.activeElement = body; back = softFocus(); repaint([new El({ id: "ie-name" })]); back();
  var k = new El({}, "DIV"); pg.kids = [k]; k.focus(); back = softFocus(); var k2 = new El({}, "DIV"); repaint([k2]); await tick(); back();
  if (k2.focused) bad.push("focused a node with no key");

  // gone after the repaint: no throw
  a = new El({ id: "gone" }); pg.kids = [a]; a.focus(); back = softFocus(); repaint([]); await tick(); back();

  // a text field gets its caret back when the text is the same
  var t = new El({ id: "rq" }, "INPUT"); t.value = "Daily"; t.selectionStart = 2; t.selectionEnd = 3; pg.kids = [t]; t.focus();
  back = softFocus(); var t2 = new El({ id: "rq" }, "INPUT"); t2.value = "Daily"; t2.setSelectionRange = function (s, e) { this.sel = [s, e]; };
  repaint([t2]); await tick(); back();
  if (document.activeElement !== t2 || !t2.sel || t2.sel[0] !== 2 || t2.sel[1] !== 3) bad.push("caret not restored");
  if (bad.length) { process.stderr.write(bad.join("\n")); process.exitCode = 1; }
})();
`, map[string]string{"SRC": src})
}

// A soft route repaint takes softFocus first and gives the focus back once painted, only if
// it is still the newest route on the same address.
func TestSoftRouteRestoresFocus(t *testing.T) {
	js := appJS(t)
	route := cutBlock(t, js, "  function route(soft) {", "\n  }\n")
	for _, want := range []string{
		"var focusBack = soft ? softFocus() : null;",
		"if (rs === routeSeq && location.hash === lastHash) focusBack();",
	} {
		if !strings.Contains(route, want) {
			t.Errorf("route(): missing %q", want)
		}
	}
}

// Enter (or Mod+Enter for the prompt) that saves an inline edit stops there: bubbling on to
// the title it reopened the editor at once, and the save's repaint then wiped that editor.
func TestInlineEditEnterStaysClosed(t *testing.T) {
	js := appJS(t)
	src := cutBlock(t, js, "  function inlineEdit(el, multi, save) {", "\n  }\n")
	runNode(t, `
function Node(tag) { this.tagName = tag; this.ls = {}; this.classList = { s: {}, add: function (c) { this.s[c] = 1; }, remove: function (c) { delete this.s[c]; }, contains: function (c) { return !!this.s[c]; } }; }
Node.prototype.addEventListener = function (n, f) { (this.ls[n] = this.ls[n] || []).push(f); };
Node.prototype.fire = function (n, e) { (this.ls[n] || []).forEach(function (f) { f(e); }); };
var el = new Node("H1"), inp = null, opened = 0, saved = [];
Object.defineProperty(el, "innerHTML", { set: function () { inp = new Node("INPUT"); inp.parentNode = el; inp.value = ""; inp.focus = function () {}; inp.select = function () {}; opened++; } });
Object.defineProperty(el, "textContent", { get: function () { return this._t || "Old"; }, set: function (v) { this._t = v; if (inp) inp.parentNode = null; } });
el.focus = function () {};
function $(sel, root) { return inp; }
function esc(s) { return s; } function T(k) { return k; } function keyLabel(k) { return k; } function submitKey(e) { return e.ctrlKey; }
function afterPress(f) { f(); } function fail() {}
eval(SRC);
inlineEdit(el, false, function (v) { saved.push(v); return Promise.resolve(); });
el.fire("click", {});
inp.value = "New";
// keydown on the input, then bubbling to el unless stopped
var stopped = false, ev = { key: "Enter", preventDefault: function () {}, stopPropagation: function () { stopped = true; } };
inp.fire("keydown", ev);
if (!stopped) el.fire("keydown", ev);
var bad = [];
if (saved.join() !== "New") bad.push("not saved: " + saved.join());
if (opened !== 1) bad.push("editor opened again after Enter (" + opened + ")");
if (el.classList.contains("editing")) bad.push("still editing");
if (bad.length) { process.stderr.write(bad.join("\n")); process.exitCode = 1; }
`, map[string]string{"SRC": src})
}
