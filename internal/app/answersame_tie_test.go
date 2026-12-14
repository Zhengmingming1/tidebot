package app

import (
	"context"
	"testing"
)

// Two runs of a task started in the same second (a scheduled run and a "Run now", or two
// clicks): "previous" is by start order, so the earlier run that finishes last is not
// marked "same as" the newer one. Before, created_at<= matched the newer run too.
func TestAnswerSameStartedSameSecond(t *testing.T) {
	a := newTestApp(t)
	ctx := context.Background()
	task, _ := a.EnsureTask(ctx, "Digest", "p", "", "", "")
	ins := func(id, created string) {
		t.Helper()
		if _, err := a.DB.Exec(`INSERT INTO runs(id, task_id, status, prompt, created_at) VALUES(?,?,'succeeded','p',?)`, id, task.ID, created); err != nil {
			t.Fatal(err)
		}
		if err := a.Store.SetRunResult(ctx, id, "price: 42"); err != nil {
			t.Fatal(err)
		}
	}
	mark := func(id string) string {
		t.Helper()
		ev := Event{Kind: EventRunFinished, TaskID: task.ID, TaskName: "Digest", RunID: id}
		a.markAnswerSame(ctx, &ev)
		return ev.AnswerSameAs
	}
	// run_1a and run_1b start in the same second, run_1b (newer id) finishes first
	ins("run_1a", "2026-12-13T08:00:00Z")
	ins("run_1b", "2026-12-13T08:00:00Z")
	if got := mark("run_1b"); got != "run_1a" {
		t.Fatalf("newer run of the same second compares with the older one: %q", got)
	}
	if got := mark("run_1a"); got != "" {
		t.Fatalf("older run marked same as a newer run: %q", got)
	}
	if id, _, _, err := a.Store.PrevAnswer(ctx, "run_1a"); err != nil || id != "" {
		t.Fatalf("prev of the first run: %q %v", id, err)
	}
	// a later second still compares with the newest earlier run
	ins("run_2", "2026-12-13T08:00:01Z")
	if got := mark("run_2"); got != "run_1b" {
		t.Fatalf("run_2: %q", got)
	}
}
