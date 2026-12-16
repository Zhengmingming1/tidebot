package app

import (
	"context"
	"testing"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/db"
)

// TestSettledSlots: a held slot (quiet hours, schedule pause) is settled by a run
// of the task itself that started after the slot and succeeded; slots after the
// latest such run are still owed. Unadopted copies, helper runs, failures and runs
// that started before the slot do not settle it.
func TestSettledSlots(t *testing.T) {
	a := newTestApp(t)
	ctx := context.Background()
	slot := time.Now().Add(-9 * time.Hour).Truncate(time.Minute).UTC()
	at := func(d time.Duration) string { return slot.Add(d).Format(time.RFC3339) }
	mk := func(name string) string {
		task, err := a.EnsureTask(ctx, name, "do it", "", "", t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		return task.ID
	}
	run := func(id, task, status, trigger, started string) {
		if _, err := a.DB.Exec(`INSERT INTO runs(id, user_id, task_id, status, trigger_kind, prompt, workspace_dir, created_at, started_at, finished_at)
VALUES(?, 'owner', ?, ?, ?, 'p', '', ?, ?, ?)`, id, task, status, trigger, started, started, started); err != nil {
			t.Fatal(err)
		}
	}
	none, manual, webhook, dry, opt, sess, failed, early, wf := mk("none"), mk("manual"), mk("webhook"), mk("dry"), mk("opt"), mk("session"), mk("failed"), mk("early"), mk("wf")
	run("r1", manual, "succeeded", "manual", at(30*time.Minute))
	run("r2", webhook, "succeeded", "webhook", at(time.Minute))
	run("r3", dry, "succeeded", "dry_run", at(30*time.Minute))
	run("r4", opt, "succeeded", "optimization", at(30*time.Minute))
	run("r5", sess, "succeeded", "session", at(30*time.Minute))
	run("r6", failed, "failed", "manual", at(30*time.Minute))
	run("r7", early, "succeeded", "manual", at(-5*time.Second)) // still going when the slot came (a "queue" task)
	if _, err := a.DB.Exec(`INSERT INTO workflows(id,name,version,created_at,updated_at) VALUES('wf1','Flow',1,'t','t')`); err != nil {
		t.Fatal(err)
	}
	if _, err := a.DB.Exec(`INSERT INTO workflow_runs(id,workflow_id,workflow_version,status,input,snapshot_json,created_at,started_at,finished_at,task_id)
VALUES('wfr1','wf1',1,'succeeded','','{}',?,?,?,?)`, at(time.Hour), slot.Add(time.Hour).Format(time.RFC3339Nano), at(time.Hour), wf); err != nil {
		t.Fatal(err)
	}
	one := []time.Time{slot}
	for id, want := range map[string]int{none: 1, manual: 0, webhook: 0, dry: 1, opt: 1, sess: 1, failed: 1, early: 1, wf: 0} {
		if got := len(a.settledSlots(ctx, db.Task{ID: id}, one)); got != want {
			t.Errorf("task %s: %d slot(s) owed, want %d", id, got, want)
		}
	}

	// hourly slots through quiet hours: a run at slot+30m settles the first one only
	hourly := []time.Time{slot, slot.Add(time.Hour), slot.Add(2 * time.Hour)}
	if got := a.settledSlots(ctx, db.Task{ID: manual}, hourly); len(got) != 2 || !got[0].Equal(hourly[1]) {
		t.Fatalf("owed %v, want the two slots after the manual run", got)
	}
	// the caller's slice is not changed
	if !hourly[0].Equal(slot) || len(hourly) != 3 {
		t.Fatalf("missed slice changed: %v", hourly)
	}
	// the workflow run started exactly at slot+1h: that slot counts as settled too only
	// when the run started after it, so slot+1h is still owed
	if got := a.settledSlots(ctx, db.Task{ID: wf}, hourly); len(got) != 2 || !got[0].Equal(hourly[1]) {
		t.Fatalf("workflow task owed %v", got)
	}
	if a.Sched.Settled == nil {
		t.Fatal("scheduler does not ask which slots are settled")
	}
	if got := a.Sched.Settled(ctx, db.Task{ID: manual}, one); len(got) != 0 {
		t.Fatalf("scheduler hook owes %v after the manual run", got)
	}
	if got := a.settledSlots(ctx, db.Task{ID: none}, nil); len(got) != 0 {
		t.Fatalf("empty in, %v out", got)
	}
}
