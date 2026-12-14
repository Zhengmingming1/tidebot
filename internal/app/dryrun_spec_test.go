package app

import (
	"context"
	"strings"
	"testing"
	"time"

	"path/filepath"

	"github.com/Zhengmingming1/tidebot/internal/cost"
	"github.com/Zhengmingming1/tidebot/internal/db"
	"github.com/Zhengmingming1/tidebot/internal/tasksvc"
)

// A dry run is a trial of the task as it would run: the task's provider,
// permission level and effort, and no cap or time limit of its own (before:
// default provider, edit, no effort, $0.50 and 15 minutes).
func TestDryRunRunsAsTheTask(t *testing.T) {
	a := newTestApp(t)
	sandboxDeps(t, true)
	fakeHome(t)
	clearModeBudgets(t, a)
	ctx := context.Background()
	argsFile := filepath.Join(t.TempDir(), "args")
	t.Setenv("TIDEBOT_MOCK_ARGS_FILE", argsFile)
	tid := mkTask(t, a, "dry spec")
	v, _ := a.Tasks.Get(ctx, tid)
	sp := *v.Spec
	sp.Provider, sp.RunMode, sp.Effort, sp.WorkspaceDir = "deepseek", "read", "high", t.TempDir()
	if _, err := a.Tasks.UpdateSpec(ctx, tid, sp, "user", "spec"); err != nil {
		t.Fatal(err)
	}
	v, _ = a.Tasks.Get(ctx, tid)
	if err := a.runTaskTrigger(ctx, v.Task, "manual", cost.BucketProduction); err != nil {
		t.Fatal(err)
	}
	real := readArgs(t, argsFile)

	dr, err := a.StartDryRun(tid)
	if err != nil {
		t.Fatal(err)
	}
	var got *DryRun
	waitFor(t, 20*time.Second, func() bool { got, _ = a.DryRunResult(dr.ID); return got.Status != "running" })
	if got.Status != "done" || got.RunID == "" {
		t.Fatalf("%+v", got)
	}
	dry := readArgs(t, argsFile)
	for _, f := range []string{"--model", "--effort", "--disallowedTools", "--permission-mode"} {
		if argAfter(dry, f) != argAfter(real, f) {
			t.Errorf("%s: dry run %q, task run %q", f, argAfter(dry, f), argAfter(real, f))
		}
	}
	if argAfter(dry, "--effort") != "high" || !strings.Contains(argAfter(dry, "--disallowedTools"), "Edit,Write") {
		t.Errorf("dry run lost effort / read-only: %q", dry)
	}
	if contains(dry, "--max-budget-usd") {
		t.Errorf("hidden per-run cap: %q", dry)
	}
	var prov, mode, effort, trig string
	_ = a.DB.QueryRow(`SELECT COALESCE(provider_name,''), run_mode, effort, trigger_kind FROM runs WHERE id=?`, got.RunID).Scan(&prov, &mode, &effort, &trig)
	if prov != "deepseek" || mode != "read" || effort != "high" || trig != "dry_run" {
		t.Errorf("row %q %q %q %q", prov, mode, effort, trig)
	}
	if runMax, _, err := a.admitRun(ctx, tid, cost.BucketDryRun, modeMeteredProfile(), 0); err != nil || runMax != 0 {
		t.Errorf("dry run cap %v %v", runMax, err)
	}

	sp.WorkflowID = "wf_x"
	v.Spec = &sp
	if _, err := a.Tasks.UpdateSpec(ctx, tid, sp, "user", "wf"); err != nil {
		t.Fatalf("workflow spec: %v", err)
	}
	if _, err := a.StartDryRun(tid); err == nil || !strings.Contains(err.Error(), "workflow") {
		t.Errorf("workflow task dry run: %v", err)
	}
}

func TestTaskTimeout(t *testing.T) {
	task := db.Task{TimeoutMinutes: 7}
	if taskTimeout(task, nil) != 7*time.Minute {
		t.Fatal("legacy column")
	}
	if taskTimeout(task, &tasksvc.TaskView{Spec: &tasksvc.Spec{}}) != 0 {
		t.Fatal("spec 0 = no limit")
	}
	if taskTimeout(task, &tasksvc.TaskView{Spec: &tasksvc.Spec{TimeoutMinutes: 30}}) != 30*time.Minute {
		t.Fatal("spec limit")
	}
}
