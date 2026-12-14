package db

import (
	"context"
	"path/filepath"
	"testing"
)

// A workflow task's node runs and the amendment structurer's runs carry the task id but are
// not the task's answer: they are never compared, and a task run is never compared with them.
func TestAnswerSameSkipsNodeRuns(t *testing.T) {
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
	ins("r1", "cron", "same answer", "2026-12-01T00:00:00Z")
	ins("n1", "workflow", "node A says hi", "2026-12-02T00:00:00Z")
	ins("n2", "workflow", "node A says hi", "2026-12-02T00:00:01Z")
	ins("a1", "amend_structure", `{"items":[]}`, "2026-12-02T00:00:02Z")
	ins("r2", "cron", "same answer", "2026-12-03T00:00:00Z")

	// the task run skips the node / structurer runs and finds its own last answer
	if same, err := s.MarkAnswerSame(ctx, "r2"); err != nil || same != "r1" {
		t.Fatalf("r2: %q %v (want r1)", same, err)
	}
	if id, _, _, err := s.PrevAnswer(ctx, "r2"); err != nil || id != "r1" {
		t.Fatalf("PrevAnswer r2: %q %v", id, err)
	}
	// node runs: nothing to compare (before: n2 "same as" n1, and n1 compared with r1)
	for _, id := range []string{"n1", "n2", "a1"} {
		if same, err := s.MarkAnswerSame(ctx, id); err != nil || same != "" {
			t.Errorf("MarkAnswerSame %s: %q %v", id, same, err)
		}
		if pid, _, _, err := s.PrevAnswer(ctx, id); err != nil || pid != "" {
			t.Errorf("PrevAnswer %s: %q %v", id, pid, err)
		}
	}
	var n int
	if err := d.QueryRow(`SELECT COUNT(1) FROM runs WHERE answer_same_as<>'' AND id<>'r2'`).Scan(&n); err != nil || n != 0 {
		t.Errorf("node runs marked: %d %v", n, err)
	}
	// a missing run is not an error (as before for PrevAnswer)
	if same, err := s.MarkAnswerSame(ctx, "nope"); err != nil || same != "" {
		t.Errorf("missing: %q %v", same, err)
	}
}
