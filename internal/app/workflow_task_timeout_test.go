package app

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/policy"
	"github.com/Zhengmingming1/tidebot/internal/tasksvc"
	"github.com/Zhengmingming1/tidebot/internal/workflow"
)

// A workflow task stopped at its time limit is a timeout on the workflow run too,
// not a stop by the owner. Without a limit of its own, a caller's deadline is still
// a timeout; the owner's stop and a caller that canceled keep their own outcomes.
func TestWorkflowTaskTimeoutRecordedOnWorkflowRun(t *testing.T) {
	for _, c := range []struct {
		name, action   string
		parallel       bool
		minutes        int
		status, reason string
	}{
		{"task limit", "deadline", false, 30, "failed", "task timeout (30 min)"},
		{"parallel task limit", "deadline", true, 5, "failed", "task timeout (5 min)"},
		{"caller deadline", "deadline", false, 0, "failed", "workflow timeout"},
		{"owner stop before deadline", "stop", false, 30, "canceled", "workflow stopped by user"},
		{"shutdown before deadline", "shutdown", false, 30, "interrupted", workflow.ErrInterrupted.Error()},
		{"caller canceled", "cancel", false, 30, "canceled", "workflow canceled by caller"},
		{"parallel caller canceled", "cancel", true, 0, "canceled", "workflow canceled by caller"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("TIDEBOT_MOCK_STEPS", "200")
			t.Setenv("TIDEBOT_MOCK_STEP_SLEEP", "0.1")
			a := newTestApp(t)
			fakeHome(t)
			var tv tasksvc.TaskView
			want := 1
			if c.parallel {
				tv = parallelWorkflowTask(t, a, "Timeout")
				want = 2
			} else {
				tv = workflowTask(t, a, "Timeout")
			}
			ctx := context.Background()
			spec := *tv.Spec
			spec.TimeoutMinutes = c.minutes
			rid, err := a.Workflows.StartWith(ctx, workflow.StartOptions{WorkflowID: spec.WorkflowID, Version: spec.WorkflowVersion,
				Input: "go", TaskID: tv.Task.ID, Trigger: "manual"})
			if err != nil {
				t.Fatal(err)
			}
			waitFor(t, 10*time.Second, func() bool {
				var n int
				_ = a.DB.QueryRow("SELECT COUNT(*) FROM runs WHERE status='running' AND trigger_kind='workflow'").Scan(&n)
				return n == want
			})
			events := a.Events.Subscribe(64)
			wait, cancel := context.WithCancel(ctx)
			cancel()
			if c.action == "deadline" || c.action == "stop" || c.action == "shutdown" {
				var stop context.CancelFunc
				wait, stop = context.WithDeadline(ctx, time.Now().Add(-time.Second))
				defer stop()
			}
			switch c.action {
			case "stop":
				if err := a.Workflows.Stop(rid); err != nil {
					t.Fatal(err)
				}
			case "shutdown":
				a.Workflows.BeginShutdown()
			}
			err = a.waitTaskWorkflow(wait, rid, spec)
			if err == nil {
				t.Fatal("wait returned no error")
			}
			r, getErr := a.Workflows.GetRun(ctx, rid)
			if getErr != nil {
				t.Fatal(getErr)
			}
			if r.Status != c.status || r.Error != c.reason {
				t.Errorf("workflow run %s %q, want %s %q", r.Status, r.Error, c.status, c.reason)
			}
			for _, run := range workflowNodeRuns(t, a) {
				if run.status != "canceled" {
					t.Errorf("node run %+v, want canceled", run)
				}
			}
			for _, n := range r.Nodes {
				if n.Status != "canceled" {
					t.Errorf("node %s: %s %q, want canceled", n.NodeID, n.Status, n.Error)
				}
				if c.action == "deadline" && n.ChildRunID == "" && n.FinishedAt == "" {
					t.Errorf("node %s did not finish", n.NodeID)
				}
			}
			if c.action != "deadline" {
				return
			}
			if wantErr := taskTimeoutError(rid, c.minutes).Error(); err.Error() != wantErr {
				t.Errorf("returned %q, want %q", err, wantErr)
			}
			if class, retry := policy.Classify(err.Error()); class != "time_limit" || retry {
				t.Errorf("returned error class %s retry %v", class, retry)
			}
			if class, retry := policy.Classify(r.Error); class != "time_limit" || retry {
				t.Errorf("stored error %q class %s retry %v", r.Error, class, retry)
			}
			a.notifyTaskWorkflow(ctx, tv.Task, rid, "manual", err)
			evs := drainRunEvents(events, 100*time.Millisecond)
			if len(evs) != 1 || evs[0].Kind != EventRunFailed {
				t.Fatalf("events %+v, want one failure", evs)
			}
			if strings.Contains(evs[0].Detail, workflow.ErrCanceled.Error()) || !strings.Contains(evs[0].Detail, fmt.Sprintf("%s (%d min)", policy.TaskTimeoutMsg, c.minutes)) {
				t.Errorf("timeout notice: %q", evs[0].Detail)
			}
		})
	}
}
