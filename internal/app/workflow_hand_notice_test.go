package app

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/workflow"
)

// handWorkflow saves a two-step workflow and starts it by hand (the workflow page's
// "Run": no task), returning the run once it has ended.
func handWorkflow(t *testing.T, a *App, name string, stopAfter time.Duration) string {
	t.Helper()
	ctx := context.Background()
	sid := importTestSkill(t, a, "lead")
	w, err := a.Workflows.Save(ctx, "", 0, workflow.Definition{Name: name, RunMode: "read", Nodes: twoNodes(sid)})
	if err != nil {
		t.Fatal(err)
	}
	rid, err := a.Workflows.Start(ctx, w.ID, "go", a.Cfg.DefaultProvider)
	if err != nil {
		t.Fatal(err)
	}
	if stopAfter > 0 {
		time.Sleep(stopAfter)
		_ = a.Workflows.Stop(rid)
	}
	wctx, done := context.WithTimeout(ctx, 20*time.Second)
	defer done()
	if err := a.Workflows.WaitRun(wctx, rid); err != nil {
		t.Fatal(err)
	}
	return rid
}

// A workflow run started by hand used to send nothing however long it took or however
// it ended (only a task's run notified). Now, like a session turn: a failure always,
// a success that took longer than chatNotifyAfter, a quick success or a stop never.
func TestHandWorkflowRunNotifies(t *testing.T) {
	t.Setenv("TIDEBOT_MOCK_STEPS", "1")
	t.Setenv("TIDEBOT_MOCK_STEP_SLEEP", "0")
	a := newTestApp(t)
	fakeHome(t)

	// quick success (default 60 s): nothing, and nothing from its node runs either
	ch := a.Events.Subscribe(64)
	rid := handWorkflow(t, a, "Quick flow", 0)
	if r, _ := a.Workflows.GetRun(context.Background(), rid); r.Status != "succeeded" {
		t.Fatalf("quick run %s: %s %s", rid, r.Status, r.Error)
	}
	if evs := drainRunEvents(ch, 300*time.Millisecond); len(evs) != 0 {
		t.Fatalf("quick hand run notified: %+v", evs)
	}

	// a success that took longer than the threshold: one run_finished for the workflow run
	a.handNotifyAfter = time.Nanosecond
	ch = a.Events.Subscribe(64)
	rid = handWorkflow(t, a, "Long flow", 0)
	evs := drainRunEvents(ch, 300*time.Millisecond)
	if len(evs) != 1 || evs[0].Kind != EventRunFinished || evs[0].RunID != rid || evs[0].TaskID != "" ||
		evs[0].TaskName != "Long flow" || evs[0].Trigger != "manual" || strings.TrimSpace(evs[0].Answer) == "" {
		t.Fatalf("long hand run: events %+v (run %s)", evs, rid)
	}
	title, body, ok := a.DesktopNotice(evs[0])
	if !ok || !strings.Contains(title, "Long flow") || body == "" {
		t.Fatalf("desktop notice %v %q %q", ok, title, body)
	}
	if _, ok := a.EventToMessage(evs[0]); ok {
		t.Fatal("a success without a task reached the bell / channels (it never did for any run)")
	}

	// failure: always, with the provider's words, linking the execution page
	a.handNotifyAfter = 0
	t.Setenv("TIDEBOT_MOCK_FAIL_MSG", "authentication_failed")
	ch = a.Events.Subscribe(64)
	rid = handWorkflow(t, a, "Bad flow", 0)
	evs = drainRunEvents(ch, 300*time.Millisecond)
	if len(evs) != 1 || evs[0].Kind != EventRunFailed || evs[0].RunID != rid || evs[0].TaskName != "Bad flow" ||
		!strings.Contains(evs[0].Detail, "authentication_failed") {
		t.Fatalf("failed hand run: events %+v (run %s)", evs, rid)
	}
	m, ok := a.EventToMessage(evs[0])
	if !ok || m.Params["run"] != rid || !strings.Contains(m.Title, "Bad flow") || !strings.Contains(m.Body, "authentication_failed") {
		t.Fatalf("message %v %q %q %v", ok, m.Title, m.Body, m.Params)
	}
}

// Stopped by the owner: nothing, even past the threshold.
func TestHandWorkflowStoppedNoNotice(t *testing.T) {
	t.Setenv("TIDEBOT_MOCK_STEPS", "50")
	t.Setenv("TIDEBOT_MOCK_STEP_SLEEP", "0.1")
	a := newTestApp(t)
	fakeHome(t)
	a.handNotifyAfter = time.Nanosecond
	ch := a.Events.Subscribe(64)
	rid := handWorkflow(t, a, "Stopped flow", 300*time.Millisecond)
	if r, _ := a.Workflows.GetRun(context.Background(), rid); r.Status != "canceled" {
		t.Fatalf("run %s: %s", rid, r.Status)
	}
	if evs := drainRunEvents(ch, 300*time.Millisecond); len(evs) != 0 {
		t.Fatalf("stopped hand run notified: %+v", evs)
	}
}

// A task's workflow run still sends exactly one notice (runTaskWorkflow's), not a
// second one from the hand-run path.
func TestTaskWorkflowNotNotifiedTwice(t *testing.T) {
	t.Setenv("TIDEBOT_MOCK_STEPS", "1")
	t.Setenv("TIDEBOT_MOCK_STEP_SLEEP", "0")
	a := newTestApp(t)
	fakeHome(t)
	a.handNotifyAfter = time.Nanosecond
	tv := workflowTask(t, a, "Once")
	ch := a.Events.Subscribe(64)
	if err := a.runTaskTriggerOn(context.Background(), tv.Task, "manual", "", nil); err != nil {
		t.Fatal(err)
	}
	if evs := drainRunEvents(ch, 300*time.Millisecond); len(evs) != 1 || evs[0].TaskID != tv.Task.ID {
		t.Fatalf("task workflow run: events %+v", evs)
	}
}

func TestHandWorkflowNoticeWanted(t *testing.T) {
	at := func(s string) string { return "2026-12-13T10:" + s + ".000000000Z" }
	cases := []struct {
		status, created, finished string
		want                      bool
	}{
		{"succeeded", at("00:00"), at("00:59"), false},
		{"succeeded", at("00:00"), at("01:00"), true},
		{"succeeded", at("00:00"), "", false},
		{"failed", at("00:00"), at("00:01"), true},
		{"canceled", at("00:00"), at("05:00"), false},
		{"interrupted", at("00:00"), at("05:00"), false},
		{"running", at("00:00"), "", false},
	}
	for _, c := range cases {
		r := workflow.Run{Status: c.status, CreatedAt: c.created, FinishedAt: c.finished}
		if got := handWorkflowNoticeWanted(r, time.Minute); got != c.want {
			t.Errorf("%+v: %v", c, got)
		}
	}
}
