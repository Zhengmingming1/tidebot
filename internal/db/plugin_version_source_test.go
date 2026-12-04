package db

import (
	"database/sql"
	"path/filepath"
	"testing"
)

// 054 gives each current plugin version its plugin's source; other versions stay unknown.
func TestPluginVersionSourceMigration(t *testing.T) {
	database, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "old.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	migrateBefore(t, database, "054_")
	for _, q := range []string{
		`INSERT INTO plugins(id,name,current_version_id,installed_at,source) VALUES('rss','RSS','v2','t','official'),('mine','Mine',NULL,'t','local')`,
		`INSERT INTO plugin_versions(id,plugin_id,version,content_hash,manifest_json,dir,created_at) VALUES('v1','rss','1','h1','{}','d','t'),('v2','rss','2','h2','{}','d','t'),('v3','mine','1','h3','{}','d','t')`,
	} {
		if _, err := database.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if err := Migrate(database); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]string{"v1": "", "v2": "official", "v3": ""} {
		var got string
		if err := database.QueryRow(`SELECT source FROM plugin_versions WHERE id=?`, id).Scan(&got); err != nil || got != want {
			t.Fatalf("%s source = %q (%v), want %q", id, got, err, want)
		}
	}
}
