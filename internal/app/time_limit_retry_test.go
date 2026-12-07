package app

import (
	"context"
	"testing"
	"time"
)

// A scheduled run stopped at the owner's max duration is not run again. The workflow
// task's "task timeout" used to classify as "network" (retryable), so with the default
// RetryMax of 2 one firing ran three times: three times the time and money capped.
func TestScheduledTimeLimitNotRetried(t *testing.T) {
	t.Setenv("TIDEBOT_MOCK_STEPS", "1")
	t.Setenv("TIDEBOT_MOCK_STEP_SLEEP", "0")
	a := newTestApp(t)
	a.retryScale = 0.0001
	ctx := context.Background()
	task, err := a.EnsureTask(ctx, "capped", "do it", "", "", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TIDEBOT_MOCK_FAIL_MSG", taskTimeoutError("wfr_1", 30).Error())
	a.runWithPolicy(ctx, task, "cron", "production", 0)
	// a retry would be scheduled within milliseconds (retryScale); give it time to show
	time.Sleep(time.Second)
	var n int
	_ = a.DB.QueryRow(`SELECT COUNT(*) FROM runs WHERE task_id=?`, task.ID).Scan(&n)
	if n != 1 {
		t.Fatalf("runs = %d, want 1 (no retry after the max duration)", n)
	}
	if f := a.Policy.Get(ctx, task.ID).ConsecutiveFailures; f != 1 {
		t.Fatalf("failures = %d, want 1", f)
	}
}
