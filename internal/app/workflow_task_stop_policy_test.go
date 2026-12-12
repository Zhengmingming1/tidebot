package app

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/runner"
)

// A scheduled workflow task run the owner stops is not the task's fault, as a stopped
// single-skill run is not: no breaker strike, no retry. Before, the stop came back as
// "workflow run canceled: workflow stopped by user", classified "unknown", and every
// stop counted toward the breaker: three stops paused the task as failing.
func TestScheduledWorkflowTaskStopNoStrike(t *testing.T) {
	t.Setenv("TIDEBOT_MOCK_STEPS", "50")
	t.Setenv("TIDEBOT_MOCK_STEP_SLEEP", "0.1")
	a := newTestApp(t)
	fakeHome(t)
	a.retryScale = 0.0001
	ctx := context.Background()
	tv := workflowTask(t, a, "Stopped")
	ch := a.Events.Subscribe(64)
	for i := 0; i < 3; i++ {
		done := make(chan struct{})
		go func() {
			defer close(done)
			a.runWithPolicy(ctx, tv.Task, "cron", "production", 0)
		}()
		var rid string
		waitFor(t, 20*time.Second, func() bool {
			_ = a.DB.QueryRow(`SELECT id FROM workflow_runs WHERE task_id=? AND status='running' ORDER BY rowid DESC LIMIT 1`, tv.Task.ID).Scan(&rid)
			return rid != ""
		})
		time.Sleep(200 * time.Millisecond)
		if err := a.Workflows.Stop(rid); err != nil {
			t.Fatal(err)
		}
		select {
		case <-done:
		case <-time.After(20 * time.Second):
			t.Fatal("stopped workflow did not end")
		}
	}
	time.Sleep(200 * time.Millisecond)
	var failures, runs int
	_ = a.DB.QueryRow(`SELECT COALESCE((SELECT consecutive_failures FROM task_policies WHERE task_id=?),0)`, tv.Task.ID).Scan(&failures)
	_ = a.DB.QueryRow(`SELECT COUNT(*) FROM workflow_runs WHERE task_id=?`, tv.Task.ID).Scan(&runs)
	view, err := a.Tasks.Get(ctx, tv.Task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if failures != 0 || runs != 3 || view.Task.Status != tv.Task.Status {
		t.Fatalf("3 stops: %d breaker strikes, %d workflow runs, status %q (was %q)", failures, runs, view.Task.Status, tv.Task.Status)
	}
	for _, e := range drainRunEvents(ch, 200*time.Millisecond) {
		t.Fatalf("stop notified: %+v", e)
	}
	select {
	case e := <-ch:
		if e.Kind == EventBreakerTripped {
			t.Fatalf("breaker tripped by stops: %+v", e)
		}
	default:
	}
}

// waitTaskWorkflow reports a stopped / interrupted workflow run with the runner's
// sentinels, so every caller treats it as a single-skill run's stop or quit.
func TestWaitTaskWorkflowStopSentinel(t *testing.T) {
	t.Setenv("TIDEBOT_MOCK_STEPS", "50")
	t.Setenv("TIDEBOT_MOCK_STEP_SLEEP", "0.1")
	a := newTestApp(t)
	fakeHome(t)
	tv := workflowTask(t, a, "Sentinel")
	var err error
	done := make(chan struct{})
	go func() {
		defer close(done)
		err = a.runTaskTriggerOn(context.Background(), tv.Task, "manual", "", func(id string) {
			go func() { time.Sleep(300 * time.Millisecond); _ = a.Workflows.Stop(id) }()
		})
	}()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("stopped workflow did not end")
	}
	if !errors.Is(err, runner.ErrStoppedByUser) {
		t.Fatalf("stopped workflow task: %v, want ErrStoppedByUser", err)
	}
}
