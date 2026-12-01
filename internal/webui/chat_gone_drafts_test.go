package webui

import (
	"strings"
	"testing"
)

// TestChatGoneNamesDrafts: a session deleted elsewhere took its skill drafts along
// (they live in the session folder). The draft bar freezes — its buttons stay off even
// when an answer of ours comes back late, later reads and session repaints are
// ignored, no error toast — and hands back the unsaved drafts from the last known state
// (nothing left to ask). The gone bar names them on a second line; none, no line.
func TestChatGoneNamesDrafts(t *testing.T) {
	js := appJS(t)
	for _, want := range []string{
		`onGone: function () { csGone(sec, s.id, drafts ? drafts.gone() : []); }`,
		`id="cs-gone-dr"`,
		`class="cs-gone-txt"`,
	} {
		if !strings.Contains(js, want) {
			t.Fatalf("a session deleted elsewhere doesn't name its drafts: missing %s", want)
		}
	}
	for _, lang := range []string{"zh-CN", "en"} {
		b, err := Static.ReadFile("static/i18n/" + lang + ".json")
		if err != nil || !strings.Contains(string(b), `"cs.gone_drafts"`) || !strings.Contains(string(b), `"cs.gone_drafts_tip"`) {
			t.Fatalf("%s: no cs.gone_drafts text %v", lang, err)
		}
	}
	css, err := Static.ReadFile("static/styles.css")
	if err != nil || !strings.Contains(string(css), ".cs-gone-txt{") {
		t.Fatalf("no .cs-gone-txt style %v", err)
	}
	src := fnSrc(t, js, "csDraftList") + fnSrc(t, js, "csDraftUnsaved") + fnSrc(t, js, "csNameList") + fnSrc(t, js, "csGoneDrafts") + fnSrc(t, js, "csGone") + fnSrc(t, js, "csDraftBar")
	runNode(t, `
function El() { this.on = {}; this.hidden = false; this.innerHTML = ""; this.disabled = false; this.before = ""; }
El.prototype.addEventListener = function (k, f) { this.on[k] = f; };
El.prototype.insertAdjacentHTML = function (w, h) { this.before += h; };
var box = new El(), tune = new El(), form = new El(), newBtn = new El(), headBtn = new El(), haveGone = false;
function $(sel) {
  if (sel === "#cs-draft") return box; if (sel === "#cs-tune") return tune; if (sel === "#rc-form") return form;
  if (sel === "#cs-gone") return haveGone ? {} : null; if (sel === "#cs-gone-new") return newBtn;
  return null;
}
function $$(sel) { return sel.indexOf(".cs-head button") === 0 ? [headBtn] : []; }
function csRowGone() {}
function T(k, o) { return k + (o ? " " + JSON.stringify(o) : ""); }
function esc(s) { return String(s).replace(/</g, "&lt;"); } function enc(s) { return s; } function ic() { return ""; }
var toasts = 0; function toast() { toasts++; } function fail() {}
function csDraftRowHtml(x, first, ed, off, lost) { return x.skill_id + (off ? "[off]" : "[on]") + (lost ? "[gone]" : ""); } function csDraftFree() { return []; }
var state = { lang: "zh-CN" }, reads = 0, reply = null, pend = null;
function api(path, o) {
  reads++;
  if (o && o.method) return new Promise(function (res, rej) { pend = { res: res, rej: rej }; });
  return Promise.resolve(reply);
}
eval(SRC);
var bad = [];
function ok(c, m) { if (!c) bad.push(m); }
(async function () {
  var ses = { id: "chat_1", status: "idle", permission_mode: "edit", draft: { drafts: [
    { skill_id: "a", skill_name: "<A>", unsaved: true },
    { skill_id: "b", skill_name: "B", unsaved: false, saved: { no: 3, status: "pending" } }] } };
  var bar = csDraftBar({}, ses);
  ok(box.innerHTML === "a[on]b[on]", "bar " + box.innerHTML);
  // 保存为版本 is out when the session is deleted elsewhere
  box.on.click({ target: { closest: function (s) { return s === "[data-dr]" ? { disabled: false, getAttribute: function () { return "save"; }, closest: function () { return { getAttribute: function () { return "a"; } }; } } : null; } } });
  ok(box.innerHTML === "a[off]b[off]", "busy " + box.innerHTML);
  ok(box.innerHTML.indexOf("[gone]") < 0, "gone before the session went " + box.innerHTML);
  var u = bar.gone(), n = reads;
  ok(JSON.stringify(u) === JSON.stringify(["<A>"]), "unsaved " + JSON.stringify(u));
  ok(n === 1, "asked the server " + n + " times");
  ok(tune.disabled, "改技能 still on");
  // the late answer (the folder is gone: 404) must not turn the buttons back on or toast
  pend.rej({ status: 404, data: { code: "not_found" } });
  await new Promise(function (r) { setTimeout(r, 0); });
  ok(box.innerHTML === "a[off][gone]b[off][gone]", "buttons back on " + box.innerHTML);
  ok(toasts === 0, "toasted " + toasts);
  // repaints and clicks after that do nothing
  bar.session({ id: "chat_1", status: "idle", draft: { drafts: [] } });
  ok(box.innerHTML === "a[off][gone]b[off][gone]", "repaint " + box.innerHTML);
  tune.on.click();
  ok(reads === n, "改技能 asked " + (reads - n));
  // the gone bar: the main line, then the drafts line (names escaped)
  csGone({}, "chat_1", u);
  ok(headBtn.disabled, "head buttons on");
  ok(form.before.indexOf('id="cs-gone-dr"') > 0 && form.before.indexOf('cs.gone_drafts {"n":1,"l":"&lt;A>"}') > 0, "drafts line " + form.before);
  ok(form.before.indexOf('data-tip="cs.gone_drafts {"n":1,"l":"&lt;A>"} cs.gone_drafts_tip"') > 0, "drafts tip names them " + form.before);
  // no unsaved drafts: no second line
  form.before = "";
  csGone({}, "chat_2", []);
  ok(form.before.indexOf("cs.gone ") < 0 && form.before.indexOf(">cs.gone<") > 0 && form.before.indexOf("cs-gone-dr") < 0, "no drafts line " + form.before);
  form.before = ""; csGone({}, "chat_3");
  ok(form.before.indexOf("cs-gone-dr") < 0, "undefined drafts " + form.before);
  state.lang = "en";
  ok(csGoneDrafts(["a", "b", "c", "d", "e", "f"]).indexOf('"n":6,"l":"a, b, c, d, e…"') > 0, "long " + csGoneDrafts(["a", "b", "c", "d", "e", "f"]));
  ok(csGoneDrafts([]) === "" && csGoneDrafts(null) === "", "empty");
  if (bad.length) { console.error(bad.join("\n")); process.exitCode = 1; }
})();
`, map[string]string{"SRC": src})
}
