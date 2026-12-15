package app

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestManualSuccessCancelsPendingRetry: a scheduled run failed and its retry is
// pending; the owner runs the task by hand and it succeeds. Before, the retry
// still ran a minute later (2 succeeded runs for one fix) and the task page kept
// "retry at HH:MM" until then. Now the success cancels it at once.
func TestManualSuccessCancelsPendingRetry(t *testing.T) {
	counter := filepath.Join(t.TempDir(), "fails")
	if err := os.WriteFile(counter, []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TIDEBOT_MOCK_STEPS", "1")
	t.Setenv("TIDEBOT_MOCK_STEP_SLEEP", "0")
	t.Setenv("TIDEBOT_MOCK_FAIL_MSG", "API Error: overloaded_error")
	t.Setenv("TIDEBOT_MOCK_FAIL_COUNTER", counter) // the scheduled run fails, later ones succeed
	a := newTestApp(t)
	a.retryScale = 1.0 / 120 // backoff 1–5 min -> 0.5–2.5 s
	ctx := context.Background()
	task, err := a.EnsureTask(ctx, "fixed by hand", "do it", "", "", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ch := a.Events.Subscribe(64)
	a.runWithPolicy(ctx, task, "cron", "production", 0)
	if n := len(storedRetries(t, a)); n != 1 {
		t.Fatalf("stored retries after the failure %d, want 1", n)
	}
	if h := a.TaskHolds()[task.ID]; h.RetryAt.IsZero() {
		t.Fatal("no pending retry shown after the failure")
	}

	if err := a.runTaskTrigger(ctx, task, "manual", "production"); err != nil {
		t.Fatalf("manual run: %v", err)
	}
	if n := len(storedRetries(t, a)); n != 0 {
		t.Fatalf("stored retries after the manual success %d, want 0", n)
	}
	if h := a.TaskHolds()[task.ID]; !h.RetryAt.IsZero() {
		t.Fatalf("retry still shown at %s", h.RetryAt)
	}
	a.policyRuns.mu.Lock()
	timers := len(a.policyRuns.timers)
	a.policyRuns.mu.Unlock()
	if timers != 0 {
		t.Fatalf("%d retry timers left", timers)
	}
	time.Sleep(3 * time.Second) // the retry would have fired by now
	var retries int
	_ = a.DB.QueryRow(`SELECT COUNT(*) FROM runs WHERE task_id=? AND trigger_kind='retry'`, task.ID).Scan(&retries)
	if retries != 0 {
		t.Fatalf("retry runs after the manual success %d, want 0", retries)
	}
	if n := countRuns(t, a, task.ID, "succeeded"); n != 1 {
		t.Fatalf("succeeded runs %d, want 1 (the manual one)", n)
	}
	for len(ch) > 0 {
		if e := <-ch; e.Kind == EventRunFailed {
			t.Fatalf("failure notice sent although the task recovered: %+v", e)
		}
	}
}

// TestRetrySuperseded: which later runs make a pending retry moot when it fires.
func TestRetrySuperseded(t *testing.T) {
	a := newTestApp(t)
	ctx := context.Background()
	mk := func(name string) string {
		task, err := a.EnsureTask(ctx, name, "do it", "", "", t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		return task.ID
	}
	since := time.Now().Add(-10 * time.Minute)
	after := since.Add(2 * time.Minute).UTC().Format(time.RFC3339Nano)
	before := since.Add(-2 * time.Minute).UTC().Format(time.RFC3339)
	run := func(id, task, status, trigger, created, finished string) {
		t.Helper()
		if _, err := a.DB.Exec(`INSERT INTO runs(id, user_id, task_id, status, trigger_kind, prompt, workspace_dir, created_at, finished_at)
VALUES(?, 'owner', ?, ?, ?, 'p', '', ?, ?)`, id, task, status, trigger, created, finished); err != nil {
			t.Fatal(err)
		}
	}
	none, manual, button, dry, opt, failed, early, cron, wf := mk("none"), mk("manual"), mk("button"), mk("dry"), mk("opt"), mk("failed"), mk("early"), mk("cron"), mk("wf")
	run("r1", manual, "succeeded", "manual", after, after)
	run("r2", button, "succeeded", "button", after, after)
	run("r3", dry, "succeeded", "dry_run", after, after)      // a copy with unadopted changes
	run("r4", opt, "succeeded", "optimization", after, after) // an optimizer variant
	run("r5", failed, "failed", "manual", after, after)
	run("r6", early, "succeeded", "manual", before, before) // before the failure
	run("r7", cron, "running", "cron", after, "")           // the next slot, still going
	if _, err := a.DB.Exec(`INSERT INTO workflows(id,name,version,created_at,updated_at) VALUES('wf1','Flow',1,'t','t')`); err != nil {
		t.Fatal(err)
	}
	if _, err := a.DB.Exec(`INSERT INTO workflow_runs(id,workflow_id,workflow_version,status,input,snapshot_json,created_at,finished_at,task_id)
VALUES('wfr1','wf1',1,'succeeded','','{}',?,?,?)`, after, after, wf); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string][2]any{
		none: {"", false}, manual: {"a later run succeeded", true}, button: {"a later run succeeded", true},
		dry: {"", false}, opt: {"", false}, failed: {"", false}, early: {"", false},
		cron: {"a later scheduled run started", false}, wf: {"a later run succeeded", true},
	} {
		why, rescued := a.retrySuperseded(ctx, id, since)
		if why != want[0] || rescued != want[1] {
			t.Errorf("task %s: (%q, %v), want %v", id, why, rescued, want)
		}
	}
	for trig, want := range map[string]bool{"manual": true, "button": true, "quick": true, "webhook": true, "cron": true, "retry": true,
		"dry_run": false, "optimization": false, "workflow": false, "amend_structure": false, "session": false} {
		if got := rescuesRetry("t1", trig); got != want {
			t.Errorf("rescuesRetry(%q) = %v", trig, got)
		}
	}
	if rescuesRetry("", "manual") {
		t.Error("a run without a task rescued a retry")
	}
}

// TestRunRetryMootNotice: a retry made moot by a success drops the failure notice it
// carried and does not run; one made moot by a later scheduled run (not succeeded
// yet) sends it.
func TestRunRetryMootNotice(t *testing.T) {
	a := newTestApp(t)
	ctx := context.Background()
	since := time.Now().Add(-time.Minute)
	after := since.Add(30 * time.Second).UTC().Format(time.RFC3339Nano)
	for _, c := range []struct {
		name, status, trigger string
		notices               int
	}{{"rescued", "succeeded", "manual", 0}, {"next slot", "running", "cron", 1}} {
		task, err := a.EnsureTask(ctx, c.name, "do it", "", "", t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := a.DB.Exec(`INSERT INTO runs(id, user_id, task_id, status, trigger_kind, prompt, workspace_dir, created_at, finished_at)
VALUES(?, 'owner', ?, ?, ?, 'p', '', ?, ?)`, "x"+task.ID, task.ID, c.status, c.trigger, after, after); err != nil {
			t.Fatal(err)
		}
		ch := a.Events.Subscribe(16)
		held := &Event{Kind: EventRunFailed, TaskID: task.ID, Detail: "overloaded"}
		a.runRetry(ctx, task, "production", 1, held, since)
		got := 0
		for len(ch) > 0 {
			if e := <-ch; e.Kind == EventRunFailed && e.TaskID == task.ID {
				got++
			}
		}
		if got != c.notices {
			t.Errorf("%s: %d failure notices, want %d", c.name, got, c.notices)
		}
		var retries int
		_ = a.DB.QueryRow(`SELECT COUNT(*) FROM runs WHERE task_id=? AND trigger_kind='retry'`, task.ID).Scan(&retries)
		if retries != 0 {
			t.Errorf("%s: the moot retry ran (%d)", c.name, retries)
		}
	}
}

// TestWaitingRetryMootAfterSuccess: a retry that fired while it had to wait (a busy
// folder, a ledger write pending: often the owner's own run) looks again before it
// starts. Before, it ran once the wait cleared even though that run had succeeded.
func TestWaitingRetryMootAfterSuccess(t *testing.T) {
	a := newTestApp(t)
	shortPolicyPoll(t)
	ctx := context.Background()
	tid := mkTask(t, a, "cron")
	task, _ := a.Store.GetTask(ctx, tid)
	since := time.Now().Add(-time.Minute)
	msg := "cost ledger persistence failed for run_x: database is locked"
	a.accountingFailure.Store(&msg)
	ch := a.Events.Subscribe(16)
	done := make(chan struct{})
	held := &Event{Kind: EventRunFailed, TaskID: tid, Detail: "overloaded"}
	go func() { a.runRetry(ctx, *task, "production", 1, held, since); close(done) }()
	time.Sleep(150 * time.Millisecond)
	if n := runCount(a, tid); n != 0 {
		t.Fatalf("%d run rows while the retry waited", n)
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := a.DB.Exec(`INSERT INTO runs(id, user_id, task_id, status, trigger_kind, prompt, workspace_dir, created_at, finished_at)
VALUES('mine', 'owner', ?, 'succeeded', 'manual', 'p', '', ?, ?)`, tid, now, now); err != nil {
		t.Fatal(err)
	}
	a.accountingFailure.Store(nil)
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("retry never ended")
	}
	var retries int
	_ = a.DB.QueryRow(`SELECT COUNT(*) FROM runs WHERE task_id=? AND trigger_kind='retry'`, tid).Scan(&retries)
	if retries != 0 {
		t.Fatalf("the retry ran after the owner's run succeeded (%d)", retries)
	}
	for len(ch) > 0 {
		if e := <-ch; e.Kind == EventRunFailed {
			t.Fatalf("failure notice sent although the task recovered: %+v", e)
		}
	}
}
