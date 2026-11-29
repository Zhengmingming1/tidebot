package webui

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

// listChats is a session app with a list; summaries says whether the app can list
// without naming bindings.
type listChats struct {
	fakeChats
	list           []ChatSession
	full, lite     int
	noSummaryLists bool
}

func (f *listChats) ListChatSessions(context.Context, int) ([]ChatSession, error) {
	f.full++
	out := append([]ChatSession(nil), f.list...)
	return out, f.err
}

type liteChats struct{ *listChats }

func (f liteChats) ListChatSessionSummaries(context.Context, int) ([]ChatSession, error) {
	f.lite++
	out := make([]ChatSession, len(f.list))
	for i, s := range f.list {
		s.Bindings = []ChatBinding{}
		out[i] = s
	}
	return out, f.err
}

func listGet(t *testing.T, c *client, path string) (*httptest.ResponseRecorder, map[string]json.RawMessage) {
	t.Helper()
	rr := c.do(http.MethodGet, path, "", nil)
	out := map[string]json.RawMessage{}
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		t.Fatalf("%s: %v %s", path, err, rr.Body)
	}
	return rr, out
}

func sigOf(t *testing.T, out map[string]json.RawMessage) string {
	t.Helper()
	var s string
	if err := json.Unmarshal(out["sig"], &s); err != nil || len(s) != 24 {
		t.Fatalf("sig %q %v", out["sig"], err)
	}
	return s
}

// TestChatSessionListSince: GET /api/chat-sessions?bindings=0 lists without naming
// bindings; every list carries a fingerprint of exactly what it sent, and ?since=<sig>
// answers {unchanged} while nothing in it changed.
func TestChatSessionListSince(t *testing.T) {
	c := login(t)
	base := &listChats{list: []ChatSession{
		{ID: "chat_a", Title: "<script>x</script>", Status: "idle", Turns: 2, CostUSD: 0.5, UpdatedAt: "u1",
			Bindings: []ChatBinding{{Kind: "skill", ID: "sk_1", Name: "pdf"}}},
		{ID: "chat_b", Title: "b", Status: "running", Turns: 0, UpdatedAt: "u0"},
	}}
	f := liteChats{base}
	c.s.deps.ChatSessions = f

	// without bindings=0: the full list (names included), as before, plus a sig
	rr, out := listGet(t, c, "/api/chat-sessions?limit=200")
	if rr.Code != 200 || base.full != 1 || base.lite != 0 || !strings.Contains(string(out["sessions"]), `"name":"pdf"`) {
		t.Fatalf("full list %d full=%d lite=%d %s", rr.Code, base.full, base.lite, rr.Body)
	}
	if strings.Contains(rr.Body.String(), "<script>") || !strings.Contains(rr.Body.String(), `\u003cscript\u003e`) {
		t.Fatalf("title not escaped: %s", rr.Body)
	}
	if out["sig"] != nil {
		t.Fatalf("full list carries a sig: %s", rr.Body)
	}

	// bindings=0: the summary lister, no names, bindings [] (not null)
	rr, out = listGet(t, c, "/api/chat-sessions?limit=200&bindings=0")
	var list []ChatSession
	if err := json.Unmarshal(out["sessions"], &list); err != nil || rr.Code != 200 || base.lite != 1 || base.full != 1 || len(list) != 2 ||
		strings.Contains(rr.Body.String(), "pdf") || !strings.Contains(rr.Body.String(), `"bindings":[]`) || strings.Contains(rr.Body.String(), `"bindings":null`) {
		t.Fatalf("lite list %d full=%d lite=%d %v %s", rr.Code, base.full, base.lite, err, rr.Body)
	}
	sig := sigOf(t, out)
	// since on the full list: ignored, the full list
	if _, out := listGet(t, c, "/api/chat-sessions?limit=200&since="+sig); out["unchanged"] != nil || out["sessions"] == nil {
		t.Fatalf("since without bindings=0: %v", out)
	}

	// the same list again: a short reply, never cached
	rr, out = listGet(t, c, "/api/chat-sessions?limit=200&bindings=0&since="+sig)
	if rr.Code != 200 || string(out["unchanged"]) != "true" || out["sessions"] != nil || sigOf(t, out) != sig || rr.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("unchanged %d %s %q", rr.Code, rr.Body, rr.Header().Get("Cache-Control"))
	}
	if rr.Body.Len() > 64 {
		t.Fatalf("unchanged reply is %d bytes", rr.Body.Len())
	}
	// a stale or made-up sig: the full list
	for _, since := range []string{"0123456789abcdef01234567", "x", sig + "0", sig[:23]} {
		rr, out = listGet(t, c, "/api/chat-sessions?limit=200&bindings=0&since="+since)
		if rr.Code != 200 || out["unchanged"] != nil || out["sessions"] == nil || sigOf(t, out) != sig {
			t.Fatalf("since=%s: %d %s", since, rr.Code, rr.Body)
		}
	}
	// any change in what the column shows is a new fingerprint
	// in this order (a slice, not a map): later edits index the list the earlier ones left
	for _, e := range []struct {
		name string
		edit func()
	}{
		{"status", func() { base.list[1].Status = "idle" }},
		{"turns", func() { base.list[1].Turns = 1 }},
		{"cost", func() { base.list[0].CostUSD = 0.75 }},
		{"title", func() { base.list[0].Title = "renamed" }},
		{"new", func() { base.list = append([]ChatSession{{ID: "chat_c", Status: "idle"}}, base.list...) }},
		{"deleted", func() { base.list = base.list[1:] }},
	} {
		name := e.name
		e.edit()
		rr, out = listGet(t, c, "/api/chat-sessions?limit=200&bindings=0&since="+sig)
		if out["unchanged"] != nil || out["sessions"] == nil {
			t.Fatalf("%s: change not seen: %s", name, rr.Body)
		}
		next := sigOf(t, out)
		if next == sig {
			t.Fatalf("%s: same sig", name)
		}
		sig = next
	}
	// a change in bindings alone doesn't matter to the column
	base.list[0].Bindings = append(base.list[0].Bindings, ChatBinding{Kind: "skill", ID: "sk_2", Name: "x"})
	if _, out = listGet(t, c, "/api/chat-sessions?limit=200&bindings=0&since="+sig); string(out["unchanged"]) != "true" {
		t.Fatalf("binding change made the column stale: %v", out)
	}

	// an app without the summary lister: the full list with bindings blanked
	c.s.deps.ChatSessions = base
	rr, out = listGet(t, c, "/api/chat-sessions?bindings=0")
	if rr.Code != 200 || strings.Contains(rr.Body.String(), `"name"`) || !strings.Contains(rr.Body.String(), `"bindings":[]`) || sigOf(t, out) != sig {
		t.Fatalf("fallback %d %s", rr.Code, rr.Body)
	}
	// no sessions: [] with a sig; errors as before
	base.list = nil
	if rr, out = listGet(t, c, "/api/chat-sessions?bindings=0"); string(out["sessions"]) != "[]" {
		t.Fatalf("empty %s", rr.Body)
	}
	base.err = ErrChatInvalid
	if rr := c.do(http.MethodGet, "/api/chat-sessions?bindings=0", "", nil); rr.Code != 400 {
		t.Fatalf("error %d %s", rr.Code, rr.Body)
	}
}

// TestChatListSinceUI: the 会话 page keeps the last list with its sig, asks for
// bindings=0 and since=<sig>, and reuses the list on {unchanged}.
func TestChatListSinceUI(t *testing.T) {
	b, err := os.ReadFile("src/chat-page.js")
	if err != nil {
		t.Fatal(err)
	}
	src := strings.ReplaceAll(string(b), "\r\n", "\n")
	if !strings.Contains(src, `api(csListPath(), { fresh: true })`) || !strings.Contains(src, `var list = csListFrom(r[0]), s = r[1];`) {
		t.Fatal("renderChat doesn't use csListPath / csListFrom")
	}
	if !strings.Contains(appJS(t), `api(csListPath(), { fresh: true })`) {
		t.Fatal("bundle lacks csListPath")
	}
	runNode(t, `
function enc(s) { return encodeURIComponent(s); }
var CS_ID = /x/;
`+src+`
var bad = [];
function ok(c, m) { if (!c) bad.push(m); }
ok(csListPath() === "/api/chat-sessions?limit=200&bindings=0", "first: no since " + csListPath());
var a = [{ id: "chat_a" }];
ok(csListFrom({ sessions: a, sig: "s1" }) === a, "full list used");
ok(csListPath() === "/api/chat-sessions?limit=200&bindings=0&since=s1", "then since " + csListPath());
ok(csListFrom({ unchanged: true, sig: "s1" }) === a, "unchanged: the kept list");
var b2 = [{ id: "chat_b" }];
ok(csListFrom({ sessions: b2, sig: "s 2&" }) === b2 && /&since=s%202%26$/.test(csListPath()), "changed: new list, escaped sig " + csListPath());
ok(csListFrom({ unchanged: true, sig: "other" }).length === 0 && csListPath().indexOf("since") < 0, "unknown unchanged: empty, ask in full next time");
ok(csListFrom({ sessions: a }) === a && csListPath().indexOf("since") < 0, "old server without sig: no since");
ok(csListFrom(null).length === 0, "failed list");
if (bad.length) { console.error(bad.join("\n")); process.exit(1); }
`, nil)
}
