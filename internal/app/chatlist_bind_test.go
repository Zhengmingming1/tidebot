package app

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/capability"
	"github.com/Zhengmingming1/tidebot/internal/webui"
)

// listFixture: n sessions, each bound to the same few skills and one capability
// (plus an unknown skill and capability), the way a session list really looks.
func listFixture(t testing.TB, n int) (*App, []string, capability.Record) {
	a := newTestApp(t)
	ctx := context.Background()
	var skills []string
	for i := 0; i < 3; i++ {
		skills = append(skills, importSkill(t, a, fmt.Sprintf("list-skill-%d", i), "body"))
	}
	l := capability.Lock{Format: capability.LockFormat, ID: "list-example", Title: "List example", Source: capability.Source{Kind: "bundle", Trust: "unknown", Adapter: "skill-dir"}, Components: []capability.Component{{Type: "mcp", Name: "server", MCP: &capability.MCPServer{Type: "http", URL: "https://example.com/mcp"}}}}
	r, err := a.caps().Install(ctx, l, map[string][]byte{"README.md": []byte("inert")})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(map[string]any{"skills": append(append([]string{}, skills...), "skill_gone"), "capabilities": []string{r.ID, "cap_gone"}})
	for i := 0; i < n; i++ {
		at := time.Date(2026, 11, 1, 0, 0, i, 0, time.UTC).Format("2006-01-02T15:04:05.000000000Z07:00")
		if _, err := a.DB.Exec(`INSERT INTO chat_sessions(id,title,origin,status,bindings_json,created_at,updated_at) VALUES(?,?,?,?,?,?,?)`,
			fmt.Sprintf("ses_list%03d", i), "s", "chat", "idle", string(raw), at, at); err != nil {
			t.Fatal(err)
		}
	}
	return a, skills, r
}

// The list names every binding as a single session would, resolving each skill and
// capability once per list instead of once per session; a deleted one is missing.
func TestListChatSessionsBindingNames(t *testing.T) {
	a, skills, r := listFixture(t, 120)
	ctx := context.Background()
	start := time.Now()
	list, err := a.ListChatSessions(ctx, 200)
	took := time.Since(start)
	if err != nil || len(list) != 120 {
		t.Fatalf("list %d %v", len(list), err)
	}
	t.Logf("ListChatSessions(120 sessions × 6 bindings): %v", took)
	one, err := a.GetChatSession(ctx, list[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	want := []webui.ChatBinding{
		{Kind: "skill", ID: skills[0], Name: "list-skill-0"}, {Kind: "skill", ID: skills[1], Name: "list-skill-1"}, {Kind: "skill", ID: skills[2], Name: "list-skill-2"},
		{Kind: "skill", ID: "skill_gone", Missing: true},
		{Kind: "capability", ID: r.ID, Name: "List example"}, {Kind: "capability", ID: "cap_gone", Missing: true},
	}
	for _, s := range list {
		if fmt.Sprint(s.Bindings) != fmt.Sprint(want) {
			t.Fatalf("%s bindings %+v, want %+v", s.ID, s.Bindings, want)
		}
	}
	if fmt.Sprint(one.Bindings) != fmt.Sprint(want) {
		t.Fatalf("detail bindings %+v", one.Bindings)
	}
	// a skill deleted since shows as missing in the next list
	if _, err := a.DB.Exec(`DELETE FROM skills WHERE id=?`, skills[1]); err != nil {
		t.Fatal(err)
	}
	list, err = a.ListChatSessions(ctx, 200)
	if err != nil || !list[0].Bindings[1].Missing || list[0].Bindings[1].Name != "" || list[len(list)-1].Bindings[0].Name != "list-skill-0" {
		t.Fatalf("after delete %v %+v", err, list[0].Bindings)
	}
}

func BenchmarkListChatSessions200(b *testing.B) {
	a, _, _ := listFixture(b, 200)
	ctx := context.Background()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := a.ListChatSessions(ctx, 200); err != nil {
			b.Fatal(err)
		}
	}
}

// The summaries are the list without binding names: every other field the same,
// bindings [] (not null), same order.
func TestListChatSessionSummaries(t *testing.T) {
	a, _, _ := listFixture(t, 30)
	ctx := context.Background()
	full, err := a.ListChatSessions(ctx, 200)
	if err != nil {
		t.Fatal(err)
	}
	lite, err := a.ListChatSessionSummaries(ctx, 200)
	if err != nil || len(lite) != len(full) {
		t.Fatalf("summaries %d %v", len(lite), err)
	}
	for i := range full {
		if lite[i].Bindings == nil || len(lite[i].Bindings) != 0 || len(full[i].Bindings) != 6 {
			t.Fatalf("%d bindings %+v / %+v", i, lite[i].Bindings, full[i].Bindings)
		}
		f := full[i]
		f.Bindings = lite[i].Bindings
		if fmt.Sprint(f) != fmt.Sprint(lite[i]) {
			t.Fatalf("%d differs:\n%+v\n%+v", i, f, lite[i])
		}
	}
	if b, _ := json.Marshal(lite[0]); !strings.Contains(string(b), `"bindings":[]`) {
		t.Fatalf("json %s", b)
	}
	if lite, err = a.ListChatSessionSummaries(ctx, 5); err != nil || len(lite) != 5 || lite[0].ID != full[0].ID {
		t.Fatalf("limit %d %v", len(lite), err)
	}
}

// What GET /api/chat-sessions?limit=200 costs the server, list + JSON.
func BenchmarkChatSessionListJSON200(b *testing.B) {
	a, _, _ := listFixture(b, 200)
	ctx := context.Background()
	for _, c := range []struct {
		name string
		list func(context.Context, int) ([]webui.ChatSession, error)
	}{{"full", a.ListChatSessions}, {"summaries", a.ListChatSessionSummaries}} {
		b.Run(c.name, func(b *testing.B) {
			n := 0
			for i := 0; i < b.N; i++ {
				l, err := c.list(ctx, 200)
				if err != nil {
					b.Fatal(err)
				}
				out, _ := json.Marshal(l)
				n = len(out)
			}
			b.ReportMetric(float64(n), "bytes")
		})
	}
}
