package db

import (
	"context"
	"path/filepath"
	"testing"
)

// A dry run carries the task id but runs in a copy of the work folder, possibly with an
// edit not adopted yet: it is not the task's answer. Before, the next scheduled run was
// compared with the dry run's answer (and its "only notify on change" notice skipped when
// they matched), even though the task's last real answer was different.
func TestAnswerSameSkipsDryRuns(t *testing.T) {
	d, err := Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	s := NewStore(d)
	ctx := context.Background()
	if _, err := d.Exec(`INSERT INTO tasks(id,name,created_at,updated_at) VALUES('tsk','T','now','now')`); err != nil {
		t.Fatal(err)
	}
	ins := func(id, kind, answer, created string) {
		t.Helper()
		if _, err := d.Exec(`INSERT INTO runs(id,task_id,status,trigger_kind,prompt,created_at,result_text) VALUES(?,'tsk','succeeded',?,'p',?,?)`, id, kind, created, answer); err != nil {
			t.Fatal(err)
		}
	}
	ins("r1", "cron", "price 10", "2026-12-01T00:00:00Z")
	ins("d1", "dry_run", "price 12", "2026-12-02T00:00:00Z")
	ins("r2", "cron", "price 12", "2026-12-03T00:00:00Z")
	ins("d2", "dry_run", "price 12", "2026-12-04T00:00:00Z")

	// the scheduled run is compared with the last real one: changed (before: "same as" d1)
	if same, err := s.MarkAnswerSame(ctx, "r2"); err != nil || same != "" {
		t.Fatalf("r2: %q %v (want changed)", same, err)
	}
	if id, _, _, err := s.PrevAnswer(ctx, "r2"); err != nil || id != "r1" {
		t.Fatalf("PrevAnswer r2: %q %v (want r1)", id, err)
	}
	// dry runs are not compared (before: d2 "same as" r2)
	for _, id := range []string{"d1", "d2"} {
		if same, err := s.MarkAnswerSame(ctx, id); err != nil || same != "" {
			t.Errorf("MarkAnswerSame %s: %q %v", id, same, err)
		}
		if pid, _, _, err := s.PrevAnswer(ctx, id); err != nil || pid != "" {
			t.Errorf("PrevAnswer %s: %q %v", id, pid, err)
		}
	}
}
