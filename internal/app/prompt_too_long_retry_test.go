package app

import (
	"context"
	"testing"
	"time"
)

// A scheduled run whose conversation outgrew the model context ("Prompt is too long",
// exit 1) is not retried: retries 1 and 5 minutes later used to start Claude Code twice
// more from the same prompt, each attempt near a full context of input tokens.
func TestScheduledPromptTooLongNotRetried(t *testing.T) {
	t.Setenv("TIDEBOT_MOCK_STEPS", "1")
	t.Setenv("TIDEBOT_MOCK_STEP_SLEEP", "0")
	t.Setenv("TIDEBOT_MOCK_FAIL_MSG", "Prompt is too long")
	a := newTestApp(t)
	a.retryScale = 0.0001
	ctx := context.Background()
	task, err := a.EnsureTask(ctx, "long talk", "do it", "", "", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a.runWithPolicy(ctx, task, "cron", "production", 0)
	time.Sleep(time.Second) // a retry would be scheduled within milliseconds (retryScale)
	var n int
	_ = a.DB.QueryRow(`SELECT COUNT(*) FROM runs WHERE task_id=?`, task.ID).Scan(&n)
	if n != 1 {
		t.Errorf("runs = %d, want 1 (no retry)", n)
	}
	if f := a.Policy.Get(ctx, task.ID).ConsecutiveFailures; f != 1 {
		t.Errorf("failures = %d, want 1", f)
	}
}
