package app

import (
	"context"
	"testing"
	"time"
)

// A provider's content safety refusal is the same on the next attempt: before, a
// scheduled run was started 3 times (process_exit, retried after 1 and 5 minutes).
// Now 1 run, and the failure counts once.
func TestScheduledContentFilterNotRetried(t *testing.T) {
	t.Setenv("TIDEBOT_MOCK_STEPS", "1")
	t.Setenv("TIDEBOT_MOCK_STEP_SLEEP", "0")
	a := newTestApp(t)
	a.retryScale = 0.0001
	ctx := context.Background()
	for i, msg := range []string{
		// the mock prints the text into its JSON result unescaped: no quotes here
		"API Error: Claude Code is unable to respond to this request, which appears to violate our Usage Policy (https://www.anthropic.com/legal/aup).",
		"error, status code: 400, message: The request was rejected because it was considered high risk",
		"API Error: 400 系统检测到输入或生成内容可能包含不安全或敏感内容，请您避免输入易产生敏感内容的提示语，感谢您的配合。",
	} {
		task, err := a.EnsureTask(ctx, "filter "+string(rune('a'+i)), "do it", "", "", t.TempDir())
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
