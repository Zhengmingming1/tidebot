package policy

import "testing"

// apiErr is how Claude Code reports an Anthropic-compatible endpoint's error, with
// tidebot's exit status tail.
func apiErr(status, typ, msg string) string {
	return `API Error: ` + status + ` {"type":"error","error":{"type":"` + typ + `","message":"` + msg + `"}}: exit status 1`
}

// The quota, balance and plan errors of the Anthropic-compatible presets (Kimi Code,
// DeepSeek, Zhipu GLM / Z.ai) arrive as 429 / 402 / 403 / 404. Before, 13 of these 16
// read as rate_limit or process_exit and a scheduled run was tried 3 times (each
// time Claude Code itself retrying the 429 for minutes); Kimi's monthly window read
// as billing ("billing cycle"), DeepSeek's JSON 402 as invalid_request.
func TestClassifyProviderQuotaAndPlan(t *testing.T) {
	for msg, want := range map[string]string{
		// Kimi Code (kimi.com/code/docs error reference)
		apiErr("429", "rate_limit_error", "You've reached your 5-hour usage limit. Your quota will reset when the current 5-hour window ends. To continue now, purchase extra usage or upgrade your plan: https://www.kimi.com/membership/subscription?tab=quota"): "usage_limit",
		apiErr("429", "rate_limit_error", "You've reached your weekly (7-day) usage limit. Your quota will reset when the current 7-day window ends."):                                                                                                             "usage_limit",
		apiErr("429", "rate_limit_error", "You've reached your monthly usage limit for this billing cycle. Your quota will be refreshed in the next cycle."):                                                                                                       "usage_limit",
		"error, status code: 429, message: You've reached your 5-hour usage limit. Your quota will reset when the current 5-hour window ends.":                                                                                                                     "usage_limit",
		apiErr("429", "rate_limit_error", "Your credit balance is insufficient. To continue, purchase extra usage or upgrade your plan"):                                                                                                                           "billing_error",
		apiErr("429", "rate_limit_error", "Your organization's Extra Usage balance has run out. Please contact your organization admin to add more Extra Usage."):                                                                                                  "billing_error",
		apiErr("429", "rate_limit_error", "You've reached the Extra Usage limit set for your account by your organization. Please contact your organization admin to increase your limit."):                                                                        "billing_error",
		apiErr("403", "permission_error", "Your current subscription does not have access to k3.1-pro. Upgrade to higher-tier Kimi Code plans."):                                                                                                                   "model_unavailable",
		apiErr("403", "permission_error", "Your current plan supports only k3 up to 256K context. 1M context is available on higher-tier Kimi Code plans."):                                                                                                        "model_unavailable",
		apiErr("404", "not_found_error", "Not found the model kimi-for-coding or Permission denied"):                                                                                                                                                               "model_unavailable",
		// Zhipu GLM / Z.ai Coding Plan (docs.z.ai api-code: 1308, 1310, 1309, 1113)
		apiErr("429", "rate_limit_error", "Usage limit reached for 5 hour. Your limit will reset at 2026-12-10 15:00:00"):                                                                              "usage_limit",
		apiErr("429", "rate_limit_error", "Weekly/Monthly Limit Exhausted. Your limit will reset at 2026-12-14 10:00:00"):                                                                              "usage_limit",
		apiErr("429", "rate_limit_error", "Your GLM Coding Plan package has expired and is temporarily unavailable. You can resume using it after renewing the subscription on the official website."): "billing_error",
		apiErr("429", "rate_limit_error", "Insufficient balance or no resource package. Please recharge."):                                                                                             "billing_error",
		apiErr("429", "1113", "余额不足或无可用资源包,请充值。"):                                                                                                                                                      "billing_error",
		// DeepSeek (api-docs.deepseek.com error codes: 402)
		"API Error: 402 Insufficient Balance: exit status 1": "billing_error",
		`API Error: 402 {"error":{"message":"Insufficient Balance","type":"unknown_error","param":null,"code":"invalid_request_error"}}: exit status 1`: "billing_error",
		// Claude Code's own wording for a model the account can't use
		"There's an issue with the selected model (claude-opus-9). It may not exist or you may not have access to it. Run /model to pick a different model.: exit status 1": "model_unavailable",
	} {
		if c, r := Classify(msg); c != want || r {
			t.Errorf("Classify(%.80q) = %q retry=%v, want %q, no retry", msg, c, r, want)
		}
	}
}

// Short-lived limits keep retrying: they clear in seconds to minutes.
func TestClassifyProviderTransientStays(t *testing.T) {
	for msg, want := range map[string]string{
		apiErr("429", "rate_limit_error", "We're receiving too many requests at the moment. Please wait a moment and try again."):                         "rate_limit",
		apiErr("429", "rate_limit_error", "You've reached your concurrent request limit. Please wait for your ongoing requests to finish and try again."): "rate_limit",
		apiErr("429", "rate_limit_error", "The engine is currently overloaded, please try again later"):                                                   "rate_limit",
		apiErr("529", "overloaded_error", "Overloaded"):                  "overloaded",
		"you've reached your goal. the usage limit is 10: exit status 1": "process_exit",
		"read the balance sheet: exit status 1":                          "process_exit",
	} {
		if c, r := Classify(msg); c != want || !r {
			t.Errorf("Classify(%.80q) = %q retry=%v, want %q, retry", msg, c, r, want)
		}
	}
}
