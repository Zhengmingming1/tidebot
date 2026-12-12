package app

import (
	"context"
	"testing"
	"time"
)

// DashScope's tokens-per-minute throttle says "You exceeded your current quota, please
// check your plan and billing details." Before, a scheduled run on the Qwen preset
// that hit it was a billing_error: 1 run, a breaker strike, no retry, though the
// throttle clears within a minute. Now it is retried like the same throttle's other
// wording ("Allocated quota exceeded"); on a provider where the sentence means an
// empty account (here the test default) it still is not.
func TestScheduledDashScopeQuotaRetried(t *testing.T) {
	t.Setenv("TIDEBOT_MOCK_STEPS", "1")
	t.Setenv("TIDEBOT_MOCK_STEP_SLEEP", "0")
	t.Setenv("TIDEBOT_MOCK_FAIL_MSG", "API Error: 429 insufficient_quota: You exceeded your current quota, please check your plan and billing details.")
	a := newTestApp(t)
	a.retryScale = 0.0001
	ctx := context.Background()
	runs := func(provider string, want int) int {
		t.Helper()
		task, err := a.EnsureTask(ctx, "quota "+provider, "do it", "", provider, t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		view, err := a.Tasks.Get(ctx, task.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got := a.taskProviderName(ctx, task, &view); provider != "" && got != provider {
			t.Fatalf("task provider = %q, want %q", got, provider)
		}
		a.runWithPolicy(ctx, task, "cron", "production", 0)
		deadline := time.Now().Add(10 * time.Second)
		var n int
		for {
			_ = a.DB.QueryRow(`SELECT COUNT(*) FROM runs WHERE task_id=? AND status NOT IN ('queued','running')`, task.ID).Scan(&n)
			if n >= want || time.Now().After(deadline) {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		time.Sleep(time.Second) // a retry would be scheduled within milliseconds (retryScale)
		_ = a.DB.QueryRow(`SELECT COUNT(*) FROM runs WHERE task_id=?`, task.ID).Scan(&n)
		return n
	}
	if n := runs("qwen", 3); n != 3 {
		t.Errorf("qwen (DashScope): runs = %d, want 3 (retried as a throttle)", n)
	}
	if n := runs("", 1); n != 1 {
		t.Errorf("default provider: runs = %d, want 1 (billing, not retried)", n)
	}
}
