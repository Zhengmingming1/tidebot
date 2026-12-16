package app

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"
)

func dataSizeWalks(a *App) int {
	a.dataSize.mu.Lock()
	defer a.dataSize.mu.Unlock()
	return a.dataSize.walks
}

func waitDataSizeIdle(t *testing.T, a *App) {
	t.Helper()
	waitFor(t, 5*time.Second, func() bool {
		a.dataSize.mu.Lock()
		defer a.dataSize.mu.Unlock()
		return a.dataSize.running == nil
	})
}

// The dashboard's data folder size walks once, is reused while fresh, served
// stale (with one background refresh) for a while, and never older than
// dataSizeMaxAge.
func TestDataDirBytesCache(t *testing.T) {
	a := newTestApp(t)
	clock := time.Now()
	var mu sync.Mutex
	a.dataSize.now = func() time.Time { mu.Lock(); defer mu.Unlock(); return clock }
	advance := func(d time.Duration) { mu.Lock(); clock = clock.Add(d); mu.Unlock() }
	add := func(name string, n int) {
		if err := os.WriteFile(filepath.Join(a.Cfg.DataDir, name), make([]byte, n), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()

	first := a.BuildDashboard(ctx).DiskBytes
	if first <= 0 || first != walkSize(a.Cfg.DataDir) || dataSizeWalks(a) != 1 {
		t.Fatalf("first %d walks %d", first, dataSizeWalks(a))
	}
	add("grow-1", 1000)
	advance(30 * time.Second)
	if got := a.BuildDashboard(ctx).DiskBytes; got != first || dataSizeWalks(a) != 1 {
		t.Fatalf("fresh: %d walks %d", got, dataSizeWalks(a))
	}
	// stale: answer at once with the old value, refresh in the background
	advance(time.Minute)
	if got := a.dataDirBytes(); got != first || dataSizeWalks(a) != 2 {
		t.Fatalf("stale: %d walks %d", got, dataSizeWalks(a))
	}
	waitDataSizeIdle(t, a)
	if got := a.dataDirBytes(); got != first+1000 || dataSizeWalks(a) != 2 {
		t.Fatalf("refreshed: %d want %d walks %d", got, first+1000, dataSizeWalks(a))
	}
	// too old: walk before answering
	add("grow-2", 500)
	advance(dataSizeMaxAge)
	if got := a.dataDirBytes(); got != first+1500 || dataSizeWalks(a) != 3 {
		t.Fatalf("old: %d walks %d", got, dataSizeWalks(a))
	}
	// cleanup / backups invalidate: the next call walks again
	add("grow-3", 7)
	if _, err := a.runCleanup(ctx, time.Now(), false); err != nil {
		t.Fatal(err)
	}
	if got := a.dataDirBytes(); got != walkSize(a.Cfg.DataDir) || dataSizeWalks(a) != 4 {
		t.Fatalf("after cleanup: %d walks %d", got, dataSizeWalks(a))
	}
	if _, err := a.ShrinkDatabase(ctx); err != nil {
		t.Fatal(err)
	}
	a.dataDirBytes()
	if dataSizeWalks(a) != 5 {
		t.Fatalf("after shrink walks %d", dataSizeWalks(a))
	}
}

// Concurrent callers share one walk (moby's "only one calculation at a time"),
// and a walk begun before invalidate doesn't count as fresh.
func TestDataDirBytesSingleWalk(t *testing.T) {
	a := newTestApp(t)
	release := make(chan struct{})
	var n int64 = 42
	var nmu sync.Mutex
	a.dataSize.walk = func(string) int64 { <-release; nmu.Lock(); defer nmu.Unlock(); return n }
	var wg sync.WaitGroup
	got := make([]int64, 16)
	for i := range got {
		wg.Add(1)
		go func(i int) { defer wg.Done(); got[i] = a.BuildDashboard(context.Background()).DiskBytes }(i)
	}
	time.Sleep(50 * time.Millisecond)
	close(release)
	wg.Wait()
	for _, g := range got {
		if g != 42 {
			t.Fatalf("got %v", got)
		}
	}
	if w := dataSizeWalks(a); w != 1 {
		t.Fatalf("16 concurrent calls walked %d times", w)
	}

	block := make(chan struct{})
	a.dataSize.walk = func(string) int64 { <-block; nmu.Lock(); defer nmu.Unlock(); return n }
	a.dataSize.invalidate()
	done := make(chan int64)
	go func() { done <- a.dataDirBytes() }() // starts walk #2 (blocked)
	waitFor(t, 5*time.Second, func() bool { return dataSizeWalks(a) == 2 })
	a.dataSize.invalidate() // e.g. a cleanup finished while walk #2 was counting
	nmu.Lock()
	n = 7
	nmu.Unlock()
	close(block)
	if v := <-done; v != 7 || dataSizeWalks(a) != 3 {
		t.Fatalf("walk begun before invalidate counted: %d walks %d", v, dataSizeWalks(a))
	}
}

// walkSize counts regular files only and doesn't follow symlinks out of the folder.
func TestWalkSize(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	os.MkdirAll(filepath.Join(root, "a", "b"), 0o755)
	os.WriteFile(filepath.Join(root, "x"), make([]byte, 10), 0o644)
	os.WriteFile(filepath.Join(root, "a", "b", "y"), make([]byte, 5), 0o644)
	os.WriteFile(filepath.Join(outside, "big"), make([]byte, 1<<20), 0o644)
	if runtime.GOOS != "windows" {
		if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
			t.Fatal(err)
		}
		os.Symlink(filepath.Join(outside, "big"), filepath.Join(root, "flink"))
	}
	if got := walkSize(root); got != 15 {
		t.Fatalf("walkSize %d want 15", got)
	}
	if walkSize(filepath.Join(root, "missing")) != 0 {
		t.Fatal("missing root")
	}
}
