package db

import (
	"database/sql"
	"path/filepath"
	"testing"
)

// 053: skill_proposals get canary_started_at. A running canary takes the
// canary pointer's time (padded to the fixed layout), or created_at when the
// pointer is missing or older than the proposal; other proposals stay empty.
func TestSkillProposalCanaryStartedAtMigration(t *testing.T) {
	database, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "old.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	migrateBefore(t, database, "053_")
	for _, q := range []string{
		`INSERT INTO skills(id,name,created_at) VALUES('sk1','a','now'),('sk2','b','now'),('sk3','c','now')`,
		`INSERT INTO versions(id,entity_type,entity_id,version_no,content_hash,source,created_at) VALUES
			('v1','skill','sk1',1,'h1','import','now'),('v2','skill','sk2',1,'h2','import','now'),('v3','skill','sk3',1,'h3','import','now')`,
		`INSERT INTO pointers(entity_type,entity_id,name,version_id,updated_at) VALUES
			('skill','sk1','canary','v1','2026-11-20T08:00:05Z'),
			('skill','sk3','canary','v3','2026-11-01T00:00:00Z')`,
		`INSERT INTO skill_proposals(id,skill_id,version_id,source,status,created_at) VALUES
			('p_run','sk1','v1','user','canary','2026-11-10T00:00:00.000000000Z'),
			('p_nopointer','sk2','v2','user','canary','2026-11-11T00:00:00.000000000Z'),
			('p_stale','sk3','v3','user','canary','2026-11-12T00:00:00.000000000Z'),
			('p_pending','sk1','v1','user','pending','2026-11-13T00:00:00.000000000Z')`,
	} {
		if _, err := database.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if err := Migrate(database); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]string{
		"p_run":       "2026-11-20T08:00:05.000000000Z",
		"p_nopointer": "2026-11-11T00:00:00.000000000Z",
		"p_stale":     "2026-11-12T00:00:00.000000000Z",
		"p_pending":   "",
	} {
		var got string
		if err := database.QueryRow(`SELECT canary_started_at FROM skill_proposals WHERE id=?`, id).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("%s: canary_started_at=%q want %q", id, got, want)
		}
	}
}
