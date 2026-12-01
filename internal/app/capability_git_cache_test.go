package app

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/capability"
	"github.com/Zhengmingming1/tidebot/internal/capability/managed"
	"github.com/Zhengmingming1/tidebot/internal/skillrepo"
	"github.com/Zhengmingming1/tidebot/internal/webui"
)

// fakeRepoCache writes a bare-repository-like folder of size bytes for url and
// dates it scanned ago.
func fakeRepoCache(t *testing.T, a *App, url string, size int, ago time.Duration) string {
	t.Helper()
	dir := filepath.Join(a.capabilityGitDir(), capKey(url))
	if err := os.MkdirAll(filepath.Join(dir, "objects", "pack"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "objects", "pack", "p.pack"), make([]byte, size), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "FETCH_HEAD"), []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-ago)
	for _, p := range []string{filepath.Join(dir, "FETCH_HEAD"), dir} {
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func gitCacheEntries(t *testing.T, a *App) []string {
	t.Helper()
	entries, err := os.ReadDir(a.capabilityGitDir())
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	out := []string{}
	for _, e := range entries {
		// Removal takes Scan's lock, whose files live outside the repositories.
		if e.Name() != ".locks" {
			out = append(out, e.Name())
		}
	}
	sort.Strings(out)
	return out
}

func insertGitProposal(t *testing.T, a *App, url, status string, expires time.Time) {
	t.Helper()
	payload := `{"source":{"kind":"git","url":"` + url + `"}}`
	if _, err := a.DB.Exec(`INSERT INTO capability_proposals(id,session_id,run_id,kind,payload_json,status,created_at,expires_at,base_version_id) VALUES(?,?,'','install',?,?,?,?,'')`,
		"capprop_"+capKey(url+status), "s", payload, status, capability.Now(), capability.Stamp(expires)); err != nil {
		t.Fatal(err)
	}
}

func TestCapabilityGitCachePruneKeepsOnlyWhatIsInUse(t *testing.T) {
	a := newTestApp(t)
	ctx := context.Background()
	const (
		pending  = "https://github.com/o/pending"
		applying = "https://github.com/o/applying"
		expired  = "https://github.com/o/expired"
		decided  = "https://github.com/o/decided"
		recent   = "https://github.com/o/recent"
		orphan   = "https://github.com/o/orphan"
	)
	for _, u := range []string{pending, applying, expired, decided, orphan} {
		fakeRepoCache(t, a, u, 64<<10, time.Hour)
	}
	fakeRepoCache(t, a, recent, 64<<10, time.Minute)
	insertGitProposal(t, a, pending, "pending", time.Now().Add(time.Hour))
	insertGitProposal(t, a, applying, "applying", time.Now().Add(-time.Hour))
	insertGitProposal(t, a, expired, "pending", time.Now().Add(-time.Minute))
	insertGitProposal(t, a, decided, "applied", time.Now().Add(time.Hour))
	// Lock files and anything not named like a cache key stay.
	lockFile := filepath.Join(a.capabilityGitDir(), ".locks", "x.lock")
	if err := os.MkdirAll(filepath.Dir(lockFile), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(lockFile, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(a.capabilityGitDir(), "notes"), 0700); err != nil {
		t.Fatal(err)
	}

	removed, freed, err := a.pruneCapabilityGitCache(ctx, time.Now(), capabilityGitGrace)
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(removed)
	want := []string{"cache/capability-git/" + capKey(decided), "cache/capability-git/" + capKey(expired), "cache/capability-git/" + capKey(orphan)}
	sort.Strings(want)
	if strings.Join(removed, ",") != strings.Join(want, ",") || freed < 3*(64<<10) {
		t.Fatalf("removed %v freed %d, want %v", removed, freed, want)
	}
	left := gitCacheEntries(t, a)
	wantLeft := []string{capKey(applying), capKey(pending), capKey(recent), "notes"}
	sort.Strings(wantLeft)
	if strings.Join(left, ",") != strings.Join(wantLeft, ",") {
		t.Fatalf("left %v, want %v", left, wantLeft)
	}

	if _, err = os.Stat(lockFile); err != nil {
		t.Fatalf("lock file removed: %v", err)
	}
	// A just-decided repository skips the grace; one still pending never goes.
	if _, _, err = a.pruneCapabilityGitCache(ctx, time.Now(), capabilityGitGrace, recent, pending); err != nil {
		t.Fatal(err)
	}
	left = gitCacheEntries(t, a)
	wantLeft = []string{capKey(applying), capKey(pending), "notes"}
	sort.Strings(wantLeft)
	if strings.Join(left, ",") != strings.Join(wantLeft, ",") {
		t.Fatalf("after decided prune left %v, want %v", left, wantLeft)
	}
}

func TestCapabilityGitCacheKeptWhilePendingAndPrunedAfterConfirm(t *testing.T) {
	a, _, sid := capFixture(t)
	ctx := context.Background()
	v, err := a.CapabilityRequest(ctx, "propose", webui.CapabilityRequest{Source: "pdf", SessionID: sid})
	if err != nil {
		t.Fatal(err)
	}
	p := v.(capabilityProposalView)
	if p.Lock.Source.Kind != "git" || p.Lock.Source.URL == "" {
		t.Fatalf("source %+v", p.Lock.Source)
	}
	// The scan just wrote the repository (inside the grace).
	fakeRepoCache(t, a, p.Lock.Source.URL, 32<<10, time.Second)
	other := fakeRepoCache(t, a, "https://github.com/o/other", 32<<10, time.Hour)
	if _, _, err = a.pruneCapabilityGitCache(ctx, time.Now(), 0); err != nil {
		t.Fatal(err)
	}
	if got := gitCacheEntries(t, a); len(got) != 1 || got[0] != capKey(p.Lock.Source.URL) {
		t.Fatalf("pending repository must stay, others go: %v", got)
	}
	if _, err = os.Stat(other); !os.IsNotExist(err) {
		t.Fatalf("other repository kept: %v", err)
	}
	if _, err = a.CapabilityRequest(ctx, "confirm", webui.CapabilityRequest{ProposalID: p.ID, SessionID: sid}); err != nil {
		t.Fatal(err)
	}
	if got := gitCacheEntries(t, a); len(got) != 0 {
		t.Fatalf("installed repository should be pruned at once: %v", got)
	}
}

func TestStorageGCAndStartupReclaimCapabilityGit(t *testing.T) {
	a := newTestApp(t)
	ctx := context.Background()
	fakeRepoCache(t, a, "https://github.com/o/a", 100<<10, time.Hour)
	fakeRepoCache(t, a, "https://github.com/o/busy", 10<<10, time.Minute)
	v, err := a.CapabilityRequest(ctx, "storage_gc", webui.CapabilityRequest{Reviewed: true})
	if err != nil {
		t.Fatal(err)
	}
	report := v.(managed.GCReport)
	found := false
	for _, f := range report.CacheFiles {
		found = found || f == "cache/capability-git/"+capKey("https://github.com/o/a")
	}
	if !found || report.FreedBytes < 100<<10 {
		t.Fatalf("report %+v", report)
	}
	if got := gitCacheEntries(t, a); len(got) != 1 || got[0] != capKey("https://github.com/o/busy") {
		t.Fatalf("left %v", got)
	}
	fakeRepoCache(t, a, "https://github.com/o/busy", 10<<10, time.Hour)
	a.recoverCapabilityProposals(ctx)
	if got := gitCacheEntries(t, a); len(got) != 0 {
		t.Fatalf("startup left %v", got)
	}
}

// limitGit fails the first scan with cache_limit and then succeeds; reads fail
// with snapshot_missing until a scan pins the commit again.
type limitGit struct {
	commit      string
	failScans   int
	scans       []string
	pinned      bool
	readMissing bool
}

func (g *limitGit) Scan(_ context.Context, _, _, ref, _ string) (skillrepo.Snapshot, error) {
	g.scans = append(g.scans, ref)
	if g.failScans > 0 {
		g.failScans--
		return skillrepo.Snapshot{}, &skillrepo.Error{Code: "cache_limit", Message: "repository cache exceeds 256 MiB"}
	}
	g.pinned = true
	return skillrepo.Snapshot{Commit: g.commit}, nil
}
func (g *limitGit) ReadSkill(context.Context, string, string, string) (map[string][]byte, error) {
	if g.readMissing && !g.pinned {
		return nil, &skillrepo.Error{Code: "snapshot_missing", Message: "snapshot unavailable; refresh the repository"}
	}
	return map[string][]byte{"SKILL.md": []byte("---\nname: x\n---\n")}, nil
}

func TestScanCapabilityGitClearsOversizedCacheAndRetries(t *testing.T) {
	a := newTestApp(t)
	ctx := context.Background()
	u := "https://github.com/o/huge"
	dir := fakeRepoCache(t, a, u, 8<<10, time.Minute)
	g := &limitGit{commit: strings.Repeat("b", 40), failScans: 1}
	a.capState.git = g
	snap, err := a.scanCapabilityGit(ctx, u, "main", ".")
	if err != nil || snap.Commit != g.commit || len(g.scans) != 2 {
		t.Fatalf("snap %+v err %v scans %v", snap, err, g.scans)
	}
	if _, err = os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("oversized cache kept: %v", err)
	}
	// Still over the limit after clearing: the error is reported, no loop.
	g.failScans, g.scans = 2, nil
	if _, err = a.scanCapabilityGit(ctx, u, "main", "."); skillrepoCode(err) != "cache_limit" || len(g.scans) != 2 {
		t.Fatalf("err %v scans %v", err, g.scans)
	}
}

func TestReadCapabilitySnapshotRefetchesPrunedCommit(t *testing.T) {
	a := newTestApp(t)
	ctx := context.Background()
	commit := strings.Repeat("c", 40)
	g := &limitGit{commit: commit, readMissing: true}
	a.capState.git = g
	src := capability.Source{Kind: "git", URL: "https://github.com/o/r", Commit: commit, Adapter: "skill-dir"}
	files, err := a.readCapabilitySnapshot(ctx, src)
	if err != nil || files["SKILL.md"] == nil || len(g.scans) != 1 || g.scans[0] != commit {
		t.Fatalf("files %v err %v scans %v", files, err, g.scans)
	}
	// The remote resolving to another commit is a changed source, not a silent swap.
	g2 := &limitGit{commit: strings.Repeat("d", 40), readMissing: true}
	a.capState.git = g2
	if _, err = a.readCapabilitySnapshot(ctx, src); err == nil || !strings.Contains(err.Error(), "changed") {
		t.Fatalf("err %v", err)
	}
}
