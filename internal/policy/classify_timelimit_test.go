package policy

import "testing"

// A run stopped at the owner's opt-in max duration is the limit working, not a flaky
// network: it must not be retried. "task timeout" / "workflow timeout" used to read as
// "network" (retryable), so a scheduled workflow task that hit its max duration was run
// again RetryMax (2 by default) times.
func TestClassifyOwnTimeLimit(t *testing.T) {
	for _, msg := range []string{
		"workflow run wfr_18f3c: task timeout (30 min)",
		"workflow timeout",
		"workflow run wfr_18f3c: failed: workflow timeout",
		"context deadline exceeded",
		"run timed out",
	} {
		if c, r := Classify(msg); c != "time_limit" || r {
			t.Errorf("Classify(%q) = %q retry=%v, want time_limit, no retry", msg, c, r)
		}
	}
}

// Provider and transport timeouts are still network errors and still retried.
func TestClassifyProviderTimeoutStillNetwork(t *testing.T) {
	for _, msg := range []string{
		"API Error: Request timed out.",
		"API Error: Connection error.",
		`Post "https://api.anthropic.com/v1/messages": context deadline exceeded (Client.Timeout exceeded while awaiting headers)`,
		"dial tcp 1.2.3.4:443: i/o timeout",
		"node a: request timeout",
	} {
		if c, r := Classify(msg); c != "network" || !r {
			t.Errorf("Classify(%q) = %q retry=%v, want network, retry", msg, c, r)
		}
	}
}
