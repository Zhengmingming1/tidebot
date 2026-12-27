package app

import (
	"context"
	"testing"

	"github.com/Zhengmingming1/tidebot/internal/skillstore"
	"github.com/Zhengmingming1/tidebot/internal/tasksvc"
	"github.com/Zhengmingming1/tidebot/internal/webui"
	"github.com/Zhengmingming1/tidebot/internal/workflow"
)

// A 只读 task denies readOnlyDeny in its runs (--disallowedTools). The task
// form and the task page check it with profile mode "task", which used to carry
// no deny list: Edit / Write / Bash showed "unchecked" instead of "blocked".
func TestDependencyReadOnlyTaskToolsBlocked(t *testing.T) {
	sandboxDeps(t, true)
	a := newTestApp(t)
	ctx := context.Background()
	tools := []skillstore.RuntimeRequirement{{Kind: "tool", Name: "Edit"}, {Kind: "tool", Name: "Write"}, {Kind: "tool", Name: "Bash"}, {Kind: "tool", Name: "Read"}}
	sk := importPreflightSkill(t, a, "ro-task-tools", "read files", skillstore.SkillManifest{Format: skillstore.SkillManifestFormat, Environment: tools})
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
	ro := mk("r", "read", nil)
	if err := a.Auth.SetSetting(ctx, "buttons", `[{"id":"b-ro","label":"ro","task_id":"`+ro+`"}]`); err != nil {
		t.Fatal(err)
	}
	readWF := workflow.Definition{Name: "wf read", RunMode: "read", Nodes: []workflow.Node{{ID: "A", Kind: "skill", Prompt: "x", SkillBindings: bind}}}

	blocked := map[string]webui.DependencyCheckRequest{
		"task form read":      {Kind: "draft", Execution: "task", Mode: "read", SkillBindings: bind},
		"form edit read":      {Kind: "draft", Execution: "task", Mode: "read", ID: ro, SkillBindings: bind},
		"form read own tools": {Kind: "draft", Execution: "task", Mode: "read", AllowedTools: []string{"Bash"}, SkillBindings: bind},
		"saved read":          {Kind: "task", ID: ro},
		"saved read own Bash": {Kind: "task", ID: mk("rb", "read", []string{"Bash"})},
		"button read task":    {Kind: "button", ID: "b-ro"},
	}
	for name, req := range blocked {
		snap, err := a.collectDependencySnapshot(ctx, req)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		for _, tl := range []string{"Edit", "Write", "Bash"} {
			if st, ev := reqStatus(snap, tl); st != "blocked" || ev != webui.DepToolModeDenied("read", tl) {
				t.Errorf("%s: %s %q %q, want blocked", name, tl, st, ev)
			}
		}
		if st, _ := reqStatus(snap, "Read"); st != "present" {
			t.Errorf("%s: Read %q, want present", name, st)
		}
		if len(snap.RuntimeProfile.DeniedTools) != len(readOnlyDeny) {
			t.Errorf("%s: denied %v", name, snap.RuntimeProfile.DeniedTools)
		}
	}
	unchanged := map[string]struct {
		req  webui.DependencyCheckRequest
		edit string
	}{
		"task form edit":  {webui.DependencyCheckRequest{Kind: "draft", Execution: "task", Mode: "edit", SkillBindings: bind}, "present"},
		"task form empty": {webui.DependencyCheckRequest{Kind: "draft", Execution: "task", SkillBindings: bind}, "present"},
		"form edit saved": {webui.DependencyCheckRequest{Kind: "draft", Execution: "task", Mode: "edit", ID: ro, SkillBindings: bind}, "present"},
		"task form exec":  {webui.DependencyCheckRequest{Kind: "draft", Execution: "task", Mode: "exec", SkillBindings: bind}, "unchecked"},
		"saved edit":      {webui.DependencyCheckRequest{Kind: "task", ID: mk("e", "edit", nil)}, "present"},
		"saved legacy":    {webui.DependencyCheckRequest{Kind: "task", ID: mk("l", "", nil)}, "present"},
		"saved exec":      {webui.DependencyCheckRequest{Kind: "task", ID: mk("x", "exec", nil)}, "unchecked"},
	}
	for name, tc := range unchanged {
		snap, err := a.collectDependencySnapshot(ctx, tc.req)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if st, _ := reqStatus(snap, "Edit"); st != tc.edit {
			t.Errorf("%s: Edit %q, want %q", name, st, tc.edit)
		}
		if len(snap.RuntimeProfile.DeniedTools) != 0 {
			t.Errorf("%s: denied %v, want none", name, snap.RuntimeProfile.DeniedTools)
		}
	}
	// a read-only workflow keeps its own deny list and evidence
	snap, err := a.collectDependencySnapshot(ctx, webui.DependencyCheckRequest{Kind: "workflow_draft", Definition: &readWF})
	if err != nil {
		t.Fatal(err)
	}
	if st, ev := reqStatus(snap, "Edit"); st != "blocked" || ev != webui.DepToolModeDenied("read", "Edit") {
		t.Errorf("wf draft read: Edit %q %q", st, ev)
	}
}
