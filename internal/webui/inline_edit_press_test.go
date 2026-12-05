package webui

import (
	"strings"
	"testing"
)

// pressSrc is the shared press queue (pressQ … afterPress) cut out of app.js.
func pressSrc(t *testing.T, js string) string {
	t.Helper()
	i := strings.Index(js, "  var pressQ = [], pressHeld = false;")
	j := strings.Index(js[i:], "  function afterPress(")
	if i < 0 || j < 0 {
		t.Fatal("no press queue")
	}
	k := strings.Index(js[i+j:], "\n  }\n")
	return js[i : i+j+k+4]
}

// Task page inline edits: leaving the 4-row prompt editor by clicking something below it
// collapsed the editor on pointerdown and pulled the control up ~99px, and the save's
// repaint replaced the page while the button was still pressed (Playwright at 1024×655:
// 0/6 clicks on 复制路径 / 下次运行 / 运行记录 tab / 编辑 after editing, 6/6 after). The save
// now starts on blur, the editor goes away after the press, focus is never pulled back,
// and keyboard Enter / Esc still close at once.
func TestInlineEditKeepsClick(t *testing.T) {
	js := appJS(t)
	src := fnSrc(t, js, "inlineEdit")
	runNode(t, `
var L = {}, timers = [];
var document = { addEventListener: function (ev, fn) { (L[ev] = L[ev] || []).push(fn); } };
var window = { addEventListener: function () {} };
function setTimeout(fn) { timers.push(fn); }
function fire(ev) { (L[ev] || []).forEach(function (f) { f({}); }); }
function tick() { var t = timers; timers = []; t.forEach(function (f) { f(); }); }
function esc(s) { return s; } function T(k) { return k; } function keyLabel(k) { return k; }
function submitKey(e) { return e.ctrlKey; } var failed = []; function fail(e) { failed.push(e); }
eval(PRESS); eval(SRC);
function mk() {
  var cls = {}, ev = {}, inp = null;
  var el = { focused: 0, ev: ev, textContent: "old name",
    classList: { add: function (c) { cls[c] = 1; }, remove: function (c) { delete cls[c]; }, contains: function (c) { return !!cls[c]; } },
    addEventListener: function (n, f) { ev[n] = f; }, focus: function () { this.focused++; } };
  Object.defineProperty(el, "innerHTML", { set: function () {
    var iev = {};
    inp = { value: "", parentNode: el, iev: iev, focus: function () {}, select: function () {}, addEventListener: function (n, f) { iev[n] = f; } };
    el.inp = inp;
  } });
  var tc = "old name";
  Object.defineProperty(el, "textContent", { get: function () { return tc; }, set: function (v) { tc = v; if (inp) inp.parentNode = null; } });
  return el;
}
var $ = function (sel, el) { return el.inp; };
var bad = [];
function ok(c, m) { if (!c) bad.push(m); }
var saves = [], el = mk();
inlineEdit(el, true, function (v) { saves.push(v); return Promise.resolve(); });
el.ev.click();
ok(el.classList.contains("editing"), "editor not opened");
el.inp.value = "new name ";
fire("pointerdown"); el.inp.iev.blur();
ok(saves.join() === "new name", "save not started on blur: " + saves);
ok(el.classList.contains("editing") && el.textContent === "old name", "editor collapsed while the press is held");
fire("pointerup");
ok(el.classList.contains("editing"), "collapsed before the click was dispatched");
tick();
ok(!el.classList.contains("editing") && el.textContent === "new name", "editor left open after the press: " + el.textContent);
ok(el.focused === 0, "leaving pulled focus back to the field");
// keyboard: Enter closes at once and keeps focus on the field; Esc keeps the old text
var el2 = mk(), s2 = [];
inlineEdit(el2, false, function (v) { s2.push(v); return Promise.resolve(); });
el2.ev.click(); el2.inp.value = "typed";
el2.inp.iev.keydown({ key: "Enter", preventDefault: function () {}, stopPropagation: function () {} });
ok(s2.join() === "typed" && el2.textContent === "typed" && el2.focused === 1 && !el2.classList.contains("editing"), "Enter");
el2.ev.click(); el2.inp.value = "nope";
el2.inp.iev.keydown({ key: "Escape", preventDefault: function () {}, stopPropagation: function () {} });
ok(s2.length === 1 && el2.textContent === "typed", "Escape saved or changed the text");
// a failed save puts the old text back, also when it fails before the press ends
var el3 = mk();
inlineEdit(el3, false, function () { return Promise.reject(new Error("x")); });
el3.ev.click(); el3.inp.value = "broken";
fire("pointerdown"); el3.inp.iev.blur();
Promise.resolve().then(function () {}).then(function () {
  fire("pointerup"); tick();
  ok(el3.textContent === "old name", "failed save kept the new text: " + el3.textContent);
  ok(failed.length === 1, "failure not shown");
  if (bad.length) { process.stderr.write(bad.join("\n")); process.exitCode = 1; }
});
`, map[string]string{"PRESS": pressSrc(t, js), "SRC": src})
}

// The task page's actions wait for an inline save still in flight (clicking 立即运行 / 编辑 /
// 复制 is what ends the edit, so without it the run used the old prompt and the form showed
// the old name), and the repaint after the save waits for the press and only paints while
// the task is still the page shown.
func TestTaskInlineSaveOrder(t *testing.T) {
	js := appJS(t)
	for _, want := range []string{
		`afterPress(function () { if (taskHashIs(id)) refresh(); });`,
		`$("#t-run").addEventListener("click", saved(function () { return api(base + "/run"`,
		`$("#t-edit").addEventListener("click", saved(function () { taskFormModal(id); }));`,
		`$("#t-dup").addEventListener("click", saved(async function () {`,
	} {
		if !strings.Contains(js, want) {
			t.Errorf("task page lost %q", want)
		}
	}
	if strings.Contains(js, `return api(base, { method: "PUT", body: f }); }).then(function () { toast(T("ie.saved")); reload(); });`) {
		t.Error("inline save still repaints the task page at once")
	}
	i := strings.Index(js, "  function taskHashIs(")
	if i < 0 {
		t.Fatal("no taskHashIs")
	}
	line := js[i : i+strings.Index(js[i:], "\n")]
	runNode(t, `
function enc(s) { return encodeURIComponent(s); }
var location = { hash: "" };
eval(SRC);
var bad = [];
[["#/tasks/t1", true], ["#/tasks/t1/runs", true], ["#/tasks/t12", false], ["#/tasks/t12/runs", false], ["#/skills", false], ["#/tasks", false]].forEach(function (c) {
  location.hash = c[0];
  if (taskHashIs("t1") !== c[1]) bad.push(c[0]);
});
if (bad.length) { process.stderr.write("taskHashIs wrong for " + bad.join(", ")); process.exitCode = 1; }
`, map[string]string{"SRC": line})
}

// Spend page cap editor: leaving it by clicking 30 天 / 导出 / another cap lost the click
// (the save's soft refresh repainted the page mid-press; Playwright 0/4 → 4/4). The
// repaint waits until no press is held and no other cap editor is open, a saving editor
// does not count, and leaving by click never moves focus to the cap button.
func TestSpendCapKeepsClick(t *testing.T) {
	js := appJS(t)
	ed := fnSrc(t, js, "editCap")
	for _, want := range []string{
		`var undo = blur ? function () { afterPress(function () { back(false); }); } : back;`,
		`return save(v, blur).then(`,
		`new Promise(function (r) { afterPress(r); }).then(function () { return confirmDialog(`,
	} {
		if !strings.Contains(ed, want) {
			t.Errorf("editCap lost %q", want)
		}
	}
	if !strings.Contains(js, `capIdle().then(refresh).then(function () { var nb = $('[data-bcap="' + k + '"]'); if (nb && !blur) nb.focus(); });`) {
		t.Error("cap save repaints without waiting for the press")
	}
	runNode(t, `
var L = {}, timers = [], open = null;
var document = { addEventListener: function (ev, fn) { (L[ev] = L[ev] || []).push(fn); },
  querySelector: function (s) { if (s !== ".cap-in input:not(:disabled)") throw new Error("selector " + s); return open; } };
var window = { addEventListener: function () {} };
function setTimeout(fn) { timers.push(fn); }
function fire(ev) { (L[ev] || []).forEach(function (f) { f({}); }); }
function tick() { var t = timers; timers = []; t.forEach(function (f) { f(); }); }
eval(PRESS); eval(SRC);
var bad = [], done = 0;
function ok(c, m) { if (!c) bad.push(m); }
fire("pointerdown");
capIdle().then(function () { done++; });
fire("pointerup"); open = {}; tick();
setImmediate(function () {
  ok(done === 0, "repainted while the next cap editor is open");
  tick(); open = null; tick();
  setImmediate(function () {
    ok(done === 1, "never repainted after the editor closed");
    if (bad.length) { process.stderr.write(bad.join("\n")); process.exitCode = 1; }
  });
});
`, map[string]string{"PRESS": pressSrc(t, js), "SRC": fnSrc(t, js, "capIdle")})
}
