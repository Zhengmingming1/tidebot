package webui

import (
	"strings"
	"testing"
)

// TestChatActionsFindGone: on the 会话 page an action's answer may be the first to find
// the session deleted elsewhere, or come back after the page learned it. bindChat's 权限 /
// 推理强度 changes that say 404 not_found go the way a read does (onGone once, no error
// line; a run's chat starts over), while a 404 without that code (a route not available)
// stays an ordinary error. The 能力 dialog closes and hands over to the page instead of
// showing "会话不存在". 删除 that finds the session gone counts as done; 存为任务 / 能力 /
// 外部工具 say nothing and their buttons stay off (chat.lost / chat.isGone).
func TestChatActionsFindGone(t *testing.T) {
	js := appJS(t)
	start := strings.Index(js, "\n  function bindChat(")
	if start < 0 {
		t.Fatal("bindChat not found")
	}
	end := strings.Index(js[start+20:], "\n  function") + start + 20
	if end < start+20 {
		t.Fatal("bindChat not found")
	}
	for _, want := range []string{
		`.then(done, function (x) { if (rcGone404(x)) done(); else throw x; });`,
		`.catch(function (x) { b.disabled = chat.isGone(); if (!x.auth) toast(rcErrText(x), true); });`,
		`.catch(lostOr(fail)).then(function () { b.disabled = chat.isGone(); });`,
		`capGrantsDialog(s.id,chat.lost).catch(lostOr(fail))`,
		`tmp.firstChild.disabled = chat.isGone();`,
		`}, chat.lost).catch(fail);`,
	} {
		if !strings.Contains(js, want) {
			t.Fatalf("a head action of the 会话 page doesn't handle a session deleted elsewhere: missing %s", want)
		}
	}
	src := fnSrc(t, js, "rcGone404") + fnSrc(t, js, "csCapsDialog") + js[start:end]
	runNode(t, `
function CL() { this.s = {}; } CL.prototype.toggle = function (c, on) { this.s[c] = !!on; }; CL.prototype.contains = function (c) { return c === "rc-turn"; };
function El(id) { this.id = id; this.children = []; this.attrs = {}; this.style = {}; this.on = {}; this.classList = new CL(); this.hidden = false; this.value = ""; this.disabled = false; this.textContent = ""; }
El.prototype.addEventListener = function (k, f) { this.on[k] = f; };
El.prototype.setAttribute = function (k, v) { this.attrs[k] = v; };
El.prototype.getAttribute = function (k) { return this.attrs[k] == null ? null : this.attrs[k]; };
El.prototype.appendChild = function (c) { this.children.push(c); return c; };
El.prototype.replaceChild = function () {};
Object.defineProperty(El.prototype, "lastElementChild", { get: function () { return this.children[this.children.length - 1] || null; } });
Object.defineProperty(El.prototype, "innerHTML", { set: function (h) { this.children = []; this._h = h; }, get: function () { return this._h || ""; } });
var els;
function fresh() {
  els = {}; ["#rc-thread", "#rc-form", "#rc-in", "#rc-send", "#rc-meta", "#rc-err", "#rc-noweb", "#rc-sep", "#rc-mode", "#rc-effort"].forEach(function (k) { els[k] = new El(k); });
  els["#rc-mode"].parentNode = new El("ml"); els["#rc-mode"].value = "edit"; els["#rc-effort"].parentNode = new El("el");
}
var sec = new El("sec");
function $(sel) { return els[sel] || null; }
function $$() { return []; }
var document = { contains: function () { return true; }, createElement: function () { return new El(); }, activeElement: null };
var window = { innerHeight: 800 };
function T(k) { return k; } function esc(s) { return String(s); } function num(n) { return String(n); } function usd(n) { return String(n); } function enc(s) { return s; } function ic() { return ""; }
function draftLoad() { return null; } function draftSave() {} function draftClear() {} function fail() {} function toast() { toasts++; }
function errorState(m) { return m; } function rcFitSelect() {}
function rcCtxHtml() { return ""; }
function rcBusy(st) { return st === "running" || st === "queued"; }
function rcTurnHtml(t) { return "<article>" + t.status + "</article>"; }
function rcTurns(s) { return (s.turn_list || []).filter(function (t) { return t.index > 0; }); }
function Blob(p) { this.size = p[0].length; }
function rcStream() {} function stopChatStream() {} function rcElapsed() {} function rcRestoreUndoCheck() {}
var rcTick = 1, RC_POLL_MS = 1500; function livePoll() {} function stopPoll() {}
function capRefreshSession() {}
var requests = [], answer = null, toasts = 0, state = { dict: {} };
function api(path, o) {
  requests.push((o && o.method ? o.method + " " : "") + path);
  if (path === "/api/skills") return Promise.resolve([]);
  if (o && o.method && answer) { var e = new Error("gone"); e.status = answer.status; e.data = answer.data; return Promise.reject(e); }
  return Promise.resolve({ id: "chat_1", sig: "s1", status: "idle", turns: 1, effort: "high", permission_mode: "read", turn_list: [{ index: 1, status: "succeeded" }] });
}
eval(SRC);
var bad = [];
function ok(c, m) { if (!c) bad.push(m); }
var tick = function () { return new Promise(function (r) { setImmediate(r); }); };
var idle = { id: "chat_1", sig: "s1", status: "idle", turns: 1, effort: "", permission_mode: "edit", turn_list: [{ index: 1, status: "succeeded" }] };
var GONE = { status: 404, data: { code: "not_found", error: "session not found" } };
(async function () {
  ok(rcGone404(GONE) && !rcGone404({ status: 404, data: { error: "not available" } }) && !rcGone404({ status: 409, data: { code: "busy" } }) && !rcGone404(null), "rcGone404");
  // 推理强度 changed after the session was deleted elsewhere
  fresh(); var gone = 0;
  var c = bindChat(sec, { id: "chat_1", key: "k", pre: idle, onGone: function () { gone++; } });
  els["#rc-in"].value = "half"; els["#rc-in"].on.input();
  answer = GONE; els["#rc-effort"].value = "high"; els["#rc-effort"].on.change(); await tick(); await tick(); await tick();
  ok(gone === 1 && c.isGone(), "effort 404: onGone " + gone);
  ok(els["#rc-err"].textContent === "", "effort 404 error line " + els["#rc-err"].textContent);
  ok(els["#rc-effort"].disabled && els["#rc-mode"].disabled && els["#rc-send"].disabled, "controls on after gone");
  ok(els["#rc-effort"].value === "" && els["#rc-in"].value === "half", "effort / text not kept");
  var n = requests.length; await c.load(); ok(requests.length === n, "read after gone");
  c.lost(); ok(gone === 1, "lost twice calls onGone again");
  // 权限 changed (to read: no sandbox check) after the delete
  fresh(); gone = 0;
  c = bindChat(sec, { id: "chat_1", key: "k", pre: idle, onGone: function () { gone++; } });
  els["#rc-mode"].value = "read"; els["#rc-mode"].on.change(); await tick(); await tick(); await tick(); await tick();
  ok(gone === 1 && els["#rc-err"].textContent === "" && els["#rc-mode"].value === "edit", "mode 404: onGone " + gone + " err " + els["#rc-err"].textContent + " mode " + els["#rc-mode"].value);
  // a 404 that is not about the session (route not available) stays an error
  fresh(); gone = 0;
  c = bindChat(sec, { id: "chat_1", key: "k", pre: idle, onGone: function () { gone++; } });
  answer = { status: 404, data: { error: "not available" } }; els["#rc-effort"].value = "low"; els["#rc-effort"].on.change(); await tick(); await tick(); await tick();
  ok(gone === 0 && !c.isGone() && els["#rc-err"].textContent === "gone" && !els["#rc-effort"].disabled, "plain 404: gone " + gone + " err " + els["#rc-err"].textContent);
  // a run's chat (no onGone) starts over instead
  fresh(); var resets = 0;
  c = bindChat(sec, { id: "chat_1", key: "k", pre: idle, onReset: function () { resets++; } });
  answer = GONE; els["#rc-effort"].value = "high"; els["#rc-effort"].on.change(); await tick(); await tick(); await tick();
  ok(resets === 1 && els["#rc-err"].textContent === "" && !c.isGone(), "run chat effort 404: resets " + resets);
  // 能力 dialog saved after the delete: closes, hands over, no error line
  var root = new El("root"), closed = 0, handed = 0, saved = 0, okBtn = new El("ok"), errEl = new El("err");
  $ = function (sel) { return sel === "#cs-caps-ok" ? okBtn : sel === "#cs-caps-err" ? errEl : null; };
  $$ = function () { return [{ checked: true, value: "sk1", getAttribute: function () { return "skill"; } }]; };
  modal = function (html, mount) { mount(root, function () { closed++; }); };
  var open = function (ans, onGone) { answer = ans; closed = handed = saved = 0; errEl.textContent = ""; okBtn.disabled = false;
    return csCapsDialog({ id: "chat_1", bindings: [] }, function () { saved++; }, onGone).then(function () { okBtn.on.click({ currentTarget: okBtn }); return tick(); }).then(tick); };
  await open(GONE, function () { handed++; });
  ok(closed === 1 && handed === 1 && saved === 0 && errEl.textContent === "", "caps 404: closed " + closed + " handed " + handed + " err " + errEl.textContent);
  await open({ status: 409, data: { code: "busy" } }, function () { handed++; });
  ok(closed === 0 && handed === 0 && errEl.textContent === "gone" && !okBtn.disabled, "caps 409: closed " + closed + " err " + errEl.textContent);
  await open(GONE);
  ok(closed === 0 && errEl.textContent === "gone", "caps 404 without onGone");
  ok(toasts === 0, "toasted " + toasts);
  if (bad.length) { console.error(bad.join("\n")); process.exit(1); }
})().catch(function (e) { console.error(e); process.exit(1); });
`, map[string]string{"SRC": src})
}
