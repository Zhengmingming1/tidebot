package app

import (
	"context"
	"testing"
	"time"
)

// Quota, balance and plan errors of the Anthropic-compatible presets come as
// "API Error: 429 {…}" (or 402 / 403): before, a scheduled run was started 3 times
// (rate_limit / process_exit, retried after 1 and 5 minutes) and the pause reason
// read "rate limited". Now 1 run, and the failure counts once.
func TestScheduledProviderQuotaNotRetried(t *testing.T) {
	t.Setenv("TIDEBOT_MOCK_STEPS", "1")
	t.Setenv("TIDEBOT_MOCK_STEP_SLEEP", "0")
	a := newTestApp(t)
	a.retryScale = 0.0001
	ctx := context.Background()
	for i, msg := range []string{
		// the mock prints the text into its JSON result unescaped: no quotes here
		"API Error: 429 error, status code: 429, message: You've reached your 5-hour usage limit. Your quota will reset when the current 5-hour window ends.",
		"API Error: 429 Your credit balance is insufficient. To continue, purchase extra usage or upgrade your plan",
		"API Error: 403 Your current subscription does not have access to k3.1-pro.",
		"API Error: 402 Insufficient Balance",
	} {
		task, err := a.EnsureTask(ctx, "quota "+string(rune('a'+i)), "do it", "", "", t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		t.Setenv("TIDEBOT_MOCK_FAIL_MSG", msg)
		a.runWithPolicy(ctx, task, "cron", "production", 0)
		time.Sleep(time.Second) // a retry would be scheduled within milliseconds (retryScale)
		var n int
		_ = a.DB.QueryRow(`SELECT COUNT(*) FROM runs WHERE task_id=?`, task.ID).Scan(&n)
		if n != 1 {
			t.Errorf("%.40q: runs = %d, want 1 (no retry)", msg, n)
		}
		if f := a.Policy.Get(ctx, task.ID).ConsecutiveFailures; f != 1 {
			t.Errorf("%.40q: failures = %d, want 1", msg, f)
		}
	}
}
