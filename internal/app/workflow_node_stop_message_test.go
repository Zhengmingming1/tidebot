package app

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/cost"
	"github.com/Zhengmingming1/tidebot/internal/db"
	"github.com/Zhengmingming1/tidebot/internal/policy"
	"github.com/Zhengmingming1/tidebot/internal/runner"
	"github.com/Zhengmingming1/tidebot/internal/tasksvc"
	"github.com/Zhengmingming1/tidebot/internal/workflow"
)

type nodeRunRow struct{ status, msg string }

func workflowNodeRuns(t *testing.T, a *App) []nodeRunRow {
	t.Helper()
	rows, err := a.DB.Query(`SELECT status, COALESCE(error_message,'') FROM runs WHERE trigger_kind='workflow' ORDER BY rowid`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []nodeRunRow
	for rows.Next() {
		var r nodeRunRow
		if err := rows.Scan(&r.status, &r.msg); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	return out
}

func workflowNodeErrors(t *testing.T, a *App) map[string]string {
	t.Helper()
	rows, err := a.DB.Query(`SELECT node_id, status || ' ' || COALESCE(error,'') FROM workflow_run_nodes`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id, v string
		if err := rows.Scan(&id, &v); err != nil {
			t.Fatal(err)
		}
		out[id] = v
	}
	return out
}

// Stopping a workflow run stops its running node runs as if the owner had stopped
// each one: they record "stopped: by user", not the untranslated "run canceled".
func TestWorkflowStopRecordsNodeRunsStoppedByUser(t *testing.T) {
	for _, par := range []bool{false, true} {
		t.Run(map[bool]string{false: "sequential", true: "parallel"}[par], func(t *testing.T) {
			t.Setenv("TIDEBOT_MOCK_STEPS", "50")
			t.Setenv("TIDEBOT_MOCK_STEP_SLEEP", "0.1")
			a := newTestApp(t)
			fakeHome(t)
			var tv tasksvc.TaskView
			if par {
				tv = parallelWorkflowTask(t, a, "Par")
			} else {
				tv = workflowTask(t, a, "Seq")
			}
			want := 1
			if par {
				want = 2
			}
			done := make(chan struct{})
			ids := make(chan string, 1)
			go func() {
				defer close(done)
				_ = a.runTaskTriggerOn(context.Background(), tv.Task, "manual", "", func(id string) { ids <- id })
			}()
			waitFor(t, 10*time.Second, func() bool {
				var n int
				_ = a.DB.QueryRow(`SELECT COUNT(*) FROM runs WHERE status='running' AND trigger_kind='workflow'`).Scan(&n)
				return n == want
			})
			select {
			case id := <-ids:
				if err := a.Workflows.Stop(id); err != nil {
					t.Fatal(err)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("workflow did not report its id")
			}
			select {
			case <-done:
			case <-time.After(20 * time.Second):
				t.Fatal("stopped workflow did not end")
			}
			runs := workflowNodeRuns(t, a)
			if len(runs) != want {
				t.Fatalf("node runs %+v, want %d", runs, want)
			}
			for _, r := range runs {
				if r.status != "canceled" || r.msg != db.RunStoppedByUserMsg {
					t.Errorf("node run %s %q, want canceled %q", r.status, r.msg, db.RunStoppedByUserMsg)
				}
			}
			for id, v := range workflowNodeErrors(t, a) {
				if v != "canceled "+db.RunStoppedByUserMsg+": run stopped by user" && v != "canceled workflow stopped before this node started" {
					t.Errorf("node %s: %q", id, v)
				}
			}
		})
	}
}

// tidebot quitting while a workflow node runs records the node run as stopped on
// quit, like a single-skill run stopped by the quit.
func TestWorkflowQuitRecordsNodeRunStoppedOnQuit(t *testing.T) {
	t.Setenv("TIDEBOT_MOCK_STEPS", "50")
	t.Setenv("TIDEBOT_MOCK_STEP_SLEEP", "0.1")
	a := newTestApp(t)
	fakeHome(t)
	tv := workflowTask(t, a, "Quit")
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = a.runTaskTrigger(context.Background(), tv.Task, "manual", cost.BucketProduction)
	}()
	waitFor(t, 10*time.Second, func() bool {
		var n int
		_ = a.DB.QueryRow(`SELECT COUNT(*) FROM runs WHERE status='running' AND trigger_kind='workflow'`).Scan(&n)
		return n > 0
	})
	a.Workflows.BeginShutdown()
	a.Runner.Drain(5*time.Second, 5*time.Second)
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("workflow did not end on shutdown")
	}
	runs := workflowNodeRuns(t, a)
	if len(runs) != 1 || runs[0].status != "canceled" || runs[0].msg != db.RunStoppedOnQuitMsg {
		t.Fatalf("node runs %+v, want one canceled %q", runs, db.RunStoppedOnQuitMsg)
	}
}

// A workflow node run still queued for a slot when the workflow run is stopped
// ends as stopped by the owner too.
func TestWorkflowStopRecordsQueuedNodeRunStoppedByUser(t *testing.T) {
	t.Setenv("TIDEBOT_MOCK_STEPS", "50")
	t.Setenv("TIDEBOT_MOCK_STEP_SLEEP", "0.1")
	a := newTestApp(t)
	fakeHome(t)
	a.Runner = runner.New(a.Store, a.Log, 1)
	blocker, err := a.Tasks.Create(context.Background(), tasksvc.CreateInput{Name: "block", Prompt: "x", Spec: &tasksvc.Spec{RunMode: "read"}})
	if err != nil {
		t.Fatal(err)
	}
	blockerCtx, stopBlocker := context.WithCancel(context.Background())
	blockerDone := make(chan struct{})
	go func() {
		defer close(blockerDone)
		_ = a.runTaskTrigger(blockerCtx, blocker.Task, "manual", cost.BucketProduction)
	}()
	t.Cleanup(func() {
		stopBlocker()
		select {
		case <-blockerDone:
		case <-time.After(20 * time.Second):
			t.Error("blocking run did not end")
		}
	})
	waitFor(t, 10*time.Second, func() bool {
		var n int
		_ = a.DB.QueryRow(`SELECT COUNT(*) FROM runs WHERE status='running'`).Scan(&n)
		return n > 0
	})
	tv := workflowTask(t, a, "Queued")
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = a.runTaskTrigger(context.Background(), tv.Task, "manual", cost.BucketProduction)
	}()
	waitFor(t, 10*time.Second, func() bool {
		var n int
		_ = a.DB.QueryRow(`SELECT COUNT(*) FROM runs WHERE status='queued' AND trigger_kind='workflow'`).Scan(&n)
		return n > 0
	})
	var wid string
	_ = a.DB.QueryRow(`SELECT id FROM workflow_runs WHERE task_id=?`, tv.Task.ID).Scan(&wid)
	if err := a.Workflows.Stop(wid); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("stopped workflow did not end")
	}
	runs := workflowNodeRuns(t, a)
	if len(runs) != 1 || runs[0].status != "canceled" || runs[0].msg != db.RunStoppedByUserMsg {
		t.Fatalf("node runs %+v, want one canceled %q", runs, db.RunStoppedByUserMsg)
	}
	if v := workflowNodeErrors(t, a)["a"]; v != "canceled "+db.RunStoppedByUserMsg+": run stopped by user" {
		t.Errorf("node a: %q", v)
	}
}

// A workflow task whose caller stopped waiting is a canceled workflow run; one whose
// time limit ended is a failed one. Neither node run was stopped by the owner: keep
// the generic cancellation.
func TestWorkflowCallerCancelKeepsNodeRunGenericCancellation(t *testing.T) {
	for _, deadline := range []bool{false, true} {
		t.Run(map[bool]string{false: "caller canceled", true: "deadline"}[deadline], func(t *testing.T) {
			t.Setenv("TIDEBOT_MOCK_STEPS", "100")
			t.Setenv("TIDEBOT_MOCK_STEP_SLEEP", "0.1")
			a := newTestApp(t)
			fakeHome(t)
			tv := workflowTask(t, a, "Caller")
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan error, 1)
			var rid string
			go func() {
				done <- a.runTaskTriggerOn(ctx, tv.Task, "manual", "", func(id string) { rid = id })
			}()
			waitFor(t, 10*time.Second, func() bool {
				var n int
				_ = a.DB.QueryRow(`SELECT COUNT(*) FROM runs WHERE status='running' AND trigger_kind='workflow'`).Scan(&n)
				return n > 0
			})
			if deadline {
				expired, stop := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
				defer stop()
				// The running workflow's id is available from the database; rid is
				// written by the goroutine and is safe to read only after it ends.
				var wid string
				if err := a.DB.QueryRow(`SELECT id FROM workflow_runs WHERE task_id=?`, tv.Task.ID).Scan(&wid); err != nil {
					t.Fatal(err)
				}
				err := a.waitTaskWorkflow(expired, wid, tasksvc.Spec{})
				if err == nil || !strings.Contains(err.Error(), policy.TaskTimeoutMsg) {
					t.Errorf("deadline error: %v", err)
				}
			} else {
				cancel()
			}
			select {
			case <-done:
			case <-time.After(20 * time.Second):
				t.Fatal("workflow did not end")
			}
			runs := workflowNodeRuns(t, a)
			if len(runs) != 1 || runs[0].status != "canceled" || runs[0].msg != "run canceled" {
				t.Fatalf("node runs %+v, want one canceled %q", runs, "run canceled")
			}
			w, err := a.Workflows.GetRun(context.Background(), rid)
			if err != nil {
				t.Fatal(err)
			}
			wantStatus, wantError := "canceled", "workflow canceled by caller"
			if deadline {
				wantStatus, wantError = "failed", policy.WorkflowTimeoutMsg
			}
			if w.Status != wantStatus || w.Error != wantError {
				t.Errorf("workflow run %s %q, want %s %q", w.Status, w.Error, wantStatus, wantError)
			}
			if !deadline {
				for _, n := range w.Nodes {
					if strings.Contains(n.Error, workflow.ErrCanceled.Error()) {
						t.Errorf("node %s attributed caller cancellation to owner: %q", n.NodeID, n.Error)
					}
				}
			}
		})
	}
}
