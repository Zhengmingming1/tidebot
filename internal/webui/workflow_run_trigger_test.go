package webui

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/tasksvc"
	"github.com/Zhengmingming1/tidebot/internal/workflow"
)

// The execution and the lists carry what started a workflow run; a run
// recorded before the trigger was kept carries none.
func TestWorkflowRunTriggerAPI(t *testing.T) {
	c := login(t)
	c.s.deps.Workflows = workflow.New(c.s.deps.DB, func(ctx context.Context, n workflow.Node, prompt, provider string, _ func(string)) (string, error) {
		return prompt, nil
	})
	t.Cleanup(func() {
		c.s.deps.Workflows.BeginShutdown()
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = c.s.deps.Workflows.Wait(ctx)
	})
	d := workflow.Definition{Name: "Nightly flow", Nodes: []workflow.Node{{ID: "a", Kind: "skill", Prompt: "{{input}}", SkillBindings: []tasksvc.SkillBinding{{SkillID: "fixture", Mode: "follow"}}}}}
	code, out := c.json(http.MethodPost, "/api/workflows", d)
	if code != 201 {
		t.Fatalf("create %d %v", code, out)
	}
	wid := out["id"].(string)
	cron, err := c.s.deps.Workflows.StartWith(context.Background(), workflow.StartOptions{WorkflowID: wid, Input: "cron", Provider: "kimi-coding", TaskID: "tsk_1", Trigger: "cron"})
	if err != nil {
		t.Fatal(err)
	}
	code, hand := c.json(http.MethodPost, "/api/workflows/"+wid+"/run", map[string]string{"input": "by hand", "provider": "kimi-coding"})
	if code != 202 {
		t.Fatalf("hand run %d %v", code, hand)
	}
	handID := hand["run_id"].(string)
	old, err := c.s.deps.Workflows.StartWith(context.Background(), workflow.StartOptions{WorkflowID: wid, Input: "old", Provider: "kimi-coding", TaskID: "tsk_1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.s.deps.DB.Exec(`UPDATE workflow_runs SET trigger_kind='' WHERE id=?`, old); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{cron: "cron", handID: "manual", old: nil}
	deadline := time.Now().Add(3 * time.Second)
	for id, trig := range want {
		var row map[string]any
		for time.Now().Before(deadline) {
			_, row = c.json(http.MethodGet, "/api/workflow-runs/"+id, nil)
			if row["status"] == "succeeded" {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		if row["status"] != "succeeded" || row["trigger"] != trig {
			t.Errorf("run %s: status %v trigger %v, want %v", id, row["status"], row["trigger"], trig)
		}
	}
	rr := c.do(http.MethodGet, "/api/workflow-runs?workflow_id="+wid, "", nil)
	var list []map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &list); err != nil || len(list) != 3 {
		t.Fatalf("list %s %v", rr.Body.String(), err)
	}
	for _, r := range list {
		if trig, ok := want[r["id"].(string)]; !ok || r["trigger"] != trig {
			t.Errorf("list row %v, want trigger %v", r, trig)
		}
	}
	rr = c.do(http.MethodGet, "/api/tasks/tsk_1/workflow-runs", "", nil)
	list = nil
	if err := json.Unmarshal(rr.Body.Bytes(), &list); err != nil || len(list) != 2 {
		t.Fatalf("task list %s %v", rr.Body.String(), err)
	}
	{
		for _, r := range list {
			if trig := want[r["id"].(string)]; r["trigger"] != trig {
				t.Errorf("task list row %v, want trigger %v", r, trig)
			}
		}
	}
}

// The workflow history, the execution page and the task's workflow run lists
// show the trigger.
func TestWorkflowRunTriggerUI(t *testing.T) {
	js := appJSSource(t)
	for _, want := range []string{
		"function wfRunTrigger(r)",
		"if (!r.trigger) return '';",
		"esc(triggerText(r.trigger))",
		"+wfRunTask(x)+wfRunTrigger(x)+wfStatus(x.status)",
		"+wfRunTask(r)+wfRunTrigger(r)+'<span class=\"muted\">'",
		"(x.trigger ? \" · \" + esc(triggerText(x.trigger)) : \"\")",
		"(r.trigger ? \" · \" + esc(triggerText(r.trigger)) : \"\")",
	} {
		if !strings.Contains(js, want) {
			t.Errorf("app.js lacks %q", want)
		}
	}
}
