package webui

import (
	"strings"
	"testing"
)

// TestChatDeleteNamesUnsavedDrafts: 删除会话 asks the draft bar for a fresh draft state
// and names the drafts whose changes are not saved as a version (they live only in the
// session folder and go with it); saved / unchanged drafts are not named. A failed read
// falls back to the last known state; no draft bar asks nothing.
func TestChatDeleteNamesUnsavedDrafts(t *testing.T) {
	js := appJS(t)
	for _, want := range []string{
		`(drafts ? drafts.unsaved() : Promise.resolve([])).then(function (u) {`,
		`body: csDelBody(u), ok: T("cs.del"), danger: true`,
	} {
		if !strings.Contains(js, want) {
			t.Fatalf("删除会话 doesn't name unsaved drafts: missing %s", want)
		}
	}
	for _, lang := range []string{"zh-CN", "en"} {
		b, err := Static.ReadFile("static/i18n/" + lang + ".json")
		if err != nil || !strings.Contains(string(b), `"cs.del_drafts"`) || !strings.Contains(string(b), "{n}") {
			t.Fatalf("%s: no cs.del_drafts text %v", lang, err)
		}
	}
	src := fnSrc(t, js, "csDraftList") + fnSrc(t, js, "csDraftUnsaved") + fnSrc(t, js, "csDelBody") + fnSrc(t, js, "csNameList") + fnSrc(t, js, "csDraftBar")
	runNode(t, `
function El() { this.on = {}; this.hidden = false; this.innerHTML = ""; }
El.prototype.addEventListener = function (k, f) { this.on[k] = f; };
var box = new El(), tune = new El();
function $(sel) { return sel === "#cs-draft" ? box : sel === "#cs-tune" ? tune : null; }
function T(k, o) { return k + (o ? " " + JSON.stringify(o) : ""); }
function esc(s) { return String(s); } function enc(s) { return s; } function ic() { return ""; }
function toast() {} function fail() {} function csDraftRowHtml(x) { return x.skill_id; } function csDraftFree() { return []; }
var state = { lang: "zh-CN" }, reads = 0, reply = null, broken = false;
function api(path) { reads++; return broken ? Promise.reject(new Error("net")) : Promise.resolve(reply); }
eval(SRC);
var bad = [];
function ok(c, m) { if (!c) bad.push(m); }
(async function () {
  // the session read carried an old state: one draft, nothing unsaved
  var ses = { id: "chat_1", status: "idle", permission_mode: "edit", draft: { drafts: [{ skill_id: "a", skill_name: "A", unsaved: false }] } };
  var bar = csDraftBar({}, ses);
  ok(reads === 0, "took the drafts that came with the session, read " + reads);
  // since then a turn changed both drafts; one was saved afterwards
  reply = { drafts: [{ skill_id: "a", skill_name: "<A>", unsaved: true }, { skill_id: "b", skill_name: "B", unsaved: false, saved: { no: 3, status: "pending" } }, { skill_id: "c", unsaved: true }] };
  var u = await bar.unsaved();
  ok(reads === 1, "asked " + reads + " times");
  ok(JSON.stringify(u) === JSON.stringify(["<A>", "c"]), "unsaved " + JSON.stringify(u));
  var body = csDelBody(u);
  ok(body.indexOf("cs.del_body") === 0 && body.indexOf('cs.del_drafts {"n":2,"l":"<A>、c"}') > 0, "body " + body);
  ok(csDelBody([]) === "cs.del_body" && csDelBody(null) === "cs.del_body", "no drafts body " + csDelBody([]));
  state.lang = "en";
  ok(csDelBody(["a", "b", "c", "d", "e", "f"]).indexOf('"l":"a, b, c, d, e…"') > 0, "long list " + csDelBody(["a", "b", "c", "d", "e", "f"]));
  // the read fails: the last known state still names them
  broken = true;
  u = await bar.unsaved();
  ok(JSON.stringify(u) === JSON.stringify(["<A>", "c"]), "fallback " + JSON.stringify(u));
  // a session with no drafts at all
  ok(csDraftUnsaved(null).length === 0 && csDraftUnsaved({ drafts: [] }).length === 0, "empty");
  if (bad.length) { console.error(bad.join("\n")); process.exitCode = 1; }
})();
`, map[string]string{"SRC": src})
}
