package policy

import "testing"

// Claude Code's own words when the subscription / plan usage window is used up.
// The run fails fast and Claude Code exits 1, so tidebot sees "<text>: exit status 1",
// which used to read as "process_exit" (retried after 1 and 5 minutes, then paused as
// "process exited abnormally"); retrying minutes later cannot help, the window resets
// in hours.
func TestClassifyUsageLimit(t *testing.T) {
	for _, msg := range []string{
		"You've hit your limit · resets 5pm (Asia/Shanghai): exit status 1",
		"You’ve hit your session limit · resets 3am: exit status 1",
		"You've hit your weekly limit · resets Dec 9, 10am",
		"Usage limit reached · limit resets 9pm",
		"Claude AI usage limit reached|1765195200: exit status 1",
		"Claude usage limit reached. Your limit will reset at 3pm (America/New_York).",
		"Opus weekly limit reached ∙ resets Oct 9, 10am",
	} {
		if c, r := Classify(msg); c != "usage_limit" || r {
			t.Errorf("Classify(%q) = %q retry=%v, want usage_limit, no retry", msg, c, r)
		}
	}
}

// Account money problems on the provider side are billing, not tidebot's budget and
// not a process crash.
func TestClassifyProviderBilling(t *testing.T) {
	for _, msg := range []string{
		"Credit balance is too low: exit status 1",
		"You've hit your monthly spend limit.: exit status 1",
		"You've hit your team's shared budget. Run /usage-credits to raise it: exit status 1",
		"You're out of extra usage: exit status 1",
	} {
		if c, r := Classify(msg); c != "billing_error" || r {
			t.Errorf("Classify(%q) = %q retry=%v, want billing_error, no retry", msg, c, r)
		}
	}
}

// Real rate limits and tidebot's own budget keep their classes.
func TestClassifyUsageLimitLeavesOthers(t *testing.T) {
	for msg, want := range map[string]string{
		`API Error: 429 {"type":"error","error":{"type":"rate_limit_error"}}`: "rate_limit",
		"daily budget exceeded":                       "budget",
		"exit status 1":                               "process_exit",
		"context limit reached":                       "unknown",
		"limit the output to 10 lines: exit status 2": "process_exit",
	} {
		if c, _ := Classify(msg); c != want {
			t.Errorf("Classify(%q) = %q, want %q", msg, c, want)
		}
	}
}
