package app

import (
	"context"
	"testing"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/cost"
	"github.com/Zhengmingming1/tidebot/internal/policy"
	"github.com/Zhengmingming1/tidebot/internal/runner"
)

// Helper runs whose result is shown by the dialog that started them (structuring a
// requirement, generating a plugin, the dependency check) used to reach the bus like a
// task's run: the requirement structurer's JSON came as the task's "Run finished"
// notice (with the JSON as the answer excerpt) when the task notified on success, and
// as a "Run failed" for the task when the structurer's call failed; a plugin generation
// or dependency check showed a desktop "Quick task finished" banner every time and a
// "Quick task failed" on the bell and every channel when it failed. Now they send none;
// the runs the owner starts (quick, button, session, dry run) and the optimizer still do.
func TestAssistRunsSendNoNotice(t *testing.T) {
	t.Setenv("TIDEBOT_MOCK_STEPS", "0")
	a := newTestApp(t)
	fakeHome(t)
	ctx := context.Background()
	task, err := a.EnsureTask(ctx, "Watch", "do it", "", "", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Policy.Put(ctx, policy.Policy{TaskID: task.ID, NotifySuccess: true}); err != nil {
		t.Fatal(err)
	}
	ch := a.Events.Subscribe(64)
	run := func(trigger, taskID string, fail bool) []Event {
		t.Helper()
		if fail {
			t.Setenv("TIDEBOT_MOCK_FAIL_MSG", "authentication_failed")
		} else {
			t.Setenv("TIDEBOT_MOCK_FAIL_MSG", "")
		}
		res, _ := a.RunPromptEx(ctx, runner.Options{Prompt: "hi", TriggerKind: trigger, TaskID: taskID, CostBucket: cost.BucketAssist}, "", time.Minute)
		if res.RunID == "" {
			t.Fatalf("%s: no run", trigger)
		}
		return drainRunEvents(ch, 200*time.Millisecond)
	}
	for _, c := range []struct{ trigger, task string }{
		{"amend_structure", task.ID}, {"plugin_ai", ""}, {"dependency_check", ""},
	} {
		for _, fail := range []bool{false, true} {
			if evs := run(c.trigger, c.task, fail); len(evs) != 0 {
				t.Errorf("%s (fail=%v): %d notices, want 0: %+v", c.trigger, fail, len(evs), evs)
			}
		}
	}
	// still notified: the task's own run, a quick run, the optimizer
	for _, c := range []struct{ trigger, task string }{
		{"manual", task.ID}, {"quick", ""}, {"optimization", task.ID},
	} {
		for _, fail := range []bool{false, true} {
			evs := run(c.trigger, c.task, fail)
			want := EventRunFinished
			if fail {
				want = EventRunFailed
			}
			if len(evs) != 1 || evs[0].Kind != want {
				t.Errorf("%s (fail=%v): events %+v, want one %s", c.trigger, fail, evs, want)
			}
		}
	}
}
