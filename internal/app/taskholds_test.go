package app

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestTaskHolds: a pending automatic retry and a run held back for power are
// listed for the task pages. Before, nothing outside the runs table told of
// them: the page showed the failed / skipped run and the next cron slot only.
func TestTaskHolds(t *testing.T) {
	counter := filepath.Join(t.TempDir(), "fails")
	if err := os.WriteFile(counter, []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TIDEBOT_MOCK_FAIL_MSG", "API Error: overloaded_error")
	t.Setenv("TIDEBOT_MOCK_FAIL_COUNTER", counter)
	a := newTestApp(t)
	ctx := context.Background()
	if h := a.TaskHolds(); h != nil {
		t.Fatalf("idle holds %+v", h)
	}
	task, err := a.EnsureTask(ctx, "holds", "do it", "", "", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a.runWithPolicy(ctx, task, "cron", "production", 0) // fails, retry in about a minute
	h := a.TaskHolds()[task.ID]
	if h.RetryAttempt != 1 || !h.PowerSince.IsZero() {
		t.Fatalf("after the failure %+v", h)
	}
	if d := time.Until(h.RetryAt); d < 30*time.Second || d > 2*time.Minute {
		t.Fatalf("retry in %s, want about a minute", d)
	}

	held := time.Now().Add(-time.Hour).Truncate(time.Second)
	a.holdForPower("other", held)
	holds := a.TaskHolds()
	if len(holds) != 2 || !holds["other"].PowerSince.Equal(held) || !holds["other"].RetryAt.IsZero() || holds[task.ID].RetryAttempt != 1 {
		t.Fatalf("with a power hold %+v", holds)
	}

	// quitting: the stopped retry is no longer promised by this core
	a.stopPolicyRuns()
	a.flushPolicyNotices()
	holds = a.TaskHolds()
	if _, ok := holds[task.ID]; ok || len(holds) != 1 {
		t.Fatalf("after quit %+v", holds)
	}
}
