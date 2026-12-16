package app

import (
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"testing"
	"time"
)

func planKey(plan retentionPlan) []string {
	var out []string
	for _, f := range plan.del {
		out = append(out, fmt.Sprintf("%s|%s|%d|%d", f.kind, f.path, f.mod.UnixNano(), f.size))
	}
	sort.Strings(out)
	return out
}

// Settings › Data measures once: the usage bar and the cleanup preview share
// one scan, and the shared plan is identical to a fresh one (what "Clean up
// now" and the automatic cleanup use).
func TestStorageUsageSharedScanMatchesFresh(t *testing.T) {
	a := newTestApp(t)
	ctx := context.Background()
	storageScanFixture(t, a, 120, 40, 70)
	policy := RetentionPolicy{LogDays: 30, ArtifactDays: 20, MaxTotalBytes: 40 << 10}
	if err := a.saveJSONSetting(ctx, setRetention, policy); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	v, err := a.StorageUsage(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	fresh, err := a.planRetention(ctx, policy, now)
	if err != nil {
		t.Fatal(err)
	}
	if v.Preview.Files != len(fresh.del) || v.Preview.Bytes != fresh.FreeBytes || len(fresh.del) == 0 {
		t.Fatalf("preview %+v, fresh plan %d files %d bytes", v.Preview, len(fresh.del), fresh.FreeBytes)
	}
	kinds := map[string]int{}
	for _, f := range fresh.del {
		kinds[f.kind]++
	}
	for _, k := range []string{"log", "artifact", "session", "session-work"} {
		if kinds[k] == 0 {
			t.Fatalf("fixture should plan some %s deletions: %v", k, kinds)
		}
	}
	// The measured scan gives the same plan as the unmeasured one.
	scan := a.scanStorage()
	_ = a.sessionUsage(scan)
	shared, err := a.planRetentionScan(ctx, policy, now, scan)
	if err != nil {
		t.Fatal(err)
	}
	if a, b := planKey(shared), planKey(fresh); len(a) != len(b) || shared.FreeBytes != fresh.FreeBytes || shared.TotalBytes != fresh.TotalBytes {
		t.Fatalf("shared plan %d/%d/%d, fresh %d/%d/%d", len(a), shared.FreeBytes, shared.TotalBytes, len(b), fresh.FreeBytes, fresh.TotalBytes)
	} else {
		for i := range a {
			if a[i] != b[i] {
				t.Fatalf("plan differs at %d: %s vs %s", i, a[i], b[i])
			}
		}
	}
	// Session bar total still equals per-folder dirSize + transcripts.
	var want int64
	ents, _ := os.ReadDir(a.chatSessionsDir())
	for _, e := range ents {
		n, _ := dirSize(filepath.Join(a.chatSessionsDir(), e.Name()))
		want += n
	}
	for _, f := range a.chatTranscriptFiles() {
		want += f.size
	}
	if v.Parts["sessions"].Bytes != want {
		t.Fatalf("sessions bytes %d, want %d", v.Parts["sessions"].Bytes, want)
	}
}

// One walk of a session folder yields the folder and work/ totals dirSize
// would give, without following symlinks; a symlinked work/ is not a folder.
func TestSessionEntryMeasure(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "big"), make([]byte, 1<<20), 0o600); err != nil {
		t.Fatal(err)
	}
	w := func(p string, n int) {
		_ = os.MkdirAll(filepath.Dir(p), 0o700)
		if err := os.WriteFile(p, make([]byte, n), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	w(filepath.Join(root, "s1", "work", "a", "f"), 300)
	w(filepath.Join(root, "s1", "work", "g"), 200)
	w(filepath.Join(root, "s1", "workshop", "h"), 50) // not under work/
	w(filepath.Join(root, "s1", "draft", "d.md"), 100)
	if err := os.Symlink(outside, filepath.Join(root, "s1", "work", "link")); err != nil {
		t.Skip("symlinks unavailable:", err)
	}
	w(filepath.Join(root, "s2", "draft", "d.md"), 10)
	if err := os.Symlink(outside, filepath.Join(root, "s2", "work")); err != nil {
		t.Fatal(err)
	}
	s1 := &sessionEntry{name: "s1", dir: true}
	s1.measure(root)
	total, _ := dirSize(filepath.Join(root, "s1"))
	work, workMod := dirSize(filepath.Join(root, "s1", "work"))
	if s1.size != 650 || s1.size != total || !s1.work || s1.workSize != 500 || s1.workSize != work || !s1.workMod.Equal(workMod) {
		t.Fatalf("s1 %+v (dirSize total %d work %d)", s1, total, work)
	}
	s2 := &sessionEntry{name: "s2", dir: true}
	s2.measure(root)
	if s2.size != 10 || s2.work || s2.workSize != 0 {
		t.Fatalf("s2 %+v", s2)
	}
	s1.size = -1
	s1.measure(root) // measured once
	if s1.size != -1 {
		t.Fatal("measure walked twice")
	}
}

// A packed log's original size is read once and reused while its size and
// mtime stay the same; changed logs are read again and removed ones forgotten.
func TestStorageUsageReusesPackedLogSizes(t *testing.T) {
	a := newTestApp(t)
	ctx := context.Background()
	runs := filepath.Join(a.Cfg.DataDir, "runs")
	_ = os.MkdirAll(runs, 0o700)
	gz := func(name, body string) {
		var b bytes.Buffer
		zw := gzip.NewWriter(&b)
		_, _ = zw.Write([]byte(body))
		_ = zw.Close()
		if err := os.WriteFile(filepath.Join(runs, name), b.Bytes(), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	gz("r1.log.gz", "hello hello hello")
	gz("r2.log.gz", "0123456789")
	if err := os.WriteFile(filepath.Join(runs, "r3.log"), []byte("plain"), 0o600); err != nil {
		t.Fatal(err)
	}
	usage := func() UsagePart {
		t.Helper()
		v, err := a.StorageUsage(ctx, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		return v.Parts["logs"]
	}
	lp := usage()
	if lp.Count != 3 || lp.Packed != 2 || lp.PackedRaw != 27 || a.gzRaw.reads != 2 {
		t.Fatalf("first %+v reads %d", lp, a.gzRaw.reads)
	}
	if lp2 := usage(); lp2 != lp || a.gzRaw.reads != 2 {
		t.Fatalf("second %+v reads %d (want no new reads)", lp2, a.gzRaw.reads)
	}
	gz("r2.log.gz", "a much longer log body than before, so size changes")
	_ = os.Remove(filepath.Join(runs, "r1.log.gz"))
	lp = usage()
	if lp.Packed != 1 || lp.PackedRaw != int64(len("a much longer log body than before, so size changes")) || a.gzRaw.reads != 3 || len(a.gzRaw.m) != 1 {
		t.Fatalf("after change %+v reads %d cached %d", lp, a.gzRaw.reads, len(a.gzRaw.m))
	}
}
