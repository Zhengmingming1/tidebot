package policy

import "testing"

const quotaMsg = "You exceeded your current quota, please check your plan and billing details."

// DashScope answers its tokens-per-minute throttle (Throttling.AllocationQuota /
// insufficient_quota, 429) with OpenAI's empty-account sentence. Before, the
// "billing" in it made it a billing_error everywhere: a scheduled Qwen run hit by
// the TPM throttle was not retried and the owner was told to top up. Elsewhere (an
// OpenAI account behind a proxy) it still means no money left.
func TestClassifyAtDashScopeQuota(t *testing.T) {
	msgs := []string{
		dashErr("429", "Throttling.AllocationQuota", quotaMsg),
		dashErr("429", "insufficient_quota", quotaMsg),
		apiErr("429", "rate_limit_error", quotaMsg),
	}
	dash := []string{
		"https://dashscope.aliyuncs.com/apps/anthropic",
		"https://coding.dashscope.aliyuncs.com/apps/anthropic",
		"https://coding-intl.dashscope.aliyuncs.com/apps/anthropic",
		"https://dashscope-intl.aliyuncs.com/apps/anthropic",
		"https://DashScope-US.aliyuncs.com/apps/anthropic",
	}
	for _, m := range msgs {
		for _, base := range dash {
			if c, r := ClassifyAt(m, base); c != "rate_limit" || !r {
				t.Errorf("ClassifyAt(%.50q, %s) = %s %v, want rate_limit retryable", m, base, c, r)
			}
		}
		for _, base := range []string{"", "https://api.anthropic.com", "https://openrouter.ai/api",
			"https://dashscope.aliyuncs.com.evil.example/apps", "https://notdashscope.aliyuncs.com/x"} {
			if c, r := ClassifyAt(m, base); c != "billing_error" || r {
				t.Errorf("ClassifyAt(%.50q, %q) = %s %v, want billing_error (unchanged)", m, base, c, r)
			}
		}
		if c, _ := Classify(m); c != "billing_error" {
			t.Errorf("Classify(%.50q) = %s, want billing_error (no provider known)", m, c)
		}
	}
	// at DashScope, its other words keep their classes
	base := dash[0]
	for msg, want := range map[string]string{
		dashErr("400", "Arrearage", "Access denied, please make sure your account is in good standing."):            "billing_error",
		apiErr("429", "rate_limit_error", "hour allocated quota exceeded"):                                          "usage_limit",
		dashErr("429", "Throttling.AllocationQuota", "Free allocated quota exceeded."):                              "model_unavailable",
		dashErr("429", "Throttling.AllocationQuota", "Allocated quota exceeded, please increase your quota limit."): "rate_limit",
		"": "ok",
	} {
		if c, _ := ClassifyAt(msg, base); c != want {
			t.Errorf("ClassifyAt(%.50q, dashscope) = %s, want %s", msg, c, want)
		}
	}
}

func TestIsDashScope(t *testing.T) {
	for base, want := range map[string]bool{
		"https://dashscope.aliyuncs.com/apps/anthropic":             true,
		"https://coding-intl.dashscope.aliyuncs.com/apps/anthropic": true,
		"https://dashscope-intl.aliyuncs.com":                       true,
		" https://dashscope.aliyuncs.com:443/x ":                    true,
		"":                                                          false,
		"https://api.anthropic.com":                                 false,
		"https://aliyuncs.com":                                      false,
		"https://oss.aliyuncs.com":                                  false,
		"https://dashscopex.aliyuncs.com":                           false,
		"https://dashscope.aliyuncs.com.evil.x":                     false,
		"://bad":                                                    false,
	} {
		if got := IsDashScope(base); got != want {
			t.Errorf("IsDashScope(%q) = %v, want %v", base, got, want)
		}
	}
}
