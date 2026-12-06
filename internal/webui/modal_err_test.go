package webui

import (
	"os"
	"strings"
	"testing"
)

// An error raised while a dialog is open used to float as a toast in the bottom-right corner,
// right over the dialog's footer at 1024×655: in the button editor "Write a prompt first."
// covered Save, and after filling in the prompt the click on Save hit the toast (Playwright:
// Save covered 4/4, saved 0/4 in zh-CN and en; after the fix 0/4 and 4/4). The error now
// shows inside the dialog, at the start of its footer.
func TestModalErrInline(t *testing.T) {
	js := appJS(t)
	src := cutBlock(t, js, "  function modalErr(msg) {", "\n  }\n") +
		cutBlock(t, js, "  function toast(msg, bad, undo, act, float) {", "\n  }\n")
	runNode(t, `
function El(tag, cls) { this.tagName = tag; this.className = cls || ""; this.kids = []; this.parent = null; this.attrs = {}; this.ls = {}; this.offsetParent = {}; this.textContent = ""; }
El.prototype.setAttribute = function (k, v) { this.attrs[k] = String(v); };
El.prototype.getAttribute = function (k) { return k in this.attrs ? this.attrs[k] : null; };
El.prototype.addEventListener = function (n, f) { (this.ls[n] = this.ls[n] || []).push(f); };
El.prototype.removeEventListener = function (n, f) { this.ls[n] = (this.ls[n] || []).filter(function (x) { return x !== f; }); };
El.prototype.fire = function (n) { (this.ls[n] || []).slice().forEach(function (f) { f({}); }); };
El.prototype.insertBefore = function (c, ref) { c.parent = this; var i = this.kids.indexOf(ref); if (i < 0) this.kids.push(c); else this.kids.splice(i, 0, c); };
El.prototype.appendChild = function (c) { c.parent = this; this.kids.push(c); };
El.prototype.remove = function () { if (this.parent) { var k = this.parent.kids; k.splice(k.indexOf(this), 1); this.parent = null; } };
Object.defineProperty(El.prototype, "firstChild", { get: function () { return this.kids[0] || null; } });
Object.defineProperty(El.prototype, "children", { get: function () { return this.kids; } });
Object.defineProperty(El.prototype, "classList", { get: function () { var e = this; return {
  contains: function (c) { return (" " + e.className + " ").indexOf(" " + c + " ") >= 0; },
  add: function (c) { e.className += " " + c; } }; } });
Object.defineProperty(El.prototype, "innerHTML", { set: function (h) { var e = this; e.html = h; e.kids = [];
  ["me-msg", "t-msg", "t-undo", "t-x"].forEach(function (c) { if (h.indexOf('class="' + c + '"') >= 0) e.appendChild(new El("SPAN", c)); }); } });
var body = new El("BODY"), root = new El("DIV"), box = null, foot = null, toastsBox = new El("DIV", "toasts");
function find(el, cls) { if (el.classList.contains(cls)) return el; for (var i = 0; i < el.kids.length; i++) { var r = find(el.kids[i], cls); if (r) return r; } return null; }
function all(el, cls, out) { out = out || []; if (el.classList.contains(cls)) out.push(el); el.kids.forEach(function (k) { all(k, cls, out); }); return out; }
function $(sel, scope) {
  if (sel === "#modal-root .modal") return find(root, "modal");
  if (sel === "#toasts") return toastsBox;
  if (sel.charAt(0) === ".") return find(scope, sel.slice(1)) || null;
  return null;
}
function $$(sel, scope) { return all(scope, sel.slice(1)); }
var document = { body: body, createElement: function (t) { return new El(t.toUpperCase()); },
  contains: function (x) { for (var p = x; p; p = p.parent) if (p === root) return true; return false; } };
function toastBox() { return toastsBox; } function ic() { return "<svg></svg>"; } function esc(s) { return s; } function T(k) { return k; }
function open() { root.kids = []; box = new El("DIV", "card modal"); var mid = new El("DIV", "actions"); foot = new El("DIV", "actions"); box.appendChild(mid); box.appendChild(foot); foot.appendChild(new El("BUTTON", "btn primary")); root.appendChild(box); }
eval(SRC);
var bad = [], floats = function () { return toastsBox.kids.length; };
(async function () {
  // no dialog: a normal floating toast
  toast("boom", true); if (floats() !== 1) bad.push("no dialog: not floated"); toastsBox.kids = [];

  // dialog open: the error goes to the start of the last .actions, not to the corner
  open(); toast("need prompt", true);
  var e = $(".modal-err", foot);
  if (!e || foot.kids[0] !== e) bad.push("error not at the start of the footer");
  if (floats()) bad.push("dialog error also floated");
  if (e && e.getAttribute("role") !== "alert") bad.push("no role=alert");
  if (e && $(".me-msg", e).textContent !== "need prompt") bad.push("message text");
  if (e && e.getAttribute("data-tip") !== "need prompt") bad.push("full text not in tooltip");

  // a second error replaces the first (one line, no stack)
  toast("need skill", true);
  if (all(foot, "modal-err").length !== 1 || $(".me-msg", $(".modal-err", foot)).textContent !== "need skill") bad.push("second error not replacing");

  // editing the form clears it
  box.fire("input"); if ($(".modal-err", foot)) bad.push("not cleared on input");
  toast("x", true); box.fire("change"); if ($(".modal-err", foot)) bad.push("not cleared on change");

  // the returned close removes it (offline notice style callers)
  var c = toast("y", true); c(); if ($(".modal-err", foot)) bad.push("close did not remove");

  // success and undo toasts still float; the offline notice (float) too
  toast("saved"); toast("deleted", false, function () {}); toast("offline", true, null, null, true);
  if (floats() !== 3 || $(".modal-err", foot)) bad.push("non-error / undo / float went inline");
  toastsBox.kids = [];

  // the discard bar is showing (footer hidden): float
  box.className += " discarding"; toast("z", true); if (floats() !== 1) bad.push("discarding: not floated"); toastsBox.kids = []; box.className = "card modal";
  foot.offsetParent = null; toast("z", true); if (floats() !== 1) bad.push("hidden footer: not floated"); toastsBox.kids = []; foot.offsetParent = {};

  // the dialog closes right after the error (fail(e); close()): it floats instead of being lost
  toast("save failed", true); root.kids = []; box.parent = null;
  await new Promise(function (r) { setTimeout(r, 5); });
  if (floats() !== 1 || $(".t-msg", toastsBox.kids[0]) === null) bad.push("closed dialog: error lost");
  if (bad.length) { process.stderr.write(bad.join("\n")); process.exitCode = 1; }
  process.exit(); // the undo toast's 10 s timer would keep node waiting
})();
`, map[string]string{"SRC": src})
}

// The offline notice never goes into a dialog: it must outlive it until the connection is back.
// The inline line has its style, and the footer keeps its height (no jump when it appears).
func TestModalErrWiring(t *testing.T) {
	js := appJS(t)
	if !strings.Contains(js, "var c = toast(e.message, true, null, null, true); net.toast") {
		t.Error("offline notice should float (float = true)")
	}
	if !strings.Contains(js, "if (bad && !undo && !float) { var inl = modalErr(msg); if (inl) return inl; }") {
		t.Error("toast should put dialog errors inline")
	}
	css, err := os.ReadFile("src/styles.css")
	if err != nil {
		t.Fatal(err)
	}
	s := string(css)
	for _, want := range []string{".modal .actions > .modal-err {", "margin-right: auto", "-webkit-line-clamp: 2", "color: var(--danger)", "line-height: 16px"} {
		if !strings.Contains(s, want) {
			t.Errorf("styles.css lacks %q", want)
		}
	}
}
