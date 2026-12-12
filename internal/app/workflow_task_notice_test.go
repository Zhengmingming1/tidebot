package app

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/tasksvc"
	"github.com/Zhengmingming1/tidebot/internal/workflow"
)

// workflowTask makes a task whose target is a two-step workflow.
func workflowTask(t *testing.T, a *App, name string) tasksvc.TaskView {
	t.Helper()
	ctx := context.Background()
	sid := importTestSkill(t, a, "lead")
	w, err := a.Workflows.Save(ctx, "", 0, workflow.Definition{Name: "Flow " + name, RunMode: "read", Nodes: twoNodes(sid)})
	if err != nil {
		t.Fatal(err)
	}
	tv, err := a.Tasks.Create(ctx, tasksvc.CreateInput{Name: name, WorkflowID: w.ID, WorkflowVersion: 1, Actor: "user"})
	if err != nil {
		t.Fatal(err)
	}
	return tv
}

// drainRunEvents collects the run_* events on ch after its producer has finished.
func drainRunEvents(ch <-chan Event, settle time.Duration) (out []Event) {
	end := time.After(settle)
	for {
		select {
		case e := <-ch:
			if strings.HasPrefix(e.Kind, "run_") {
				out = append(out, e)
			}
		case <-end:
			return out
		}
	}
}

// A workflow task's run used to send no notice at all: its node runs are muted (the
// workflow owns the outcome) and the workflow run itself sent nothing, so a scheduled
// workflow that failed was only heard of when the breaker paused the task. Now the
// workflow run notifies once, like a single-skill task's run, linking the workflow run.
func TestWorkflowTaskRunNotifies(t *testing.T) {
	t.Setenv("TIDEBOT_MOCK_STEPS", "1")
	t.Setenv("TIDEBOT_MOCK_STEP_SLEEP", "0")
	a := newTestApp(t)
	fakeHome(t)
	a.retryScale = 0.0001
	ctx := context.Background()

	// succeeded by hand: one run_finished for the workflow run, none for its 2 nodes
	tv := workflowTask(t, a, "Nightly")
	ch := a.Events.Subscribe(64)
	var rid string
	if err := a.runTaskTriggerOn(ctx, tv.Task, "manual", "", func(id string) { rid = id }); err != nil {
		t.Fatal(err)
	}
	evs := drainRunEvents(ch, 300*time.Millisecond)
	if len(evs) != 1 || evs[0].Kind != EventRunFinished || evs[0].RunID != rid || !strings.HasPrefix(rid, "wfr_") ||
		evs[0].TaskID != tv.Task.ID || evs[0].TaskName != "Nightly" || evs[0].Trigger != "manual" {
		t.Fatalf("succeeded workflow task: events %+v (run %s)", evs, rid)
	}
	r, _ := a.Workflows.GetRun(ctx, rid)
	if want := a.workflowRunCostUSD(ctx, r); evs[0].CostUSD != want {
		t.Fatalf("cost %v, want the nodes' %v", evs[0].CostUSD, want)
	}

	// scheduled, not retryable: 1 workflow run, 1 run_failed with the provider's words
	t.Setenv("TIDEBOT_MOCK_FAIL_MSG", "authentication_failed")
	tv = workflowTask(t, a, "Bad key")
	ch = a.Events.Subscribe(64)
	a.runWithPolicy(ctx, tv.Task, "cron", "production", 0)
	evs = drainRunEvents(ch, 300*time.Millisecond)
	if len(evs) != 1 || evs[0].Kind != EventRunFailed || !strings.HasPrefix(evs[0].RunID, "wfr_") || evs[0].Retries != 0 ||
		!strings.Contains(evs[0].Detail, "authentication_failed") || evs[0].Trigger != "cron" {
		t.Fatalf("failed workflow task: events %+v", evs)
	}
	// the node's error carries the provider's words, so the task's retry policy sees an
	// auth failure (not "exit status 1", retried) and the execution page explains it
	var runs int
	_ = a.DB.QueryRow(`SELECT COUNT(*) FROM workflow_runs WHERE task_id=?`, tv.Task.ID).Scan(&runs)
	r, _ = a.Workflows.GetRun(ctx, evs[0].RunID)
	if runs != 1 || len(r.Nodes) == 0 || !strings.Contains(r.Nodes[0].Error+r.Nodes[1].Error, "authentication_failed") {
		t.Fatalf("not retryable: %d workflow runs, nodes %+v", runs, r.Nodes)
	}
	m, ok := a.EventToMessage(evs[0])
	if !ok || m.Params["run"] != evs[0].RunID || !strings.Contains(m.Body, "authentication_failed") {
		t.Fatalf("message %v %q %v", ok, m.Body, m.Params)
	}

	// scheduled, retryable: 3 workflow runs (RetryMax 2), still 1 notice, after 2 retries
	t.Setenv("TIDEBOT_MOCK_FAIL_MSG", "API Error: overloaded_error")
	tv = workflowTask(t, a, "Overloaded")
	ch = a.Events.Subscribe(64)
	a.runWithPolicy(ctx, tv.Task, "cron", "production", 0)
	waitFor(t, 20*time.Second, func() bool {
		var n int
		_ = a.DB.QueryRow(`SELECT COUNT(*) FROM workflow_runs WHERE task_id=? AND status NOT IN ('queued','running')`, tv.Task.ID).Scan(&n)
		return n >= 3
	})
	evs = drainRunEvents(ch, time.Second)
	var last string
	_ = a.DB.QueryRow(`SELECT id FROM workflow_runs WHERE task_id=? ORDER BY rowid DESC LIMIT 1`, tv.Task.ID).Scan(&last)
	if len(evs) != 1 || evs[0].Kind != EventRunFailed || evs[0].Retries != 2 || evs[0].RunID != last {
		t.Fatalf("retried workflow task: events %+v (last run %s)", evs, last)
	}
}

// A workflow task run the owner stops sends no failure notice, as a stopped run does not.
func TestWorkflowTaskStoppedNoNotice(t *testing.T) {
	t.Setenv("TIDEBOT_MOCK_STEPS", "50")
	t.Setenv("TIDEBOT_MOCK_STEP_SLEEP", "0.1")
	a := newTestApp(t)
	fakeHome(t)
	tv := workflowTask(t, a, "Long")
	ch := a.Events.Subscribe(64)
	done := make(chan error, 1)
	go func() {
		done <- a.runTaskTriggerOn(context.Background(), tv.Task, "manual", "", func(id string) {
			go func() { time.Sleep(300 * time.Millisecond); _ = a.Workflows.Stop(id) }()
		})
	}()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("stopped workflow did not end")
	}
	if evs := drainRunEvents(ch, 300*time.Millisecond); len(evs) != 0 {
		t.Fatalf("stopped workflow task notified: %+v", evs)
	}
}
