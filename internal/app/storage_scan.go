package app

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/runner"
)

// One listing of the per-run and per-session trees for Settings › Data.
//
// StorageUsage used to measure everything twice: once for the usage bar and
// again in planRetention for the "Clean up now" preview (every run log, every
// artifact folder, every Claude Code transcript and its sidecar folder, the
// orphan session folders), and it opened every gzipped log on each open to
// read its original size. Now the bar and the preview share one scan, and a
// packed log's original size is reused while its size and mtime are unchanged
// (a .log.gz is written once and never appended to).
//
// Idea from restic/restic internal/archiver/archiver.go (fileChanged: a file
// whose size and mtime match the parent snapshot's node is not read again).
// Only the idea; code written here.

type storageScan struct {
	runs        []runFile // runFiles()
	transcripts []runFile // chatTranscriptFiles()
	sessions    []*sessionEntry
	sessionsOK  bool // chat-sessions could be listed
}

// sessionEntry is one entry of <data>/chat-sessions. Folder sizes are measured
// lazily (measure) so ApplyRetention, which only needs orphans and idle work/
// folders, does not walk every live session.
type sessionEntry struct {
	name string
	dir  bool
	file int64 // regular file at the top level: its size; -1 otherwise

	measured bool
	size     int64     // whole folder
	mod      time.Time // newest regular file in it
	work     bool      // <name>/work is a real directory
	workSize int64
	workMod  time.Time
}

func (a *App) scanStorage() *storageScan {
	s := &storageScan{runs: a.runFiles(), transcripts: a.chatTranscriptFiles()}
	s.sessions, s.sessionsOK = a.listSessionEntries()
	return s
}

func (a *App) listSessionEntries() ([]*sessionEntry, bool) {
	root := a.chatSessionsDir()
	ents, err := os.ReadDir(root)
	if err != nil {
		return nil, false
	}
	out := make([]*sessionEntry, 0, len(ents))
	for _, e := range ents {
		se := &sessionEntry{name: e.Name(), dir: e.IsDir(), file: -1}
		if !se.dir {
			if fi, err := e.Info(); err == nil && fi.Mode().IsRegular() {
				se.file = fi.Size()
			}
		}
		out = append(out, se)
	}
	return out, true
}

// measure walks the folder once, totalling the whole folder and its work/
// subtree (same rules as dirSize: regular files, symlinks not followed).
func (se *sessionEntry) measure(root string) {
	if se.measured || !se.dir {
		return
	}
	se.measured = true
	dir := filepath.Join(root, se.name)
	work := filepath.Join(dir, "work")
	workPrefix := work + string(filepath.Separator)
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if p == work {
			se.work = d.IsDir()
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return nil
		}
		se.size += fi.Size()
		if fi.ModTime().After(se.mod) {
			se.mod = fi.ModTime()
		}
		if strings.HasPrefix(p, workPrefix) {
			se.workSize += fi.Size()
			if fi.ModTime().After(se.workMod) {
				se.workMod = fi.ModTime()
			}
		}
		return nil
	})
}

// gzRawCache remembers the original size of packed run logs, keyed by path and
// checked against size and mtime. Each StorageUsage keeps only the logs it saw.
type gzRawCache struct {
	mu    sync.Mutex
	m     map[string]gzRawEntry
	reads int // tests: files opened
}

type gzRawEntry struct {
	size int64
	mod  time.Time
	raw  int64
	ok   bool
}

// rawSizes returns path → original size for the packed logs in files.
func (c *gzRawCache) rawSizes(files []runFile) map[string]int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	next := make(map[string]gzRawEntry, len(c.m))
	out := map[string]int64{}
	for _, f := range files {
		if !f.packed {
			continue
		}
		e, hit := c.m[f.path]
		if !hit || e.size != f.size || !e.mod.Equal(f.mod) {
			c.reads++
			e = gzRawEntry{size: f.size, mod: f.mod}
			e.raw, e.ok = runner.GzipRawSize(f.path)
		}
		next[f.path] = e
		if e.ok {
			out[f.path] = e.raw
		}
	}
	c.m = next
	return out
}
