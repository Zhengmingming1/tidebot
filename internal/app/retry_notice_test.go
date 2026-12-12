package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// retryNoticeRun fires a task once on schedule and returns the run_failed / run_finished
// events it produced once all its attempts have ended (want runs in total).
func retryNoticeRun(t *testing.T, a *App, name string, want int) (failed, finished []Event) {
	t.Helper()
	ctx := context.Background()
	task, err := a.EnsureTask(ctx, name, "do it", "", "", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ch := a.Events.Subscribe(64)
	a.runWithPolicy(ctx, task, "cron", "production", 0)
	waitFor(t, 10*time.Second, func() bool {
		var n int
		_ = a.DB.QueryRow(`SELECT COUNT(*) FROM runs WHERE task_id=? AND status NOT IN ('queued','running')`, task.ID).Scan(&n)
		return n >= want
	})
	time.Sleep(time.Second) // another retry would start within milliseconds (retryScale)
	var n int
	_ = a.DB.QueryRow(`SELECT COUNT(*) FROM runs WHERE task_id=?`, task.ID).Scan(&n)
	if n != want {
		t.Fatalf("%s: runs = %d, want %d", name, n, want)
	}
	for len(ch) > 0 {
		switch e := <-ch; e.Kind {
		case EventRunFailed:
			failed = append(failed, e)
		case EventRunFinished:
			finished = append(finished, e)
		}
	}
	return failed, finished
}

// A scheduled run whose failure is retried used to send a "run failed" notice for every
// attempt: 3 for one firing that failed (RetryMax 2), and 1 false alarm for a firing a
// retry rescued. Now only the attempt after which nothing more is tried notifies, and
// says how many retries came before it.
func TestScheduledRetryNotifiesOnce(t *testing.T) {
	t.Setenv("TIDEBOT_MOCK_STEPS", "1")
	t.Setenv("TIDEBOT_MOCK_STEP_SLEEP", "0")
	a := newTestApp(t)
	a.retryScale = 0.0001

	// always overloaded (retryable): 3 runs, 1 notice after 2 retries
	t.Setenv("TIDEBOT_MOCK_FAIL_MSG", "API Error: overloaded_error")
	failed, _ := retryNoticeRun(t, a, "always overloaded", 3)
	if len(failed) != 1 {
		t.Fatalf("always failing: %d run_failed notices, want 1", len(failed))
	}
	if failed[0].Retries != 2 || failed[0].Trigger != "retry" || failed[0].RunID == "" {
		t.Fatalf("final notice retries=%d trigger=%q run=%q", failed[0].Retries, failed[0].Trigger, failed[0].RunID)
	}
	var last string
	_ = a.DB.QueryRow(`SELECT id FROM runs WHERE task_id=(SELECT task_id FROM runs WHERE id=?) ORDER BY rowid DESC LIMIT 1`, failed[0].RunID).Scan(&last)
	if last != failed[0].RunID {
		t.Fatalf("notice links run %s, last attempt is %s", failed[0].RunID, last)
	}
	m, ok := a.EventToMessage(failed[0])
	if !ok || m.Params["retries"] != "2" || !strings.Contains(m.Body, "2") || !strings.Contains(m.Body, "overloaded_error") {
		t.Fatalf("message %v %q %v", ok, m.Body, m.Params)
	}
	if _, body, ok := a.DesktopNotice(failed[0]); !ok || !strings.Contains(body, "2") || !strings.Contains(body, "overloaded_error") {
		t.Fatalf("desktop %v %q", ok, body)
	}

	// fails once, the retry succeeds: no failure notice at all
	cnt := filepath.Join(t.TempDir(), "cnt")
	if err := os.WriteFile(cnt, []byte("1"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TIDEBOT_MOCK_FAIL_COUNTER", cnt)
	failed, finished := retryNoticeRun(t, a, "rescued", 2)
	if len(failed) != 0 || len(finished) != 1 {
		t.Fatalf("rescued by a retry: %d failed, %d finished notices, want 0 / 1", len(failed), len(finished))
	}
	t.Setenv("TIDEBOT_MOCK_FAIL_COUNTER", "")

	// not retryable: 1 run, 1 notice as before, no retry count
	t.Setenv("TIDEBOT_MOCK_FAIL_MSG", "authentication_failed")
	failed, _ = retryNoticeRun(t, a, "bad key", 1)
	if len(failed) != 1 || failed[0].Retries != 0 {
		t.Fatalf("not retryable: %d notices %+v", len(failed), failed)
	}
	if m, _ := a.EventToMessage(failed[0]); m.Params["retries"] != "" || m.Body != failed[0].Detail {
		t.Fatalf("no-retry message changed: %q %v", m.Body, m.Params)
	}
}

// A retry that never gets to run (tidebot closing meanwhile) still sends the failure
// it was carrying, instead of losing it.
func TestHeldFailureSentWhenRetryCannotRun(t *testing.T) {
	a := newTestApp(t)
	ctx := context.Background()
	task, err := a.EnsureTask(ctx, "held", "do it", "", "", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ch := a.Events.Subscribe(8)
	a.stopPolicyRuns() // closing: enterPolicyRun refuses
	held := &Event{Kind: EventRunFailed, TaskID: task.ID, RunID: "r1", Detail: "API Error: overloaded_error", Trigger: "cron"}
	a.runPolicyAttempt(ctx, task, "retry", "production", 1, held)
	select {
	case e := <-ch:
		if e.Kind != EventRunFailed || e.RunID != "r1" {
			t.Fatalf("event %+v", e)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("held failure lost")
	}
}

// A failure outside a scheduled attempt (Run now, a button) is not held.
func TestHoldFailureOnlyInScheduledAttempt(t *testing.T) {
	if holdFailure(context.Background(), Event{Kind: EventRunFailed}) {
		t.Fatal("held without a sink")
	}
	s := &failureSink{}
	ctx := context.WithValue(context.Background(), failureSinkKey{}, s)
	if !holdFailure(ctx, Event{Kind: EventRunFailed, RunID: "x"}) || s.peek().RunID != "x" || s.take().RunID != "x" || s.take() != nil {
		t.Fatal("sink")
	}
	if holdFailure(context.WithValue(ctx, failureSinkKey{}, (*failureSink)(nil)), Event{}) {
		t.Fatal("a retry's context must not reuse the earlier attempt's sink")
	}
}
