package app

import (
	"io/fs"
	"path/filepath"
	"sync"
	"time"
)

// Size of the data folder for the Plugins page's health card (rpc "dashboard")
// and /metrics (tidebot_disk_bytes). Both used to walk the whole folder on every
// call: run logs, sessions, managed tool environments and snapshots easily reach
// 100k+ files, so each page open or Prometheus scrape cost a full tree walk and
// concurrent callers walked it in parallel.
//
// Idea from moby/moby daemon/disk_usage.go (containerDiskUsage / imageDiskUsage):
// "only one calculation is performed at the same time", concurrent callers share
// it. On top of that the result is reused for a short while, and a recent-but-not-
// fresh value is served at once while one background walk refreshes it, so a
// scraper never waits; a value older than dataSizeMaxAge is never shown.

const (
	dataSizeFresh  = time.Minute      // reuse without walking
	dataSizeMaxAge = 10 * time.Minute // older than this: walk before answering
)

type dataSizeCache struct {
	mu      sync.Mutex
	bytes   int64
	at      time.Time          // when the last walk finished; zero = never / invalidated
	running chan struct{}      // closed when the walk in progress finishes
	gen     int                // bumped by invalidate; a walk begun before it doesn't count
	walks   int                // tests: how many walks ran
	now     func() time.Time   // tests
	walk    func(string) int64 // tests; nil = walkSize
}

// dataDirBytes is the total size of regular files under the data folder.
func (a *App) dataDirBytes() int64 {
	c := &a.dataSize
	c.mu.Lock()
	defer c.mu.Unlock()
	for {
		now := time.Now()
		if c.now != nil {
			now = c.now()
		}
		age := now.Sub(c.at)
		if !c.at.IsZero() && age < dataSizeMaxAge {
			if age >= dataSizeFresh && c.running == nil {
				c.startWalk(a.Cfg.DataDir) // serve this one, refresh for the next
			}
			return c.bytes
		}
		wait := c.running
		if wait == nil {
			wait = c.startWalk(a.Cfg.DataDir)
		}
		c.mu.Unlock()
		<-wait
		c.mu.Lock()
	}
}

// startWalk begins the one walk; the caller holds c.mu.
func (c *dataSizeCache) startWalk(root string) chan struct{} {
	done := make(chan struct{})
	c.running = done
	c.walks++
	gen := c.gen
	walk := c.walk
	if walk == nil {
		walk = walkSize
	}
	go func() {
		n := walk(root)
		c.mu.Lock()
		if gen == c.gen {
			c.bytes = n
			c.at = time.Now()
			if c.now != nil {
				c.at = c.now()
			}
		}
		c.running = nil
		c.mu.Unlock()
		close(done)
	}()
	return done
}

// invalidate makes the next call walk again (after cleanup frees space).
func (c *dataSizeCache) invalidate() {
	c.mu.Lock()
	c.at = time.Time{}
	c.gen++
	c.mu.Unlock()
}

// walkSize sums regular files without following symlinks. WalkDir only stats
// files (directories come from the listing), unlike filepath.Walk.
func walkSize(root string) int64 {
	var n int64
	_ = filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return nil
		}
		if fi, err := d.Info(); err == nil {
			n += fi.Size()
		}
		return nil
	})
	return n
}
