package app

import (
	"context"
	"testing"

	"github.com/Zhengmingming1/tidebot/internal/skillstore"
	"github.com/Zhengmingming1/tidebot/internal/tasksvc"
	"github.com/Zhengmingming1/tidebot/internal/webui"
	"github.com/Zhengmingming1/tidebot/internal/workflow"
)

// 可修改 pre-authorizes Edit (allowEditTools): the check reports Edit available
// there, as it does for Bash under 可执行命令, instead of "unchecked".
func TestDependencyEditModeEditAvailable(t *testing.T) {
	sandboxDeps(t, true)
	a := newTestApp(t)
	ctx := context.Background()
	tools := []skillstore.RuntimeRequirement{{Kind: "tool", Name: "Edit"}, {Kind: "tool", Name: "Write"}, {Kind: "tool", Name: "Bash"}}
	sk := importPreflightSkill(t, a, "edit-tools", "edit files", skillstore.SkillManifest{Format: skillstore.SkillManifestFormat, Environment: tools})
	bind := []tasksvc.SkillBinding{{SkillID: sk, Mode: "follow"}}
	mk := func(name, mode string, allowed []string) string {
		task, err := a.Tasks.Create(ctx, tasksvc.CreateInput{Name: name, Prompt: "x"})
		if err != nil {
			t.Fatal(err)
		}
		spec := *task.Spec
		spec.RunMode, spec.SkillBindings, spec.AllowedTools = mode, bind, allowed
		if _, err := a.Tasks.UpdateSpec(ctx, task.Task.ID, spec, "test", "x"); err != nil {
			t.Fatal(err)
		}
		return task.Task.ID
	}
	ws := t.TempDir()
	node := []workflow.Node{{ID: "A", Kind: "skill", Prompt: "x", SkillBindings: bind}}
	editWF := workflow.Definition{Name: "wf edit", RunMode: "edit", Nodes: node}
	readWF := workflow.Definition{Name: "wf read", RunMode: "read", Nodes: node}
	execWF := workflow.Definition{Name: "wf exec", RunMode: "exec", Nodes: node}

	present := map[string]webui.DependencyCheckRequest{
		"run edit":        {Kind: "draft", Mode: "edit", Workspace: ws, SkillBindings: bind},
		"task form edit":  {Kind: "draft", Execution: "task", Mode: "edit", SkillBindings: bind},
		"task form empty": {Kind: "draft", Execution: "task", SkillBindings: bind},
		"saved edit":      {Kind: "task", ID: mk("e", "edit", nil)},
		"saved legacy":    {Kind: "task", ID: mk("l", "", nil)},
		"wf draft edit":   {Kind: "workflow_draft", Definition: &editWF},
	}
	for name, req := range present {
		snap, err := a.collectDependencySnapshot(ctx, req)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if st, ev := reqStatus(snap, "Edit"); st != "present" || ev != webui.DepEvidenceToolEditMode {
			t.Errorf("%s: Edit %q %q", name, st, ev)
		}
		// only Edit is pre-authorized at 可修改
		if st, _ := reqStatus(snap, "Write"); st != "unchecked" {
			t.Errorf("%s: Write %q", name, st)
		}
	}
	unchanged := map[string]struct {
		req  webui.DependencyCheckRequest
		want string
	}{
		"run read":        {webui.DependencyCheckRequest{Kind: "draft", Mode: "read", Workspace: ws, SkillBindings: bind}, "blocked"},
		"run exec":        {webui.DependencyCheckRequest{Kind: "draft", Mode: "exec", SkillBindings: bind}, "unchecked"},
		"task form exec":  {webui.DependencyCheckRequest{Kind: "draft", Execution: "task", Mode: "exec", SkillBindings: bind}, "unchecked"},
		"saved exec":      {webui.DependencyCheckRequest{Kind: "task", ID: mk("x", "exec", nil)}, "unchecked"},
		"saved own tools": {webui.DependencyCheckRequest{Kind: "task", ID: mk("o", "edit", []string{"Read"})}, "unchecked"},
		"saved own Edit":  {webui.DependencyCheckRequest{Kind: "task", ID: mk("oe", "edit", []string{"Edit"})}, "present"},
		"wf draft read":   {webui.DependencyCheckRequest{Kind: "workflow_draft", Definition: &readWF}, "blocked"},
		"wf draft exec":   {webui.DependencyCheckRequest{Kind: "workflow_draft", Definition: &execWF}, "unchecked"},
		"form own tools":  {webui.DependencyCheckRequest{Kind: "draft", Execution: "task", Mode: "edit", AllowedTools: []string{"Read"}, SkillBindings: bind}, "unchecked"},
	}
	for name, tc := range unchanged {
		snap, err := a.collectDependencySnapshot(ctx, tc.req)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		st, ev := reqStatus(snap, "Edit")
		if st != tc.want || ev == webui.DepEvidenceToolEditMode {
			t.Errorf("%s: Edit %q %q, want %q", name, st, ev, tc.want)
		}
	}
}
