package app

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Zhengmingming1/tidebot/internal/cost"
	"github.com/Zhengmingming1/tidebot/internal/runner"
	"github.com/Zhengmingming1/tidebot/internal/tasksvc"
)

func TestEditPathRule(t *testing.T) {
	dir := t.TempDir()
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	got, ok := editPathRule(dir, runtime.GOOS)
	want := "Edit(/" + filepath.ToSlash(dir) + "/**)"
	if runtime.GOOS == "windows" {
		want, _ = editPathRule(dir, "windows")
	}
	if !ok || got != want {
		t.Fatalf("linux rule %q %v for %s", got, ok, dir)
	}
	for _, c := range []struct {
		dir, goos, want string
		ok              bool
	}{
		{`C:\Users\me\proj`, "windows", "Edit(//c/Users/me/proj/**)", true},
		{`D:\work`, "windows", "Edit(//d/work/**)", true},
		{`\\server\share\p`, "windows", "", false},
		{"/srv/a*b", "linux", "", false},
		{"/srv/a?b", "linux", "", false},
		{"/srv/a[b", "linux", "", false},
		{"/srv/a,b", "linux", "", false},
		{"/srv/a)b", "linux", "", false},
		{"", "linux", "", false},
	} {
		if c.goos == "windows" && runtime.GOOS != "windows" {
			continue // a drive path is not absolute elsewhere
		}
		got, ok := editPathRule(c.dir, c.goos)
		if ok != c.ok || got != c.want {
			t.Errorf("%q %s: %q %v, want %q %v", c.dir, c.goos, got, ok, c.want, c.ok)
		}
	}
}

func editRules(args []string) []string {
	var out []string
	for _, t := range allowedList(args) {
		if strings.HasPrefix(t, "Edit(") {
			out = append(out, t)
		}
	}
	return out
}

// A 可执行命令 run pre-authorizes Edit only inside its working folder, on every
// trigger; read-only runs still deny Edit and 可修改 runs keep the bare Edit
// under --restricted.
func TestExecRunsMayEditInWorkingFolder(t *testing.T) {
	a := newTestApp(t)
	sandboxDeps(t, true)
	fakeHome(t)
	ctx := context.Background()
	ws := t.TempDir()
	if real, err := filepath.EvalSymlinks(ws); err == nil {
		ws = real
	}
	want, _ := editPathRule(ws, runtime.GOOS)
	for _, trig := range []string{"manual", "cron", "webhook", "plugin"} {
		v, err := a.Tasks.Create(ctx, tasksvc.CreateInput{Name: "exec", Prompt: "change it", WorkspaceDir: ws, Spec: &tasksvc.Spec{RunMode: "exec"}})
		if err != nil {
			t.Fatal(err)
		}
		af := filepath.Join(t.TempDir(), "args")
		t.Setenv("TIDEBOT_MOCK_ARGS_FILE", af)
		if err := a.runTaskTrigger(ctx, v.Task, trig, cost.BucketProduction); err != nil {
			t.Fatalf("%s: %v", trig, err)
		}
		args := readArgs(t, af)
		if got := editRules(args); len(got) != 1 || got[0] != want {
			t.Errorf("%s: Edit rules %q, want [%q] (allowed %q)", trig, got, want, argAfter(args, "--allowedTools"))
		}
		if hasTool(args, "Edit") {
			t.Errorf("%s: bare Edit allowed, which is not confined to the working folder", trig)
		}
		if contains(args, "--restricted") {
			t.Errorf("%s: command run got --restricted, which drops Bash", trig)
		}
		for _, tool := range execRunTools(runtime.GOOS) {
			if !hasTool(args, tool) {
				t.Errorf("%s: lost %s", trig, tool)
			}
		}
	}
	// read-only: no Edit rule, and Edit stays denied
	v, err := a.Tasks.Create(ctx, tasksvc.CreateInput{Name: "read", Prompt: "x", WorkspaceDir: ws, Spec: &tasksvc.Spec{RunMode: "read"}})
	if err != nil {
		t.Fatal(err)
	}
	af := filepath.Join(t.TempDir(), "args")
	t.Setenv("TIDEBOT_MOCK_ARGS_FILE", af)
	if err := a.runTaskTrigger(ctx, v.Task, "manual", cost.BucketProduction); err != nil {
		t.Fatal(err)
	}
	if args := readArgs(t, af); len(editRules(args)) != 0 || !strings.Contains(argAfter(args, "--disallowedTools"), "Edit") {
		t.Errorf("read-only run: %q", args)
	}
	// a glob character in the folder name: no rule (the pattern would widen)
	glob := filepath.Join(t.TempDir(), "a*b")
	if err := os.Mkdir(glob, 0o755); err != nil {
		t.Fatal(err)
	}
	opts := runner.Options{WorkspaceDir: glob}
	allowExecEditTools(&opts)
	if len(opts.ExtraArgs) != 0 {
		t.Errorf("glob folder got %q", opts.ExtraArgs)
	}
	// an --add-dir folder (a session's skill draft) gets its own rule
	draft := t.TempDir()
	opts = runner.Options{WorkspaceDir: ws, ExtraArgs: []string{"--add-dir", draft}}
	allowExecEditTools(&opts)
	dr, _ := editPathRule(draft, runtime.GOOS)
	if got := editRules(opts.ExtraArgs); len(got) != 2 || got[0] != want || got[1] != dr {
		t.Errorf("add-dir rules %q, want [%q %q]", got, want, dr)
	}
}
