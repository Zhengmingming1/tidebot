package skillrepo

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

func randomFixture(t *testing.T, repo string, n int) {
	t.Helper()
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	fixtureFile(t, repo, "skills/a/data.txt", hex.EncodeToString(b))
}

func snapshotRefCount(t *testing.T, c *Client, id string) int {
	t.Helper()
	b, err := c.run(context.Background(), filepath.Join(c.CacheDir, id), "", 1<<20, nil, "for-each-ref", "--format=%(refname)", snapshotRefs)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, ch := range b {
		if ch == '\n' {
			n++
		}
	}
	return n
}

// Refreshing a changing repository no longer grows the cache without bound:
// only the kept commits stay readable and the size stays near one snapshot.
func TestPruneSnapshotsBoundsRefreshGrowth(t *testing.T) {
	repo, c := fixture(t)
	ctx := context.Background()
	fixtureFile(t, repo, "skills/a/SKILL.md", "---\nname: a\n---\n")
	randomFixture(t, repo, 1<<20) // 2 MB of hex
	commitFixture(t, repo)
	first, err := c.Scan(ctx, "repo1", "https://fixture.invalid/skills.git", "main", "")
	if err != nil {
		t.Fatal(err)
	}
	one, _ := dirSize(filepath.Join(c.CacheDir, "repo1"))
	var last Snapshot
	var peak int64
	for i := 0; i < 9; i++ {
		randomFixture(t, repo, 1<<20)
		commitFixture(t, repo)
		if last, err = c.Scan(ctx, "repo1", "https://fixture.invalid/skills.git", "main", ""); err != nil {
			t.Fatal(err)
		}
		// first stands for a preview opened before all of these refreshes.
		if _, err = c.PruneSnapshots(ctx, "repo1", []string{first.Commit, last.Commit}); err != nil {
			t.Fatal(err)
		}
		size, _ := dirSize(filepath.Join(c.CacheDir, "repo1"))
		if size > peak {
			peak = size
		}
	}
	if peak > 3*one {
		t.Fatalf("cache grew to %d bytes; one snapshot is %d", peak, one)
	}
	if n := snapshotRefCount(t, c, "repo1"); n != 2 {
		t.Fatalf("snapshot refs: %d", n)
	}
	for _, commit := range []string{first.Commit, last.Commit} {
		if _, err = c.ReadSkill(ctx, "repo1", commit, "skills/a"); err != nil {
			t.Fatalf("kept snapshot %s: %v", commit, err)
		}
	}
	freed, err := c.PruneSnapshots(ctx, "repo1", []string{last.Commit})
	if err != nil || freed <= 0 {
		t.Fatalf("dropping the preview freed %d: %v", freed, err)
	}
	if _, err = c.ReadSkill(ctx, "repo1", first.Commit, "skills/a"); err == nil || err.(*Error).Code != "snapshot_missing" {
		t.Fatalf("pruned snapshot still readable: %v", err)
	}
	// The kept commit's files survive gc, and a later scan works as before.
	files, err := c.ReadSkill(ctx, "repo1", last.Commit, "skills/a")
	if err != nil || len(files["data.txt"]) != 2<<20 {
		t.Fatalf("kept files after gc: %d %v", len(files["data.txt"]), err)
	}
	if _, err = c.Scan(ctx, "repo1", "https://fixture.invalid/skills.git", "main", ""); err != nil {
		t.Fatal(err)
	}
	// Nothing to drop: no Git process, nothing freed.
	if freed, err = c.PruneSnapshots(ctx, "repo1", []string{last.Commit}); err != nil || freed != 0 {
		t.Fatalf("no-op prune freed %d: %v", freed, err)
	}
}

func TestPruneSnapshotsMissingOrInvalidRepository(t *testing.T) {
	c := New(t.TempDir())
	if freed, err := c.PruneSnapshots(context.Background(), "never-scanned", nil); err != nil || freed != 0 {
		t.Fatalf("missing cache: %d %v", freed, err)
	}
	if _, err := c.PruneSnapshots(context.Background(), "../x", nil); err == nil {
		t.Fatal("accepted unsafe id")
	}
	if _, err := os.Stat(filepath.Join(c.CacheDir, "never-scanned")); !os.IsNotExist(err) {
		t.Fatal("prune created a cache directory")
	}
}
