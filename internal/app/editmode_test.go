package app

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Zhengmingming1/tidebot/internal/cost"
	"github.com/Zhengmingming1/tidebot/internal/policy"
	"github.com/Zhengmingming1/tidebot/internal/runner"
	"github.com/Zhengmingming1/tidebot/internal/tasksvc"
	"github.com/Zhengmingming1/tidebot/internal/webui"
)

func allowedList(args []string) []string {
	var out []string
	for _, list := range [][]string{args} {
		for i := 0; i+1 < len(list); i++ {
			if list[i] == "--allowedTools" {
				for _, t := range strings.Split(list[i+1], ",") {
					out = append(out, strings.TrimSpace(t))
				}
			}
		}
	}
	return out
}

func hasTool(args []string, tool string) bool {
	for _, t := range allowedList(args) {
		if t == tool {
			return true
		}
	}
	return false
}

// Claude Code's dontAsk mode refuses Edit unless it is pre-authorized, so a
// 可修改 run must pass --allowedTools Edit; read-only and command runs must not
// gain it (command runs drop --restricted, which would let Edit write anywhere).
func TestEditRunsMayEditFiles(t *testing.T) {
	a := newTestApp(t)
	sandboxDeps(t, true)
	fakeHome(t)
	ctx := context.Background()
	for _, c := range []struct {
		mode, trig string
		want       bool
	}{
		{"edit", "manual", true},
		{"edit", "cron", true},
		{"edit", "webhook", true},
		{"edit", "plugin", true},
		{"", "manual", true}, // legacy task: runs as 可修改
		{"", "webhook", true},
		{"read", "manual", false},
		{"read", "webhook", false},
		{"exec", "manual", false},
		{"exec", "webhook", false},
	} {
		v, err := a.Tasks.Create(ctx, tasksvc.CreateInput{Name: "edit", Prompt: "change it", WorkspaceDir: t.TempDir(), Spec: &tasksvc.Spec{RunMode: c.mode}})
		if err != nil {
			t.Fatal(err)
		}
		af := filepath.Join(t.TempDir(), "args")
		t.Setenv("TIDEBOT_MOCK_ARGS_FILE", af)
		if err := a.runTaskTrigger(ctx, v.Task, c.trig, cost.BucketProduction); err != nil {
			t.Fatalf("%s %s: %v", c.mode, c.trig, err)
		}
		args := readArgs(t, af)
		if got := hasTool(args, "Edit"); got != c.want {
			t.Errorf("mode %q trigger %s: Edit allowed = %v, want %v (allowed %q)", c.mode, c.trig, got, c.want, argAfter(args, "--allowedTools"))
		}
		if c.want && !contains(args, "--restricted") {
			t.Errorf("mode %q trigger %s: edit run lost --restricted", c.mode, c.trig)
		}
		if c.mode == "read" && !strings.Contains(argAfter(args, "--disallowedTools"), "Edit,Write") {
			t.Errorf("read run lost its Edit deny: %q", args)
		}
	}
}

// A task that declares its own allowed tools keeps exactly that list.
func TestEditRunKeepsTaskAllowedTools(t *testing.T) {
	a := newTestApp(t)
	sandboxDeps(t, true)
	fakeHome(t)
	ctx := context.Background()
	v, err := a.Tasks.Create(ctx, tasksvc.CreateInput{Name: "limited", Prompt: "x", WorkspaceDir: t.TempDir(), Spec: &tasksvc.Spec{RunMode: "edit", AllowedTools: []string{"Read"}}})
	if err != nil {
		t.Fatal(err)
	}
	af := filepath.Join(t.TempDir(), "args")
	t.Setenv("TIDEBOT_MOCK_ARGS_FILE", af)
	if err := a.runTaskTrigger(ctx, v.Task, "manual", cost.BucketProduction); err != nil {
		t.Fatal(err)
	}
	if got := argAfter(readArgs(t, af), "--allowedTools"); got != "Read" {
		t.Errorf("spec allowed tools changed: %q", got)
	}
	v2, err := a.Tasks.Create(ctx, tasksvc.CreateInput{Name: "policy", Prompt: "x", WorkspaceDir: t.TempDir(), Spec: &tasksvc.Spec{RunMode: "edit"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Policy.Put(ctx, policy.Policy{TaskID: v2.Task.ID, AllowedTools: "Read,Grep"}); err != nil {
		t.Fatal(err)
	}
	if err := a.runTaskTrigger(ctx, v2.Task, "manual", cost.BucketProduction); err != nil {
		t.Fatal(err)
	}
	if got := argAfter(readArgs(t, af), "--allowedTools"); got != "Read,Grep" {
		t.Errorf("policy allowed tools changed: %q", got)
	}
}

// Run dialog and sessions: 可修改 may edit, 只读 may not, 可执行命令 unchanged.
func TestEditModeRunDialogAndSession(t *testing.T) {
	chatHome(t)
	a := newTestApp(t)
	sandboxDeps(t, true)
	fakeHome(t)
	ctx := context.Background()
	af := filepath.Join(t.TempDir(), "args")
	t.Setenv("TIDEBOT_MOCK_ARGS_FILE", af)

	runID, err := a.startRun(webui.RunRequest{Prompt: "fix it", Workspace: t.TempDir(), Mode: "edit"})
	if err != nil {
		t.Fatal(err)
	}
	waitRunDone(t, a, runID)
	if args := readArgs(t, af); !hasTool(args, "Edit") || !contains(args, "--restricted") {
		t.Errorf("run dialog edit: %q", args)
	}

	ses, err := a.CreateChatSession(ctx, webui.ChatSessionCreate{Origin: "chat", PermissionMode: "edit"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.SendChatTurn(ctx, ses.ID, "change it"); err != nil {
		t.Fatal(err)
	}
	waitTurn(t, a, ses.ID, 1)
	if args := readArgs(t, af); !hasTool(args, "Edit") || !hasTool(args, "mcp__tidebot") || !contains(args, "--restricted") {
		t.Errorf("edit session turn: %q", args)
	}
	if _, err := a.SetChatMode(ctx, ses.ID, "read"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.SendChatTurn(ctx, ses.ID, "look"); err != nil {
		t.Fatal(err)
	}
	waitTurn(t, a, ses.ID, 2)
	if args := readArgs(t, af); hasTool(args, "Edit") {
		t.Errorf("read session turn got Edit: %q", args)
	}

	// an ad-hoc run without a mode is read-only, as before
	if _, err := a.RunPromptEx(ctx, runner.Options{Prompt: "hello", TriggerKind: "manual"}, "anthropic", 0); err != nil {
		t.Fatal(err)
	}
	if args := readArgs(t, af); hasTool(args, "Edit") {
		t.Errorf("ad-hoc run got Edit: %q", args)
	}
}
