package app

import (
	"context"
	"testing"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/runner"
)

// TestTaskHoldsListsSchedHolds: a scheduled run held at its slot by "pause all" or
// quiet hours is listed by TaskHolds with when the hold ends, so the task pages
// and Home can say it will be caught up. Before, TaskHolds knew only retries and
// power holds, and the task showed just its next cron slot.
func TestTaskHoldsListsSchedHolds(t *testing.T) {
	t.Setenv("TIDEBOT_MOCK_STEPS", "4")
	t.Setenv("TIDEBOT_MOCK_STEP_SLEEP", "0.3")
	a := newTestApp(t)
	a.Runner = runner.New(a.Store, a.Log, 1)
	ctx := context.Background()
	running, task, done := queueBehind(t, a)
	if _, err := a.SetSchedPause(ctx, true, "1h"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.StopRun(ctx, running); err != nil {
		t.Fatal(err)
	}
	waitClosed(t, done)
	if schedHeldCount(a) != 1 {
		t.Fatalf("held=%d, want 1; runs %v", schedHeldCount(a), taskRuns(t, a, task.ID))
	}
	h, ok := a.TaskHolds()[task.ID]
	if !ok || h.SchedSince.IsZero() || h.SchedWhy != "paused" {
		t.Fatalf("hold %+v ok=%v", h, ok)
	}
	_, until := a.Sched.PauseState(time.Now())
	if until.IsZero() || !h.SchedUntil.Equal(until) {
		t.Fatalf("until %v, want pause end %v", h.SchedUntil, until)
	}
	if !h.RetryAt.IsZero() || !h.PowerSince.IsZero() {
		t.Fatalf("unexpected retry/power %+v", h)
	}

	// manual pause: no end known
	if _, err := a.SetSchedPause(ctx, true, "manual"); err != nil {
		t.Fatal(err)
	}
	if h = a.TaskHolds()[task.ID]; h.SchedWhy != "paused" || !h.SchedUntil.IsZero() {
		t.Fatalf("manual pause hold %+v", h)
	}

	if _, err := a.SetSchedPause(ctx, false, ""); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 10*time.Second, func() bool { return countTaskRuns(a, task.ID, "succeeded") == 1 })
	waitFor(t, 5*time.Second, func() bool { _, ok := a.TaskHolds()[task.ID]; return !ok })
	if h, ok := a.TaskHolds()[task.ID]; ok {
		t.Fatalf("hold still listed after catch-up %+v", h)
	}
}

// TestSchedHoldRelease: the listed end is when both "pause all" and quiet hours
// are over; a manual pause has no end.
func TestSchedHoldRelease(t *testing.T) {
	a := newTestApp(t)
	ctx := context.Background()
	now := time.Now()
	if why, until := a.schedHoldRelease(now); why != "" || !until.IsZero() {
		t.Fatalf("idle: %q %v", why, until)
	}
	q := quietWindowCovering(now, a.Loc())
	if _, err := a.SetQuiet(ctx, q); err != nil {
		t.Fatal(err)
	}
	_, qend := a.Sched.QuietState(now)
	if why, until := a.schedHoldRelease(now); why != "quiet" || !until.Equal(qend) {
		t.Fatalf("quiet: %q %v, want quiet %v", why, until, qend)
	}
	if _, err := a.SetSchedPause(ctx, true, "1h"); err != nil {
		t.Fatal(err)
	}
	_, pend := a.Sched.PauseState(now)
	want := pend
	if qq, qqe := a.Sched.QuietState(pend); qq && qqe.After(want) {
		want = qqe
	}
	if qend.After(want) {
		want = qend
	}
	if why, until := a.schedHoldRelease(now); why != "paused" || !until.Equal(want) {
		t.Fatalf("timed pause + quiet: %q %v, want paused %v", why, until, want)
	}
	if _, err := a.SetSchedPause(ctx, true, "manual"); err != nil {
		t.Fatal(err)
	}
	if why, until := a.schedHoldRelease(now); why != "paused" || !until.IsZero() {
		t.Fatalf("manual pause: %q %v", why, until)
	}
}
