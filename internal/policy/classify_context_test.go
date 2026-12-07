package policy

import "testing"

// tidebot refuses to run when skill / plugin instructions do not fit the model context.
// Those errors used to classify as "budget" (shown as 预算不足 / "The budget has been
// used up", and as a breaker pause reason), sending the owner to spending settings.
func TestClassifyContextTooLarge(t *testing.T) {
	for _, msg := range []string{
		"skill instructions exceed the 256 KiB context budget (300000 bytes); shorten SKILL.md or split the workflow; instructions were not truncated",
		"skill instructions exceed the 256 KiB context budget; instructions were not truncated",
		"plugin instructions exceed the 256 KiB context budget",
		"context budget exceeded; required instructions were not truncated",
		"skill instructions exceed the legacy Claude limit; update Claude Code; instructions were not truncated",
	} {
		if c, r := Classify(msg); c != "context_too_large" || r {
			t.Errorf("Classify(%q) = %q retry=%v, want context_too_large, no retry", msg, c, r)
		}
	}
}

// Money budgets still classify as budget; internal work budgets do not.
func TestClassifyMoneyBudgetOnly(t *testing.T) {
	cases := map[string]string{
		"budget blocked: daily budget reached":                   "budget",
		"workflow budget reached":                                "budget",
		"cost budget exceeded: 0.5000 USD > 0.4000 USD":          "budget",
		"daily budget exceeded":                                  "budget",
		"Evaluation budget exhausted.":                           "budget",
		"Python resolver search budget exceeded":                 "unknown",
		"package metadata budget exceeded":                       "unknown",
		"package metadata budget exceeded; daily budget blocked": "budget",
	}
	for msg, want := range cases {
		if got, _ := Classify(msg); got != want {
			t.Errorf("Classify(%q) = %q, want %q", msg, got, want)
		}
	}
}

// "dangerous" counts as a whole word only: Claude Code's own option names
// (--dangerously-skip-permissions, dangerouslyDisableSandbox) in an error are not a
// blocked dangerous operation.
func TestClassifyDangerousWord(t *testing.T) {
	cases := map[string]string{
		"dangerous operation blocked": "danger_blocked",
		"Blocked by guard: rm -rf /":  "danger_blocked",
		"refused: Dangerous command":  "danger_blocked",
		"--dangerously-skip-permissions cannot be used with root/sudo privileges for security reasons: exit status 1": "process_exit",
		"dangerouslyDisableSandbox is not allowed by policy: exit status 1":                                           "process_exit",
	}
	for msg, want := range cases {
		if got, _ := Classify(msg); got != want {
			t.Errorf("Classify(%q) = %q, want %q", msg, got, want)
		}
	}
}
