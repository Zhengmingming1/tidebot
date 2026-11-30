package webui

import (
	"os"
	"strings"
	"testing"
)

// TestChatListLive runs the 会话 history column's refresh under node: a poke from the event
// stream asks with since=<sig>, {unchanged} touches nothing, a changed list replaces only the
// rows whose HTML moved (others are the same nodes, reordered), drops deleted rows, keeps the
// active row and focus, and an unmatched {unchanged} forgets the sig. rev pokes wait out the
// gap; busy pokes go at once; a poke while a request is out runs once after it.
func TestChatListLive(t *testing.T) {
	b, err := os.ReadFile("src/chat-page.js")
	if err != nil {
		t.Fatal(err)
	}
	src := strings.ReplaceAll(string(b), "\r\n", "\n")
	start := strings.Index(src, "  var csListLast = null;")
	end := strings.Index(src, "  function renderChat(")
	if start < 0 || end < start {
		t.Fatal("list section not found")
	}
	if !strings.Contains(src, `$$("#cs-list .cs-item").forEach(function (el, i) { if (list[i]) el._h = csItemHtml(list[i], s ? s.id : ""); });`) {
		t.Fatal("renderChat doesn't tag the first rows with their HTML")
	}
	if strings.Contains(src[start:end], "\n  setInterval(") || !strings.Contains(src, "csListWatch.cur = s ? s.id : \"\"; csListWatch.check = null;\n      csListTimer();") {
		t.Fatal("the fallback check must start with the page, not when the script loads")
	}
	live, err := os.ReadFile("src/live-session.js")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(live), "csListPoke(st.busy !== prev.busy)") || !strings.Contains(string(live), "if (!prev) { csListPoke(false); return; }") {
		t.Fatal("evsApply doesn't poke the history column")
	}
	if !strings.Contains(appJS(t), "function csListPatch(nav, list)") {
		t.Fatal("bundle lacks csListPatch")
	}
	runNode(t, `
function El(html) { this.outerHTML = html; this.parent = null; var m = /data-cs="([^"]*)"/.exec(html); this.cs = m ? m[1] : ""; this.cls = /class="([^"]*)"/.exec(html)[1].split(" "); var el = this; this.attrs = {};
  this.classList = { contains: function (c) { return el.cls.indexOf(c) >= 0; }, add: function (c) { if (el.cls.indexOf(c) < 0) el.cls.push(c); } }; }
El.prototype.getAttribute = function (k) { return k === "data-cs" ? this.cs : (this.attrs[k] == null ? null : this.attrs[k]); };
El.prototype.setAttribute = function (k, v) { this.attrs[k] = v; };
El.prototype.remove = function () { if (this.parent) { var k = this.parent.children; k.splice(k.indexOf(this), 1); this.parent = null; } };
El.prototype.focus = function () { document.activeElement = this; };
var nav = { children: [], contains: function (e) { return !!e && e.parent === nav; },
  insertBefore: function (el, ref) { el.remove(); var i = ref ? this.children.indexOf(ref) : this.children.length; this.children.splice(i, 0, el); el.parent = nav; },
  insertAdjacentHTML: function (where, html) { nav.insertBefore(new El(html), null); } };
var hasNav = true, page = { cls: ["cs", "cs-no-history"],
  classList: { remove: function (c) { page.cls = page.cls.filter(function (x) { return x !== c; }); } },
  insertAdjacentHTML: function (where, html) { hasNav = true; page.side = html; nav.children = [];
    (html.match(/<a class="cs-item[^]*?<\/a>/g) || []).forEach(function (h) { nav.insertBefore(new El(h), null); }); } };
var document = { hidden: false, activeElement: null, contains: function (n) { return (n === nav || n === page) && mounted; },
  createElement: function () { var d = {}; Object.defineProperty(d, "innerHTML", { set: function (h) { d.firstChild = new El(h); } }); return d; } };
var mounted = true;
function has(el, sel) {
  if (sel === ".cs-item" || sel === "#cs-list .cs-item") return el.cls.indexOf("cs-item") >= 0;
  if (sel === ".cs-item.active") return el.cls.indexOf("cs-item") >= 0 && el.cls.indexOf("active") >= 0;
  if (sel === ".cs-none") return el.cls.indexOf("cs-none") >= 0;
  var m = /^\[data-cs="(.*)"\]$/.exec(sel); return !!m && el.cs === m[1];
}
function $(sel, root) { if (sel === "#cs-list") return mounted && hasNav ? nav : null; if (sel === "#cs") return mounted ? page : null; sel = sel.replace(/^#cs-list /, ""); return nav.children.filter(function (e) { return has(e, sel); })[0] || null; }
function T(k) { return k; } function esc(s) { return String(s); }
var drafts = {}; function draftLoad(k) { return drafts[k] ? { text: drafts[k] } : null; } function draftSave(k, v) { drafts[k] = v; } function draftClear(k) { delete drafts[k]; }
var checks = 0;
function $$(sel) { return nav.children.filter(function (e) { return has(e, sel); }); }
function enc(s) { return encodeURIComponent(s); }
function evsLive() { return true; }
var state = { csrf: "x" };
var timers = [];
function setTimeout(f, ms) { var t = { f: f, ms: ms }; timers.push(t); return t; }
function clearTimeout(t) { if (t) t.off = true; }
function setInterval() {}
function csSideHtml(items, open) { return '<aside data-open="' + open + '"><nav id="cs-list">' + items + "</nav></aside>"; }
function csItemHtml(s, cur) { return '<a class="cs-item' + (s.id === cur ? " active" : "") + '" data-cs="' + s.id + '">' + s.title + "·" + s.status + "</a>"; }
var calls = [], replies = [];
function api(p) { calls.push(p); var r = replies.shift(); return r instanceof Error ? Promise.reject(r) : Promise.resolve(r); }
`+src[start:end]+`
var bad = [];
function ok(c, m) { if (!c) bad.push(m); }
function row(id, title, status) { return { id: id, title: title, status: status || "idle" }; }
function mount(list, cur) { nav.children = []; list.forEach(function (x) { var e = new El(csItemHtml(x, cur)); e._h = e.outerHTML; nav.insertBefore(e, null); }); }
function due() { var t = timers.filter(function (x) { return !x.off && !x.done; }); t.forEach(function (x) { x.done = true; }); return t; }
var tick = function () { return new Promise(function (r) { setImmediate(r); }); };
(async function () {
  var F0, A = row("ses_a", "A"), B = row("ses_b", "B"), C = row("ses_c", "C");
  csListFrom({ sessions: [A, B, C], sig: "s1" });
  mount([A, B, C], "ses_b");
  var a0 = nav.children[0], b0 = nav.children[1], c0 = nav.children[2];
  b0.focus();
  // no change: one 52 B ask, nothing touched
  replies.push({ unchanged: true, sig: "s1" });
  csListPoke(true); var t = due(); ok(t.length === 1 && t[0].ms === 0, "busy poke not at once"); t[0].f(); await tick(); await tick();
  ok(calls[0] === "/api/chat-sessions?limit=200&bindings=0&since=s1", "since " + calls[0]);
  ok(nav.children[0] === a0 && nav.children[1] === b0 && nav.children[2] === c0, "unchanged touched rows");
  // C starts answering in another tab and moves to the top; A is deleted; D is new
  var C2 = row("ses_c", "C", "running"), D = row("ses_d", "D");
  replies.push({ sessions: [C2, D, B], sig: "s2" });
  csListPoke(true); due()[0].f(); await tick(); await tick();
  var ids = nav.children.map(function (e) { return e.cs; }).join();
  ok(ids === "ses_c,ses_d,ses_b", "order " + ids);
  ok(nav.children[2] === b0, "unchanged row B replaced");
  ok(nav.children[0] !== c0 && /running/.test(nav.children[0].outerHTML), "changed row C not redrawn");
  ok(a0.parent === null, "deleted row A left");
  ok(/active/.test(b0.outerHTML) && document.activeElement === b0, "active / focus lost");
  ok(calls[1] === "/api/chat-sessions?limit=200&bindings=0&since=s1" && csListPath().indexOf("since=s2") > 0, "sig not advanced " + csListPath());
  // rev pokes wait out the gap after the last ask and don't stack
  csListPoke(false); csListPoke(false); t = due();
  ok(t.length === 1 && t[0].ms > 2000 && t[0].ms <= 3000, "rev poke gap " + (t[0] && t[0].ms));
  // a busy poke during a rev wait goes at once
  csListPoke(false); csListPoke(true); t = due();
  ok(t.length === 1 && t[0].ms === 0, "busy poke didn't jump the wait");
  // a poke while asking runs once afterwards
  var hold; replies.push(new Promise(function (r) { hold = r; }));
  t[0].f(); csListPoke(true); csListPoke(false);
  ok(due().length === 0, "poked while busy");
  hold({ unchanged: true, sig: "s2" }); await tick(); await tick(); await tick();
  t = due(); ok(t.length === 1, "no follow-up after busy " + t.length);
  // an {unchanged} with another sig: rows stay, sig forgotten (full list next time)
  replies.push({ unchanged: true, sig: "zz" }); t[0].f(); await tick(); await tick();
  ok(nav.children.length === 3 && csListPath().indexOf("since") < 0, "unmatched unchanged");
  // a failed ask leaves the column alone
  csListWatch.check = function () { checks++; };
  replies.push(new Error("down")); csListPoke(true); due()[0].f(); await tick(); await tick();
  ok(nav.children.length === 3 && checks === 0, "failed list touched the column");
  // the open session B drops out of the list: its row stays in place (no jump) and its own
  // read is asked once (it may only have left the newest 200); the others patch as usual
  replies.push({ sessions: [C2, D], sig: "g1" }); csListPoke(true); due()[0].f(); await tick(); await tick();
  ok(nav.children.map(function (e) { return e.cs; }).join() === "ses_c,ses_d,ses_b" && nav.children[2] === b0, "open row moved / dropped " + nav.children.map(function (e) { return e.cs; }));
  ok(checks === 1, "open session not checked " + checks);
  // its read said 404: greyed with the reason; later lists keep it and don't ask again
  csRowGone(b0); csRowGone(b0);
  ok(b0.cls.join(" ") === "cs-item active gone" && b0.attrs["aria-disabled"] === "true" && b0.title === "cs.gone_tip", "gone row " + b0.cls);
  // emptied elsewhere: only the open (gone) row is left, nothing else, no 「还没有会话」 yet
  replies.push({ sessions: [], sig: "s3" }); csListPoke(true); due()[0].f(); await tick(); await tick();
  ok(nav.children.length === 1 && nav.children[0] === b0 && checks === 1, "empty list with the open row " + nav.children.length + " " + checks);
  // with no open session in the column an emptied list says so, once, and a new session replaces it
  nav.children = []; mount([A, D], ""); csListLast = { sig: "n0", list: [A, D] };
  replies.push({ sessions: [], sig: "n1" }); csListPoke(true); due()[0].f(); await tick(); await tick();
  ok(nav.children.length === 1 && nav.children[0].cls[0] === "cs-none" && checks === 1, "emptied column " + nav.children.map(function (e) { return e.cls; }));
  replies.push({ sessions: [], sig: "n2" }); csListPoke(true); due()[0].f(); await tick(); await tick();
  ok(nav.children.length === 1, "cs-none added twice");
  replies.push({ sessions: [F0 = row("ses_g", "G")], sig: "n3" }); csListPoke(true); due()[0].f(); await tick(); await tick();
  ok(nav.children.length === 1 && nav.children[0].cs === "ses_g", "cs-none kept beside a row");
  // 在新会话中继续 takes the typed text after any text waiting for the new session
  drafts = { cs_ses_b: "half", cs_new: "older  " };
  csGoneCarry("ses_b", "half"); ok(drafts.cs_new === "older\n\nhalf" && !("cs_ses_b" in drafts), "carry " + JSON.stringify(drafts));
  drafts = { cs_ses_b: "x" }; csGoneCarry("ses_b", "  "); ok(!("cs_new" in drafts) && !("cs_ses_b" in drafts), "carry blank " + JSON.stringify(drafts));
  drafts = {}; csGoneCarry("ses_b", "same"); csGoneCarry("ses_b", "same"); ok(drafts.cs_new === "same", "carry twice " + drafts.cs_new);
  // off the page: no ask
  mounted = false; var n = calls.length; csListPoke(true); ok(due().length === 0 && calls.length === n, "asked off the page");
  // a page opened with no history (no column): still watched; nothing yet leaves it alone,
  // the first session made elsewhere adds the column in place with tagged rows
  mounted = true; hasNav = false; nav.children = []; csListLast = null; csListWatch.cur = "";
  replies.push({ sessions: [], sig: "e0" }); csListPoke(true); t = due();
  ok(t.length === 1, "no-history page not watched"); t[0].f(); await tick(); await tick();
  ok(!hasNav && page.cls.indexOf("cs-no-history") >= 0, "empty list added a column");
  var E = row("ses_e", "E<b>", "running");
  replies.push({ sessions: [E], sig: "e1" }); csListPoke(true); due()[0].f(); await tick(); await tick();
  ok(calls[calls.length - 1] === "/api/chat-sessions?limit=200&bindings=0&since=e0", "since on empty " + calls[calls.length - 1]);
  ok(hasNav && page.cls.indexOf("cs-no-history") < 0 && /data-open="false"/.test(page.side), "column not added " + page.cls);
  ok(nav.children.length === 1 && nav.children[0].cs === "ses_e" && nav.children[0]._h === csItemHtml(E, ""), "added rows " + nav.children.length);
  // later changes patch the added column like any other
  var e0 = nav.children[0], F = row("ses_f", "F");
  replies.push({ sessions: [F, E], sig: "e2" }); csListPoke(true); due()[0].f(); await tick(); await tick();
  ok(nav.children.map(function (e) { return e.cs; }).join() === "ses_f,ses_e" && nav.children[1] === e0, "patch after add");
  // an open session not yet listed: the added column knows which row is current
  hasNav = false; nav.children = []; csListLast = null; csListWatch.cur = "ses_e";
  replies.push({ sessions: [E], sig: "e3" }); csListPoke(true); due()[0].f(); await tick(); await tick();
  ok(/data-open="true"/.test(page.side) && /active/.test(nav.children[0].outerHTML), "current row not marked");
  if (bad.length) { console.error(bad.join("\n")); process.exit(1); }
})();
`, nil)
}
