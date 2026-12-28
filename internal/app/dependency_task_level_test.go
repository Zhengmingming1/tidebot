package app

import (
	"context"
	"testing"

	"github.com/Zhengmingming1/tidebot/internal/tasksvc"
	"github.com/Zhengmingming1/tidebot/internal/webui"
	"github.com/Zhengmingming1/tidebot/internal/workflow"
)

// The dependency check's runtime block describes a prompt task with mode
// "task" ("task policy"). TaskLevel adds the level the task runs at, so the
// drawer can tell 只读, 可修改 and 可执行命令 apart.
func TestDependencyTaskLevelShown(t *testing.T) {
	sandboxDeps(t, true)
	a := newTestApp(t)
	ctx := context.Background()
	mk := func(name, mode string) string {
		task, err := a.Tasks.Create(ctx, tasksvc.CreateInput{Name: name, Prompt: "x"})
		if err != nil {
			t.Fatal(err)
		}
		spec := *task.Spec
		spec.RunMode = mode
		if _, err := a.Tasks.UpdateSpec(ctx, task.Task.ID, spec, "test", "x"); err != nil {
			t.Fatal(err)
		}
		return task.Task.ID
	}
	ro, legacy, ex := mk("r", "read"), mk("l", ""), mk("x", "exec")
	if err := a.Auth.SetSetting(ctx, "buttons", `[{"id":"b-ro","label":"ro","task_id":"`+ro+`"}]`); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name  string
		req   webui.DependencyCheckRequest
		mode  string
		level string
	}{
		{"form read", webui.DependencyCheckRequest{Prompt: "x", Kind: "draft", Execution: "task", Mode: "read"}, "task", "read"},
		{"form edit", webui.DependencyCheckRequest{Prompt: "x", Kind: "draft", Execution: "task", Mode: "edit"}, "task", "edit"},
		{"form empty", webui.DependencyCheckRequest{Prompt: "x", Kind: "draft", Execution: "task"}, "task", "edit"},
		{"form exec", webui.DependencyCheckRequest{Prompt: "x", Kind: "draft", Execution: "task", Mode: "exec"}, "task", "exec"},
		{"form editing saved read", webui.DependencyCheckRequest{Prompt: "x", Kind: "draft", Execution: "task", Mode: "exec", ID: ro}, "task", "exec"},
		{"saved read", webui.DependencyCheckRequest{Prompt: "x", Kind: "task", ID: ro}, "task", "read"},
		{"saved legacy", webui.DependencyCheckRequest{Prompt: "x", Kind: "task", ID: legacy}, "task", "edit"},
		{"saved exec", webui.DependencyCheckRequest{Prompt: "x", Kind: "task", ID: ex}, "task", "exec"},
		{"button read task", webui.DependencyCheckRequest{Prompt: "x", Kind: "button", ID: "b-ro"}, "task", "read"},
		{"run dialog exec", webui.DependencyCheckRequest{Prompt: "x", Kind: "draft", Mode: "exec"}, "exec", ""},
		{"workflow draft read", webui.DependencyCheckRequest{Prompt: "x", Kind: "workflow_draft", Definition: &workflow.Definition{Name: "w", RunMode: "read", Nodes: []workflow.Node{{ID: "A", Kind: "prompt", Prompt: "x"}}}}, "read", ""},
	}
	for _, tc := range cases {
		snap, err := a.collectDependencySnapshot(ctx, tc.req)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		p := snap.RuntimeProfile
		if p.Mode != tc.mode || p.TaskLevel != tc.level {
			t.Errorf("%s: mode %q level %q, want %q %q", tc.name, p.Mode, p.TaskLevel, tc.mode, tc.level)
		}
	}
}
