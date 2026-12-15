package app

import (
	"context"
	"strings"
	"testing"
	"time"
)

// A scheduled run that failed and was waiting for its automatic retry (1–5 minutes)
// when tidebot quit used to end silently: the retry was canceled and the failure
// notice it carried went with it (0 bell rows, 0 channel messages). Now the notice is
// written while quitting: one "run failed" row naming the attempt and how many
// retries already ran.
func TestRetryDroppedAtQuitStillNotifies(t *testing.T) {
	t.Setenv("TIDEBOT_MOCK_STEPS", "1")
	t.Setenv("TIDEBOT_MOCK_STEP_SLEEP", "0")
	t.Setenv("TIDEBOT_MOCK_FAIL_MSG", "API Error: overloaded_error")
	a := newTestApp(t)
	ctx := context.Background()
	task, err := a.EnsureTask(ctx, "quit while waiting", "do it", "", "", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	evaluationTestIPC(t, a) // short socket path (macOS)
	d, err := a.StartDaemon(ctx)
	if err != nil {
		t.Fatal(err)
	}
	a.runWithPolicy(ctx, task, "cron", "production", 0) // fails, retry in about a minute
	a.policyRuns.mu.Lock()
	pending := len(a.policyRuns.timers)
	a.policyRuns.mu.Unlock()
	if pending != 1 {
		t.Fatalf("pending retries = %d, want 1", pending)
	}
	var runID string
	_ = a.DB.QueryRow(`SELECT id FROM runs WHERE task_id=?`, task.ID).Scan(&runID)
	d.Stop() // quit before the retry

	var n int
	var key, params string
	_ = a.DB.QueryRow(`SELECT COUNT(*), COALESCE(MAX(msg_key),''), COALESCE(MAX(msg_params),'') FROM notifications WHERE event=? AND ref=?`, EventRunFailed, task.ID).Scan(&n, &key, &params)
	if n != 1 || key != EventRunFailed {
		t.Fatalf("run_failed notices after quit = %d (key %q), want 1", n, key)
	}
	var runs int
	_ = a.DB.QueryRow(`SELECT COUNT(*) FROM runs WHERE task_id=?`, task.ID).Scan(&runs)
	if runs != 1 || runID == "" {
		t.Fatalf("runs = %d", runs)
	}
	// a second close (the desktop calls Daemon.Stop then App.Close) sends nothing more
	a.flushPolicyNotices()
	_ = a.DB.QueryRow(`SELECT COUNT(*) FROM notifications WHERE event=?`, EventRunFailed).Scan(&n)
	if n != 1 {
		t.Fatalf("notices after second flush = %d", n)
	}
}

// The notice a dropped retry carries counts the retries that already ran.
func TestDroppedRetryNoticeCountsRetries(t *testing.T) {
	a := newTestApp(t)
	ch := a.Events.Subscribe(8)
	held := &Event{Kind: EventRunFailed, TaskID: "t1", RunID: "r2", Detail: "API Error: overloaded_error", Trigger: "retry", Retries: 1}
	if !a.schedulePolicyRetry(context.Background(), time.Hour, held, nil, func() { t.Error("retry ran after quit") }) {
		t.Fatal("not scheduled")
	}
	a.schedulePolicyRetry(context.Background(), time.Hour, nil, nil, func() {}) // carries nothing
	a.stopPolicyRuns()
	select {
	case e := <-ch:
		if e.RunID != "r2" || e.Retries != 1 {
			t.Fatalf("event %+v", e)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("dropped retry's notice not emitted")
	}
	if len(ch) != 0 {
		t.Fatalf("extra events: %d", len(ch))
	}
	a.policyRuns.mu.Lock()
	dropped := len(a.policyRuns.dropped)
	a.policyRuns.mu.Unlock()
	if dropped != 1 {
		t.Fatalf("kept for the quit flush: %d, want 1", dropped)
	}
	a.flushPolicyNotices()
	var params string
	_ = a.DB.QueryRow(`SELECT msg_params FROM notifications WHERE event=?`, EventRunFailed).Scan(&params)
	if params == "" || !strings.Contains(params, `"retries":"1"`) {
		t.Fatalf("notice params %q", params)
	}
}
