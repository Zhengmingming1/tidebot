package db

import (
	"database/sql"
	"path/filepath"
	"testing"
)

// Old workflow runs did not store what started them; 060 marks the ones started
// by hand (no task) as manual and leaves task runs unknown (”).
func TestWorkflowRunTriggerBackfill(t *testing.T) {
	database, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "old.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	migrateBefore(t, database, "060_")
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := database.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO workflows(id,name,version,created_at,updated_at) VALUES('wf1','Flow',1,'t','t')`)
	exec(`INSERT INTO workflow_runs(id,workflow_id,workflow_version,status,input,snapshot_json,created_at,task_id) VALUES('wfr_task','wf1',1,'succeeded','','{}','t','tsk_1')`)
	exec(`INSERT INTO workflow_runs(id,workflow_id,workflow_version,status,input,snapshot_json,created_at,task_id) VALUES('wfr_hand','wf1',1,'succeeded','','{}','t','')`)
	if err := Migrate(database); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]string{"wfr_task": "", "wfr_hand": "manual"} {
		var got string
		if err := database.QueryRow(`SELECT trigger_kind FROM workflow_runs WHERE id=?`, id).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("%s trigger %q, want %q", id, got, want)
		}
	}
}
