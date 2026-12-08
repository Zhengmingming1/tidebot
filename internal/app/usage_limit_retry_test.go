package app

import (
	"context"
	"testing"
	"time"
)

// A scheduled run that hits the provider's usage window (Claude Code exits 1 with
// "You've hit your limit · resets …") is not retried: the window resets in hours, so
// retries 1 and 5 minutes later used to start Claude Code twice more for nothing and
// the pause reason read "process exited abnormally".
func TestScheduledUsageLimitNotRetried(t *testing.T) {
	t.Setenv("TIDEBOT_MOCK_STEPS", "1")
	t.Setenv("TIDEBOT_MOCK_STEP_SLEEP", "0")
	a := newTestApp(t)
	a.retryScale = 0.0001
	ctx := context.Background()
	for _, msg := range []string{
		"You've hit your limit · resets 5pm (Asia/Shanghai)",
		"Credit balance is too low",
	} {
		task, err := a.EnsureTask(ctx, "limited "+msg[:5], "do it", "", "", t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		t.Setenv("TIDEBOT_MOCK_FAIL_MSG", msg)
		a.runWithPolicy(ctx, task, "cron", "production", 0)
		time.Sleep(time.Second) // a retry would be scheduled within milliseconds (retryScale)
		var n int
		_ = a.DB.QueryRow(`SELECT COUNT(*) FROM runs WHERE task_id=?`, task.ID).Scan(&n)
		if n != 1 {
			t.Errorf("%q: runs = %d, want 1 (no retry)", msg, n)
		}
		if f := a.Policy.Get(ctx, task.ID).ConsecutiveFailures; f != 1 {
			t.Errorf("%q: failures = %d, want 1", msg, f)
		}
	}
}
