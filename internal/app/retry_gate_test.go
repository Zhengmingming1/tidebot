package app

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/scheduler"
)

func gatedCount(a *App) int {
	a.policyRuns.mu.Lock()
	defer a.policyRuns.mu.Unlock()
	return len(a.policyRuns.gated)
}

func waitGatedCount(t *testing.T, a *App, want int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if gatedCount(a) == want {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("gated retries = %d, want %d", gatedCount(a), want)
}

func quietWindowCovering(now time.Time, loc *time.Location) scheduler.Quiet {
	l := now.In(loc)
	from := l.Add(-time.Hour).Format("15:04")
	to := l.Add(time.Hour).Format("15:04")
	return scheduler.Quiet{On: true, From: from, To: to}
}

// TestRetryWaitsForManualSchedulePause: a pending automatic retry that comes due
// while "pause all schedules" is active (manual pause) does not run and does not
// emit a failure notice while paused; it stays in policy.retries and TaskHolds,
// and runs once when schedules are resumed.
func TestRetryWaitsForManualSchedulePause(t *testing.T) {
	counter := filepath.Join(t.TempDir(), "fails")
	if err := os.WriteFile(counter, []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TIDEBOT_MOCK_STEPS", "1")
	t.Setenv("TIDEBOT_MOCK_STEP_SLEEP", "0")
	t.Setenv("TIDEBOT_MOCK_FAIL_MSG", "API Error: overloaded_error")
	t.Setenv("TIDEBOT_MOCK_FAIL_COUNTER", counter) // first attempt fails, retry succeeds
	a := newTestApp(t)
	a.retryScale = 1.0 / 60 // backoff 1-5 min -> 0.8-1.2 s
	ctx := context.Background()
	task, err := a.EnsureTask(ctx, "paused retry", "do it", "", "", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ch := a.Events.Subscribe(64)
	// the scheduled attempt fails while schedules run, then "pause all" begins
	// before its retry is due (a cron run dispatched during the pause would be
	// held at its start, schedgate.go)
	a.runWithPolicy(ctx, task, "cron", "production", 0)
	if _, err := a.SetSchedPause(ctx, true, "manual"); err != nil {
		t.Fatal(err)
	}
	waitGatedCount(t, a, 1)
	time.Sleep(300 * time.Millisecond)

	if n := countRuns(t, a, task.ID, "succeeded"); n != 0 {
		t.Fatalf("retry ran while schedules were paused: %d succeeded", n)
	}
	if n := len(storedRetries(t, a)); n != 1 {
		t.Fatalf("stored retries while paused = %d, want 1", n)
	}
	if h := a.TaskHolds()[task.ID]; h.RetryAt.IsZero() {
		t.Fatal("TaskHolds missing parked retry during manual pause")
	}
	for len(ch) > 0 {
		if e := <-ch; e.Kind == EventRunFailed {
			t.Fatalf("failure notice emitted while retry is parked: %+v", e)
		}
	}

	// Resume: the parked retry wakes immediately, runs once and succeeds.
	if _, err := a.SetSchedPause(ctx, false, ""); err != nil {
		t.Fatal(err)
	}
	waitRuns(t, a, task.ID, "succeeded", 1)
	waitGatedCount(t, a, 0)
	if n := len(storedRetries(t, a)); n != 0 {
		t.Fatalf("stored retries after resume = %d, want 0", n)
	}
	if h := a.TaskHolds()[task.ID]; !h.RetryAt.IsZero() {
		t.Fatalf("TaskHolds still shows retry at %s", h.RetryAt)
	}
	for len(ch) > 0 {
		if e := <-ch; e.Kind == EventRunFailed {
			t.Fatalf("failure notice emitted although retry succeeded: %+v", e)
		}
	}
}

// TestRetryWaitsForTimedSchedulePause: a retry that comes due during a timed
// pause waits until the pause ends and runs automatically; resuming early wakes
// it right away instead of waiting for the full pause duration.
func TestRetryWaitsForTimedSchedulePause(t *testing.T) {
	t.Run("expires naturally", func(t *testing.T) {
		counter := filepath.Join(t.TempDir(), "fails")
		if err := os.WriteFile(counter, []byte("1"), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("TIDEBOT_MOCK_STEPS", "1")
		t.Setenv("TIDEBOT_MOCK_STEP_SLEEP", "0")
		t.Setenv("TIDEBOT_MOCK_FAIL_MSG", "API Error: overloaded_error")
		t.Setenv("TIDEBOT_MOCK_FAIL_COUNTER", counter)
		a := newTestApp(t)
		a.retryScale = 1.0 / 60 // backoff 1-5 min -> 0.8-1.2 s
		ctx := context.Background()
		task, err := a.EnsureTask(ctx, "timed pause retry", "do it", "", "", t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		a.runWithPolicy(ctx, task, "cron", "production", 0)
		until := time.Now().Add(1500 * time.Millisecond)
		a.Sched.PauseUntil(true, until)
		waitGatedCount(t, a, 1)
		if n := countRuns(t, a, task.ID, "succeeded"); n != 0 {
			t.Fatalf("retry ran before timed pause ended: %d", n)
		}
		if h := a.TaskHolds()[task.ID]; h.RetryAt.IsZero() {
			t.Fatal("TaskHolds missing timed-pause retry")
		}
		waitRuns(t, a, task.ID, "succeeded", 1)
		waitGatedCount(t, a, 0)
	})

	t.Run("early resume wakes immediately", func(t *testing.T) {
		counter := filepath.Join(t.TempDir(), "fails")
		if err := os.WriteFile(counter, []byte("1"), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("TIDEBOT_MOCK_STEPS", "1")
		t.Setenv("TIDEBOT_MOCK_STEP_SLEEP", "0")
		t.Setenv("TIDEBOT_MOCK_FAIL_MSG", "API Error: overloaded_error")
		t.Setenv("TIDEBOT_MOCK_FAIL_COUNTER", counter)
		a := newTestApp(t)
		a.retryScale = 1.0 / 60 // backoff 1-5 min -> 0.8-1.2 s
		ctx := context.Background()
		task, err := a.EnsureTask(ctx, "early resume retry", "do it", "", "", t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		a.runWithPolicy(ctx, task, "cron", "production", 0)
		if _, err := a.SetSchedPause(ctx, true, "1h"); err != nil {
			t.Fatal(err)
		}
		waitGatedCount(t, a, 1)
		if _, err := a.SetSchedPause(ctx, false, ""); err != nil {
			t.Fatal(err)
		}
		waitRuns(t, a, task.ID, "succeeded", 1)
		waitGatedCount(t, a, 0)
	})
}

// TestRetryWaitsForQuietHours: a retry coming due inside quiet hours does not
// run or notify; TaskHolds points to the quiet window's end, and turning quiet
// hours off wakes it immediately.
func TestRetryWaitsForQuietHours(t *testing.T) {
	counter := filepath.Join(t.TempDir(), "fails")
	if err := os.WriteFile(counter, []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TIDEBOT_MOCK_STEPS", "1")
	t.Setenv("TIDEBOT_MOCK_STEP_SLEEP", "0")
	t.Setenv("TIDEBOT_MOCK_FAIL_MSG", "API Error: overloaded_error")
	t.Setenv("TIDEBOT_MOCK_FAIL_COUNTER", counter)
	a := newTestApp(t)
	a.retryScale = 1.0 / 60 // backoff 1-5 min -> 0.8-1.2 s
	ctx := context.Background()
	task, err := a.EnsureTask(ctx, "quiet retry", "do it", "", "", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	q := quietWindowCovering(time.Now(), a.Loc())
	if _, err := a.SetQuiet(ctx, q); err != nil {
		t.Fatal(err)
	}
	in, end := a.Sched.QuietState(time.Now())
	if !in {
		t.Fatalf("expected quiet hours active for %+v", q)
	}
	ch := a.Events.Subscribe(64)
	q.On = false
	if _, err := a.SetQuiet(ctx, q); err != nil {
		t.Fatal(err)
	}
	a.runWithPolicy(ctx, task, "cron", "production", 0)
	q.On = true
	if _, err := a.SetQuiet(ctx, q); err != nil {
		t.Fatal(err)
	}
	waitGatedCount(t, a, 1)
	time.Sleep(250 * time.Millisecond)

	if n := countRuns(t, a, task.ID, "succeeded"); n != 0 {
		t.Fatalf("retry ran during quiet hours: %d succeeded", n)
	}
	h := a.TaskHolds()[task.ID]
	if h.RetryAt.IsZero() || h.RetryAt.UTC().Truncate(time.Second) != end.UTC().Truncate(time.Second) {
		t.Fatalf("TaskHolds RetryAt = %s, want quiet end %s", h.RetryAt, end)
	}
	for len(ch) > 0 {
		if e := <-ch; e.Kind == EventRunFailed {
			t.Fatalf("failure notice emitted during quiet hours: %+v", e)
		}
	}

	// Turning quiet hours off wakes the parked retry immediately.
	q.On = false
	if _, err := a.SetQuiet(ctx, q); err != nil {
		t.Fatal(err)
	}
	waitRuns(t, a, task.ID, "succeeded", 1)
	waitGatedCount(t, a, 0)
}

// TestGatedRetryCanceledByManualSuccessOrDelete: while parked during pause all,
// a manual success or task deletion drops the parked retry immediately so
// resuming neither runs a duplicate nor emits a stale failure notice.
func TestGatedRetryCanceledByManualSuccessOrDelete(t *testing.T) {
	a := newTestApp(t)
	ctx := context.Background()
	tkManual, err := a.EnsureTask(ctx, "rescued", "do it", "", "", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	tkDel, err := a.EnsureTask(ctx, "deleted", "do it", "", "", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.SetSchedPause(ctx, true, "manual"); err != nil {
		t.Fatal(err)
	}
	ch := a.Events.Subscribe(64)
	now := time.Now()
	held1 := &Event{Kind: EventRunFailed, TaskID: tkManual.ID, RunID: "r1", Detail: "overloaded"}
	held2 := &Event{Kind: EventRunFailed, TaskID: tkDel.ID, RunID: "r2", Detail: "overloaded"}
	a.runRetryDue(ctx, tkManual, "production", 1, held1, now.Add(-time.Minute), now)
	a.runRetryDue(ctx, tkDel, "production", 1, held2, now.Add(-time.Minute), now)
	waitGatedCount(t, a, 2)

	// Manual run succeeds -> drops tkManual's parked retry.
	if err := a.runTaskTrigger(ctx, tkManual, "manual", "production"); err != nil {
		t.Fatal(err)
	}
	waitGatedCount(t, a, 1)
	if h := a.TaskHolds()[tkManual.ID]; !h.RetryAt.IsZero() {
		t.Fatalf("rescued task still in TaskHolds: %+v", h)
	}

	// Delete tkDel -> drops tkDel's parked retry.
	a.taskDeleted(ctx, tkDel.ID)
	waitGatedCount(t, a, 0)
	if n := len(storedRetries(t, a)); n != 0 {
		t.Fatalf("stored retries = %d, want 0", n)
	}

	if _, err := a.SetSchedPause(ctx, false, ""); err != nil {
		t.Fatal(err)
	}
	time.Sleep(250 * time.Millisecond)
	if n := countRuns(t, a, tkManual.ID, "succeeded"); n != 1 {
		t.Fatalf("rescued task succeeded runs = %d, want 1 (manual only)", n)
	}
	if n := countRuns(t, a, tkDel.ID, "succeeded"); n != 0 {
		t.Fatalf("deleted task ran after resume: %d", n)
	}
	for len(ch) > 0 {
		if e := <-ch; e.Kind == EventRunFailed {
			t.Fatalf("unexpected failure notice: %+v", e)
		}
	}
}

// TestGatedRetryExpiredAndSkipPolicyOnResume: when a parked retry wakes after
// pause all ends, tasks with catchup="skip" or whose catch-up grace window has
// passed do not run, and their earlier failure notice is emitted.
func TestGatedRetryExpiredAndSkipPolicyOnResume(t *testing.T) {
	a := newTestApp(t)
	ctx := context.Background()
	tkSkip, err := a.EnsureTask(ctx, "skip catchup", "do it", "", "", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	tkOld, err := a.EnsureTask(ctx, "old retry", "do it", "", "", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	setPrio(t, a, tkSkip.ID, "normal", "skip")
	if _, err := a.SetSchedPause(ctx, true, "manual"); err != nil {
		t.Fatal(err)
	}
	ch := a.Events.Subscribe(64)
	now := time.Now()
	a.runRetryDue(ctx, tkSkip, "production", 1, &Event{Kind: EventRunFailed, TaskID: tkSkip.ID, RunID: "r_skip"}, now.Add(-time.Minute), now)
	a.runRetryDue(ctx, tkOld, "production", 1, &Event{Kind: EventRunFailed, TaskID: tkOld.ID, RunID: "r_old"}, now.Add(-8*time.Hour), now.Add(-7*time.Hour))
	waitGatedCount(t, a, 2)

	if _, err := a.SetSchedPause(ctx, false, ""); err != nil {
		t.Fatal(err)
	}
	waitGatedCount(t, a, 0)
	got := map[string]bool{}
	deadline := time.After(3 * time.Second)
	for len(got) < 2 {
		select {
		case e := <-ch:
			if e.Kind == EventRunFailed {
				got[e.TaskID] = true
			}
		case <-deadline:
			t.Fatalf("expected 2 failure notices, got %v", got)
		}
	}
	time.Sleep(250 * time.Millisecond)
	if n := countRuns(t, a, tkSkip.ID, "succeeded"); n != 0 {
		t.Fatalf("skip-policy task ran on resume: %d", n)
	}
	if n := countRuns(t, a, tkOld.ID, "succeeded"); n != 0 {
		t.Fatalf("expired retry ran on resume: %d", n)
	}
}

// TestGatedRetrySurvivesRestartAndFlushesNoticeAtQuit: quitting while a retry is
// parked flushes its held failure notice and keeps it in policy.retries; on
// restart while still paused it stays parked until resumed, then runs once.
func TestGatedRetrySurvivesRestartAndFlushesNoticeAtQuit(t *testing.T) {
	shortResume(t)
	a := newTestApp(t)
	ctx := context.Background()
	task, err := a.EnsureTask(ctx, "gated restart", "do it", "", "", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.SetSchedPause(ctx, true, "manual"); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	held := &Event{Kind: EventRunFailed, TaskID: task.ID, RunID: "r_quit", Detail: "overloaded"}
	a.runRetryDue(ctx, task, "production", 1, held, now.Add(-time.Minute), now)
	waitGatedCount(t, a, 1)

	a.stopPolicyRuns()
	a.flushPolicyNotices()
	var notices int
	_ = a.DB.QueryRow("SELECT COUNT(*) FROM notifications WHERE event=? AND ref=?", EventRunFailed, task.ID).Scan(&notices)
	if notices != 1 {
		t.Fatalf("run_failed notices flushed at quit = %d, want 1", notices)
	}
	if n := len(storedRetries(t, a)); n != 1 {
		t.Fatalf("stored retries after quit = %d, want 1", n)
	}

	// Restart while still paused: restored retry re-parks instead of running.
	restartPolicyRuns(a)
	a.restorePolicyRetries(ctx)
	waitGatedCount(t, a, 1)
	time.Sleep(200 * time.Millisecond)
	if n := countRuns(t, a, task.ID, "succeeded"); n != 0 {
		t.Fatalf("restored retry ran while still paused: %d", n)
	}

	// Resume: runs once and succeeds.
	if _, err := a.SetSchedPause(ctx, false, ""); err != nil {
		t.Fatal(err)
	}
	waitRuns(t, a, task.ID, "succeeded", 1)
	waitGatedCount(t, a, 0)
	if n := len(storedRetries(t, a)); n != 0 {
		t.Fatalf("stored retries after resume = %d, want 0", n)
	}
}

// TestGatedRetryQuietHoursGraceCountsFromWindowEnd: a quiet window longer than
// the 6-hour default catch-up grace (e.g. 23:00-07:00) does not expire a retry
// that waited through it: the window counts from when quiet hours ended.
func TestGatedRetryQuietHoursGraceCountsFromWindowEnd(t *testing.T) {
	a := newTestApp(t)
	ctx := context.Background()
	task, err := a.EnsureTask(ctx, "long quiet", "do it", "", "", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().In(a.Loc())
	// Quiet window that ended 10 minutes ago and lasted 8 hours (> 6 h default grace).
	end := now.Add(-10 * time.Minute)
	start := end.Add(-8 * time.Hour)
	q := scheduler.Quiet{On: true, From: start.Format("15:04"), To: end.Format("15:04")}
	if _, err := a.SetQuiet(ctx, q); err != nil {
		t.Fatal(err)
	}
	due := end.Add(-7 * time.Hour) // 7h10m ago: past 6h grace if not shifted to quiet end
	if why := a.gatedRetryExpired(ctx, task.ID, due, true, now); why != "" {
		t.Fatalf("retry held through 8h quiet window expired: %q", why)
	}
	if why := a.gatedRetryExpired(ctx, task.ID, due, false, now); why == "" {
		t.Fatal("non-quiet retry older than 6h grace should expire")
	}
}

// TestGatedRetryResumeIntoQuietHoursStaysHeld: resuming a manual schedule pause
// while quiet hours are active keeps the retry parked until quiet hours end.
func TestGatedRetryResumeIntoQuietHoursStaysHeld(t *testing.T) {
	a := newTestApp(t)
	ctx := context.Background()
	task, err := a.EnsureTask(ctx, "pause into quiet", "do it", "", "", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	q := quietWindowCovering(time.Now(), a.Loc())
	if _, err := a.SetQuiet(ctx, q); err != nil {
		t.Fatal(err)
	}
	if _, err := a.SetSchedPause(ctx, true, "manual"); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	a.runRetryDue(ctx, task, "production", 1, nil, now.Add(-time.Minute), now)
	waitGatedCount(t, a, 1)

	// Resume manual pause while quiet hours are still active -> stays parked.
	if _, err := a.SetSchedPause(ctx, false, ""); err != nil {
		t.Fatal(err)
	}
	waitGatedCount(t, a, 1)
	time.Sleep(250 * time.Millisecond)
	if n := countRuns(t, a, task.ID, "succeeded"); n != 0 {
		t.Fatalf("retry ran while quiet hours were still active: %d", n)
	}

	// Turn off quiet hours -> runs once and succeeds.
	q.On = false
	if _, err := a.SetQuiet(ctx, q); err != nil {
		t.Fatal(err)
	}
	waitRuns(t, a, task.ID, "succeeded", 1)
	waitGatedCount(t, a, 0)
}
