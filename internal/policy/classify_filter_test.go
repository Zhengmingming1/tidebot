package policy

import "testing"

// Content safety refusals (Claude Code, Kimi, DeepSeek, Zhipu GLM) come back the
// same for the same prompt and skill. Before, the Claude Code / Kimi / GLM ones read
// as process_exit (a scheduled run tried 3 times) and DeepSeek's as invalid_request.
func TestClassifyContentFilter(t *testing.T) {
	for _, msg := range []string{
		// Claude Code (code.claude.com/docs errors: Usage Policy refusal, cyber safeguard)
		"API Error: Claude Code is unable to respond to this request, which appears to violate our Usage Policy (https://www.anthropic.com/legal/aup). Please double press esc to edit your last message or start a new session for Claude Code to assist with a different task.: exit status 1",
		"API Error: Claude Code is unable to respond to this request, which appears to violate our Usage Policy (https://www.anthropic.com/legal/aup). This request triggered cyber-related safeguards. Try rephrasing the request or attempting a different approach.\n\nRequest ID: req_011CbAo6udqriFxWqQCUVvJo: exit status 1",
		"API Error: Opus 4.8 has safety measures that flagged this message for a cybersecurity topic. To learn about the Cyber Verification Program and apply for access, visit our help center: https://support.claude.com/en/articles/14604842-real-time-cyber-safeguards-on-claude.: exit status 1",
		"API Error: Opus 4.7's safeguards flagged this message for a cybersecurity topic. If your work requires this access, you can apply for an exemption: https://claude.com/form/cyber-use-case: exit status 1",
		// Kimi (platform.kimi.com/docs/api/errors, Kimi Code error reference)
		apiErr("400", "content_filter", "The request was rejected because it was considered high risk"),
		"error, status code: 400, message: The request was rejected because it was considered high risk: exit status 1",
		// DeepSeek
		`API Error: 400 {"error":{"message":"Content Exists Risk","type":"invalid_request_error","param":null,"code":"invalid_request_error"}}: exit status 1`,
		// Zhipu GLM / Z.ai (docs.bigmodel.cn content safety: 1301)
		`API Error: 400 {"contentFilter":[{"level":1,"role":"user"}],"error":{"code":"1301","message":"系统检测到输入或生成内容可能包含不安全或敏感内容，请您避免输入易产生敏感内容的提示语，感谢您的配合。"}}: exit status 1`,
		apiErr("400", "1301", "系统检测到输入或生成内容可能包含不安全或敏感内容，请您避免输入易产生敏感内容的提示语，感谢您的配合。"),
	} {
		if c, r := Classify(msg); c != "content_filter" || r {
			t.Errorf("Classify(%.90q) = %q retry=%v, want content_filter, no retry", msg, c, r)
		}
	}
}

// Words near the filter phrases that are not a refusal keep their old classes.
func TestClassifyContentFilterNearMisses(t *testing.T) {
	for msg, want := range map[string]string{
		"read the usage policy doc: exit status 1":                                     "process_exit",
		"the risk report has high risk items: exit status 1":                           "process_exit",
		apiErr("400", "invalid_request_error", "Invalid model name"):                   "invalid_request",
		"Usage limit reached for 5 hour. Your limit will reset at 2026-12-10 15:00:00": "usage_limit",
	} {
		if c, _ := Classify(msg); c != want {
			t.Errorf("Classify(%.80q) = %q, want %q", msg, c, want)
		}
	}
}
