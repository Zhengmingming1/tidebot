package webui

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/tasksvc"
	"github.com/Zhengmingming1/tidebot/internal/workflow"
)

const dashQuota = `API Error: 429 {"error":{"code":"insufficient_quota","message":"You exceeded your current quota, please check your plan and billing details."}}: exit status 1`

type quotaChats struct {
	fakeChats
	turns []ChatTurn
}

func (q *quotaChats) GetChatSession(_ context.Context, id string) (ChatSessionDetail, error) {
	if id != "chat_q" {
		return ChatSessionDetail{}, ErrChatSessionNotFound
	}
	return ChatSessionDetail{ChatSession: ChatSession{ID: id}, TurnList: append([]ChatTurn(nil), q.turns...)}, nil
}

// A session turn on a DashScope provider that hit the TPM throttle read "provider
// account out of money" (run_billing_error) while the same run's page said "rate
// limited"; now the turn is explained for its run's provider too.
func TestChatTurnErrorInfoDependsOnProvider(t *testing.T) {
	c := login(t)
	calls := 0
	c.s.deps.Providers = quotaProviderAdmin{calls: &calls}
	f := &quotaChats{turns: []ChatTurn{
		{Index: 0, RunID: "r0", Status: "failed", Error: dashQuota, Provider: "qwen"},
		{Index: 1, RunID: "r1", Status: "failed", Error: dashQuota, Provider: "proxy"},
		{Index: 2, RunID: "r2", Status: "failed", Error: dashQuota, Provider: ""},
		{Index: 3, RunID: "r3", Status: "failed", Error: "API Error: 429 rate_limit_error", Provider: "proxy"},
		{Index: 4, RunID: "r4", Status: "succeeded", Provider: "qwen"},
	}}
	c.s.deps.ChatSessions = f
	code, out := c.json(http.MethodGet, "/api/chat-sessions/chat_q", nil)
	if code != 200 {
		t.Fatalf("get %d %v", code, out)
	}
	want := []string{"run_rate_limit", "run_billing_error", "run_rate_limit", "run_rate_limit", ""}
	for i, tr := range out["turn_list"].([]any) {
		info, _ := tr.(map[string]any)["error_info"].(map[string]any)
		got, _ := info["code"].(string)
		if got != want[i] {
			t.Errorf("turn %d: error_info %v, want %q", i, info, want[i])
		}
	}
	if calls != 1 {
		t.Errorf("provider lookups for one session = %d, want 1", calls)
	}
	// a session without such an error does not list providers
	f.turns = f.turns[3:]
	calls = 0
	if code, _ := c.json(http.MethodGet, "/api/chat-sessions/chat_q", nil); code != 200 || calls != 0 {
		t.Errorf("session without quota errors: %d, provider lookups = %d, want 0", code, calls)
	}
}

// The workflow engine already retries a DashScope step hit by the TPM throttle, but
// the execution page explained the step ("步骤运行失败：<cause>") and the run
// ("node a: …") as run_billing_error; now both causes follow the run's provider.
func TestWorkflowRunErrorInfoDependsOnProvider(t *testing.T) {
	c := login(t)
	calls := 0
	c.s.deps.Providers = quotaProviderAdmin{calls: &calls}
	c.s.deps.Workflows = workflow.New(c.s.deps.DB, func(ctx context.Context, n workflow.Node, prompt, provider string, _ func(string)) (string, error) {
		return "", errors.New("node run failed: " + dashQuota)
	})
	t.Cleanup(func() {
		c.s.deps.Workflows.BeginShutdown()
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = c.s.deps.Workflows.Wait(ctx)
	})
	bind := []tasksvc.SkillBinding{{SkillID: "fixture", Mode: "follow"}}
	d := workflow.Definition{Name: "g", Nodes: []workflow.Node{{ID: "a", Kind: "skill", Prompt: "{{input}}", SkillBindings: bind}}}
	code, out := c.json(http.MethodPost, "/api/workflows", d)
	if code != 201 {
		t.Fatalf("create %d %v", code, out)
	}
	wid := out["id"].(string)
	run := func(provider string) map[string]any {
		t.Helper()
		code, out := c.json(http.MethodPost, "/api/workflows/"+wid+"/run", map[string]string{"input": "x", "provider": provider})
		if code != 202 {
			t.Fatalf("run %s: %d %v", provider, code, out)
		}
		rid := out["run_id"].(string)
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
			if _, out = c.json(http.MethodGet, "/api/workflow-runs/"+rid, nil); out["status"] == "failed" {
				return out
			}
		}
		t.Fatalf("run %s did not fail: %v", provider, out)
		return nil
	}
	causes := func(info any) []string {
		var codes []string
		for m, _ := info.(map[string]any); m != nil; m, _ = m["cause"].(map[string]any) {
			codes = append(codes, m["code"].(string))
		}
		return codes
	}
	for provider, want := range map[string]string{"qwen": "run_rate_limit", "kimi-coding": "run_billing_error"} {
		out := run(provider)
		if got := causes(out["error_info"]); len(got) != 3 || got[0] != "wf_node" || got[1] != "wf_child_run" || got[2] != want {
			t.Errorf("%s: run error_info %v, want wf_node > wf_child_run > %s", provider, got, want)
		}
		n := out["nodes"].([]any)[0].(map[string]any)
		if got := causes(n["error_info"]); len(got) != 2 || got[0] != "wf_child_run" || got[1] != want {
			t.Errorf("%s: step error_info %v, want wf_child_run > %s", provider, got, want)
		}
		if n["error"] == nil || n["error"].(string) == "" {
			t.Errorf("%s: step lost its English error", provider)
		}
	}
	// the list: one provider lookup for the page, whatever the number of runs
	calls = 0
	if code := c.do(http.MethodGet, "/api/workflow-runs?workflow_id="+wid, "", nil).Code; code != 200 || calls != 1 {
		t.Errorf("list: %d, provider lookups = %d, want 1", code, calls)
	}
}

// reexplainAt copies a wrapper before changing its cause: the catalog's shared
// errInfo values are never written.
func TestReexplainAtKeepsOriginal(t *testing.T) {
	msg := "node a: node run failed: " + dashQuota
	orig := explainError(msg)
	if orig == nil || orig.Cause == nil || orig.Cause.Cause == nil || orig.Cause.Cause.Code != "run_billing_error" {
		t.Fatalf("explainError %+v", orig)
	}
	got := explainAtProvider(orig, msg, "qwen", func(string) string { return "https://dashscope.aliyuncs.com/apps/anthropic" })
	if got.Cause.Cause.Code != "run_rate_limit" || orig.Cause.Cause.Code != "run_billing_error" {
		t.Fatalf("got %+v, original now %+v", got.Cause.Cause, orig.Cause.Cause)
	}
	if again := explainAtProvider(orig, msg, "", func(string) string { return "" }); again != orig {
		t.Fatalf("unknown provider should keep the same info")
	}
}
