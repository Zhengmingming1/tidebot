package app

import (
	"context"
	"testing"
	"time"
)

// Qwen / DashScope Coding Plan allowance, arrears, a model the account can't use and
// the content inspection refusal: before, one scheduled fire started Claude Code 3
// times (rate_limit / process_exit, retried after 1 and 5 minutes). Now 1 run, and
// the failure counts once.
func TestScheduledDashScopeNotRetried(t *testing.T) {
	t.Setenv("TIDEBOT_MOCK_STEPS", "1")
	t.Setenv("TIDEBOT_MOCK_STEP_SLEEP", "0")
	a := newTestApp(t)
	a.retryScale = 0.0001
	ctx := context.Background()
	for i, msg := range []string{
		// the mock prints the text into its JSON result unescaped: no quotes here
		"API Error: 429 hour allocated quota exceeded",
		"API Error: 400 Arrearage: Access denied, please make sure your account is in good standing.",
		"API Error: 403 Model.AccessDenied: Model access denied.",
		"API Error: 400 DataInspectionFailed: Input data may contain inappropriate content.",
	} {
		task, err := a.EnsureTask(ctx, "dashscope "+string(rune('a'+i)), "do it", "", "", t.TempDir())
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
