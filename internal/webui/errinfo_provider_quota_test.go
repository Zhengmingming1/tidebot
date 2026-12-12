package webui

import (
	"context"
	"net/http"
	"testing"
	"time"
)

type quotaProviderAdmin struct {
	ProviderAdmin
	calls *int
}

func (q quotaProviderAdmin) ListProviders(context.Context) []ProviderView {
	*q.calls++
	return []ProviderView{
		{Name: "qwen", BaseURL: "https://dashscope.aliyuncs.com/apps/anthropic"},
		{Name: "proxy", BaseURL: "https://openai-proxy.example/anthropic"},
		{Name: "qwen-default", BaseURL: "https://coding.dashscope.aliyuncs.com/apps/anthropic", Default: true},
	}
}

// DashScope's TPM throttle says "You exceeded your current quota, please check your
// plan and billing details.". Before, the run page called every copy of it
// run_billing_error ("the provider account is out of money"); for a run on a
// DashScope provider it is now run_rate_limit, elsewhere unchanged. Providers are
// only listed when such an error is on the page.
func TestRunErrorInfoDependsOnProvider(t *testing.T) {
	c := login(t)
	calls := 0
	c.s.deps.Providers = quotaProviderAdmin{calls: &calls}
	now := time.Now().UTC().Format(time.RFC3339)
	quota := `API Error: 429 {"error":{"code":"insufficient_quota","message":"You exceeded your current quota, please check your plan and billing details."}}: exit status 1`
	for _, r := range [][3]string{
		{"run_q_dash", "qwen", quota},
		{"run_q_proxy", "proxy", quota},
		{"run_q_default", "", quota},
		{"run_q_gone", "deleted-provider", quota},
		{"run_q_other", "qwen", "API Error: 429 rate_limit_error"},
	} {
		if _, err := c.s.deps.DB.Exec(`INSERT INTO runs(id,status,trigger_kind,prompt,provider_name,error_message,created_at,started_at,finished_at) VALUES(?,'failed','quick','p',?,?,?,?,?)`,
			r[0], r[1], r[2], now, now, now); err != nil {
			t.Fatal(err)
		}
	}
	for id, want := range map[string]string{
		"run_q_dash":    "run_rate_limit",
		"run_q_proxy":   "run_billing_error",
		"run_q_default": "run_rate_limit",
		"run_q_gone":    "run_billing_error",
		"run_q_other":   "run_rate_limit",
	} {
		code, out := c.json(http.MethodGet, "/api/runs/"+id, nil)
		info, _ := out["error_info"].(map[string]any)
		if code != 200 || info["code"] != want {
			t.Errorf("%s: %d error_info %v, want %s", id, code, info, want)
		}
	}
	// the list: one provider lookup for the page
	calls = 0
	code, out := c.json(http.MethodGet, "/api/runs", nil)
	if code != 200 {
		t.Fatalf("runs: %d %v", code, out)
	}
	if calls != 1 {
		t.Errorf("provider lookups for one page = %d, want 1", calls)
	}
	// a page without such an error does not list providers
	if _, err := c.s.deps.DB.Exec(`DELETE FROM runs WHERE error_message LIKE '%current quota%'`); err != nil {
		t.Fatal(err)
	}
	calls = 0
	if code, _ := c.json(http.MethodGet, "/api/runs", nil); code != 200 || calls != 0 {
		t.Errorf("runs without quota errors: %d, provider lookups = %d, want 0", code, calls)
	}
}
