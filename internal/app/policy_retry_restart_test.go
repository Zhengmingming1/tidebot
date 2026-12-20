package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// restartPolicyRuns clears what the core keeps in memory about scheduled runs, as
// quitting and reopening tidebot does (the database stays). Fields are reset in
// place: the struct itself is shared with goroutines of the test's earlier core.
func restartPolicyRuns(a *App) {
	s := &a.policyRuns
	s.mu.Lock()
	s.closing = false
	s.timers = nil
	s.kept = nil
	s.gated = nil
	s.dropped = nil
	s.mu.Unlock()
}

func storedRetries(t *testing.T, a *App) []storedRetry {
	t.Helper()
	raw, _ := a.Auth.GetSetting(context.Background(), setPolicyRetries)
	var list []storedRetry
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), &list); err != nil {
			t.Fatalf("stored %q: %v", raw, err)
		}
	}
	return list
}

func shortResume(t *testing.T) {
	old := retryResumeDelay
	retryResumeDelay = 10 * time.Millisecond
	t.Cleanup(func() { retryResumeDelay = old })
}

// TestPendingRetrySurvivesRestart: a scheduled run that failed and waited for its
// automatic retry when tidebot quit is retried after the restart. Before, the
// retry was only a timer in memory and the cron slot was already used: after the
// restart nothing retried it and the task waited for its next slot.
func TestPendingRetrySurvivesRestart(t *testing.T) {
	counter := filepath.Join(t.TempDir(), "fails")
	if err := os.WriteFile(counter, []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TIDEBOT_MOCK_FAIL_MSG", "API Error: overloaded_error")
	t.Setenv("TIDEBOT_MOCK_FAIL_COUNTER", counter) // the first attempt fails, later ones succeed
	shortResume(t)
	a := newTestApp(t)
	ctx := context.Background()
	task, err := a.EnsureTask(ctx, "retry across restart", "do it", "", "", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a.runWithPolicy(ctx, task, "cron", "production", 0) // fails, retry in about a minute
	list := storedRetries(t, a)
	if len(list) != 1 || list[0].TaskID != task.ID || list[0].Attempt != 1 || list[0].Bucket != "production" {
		t.Fatalf("stored after the failure %+v", list)
	}
	due, _ := time.Parse(time.RFC3339, list[0].Due)
	if d := time.Until(due); d < 30*time.Second || d > 2*time.Minute {
		t.Fatalf("due in %s, want about a minute", d)
	}

	a.stopPolicyRuns() // quit before the retry: the stored retry stays
	a.flushPolicyNotices()
	if n := len(storedRetries(t, a)); n != 1 {
		t.Fatalf("stored after quit %d, want 1", n)
	}
	restartPolicyRuns(a)
	// reopened a while later: the retry is due by now
	list = storedRetries(t, a)
	list[0].Due = time.Now().Add(-time.Second).UTC().Format(time.RFC3339)
	if err := a.saveJSONSetting(ctx, setPolicyRetries, list); err != nil {
		t.Fatal(err)
	}
	a.restorePolicyRetries(ctx)
	waitRuns(t, a, task.ID, "succeeded", 1)
	var trig string
	_ = a.DB.QueryRow(`SELECT trigger_kind FROM runs WHERE task_id=? AND status='succeeded'`, task.ID).Scan(&trig)
	if trig != "retry" {
		t.Fatalf("resumed run trigger %q", trig)
	}
	if n := len(storedRetries(t, a)); n != 0 {
		t.Fatalf("stored after the retry ran %d", n)
	}
	// a second restart does not run it again
	restartPolicyRuns(a)
	a.restorePolicyRetries(ctx)
	time.Sleep(100 * time.Millisecond)
	if n := countRuns(t, a, task.ID, "succeeded"); n != 1 {
		t.Fatalf("succeeded runs after second restart %d", n)
	}
}

// TestPendingRetryRestoreRules: a stored retry is resumed by the missed-schedule
// rules; the others are dropped from settings.
func TestPendingRetryRestoreRules(t *testing.T) {
	shortResume(t)
	a := newTestApp(t)
	ctx := context.Background()
	mk := func(name string) string {
		task, err := a.EnsureTask(ctx, name, "do it", "", "", t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		return task.ID
	}
	paused, skip, late, moot, ok := mk("paused"), mk("skip"), mk("late"), mk("moot"), mk("ok")
	if _, err := a.DB.Exec(`UPDATE tasks SET status='paused' WHERE id=?`, paused); err != nil {
		t.Fatal(err)
	}
	setPrio(t, a, skip, "normal", "skip")
	now := time.Now()
	ago := func(d time.Duration) time.Time { return now.Add(-d) }
	// "moot" had a later scheduled run (its next slot) before the retry was resumed
	if _, err := a.DB.Exec(`INSERT INTO runs(id, user_id, task_id, status, trigger_kind, prompt, workspace_dir, created_at)
VALUES('later', 'owner', ?, 'succeeded', 'cron', 'p', '', ?)`, moot, ago(time.Minute).UTC().Format(time.RFC3339)); err != nil {
		t.Fatal(err)
	}
	list := []storedRetry{
		newStoredRetry(paused, 1, "production", ago(time.Hour), time.Minute),
		newStoredRetry(skip, 1, "production", ago(time.Hour), time.Minute),
		newStoredRetry(late, 2, "production", ago(7*time.Hour), time.Minute), // default window 6 h
		newStoredRetry(moot, 1, "production", ago(time.Hour), time.Minute),
		newStoredRetry(ok, 2, "production", ago(time.Hour), time.Minute),
		{TaskID: ok, Attempt: 1, Due: "yesterday", Since: "x"},
		newStoredRetry("gone", 1, "production", ago(time.Hour), time.Minute),
	}
	if err := a.saveJSONSetting(ctx, setPolicyRetries, list); err != nil {
		t.Fatal(err)
	}
	a.restorePolicyRetries(ctx)
	// resumed: "ok" and "moot" (moot is checked when it fires); stored until they fire
	if got := storedRetries(t, a); len(got) != 2 {
		t.Fatalf("stored after restore %+v", got)
	}
	waitRuns(t, a, ok, "succeeded", 1)
	time.Sleep(200 * time.Millisecond)
	for id, want := range map[string]int{paused: 0, skip: 0, late: 0, moot: 0, ok: 1} {
		var n int
		_ = a.DB.QueryRow(`SELECT COUNT(*) FROM runs WHERE task_id=? AND trigger_kind='retry'`, id).Scan(&n)
		if n != want {
			t.Errorf("task %s: %d retry runs, want %d", id, n, want)
		}
	}
	if got := storedRetries(t, a); len(got) != 0 {
		t.Fatalf("stored after firing %+v", got)
	}
}
