package webui

import "testing"

// Qwen / DashScope errors on the run page: the right class, and for the classes that
// keep the provider's words, the JSON's message. Alibaba Cloud's own budget stop is
// a billing problem at the provider, not tidebot's daily budget (before: run_budget,
// which sends the owner to tidebot's spending settings).
func TestErrInfoDashScope(t *testing.T) {
	for msg, want := range map[string][2]string{
		`API Error: 429 {"type":"error","error":{"type":"rate_limit_error","message":"week allocated quota exceeded"}}: exit status 1`:                      {"run_usage_limit", "week allocated quota exceeded"},
		`API Error: 404 {"error":{"code":"ModelNotFound","message":"Model can not be found."}}: exit status 1`:                                              {"run_model_unavailable", "Model can not be found."},
		`API Error: 400 {"error":{"code":"DataInspectionFailed","message":"Input data may contain inappropriate content."}}: exit status 1`:                 {"run_content_filter", "Input data may contain inappropriate content."},
		`API Error: 400 {"error":{"code":"Arrearage","message":"Access denied, please make sure your account is in good standing."}}: exit status 1`:        {"run_billing_error", ""},
		`API Error: 429 {"error":{"code":"BudgetLimitExceeded","message":"The budget configured in Budget Management has been exhausted."}}: exit status 1`: {"run_billing_error", ""},
		`API Error: 429 {"error":{"code":"Throttling.RateQuota","message":"Requests rate limit exceeded, please try again later."}}: exit status 1`:         {"run_rate_limit", ""},
	} {
		info := explainError(msg)
		if info == nil || info.Code != want[0] || info.Params["detail"] != want[1] {
			t.Errorf("explainError(%.70q) = %+v, want %s detail %q", msg, info, want[0], want[1])
		}
	}
}
