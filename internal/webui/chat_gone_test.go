package webui

import (
	"strings"
	"testing"
)

// TestChatGoneStopsSending runs bindChat under node with an o.onGone hook (the 会话 page):
// a read that says 404 calls onGone once, stops polling, keeps the typed text and disables
// send; later loads and sends ask nothing. A send that says 404 (deleted before the list
// noticed) goes the same way without an error line. Without onGone (a run's chat) a read
// or send 404 starts over from the run (o.onReset once, text kept, next send creates).
func TestChatGoneStopsSending(t *testing.T) {
	js := appJS(t)
	start := strings.Index(js, "\n  function bindChat(")
	if start < 0 {
		t.Fatal("bindChat not found")
	}
	end := strings.Index(js[start+20:], "\n  function") + start + 20
	if end < start+20 {
		t.Fatal("bindChat not found")
	}
	if !strings.Contains(js, "onReset: function () { rcResetNote(sec); }") || !strings.Contains(js, `id="rc-reset"`) {
		t.Fatal("a run's chat doesn't explain a conversation deleted elsewhere")
	}
	if !strings.Contains(js, "onGone: function () { csGone(sec, s.id, drafts ? drafts.gone() : []); }") || !strings.Contains(js, "csListWatch.check = chat.load;") {
		t.Fatal("the 会话 page doesn't mark a session deleted elsewhere in place")
	}
	runNode(t, `
function El(id) { this.id = id; this.children = []; this.attrs = {}; this.style = {}; this.on = {}; this.classList = { contains: function (c) { return c === "rc-turn"; } }; this.hidden = false; this.value = ""; this.disabled = false; this.textContent = ""; }
El.prototype.addEventListener = function (k, f) { this.on[k] = f; };
El.prototype.setAttribute = function (k, v) { this.attrs[k] = v; };
El.prototype.getAttribute = function (k) { return this.attrs[k] == null ? null : this.attrs[k]; };
El.prototype.appendChild = function (c) { this.children.push(c); c.parent = this; return c; };
El.prototype.replaceChild = function (n, o) { this.children[this.children.indexOf(o)] = n; };
El.prototype.remove = function () {};
Object.defineProperty(El.prototype, "firstElementChild", { get: function () { return this.children[0] || null; } });
Object.defineProperty(El.prototype, "lastElementChild", { get: function () { return this.children[this.children.length - 1] || null; } });
Object.defineProperty(El.prototype, "innerHTML", { set: function (h) { this.children = []; this._h = h; var m = /data-turn="(\d+)"/.exec(h); if (m) { this.firstChild = new El(); this.firstChild.attrs["data-turn"] = m[1]; } }, get: function () { return this._h || ""; } });
var els;
function fresh() { els = {}; ["#rc-thread", "#rc-form", "#rc-in", "#rc-send", "#rc-meta", "#rc-err", "#rc-noweb", "#rc-sep"].forEach(function (k) { els[k] = new El(k); }); }
var sec = new El("sec");
function $(sel, root) { if (els[sel]) return els[sel]; var m = /data-turn="(\d+)"/.exec(sel); if (m) return els["#rc-thread"].children.filter(function (c) { return c.attrs["data-turn"] === m[1]; })[0] || null; return null; }
function $$() { return []; }
var document = { contains: function () { return true; }, createElement: function () { return new El(); } };
var window = { innerHeight: 800 };
function Blob(p) { this.size = p[0].length; }
function T(k) { return k; } function esc(s) { return String(s); } function num(n) { return String(n); } function usd(n) { return String(n); } function enc(s) { return s; }
function draftLoad() { return null; } function draftSave() {} function draftClear() { cleared++; } function copyText() { return Promise.resolve(); } function fail() {} function stopRun() { return Promise.resolve(); }
function errorState(m) { return m; } function rcErrText(e) { return "ERR " + e.message; }
function rcCtxHtml() { return ""; }
function rcBusy(st) { return st === "running" || st === "queued"; }
function rcTurnHtml(t) { return '<article class="rc-turn" data-turn="' + t.index + '">' + t.status + "</article>"; }
function rcTurns(s) { return (s.turn_list || []).filter(function (t) { return t.index > 0; }); }
var streams = 0; function rcStream() {} function stopChatStream() { streams++; } function rcElapsed() {} function rcRestoreUndoCheck() {}
var rcTick = 1, RC_POLL_MS = 1500;
var stops = 0; function livePoll() {} function stopPoll() { stops++; }
function capRefreshSession() {}
var requests = [], status = 200, cleared = 0;
function api(path, o) {
  requests.push((o && o.method ? o.method + " " : "") + path);
  if (status === 404) { var e = new Error("gone"); e.status = 404; return Promise.reject(e); }
  return Promise.resolve({ id: "chat_1", sig: "s1", status: "idle", turns: 1, turn_list: [{ index: 1, status: "succeeded" }] });
}
eval(SECTION);
var bad = [];
function ok(c, m) { if (!c) bad.push(m); }
var tick = function () { return new Promise(function (r) { setImmediate(r); }); };
function submit() { els["#rc-form"].on.submit({ preventDefault: function () {} }); }
(async function () {
  // a running session deleted elsewhere: its read says 404
  fresh(); var gone = 0;
  var pre = { id: "chat_1", sig: "s0", status: "running", turns: 0, turn_list: [{ index: 1, status: "running", run_id: "r1" }] };
  var c = bindChat(sec, { id: "chat_1", key: "k", pre: pre, onGone: function () { gone++; } });
  els["#rc-in"].value = "half typed"; els["#rc-in"].on.input();
  status = 404; await c.load(); await c.load();
  ok(gone === 1, "onGone calls " + gone);
  ok(stops >= 1 && streams >= 1, "poll / stream not stopped " + stops + " " + streams);
  ok(els["#rc-send"].disabled === true, "send enabled after gone");
  ok(els["#rc-in"].value === "half typed" && cleared === 0, "typed text lost");
  var n = requests.length; status = 200; await c.load(); submit(); await tick(); await tick();
  ok(requests.length === n, "asked after gone: " + requests.slice(n));
  // an idle session whose send says 404 (deleted before the list noticed)
  fresh(); gone = 0; requests = [];
  c = bindChat(sec, { id: "chat_1", key: "k", pre: { id: "chat_1", sig: "s1", status: "idle", turns: 1, turn_list: [{ index: 1, status: "succeeded" }] }, onGone: function () { gone++; } });
  els["#rc-in"].value = "hello"; els["#rc-in"].on.input();
  ok(els["#rc-send"].disabled === false, "send disabled before");
  status = 404; submit(); await tick(); await tick(); await tick();
  ok(requests[0] === "POST /api/chat-sessions/chat_1/turns" && gone === 1, "send 404 not gone " + gone + " " + requests);
  ok(els["#rc-err"].textContent === "" && els["#rc-send"].disabled === true && els["#rc-in"].value === "hello", "send 404 state " + els["#rc-err"].textContent);
  // a run's chat (no onGone): a send 404 starts over from the run instead of failing on
  // every send; onReset is told once, the typed text stays, no error line
  fresh(); requests = []; var resets = 0;
  c = bindChat(sec, { id: "chat_1", key: "k", pre: { id: "chat_1", sig: "s1", status: "idle", turns: 1, turn_list: [{ index: 1, status: "succeeded" }] },
    create: function () { requests.push("CREATE"); return Promise.resolve({ id: "chat_2" }); }, onReset: function () { resets++; } });
  els["#rc-in"].value = "hello"; els["#rc-in"].on.input();
  submit(); await tick(); await tick(); await tick();
  ok(resets === 1 && els["#rc-err"].textContent === "", "run chat send 404: resets " + resets + " err " + els["#rc-err"].textContent);
  ok(els["#rc-in"].value === "hello" && els["#rc-send"].disabled === false && els["#rc-thread"].children.length === 0, "run chat send 404 state");
  // the next send makes a new conversation from the run
  status = 200; n = requests.length; submit(); await tick(); await tick(); await tick(); await tick();
  ok(requests[n] === "CREATE" && requests[n + 1] === "POST /api/chat-sessions/chat_2/turns", "no new conversation: " + requests.slice(n));
  // a read 404 resets the same way (stops a poll that was running)
  fresh(); resets = 0; stops = 0;
  c = bindChat(sec, { id: "chat_1", key: "k", pre: pre, onReset: function () { resets++; } });
  status = 404; await c.load();
  ok(resets === 1 && stops >= 1, "run chat read 404: resets " + resets + " stops " + stops);
  n = requests.length; await c.load();
  ok(requests.length === n, "read after reset asked " + requests.slice(n));
  if (bad.length) { console.error(bad.join("\n")); process.exit(1); }
})().catch(function (e) { console.error(e); process.exit(1); });
`, map[string]string{"SECTION": js[start:end]})
}
