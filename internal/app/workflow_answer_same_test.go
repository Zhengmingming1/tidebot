package app

import (
	"context"
	"testing"
)

// The execution page had no "same as last time": the comparison a workflow task run made
// for its notice was dropped. It is now stored on the run whatever the notify settings.
func TestWorkflowRunAnswerSameStored(t *testing.T) {
	t.Setenv("TIDEBOT_MOCK_STEPS", "1")
	t.Setenv("TIDEBOT_MOCK_STEP_SLEEP", "0")
	a := newTestApp(t)
	fakeHome(t)
	ctx := context.Background()
	tv := workflowTask(t, a, "Digest") // notify settings left at their defaults
	run := func(answer string) (string, string) {
		t.Helper()
		t.Setenv("TIDEBOT_MOCK_RESULT_TEXT", answer)
		var rid string
		if err := a.runTaskTriggerOn(ctx, tv.Task, "manual", "", func(id string) { rid = id }); err != nil {
			t.Fatal(err)
		}
		var same string
		if err := a.DB.QueryRowContext(ctx, `SELECT answer_same_as FROM workflow_runs WHERE id=?`, rid).Scan(&same); err != nil {
			t.Fatal(err)
		}
		return rid, same
	}
	r1, s1 := run("Top stories:\n- a\n- b")
	_, s2 := run("Top stories:\r\n- a\n\n- b\n")
	_, s3 := run("Top stories:\n- a\n- c")
	if s1 != "" || s2 != r1 || s3 != "" {
		t.Fatalf("answer_same_as: first %q, same %q (want %s), changed %q", s1, s2, r1, s3)
	}
}
