package webui

import (
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/Zhengmingming1/tidebot/internal/skillrepo"
)

// A refresh keeps only the new commit and the commits of open previews.
func TestRepositoryRefreshPrunesToNewCommitAndOpenPreviews(t *testing.T) {
	c, f, repo := repositoryWebFixture(t)
	old := f.snapshot.Commit
	if len(f.prunes) != 1 || !reflect.DeepEqual(f.prunes[0], []string{old}) {
		t.Fatalf("first refresh keep: %v", f.prunes)
	}
	p := repositoryPreview(t, c, repo, old)
	next := strings.Repeat("b", 40)
	f.snapshot.Commit = next
	f.files[next] = f.files[old]
	if code, out := c.json("POST", "/api/skill-repositories/"+repo+"/refresh", nil); code != 200 {
		t.Fatalf("refresh %d %v", code, out)
	}
	keep := append([]string{}, f.prunes[len(f.prunes)-1]...)
	sort.Strings(keep)
	if !reflect.DeepEqual(keep, []string{old, next}) {
		t.Fatalf("open preview's commit not kept: %v", keep)
	}
	// The preview opened before the refresh still installs from its commit.
	repositoryInstall(t, c, repo, p)
	third := strings.Repeat("c", 40)
	f.snapshot.Commit = third
	if code, _ := c.json("POST", "/api/skill-repositories/"+repo+"/refresh", nil); code != 200 {
		t.Fatal(code)
	}
	if keep = f.prunes[len(f.prunes)-1]; !reflect.DeepEqual(keep, []string{third}) {
		t.Fatalf("installed preview still pinned: %v", keep)
	}
}

// A cache left oversized by older versions recovers on the next refresh.
func TestRepositoryRefreshRecoversFromCacheLimit(t *testing.T) {
	c, f, repo := repositoryWebFixture(t)
	limit := &skillrepo.Error{Code: "cache_limit", Message: "repository cache exceeds 256 MiB"}
	f.scans, f.prunes = 0, nil
	f.scanErrs = []error{limit, nil}
	if code, out := c.json("POST", "/api/skill-repositories/"+repo+"/refresh", nil); code != 200 {
		t.Fatalf("prune then rescan: %d %v", code, out)
	}
	if f.scans != 2 || f.removed != 0 || len(f.prunes) != 2 {
		t.Fatalf("scans %d removed %d prunes %v", f.scans, f.removed, f.prunes)
	}
	p := repositoryPreview(t, c, repo, f.snapshot.Commit)
	f.scans = 0
	f.scanErrs = []error{limit, limit, nil}
	if code, out := c.json("POST", "/api/skill-repositories/"+repo+"/refresh", nil); code != 200 {
		t.Fatalf("clear then rescan: %d %v", code, out)
	}
	if f.scans != 3 || f.removed != 1 {
		t.Fatalf("scans %d removed %d", f.scans, f.removed)
	}
	// Previews pointing into the cleared cache are gone rather than failing later.
	code, _ := c.json("POST", "/api/skill-repositories/"+repo+"/install", map[string]any{"stage_id": p["stage_id"], "name": p["name"], "expected_current_version_id": p["expected_current_version_id"]})
	if code != 409 {
		t.Fatal("stale preview after clear", code)
	}
	f.scans = 0
	f.scanErrs = []error{limit, limit, limit}
	if code, out := c.json("POST", "/api/skill-repositories/"+repo+"/refresh", nil); code != 400 || out["code"] != "repo_cache_limit" || f.scans != 3 {
		t.Fatalf("still oversized: %d %v scans %d", code, out, f.scans)
	}
}
