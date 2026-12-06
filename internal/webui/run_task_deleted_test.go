package webui

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/tasksvc"
)

// A run of a task deleted since is history only: the run carries task_deleted, its
// "Run again" answers 404 task_deleted without starting anything (before: 400 with the
// English "task not found", and the button stayed live on the page and in the list).
// A run of a live task and an ad-hoc run do not carry the flag.
func TestRerunOfDeletedTask(t *testing.T) {
	c := login(t)
	ctx := context.Background()
	starts := 0
	c.s.deps.RunTask = func(taskID, bucket string) (string, error) { starts++; return "run_new", nil }
	live, err := c.s.deps.Tasks.Create(ctx, tasksvc.CreateInput{Name: "kept", Prompt: "work", Actor: "user"})
	if err != nil {
		t.Fatal(err)
	}
	gone, err := c.s.deps.Tasks.Create(ctx, tasksvc.CreateInput{Name: "gone", Prompt: "work", Actor: "user"})
	if err != nil {
		t.Fatal(err)
	}
	seedRun(t, c, "run_live", "a", "failed", 0, time.Now())
	seedRun(t, c, "run_gone", "b", "failed", 0, time.Now())
	seedRun(t, c, "run_adhoc", "c", "failed", 0, time.Now())
	for id, task := range map[string]string{"run_live": live.Task.ID, "run_gone": gone.Task.ID} {
		if _, err := c.s.deps.DB.Exec(`UPDATE runs SET task_id=? WHERE id=?`, task, id); err != nil {
			t.Fatal(err)
		}
	}
	if code, _ := c.json(http.MethodDelete, "/api/tasks/"+gone.Task.ID, nil); code != 200 {
		t.Fatalf("delete %d", code)
	}
	for id, want := range map[string]bool{"run_live": false, "run_gone": true, "run_adhoc": false} {
		_, r := c.json(http.MethodGet, "/api/runs/"+id, nil)
		if got, _ := r["task_deleted"].(bool); got != want {
			t.Errorf("%s task_deleted=%v want %v", id, r["task_deleted"], want)
		}
	}
	if page := c.do(http.MethodGet, "/api/runs?limit=10", "", nil).Body.String(); strings.Count(page, `"task_deleted":true`) != 1 {
		t.Errorf("runs list: want one task_deleted run: %s", page)
	}
	if code, out := c.json(http.MethodPost, "/api/runs/run_gone/rerun", nil); code != 404 || out["code"] != "task_deleted" || starts != 0 {
		t.Fatalf("rerun deleted %d %v starts=%d", code, out, starts)
	}
	if code, out := c.json(http.MethodPost, "/api/runs/run_live/rerun", nil); code != 202 || starts != 1 {
		t.Fatalf("rerun live %d %v starts=%d", code, out, starts)
	}
}

// "Run now" / "Run again" refused because the task was deleted or is gone (the service
// answers ErrTaskArchived / ErrTaskNotFound), or because a bound skill is gone
// (ErrUnknownSkill), is 404 with a code the page translates
// (before: 500 / 400 and the English text).
func TestStartErrTaskCodes(t *testing.T) {
	c := login(t)
	var answer error
	c.s.deps.RunTask = func(taskID, bucket string) (string, error) { return "", answer }
	for _, tc := range []struct {
		err  error
		code string
	}{{tasksvc.ErrTaskArchived, "task_deleted"}, {tasksvc.ErrTaskNotFound, "not_found"},
		// a bound skill (or its pinned version) is gone (app.runTaskTriggerOn wraps it)
		{fmt.Errorf("%w: stage skills: skill version not found", ErrUnknownSkill), "skill_missing"}} {
		answer = tc.err
		if code, out := c.json(http.MethodPost, "/api/tasks/task_x/run", map[string]any{}); code != 404 || out["code"] != tc.code {
			t.Errorf("%v: %d %v", tc.err, code, out)
		}
	}
}

// The page side: the run page turns "Run again" off for a deleted task's run and says
// why, the list hides the row's rerun button, and a start refused with task_deleted /
// not_found is told in the reader's language.
func TestRerunDeletedTaskUI(t *testing.T) {
	src := strings.ReplaceAll(appJSSource(t), "\r\n", "\n")
	for _, want := range []string{
		`(live || r.task_deleted ? " disabled" : "")`,
		`r.task_deleted ? T("rd.rerun_deleted_tip")`,
		`T("rd.task_deleted")`,
		`rerun && !r.task_deleted && /failed|timeout|canceled/.test(r.status)`,
		`code === "task_deleted" ? "err.task_deleted" : "err.task_not_found"`,
		`err.data.code === "task_deleted") b.setAttribute("data-tip", T("rd.rerun_deleted_tip"))`,
	} {
		if !strings.Contains(src, want) {
			t.Errorf("app.js lost %q", want)
		}
	}
}
