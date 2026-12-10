package webui

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/Zhengmingming1/tidebot/internal/auth"
)

type fakeFreshChats struct {
	fakeChats
	resets int
}

func (f *fakeFreshChats) ResetChatContext(_ context.Context, id string) (ChatSession, error) {
	f.resets++
	return ChatSession{ID: id, ContextReset: f.err == nil}, f.err
}

// POST …/fresh-context sets the session's conversation aside (login + CSRF);
// busy / missing sessions keep their codes; other methods and apps without it
// are refused.
func TestChatFreshContextAPI(t *testing.T) {
	c := login(t)
	f := &fakeFreshChats{}
	c.s.deps.ChatSessions = f
	if code, out := c.json(http.MethodPost, "/api/chat-sessions/chat_1/fresh-context", nil); code != 200 || out["context_reset"] != true || f.resets != 1 {
		t.Fatalf("reset %d %v", code, out)
	}
	if code, _ := c.json(http.MethodGet, "/api/chat-sessions/chat_1/fresh-context", nil); code != 405 && code != 404 {
		t.Fatalf("GET %d", code)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/chat-sessions/chat_1/fresh-context", strings.NewReader(`{}`))
	req.AddCookie(&http.Cookie{Name: auth.SessionCookie, Value: c.sid})
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()
	c.s.routes().ServeHTTP(rr, req)
	if rr.Code != 403 || f.resets != 1 {
		t.Fatalf("POST without CSRF %d", rr.Code)
	}
	f.err = ErrChatSessionBusy
	if code, out := c.json(http.MethodPost, "/api/chat-sessions/chat_1/fresh-context", nil); code != 409 || out["code"] != "busy" {
		t.Fatalf("busy %d %v", code, out)
	}
	f.err = ErrChatSessionNotFound
	if code, out := c.json(http.MethodPost, "/api/chat-sessions/chat_1/fresh-context", nil); code != 404 || out["code"] != "not_found" {
		t.Fatalf("missing %d %v", code, out)
	}
	c.s.deps.ChatSessions = &fakeChats{}
	if code, _ := c.json(http.MethodPost, "/api/chat-sessions/chat_1/fresh-context", nil); code != 404 {
		t.Fatalf("no resetter %d", code)
	}
}

// The bar above the message box: only for a last turn that failed with
// run_prompt_too_long or run_content_filter, with the button until the context was set aside.
func TestChatFreshContextUI(t *testing.T) {
	b, err := os.ReadFile("src/run-chat.js")
	if err != nil {
		t.Fatal(err)
	}
	src := strings.ReplaceAll(string(b), "\r\n", "\n")
	app := appJSSource(t)
	for _, want := range []string{
		`var ctx = st.gone ? "" : rcCtxHtml(s), cur = $("#rc-ctx", sec);`,
		`api("/api/chat-sessions/" + enc(st.id) + "/fresh-context", { method: "POST" })`,
		`if (rcGone404(e)) { lost(); return; }`,
	} {
		if !strings.Contains(app, want) {
			t.Errorf("app.js lacks %q", want)
		}
	}
	if !strings.Contains(cssSource(t), "#rc-ctx { min-height: 46px; }") {
		t.Error("styles.css lacks the bar's min-height")
	}
	keys := []string{"rc.ctx_full", "rc.ctx_full_tip", "rc.ctx_filter", "rc.ctx_filter_tip", "rc.ctx_fresh", "rc.ctx_fresh_tip", "rc.ctx_reset", "rc.ctx_reset_tip", "rc.ctx_done"}
	for _, f := range []string{"static/i18n/zh-CN.json", "static/i18n/en.json"} {
		var d map[string]string
		raw, _ := os.ReadFile(f)
		if err := json.Unmarshal(raw, &d); err != nil {
			t.Fatal(err)
		}
		for _, k := range keys {
			if d[k] == "" {
				t.Errorf("%s: no %s", f, k)
			}
		}
	}
	runNode(t, `
var state = { dict: {} };
function esc(s) { return String(s == null ? "" : s).replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;").replace(/"/g, "&quot;").replace(/'/g, "&#39;"); }
function enc(s) { return encodeURIComponent(s); }
function T(k, v) { return k + (v ? JSON.stringify(v) : ""); }
function ic(n) { return "<i:" + n + ">"; }
function skeleton() { return "<sk>"; }
`+src+`
var bad = [];
function ok(c, m) { if (!c) bad.push(m); }
var full = { code: "run_prompt_too_long" };
function ses(last, extra) { return Object.assign({ status: "idle", turn_list: [{ index: 0, status: "succeeded" }].concat(last ? [last] : []) }, extra || {}); }
var h = rcCtxHtml(ses({ index: 2, status: "failed", error_info: full }));
ok(h.indexOf('id="rc-ctx"') > 0 && h.indexOf("data-rc-fresh") > 0 && h.indexOf(">rc.ctx_full<") > 0 && h.indexOf('data-tip="rc.ctx_full_tip"') > 0, "full: bar with button " + h);
var r = rcCtxHtml(ses({ index: 2, status: "failed", error_info: full }, { context_reset: true }));
ok(r.indexOf(">rc.ctx_reset<") > 0 && r.indexOf("data-rc-fresh") < 0, "reset: note without button " + r);
var flt = rcCtxHtml(ses({ index: 2, status: "failed", error_info: { code: "run_content_filter" } }));
ok(flt.indexOf("data-rc-fresh") > 0 && flt.indexOf(">rc.ctx_filter<") > 0 && flt.indexOf('data-tip="rc.ctx_filter_tip"') > 0, "content filter: bar with button " + flt);
var fr = rcCtxHtml(ses({ index: 2, status: "failed", error_info: { code: "run_content_filter" } }, { context_reset: true }));
ok(fr.indexOf(">rc.ctx_reset<") > 0 && fr.indexOf("data-rc-fresh") < 0, "content filter reset: note without button " + fr);
ok(rcCtxHtml(ses({ index: 2, status: "failed", error_info: { code: "run_network" } })) === "", "other failure: none");
ok(rcCtxHtml(ses({ index: 2, status: "failed", error_info: { code: "hasOwnProperty" } })) === "", "prototype name: none");
ok(rcCtxHtml(ses({ index: 2, status: "succeeded" })) === "", "succeeded: none");
ok(rcCtxHtml(ses({ index: 2, status: "failed", error_info: full }, { status: "running" })) === "", "running: none");
ok(rcCtxHtml(ses(null)) === "", "only the origin run: none");
ok(rcCtxHtml({ status: "idle", turn_list: [{ index: 1, status: "failed", error_info: full }, { index: 2, status: "succeeded" }] }) === "", "an older overflow: none");
ok(rcCtxHtml(null) === "" && rcCtxHtml({}) === "", "no session: none");
if (bad.length) { console.error(bad.join("\n")); process.exitCode = 1; }
`, nil)
}
