package skillrepo

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// PruneSnapshots drops the snapshot refs of commits not listed in keep and
// lets Git delete the objects only they reached. Every Scan pins its commit
// so an open preview survives a refresh; without pruning each refresh of a
// changed repository kept another tree forever until the cache reached
// MaxCacheBytes and every later scan failed with cache_limit. It returns the
// bytes freed; nothing is run when no ref needs to go.
func (c *Client) PruneSnapshots(ctx context.Context, id string, keep []string) (int64, error) {
	ctx, cancel := context.WithTimeout(ctx, OperationTimeout)
	defer cancel()
	dir, err := c.directory(id)
	if err != nil {
		return 0, err
	}
	unlock, err := acquire(ctx, dir)
	if err != nil {
		return 0, err
	}
	defer unlock()
	if _, err = os.Stat(dir); os.IsNotExist(err) {
		return 0, nil
	} else if err != nil {
		return 0, err
	}
	wanted := map[string]bool{}
	for _, commit := range keep {
		wanted[commit] = true
	}
	b, err := c.run(ctx, dir, "", 1<<20, nil, "for-each-ref", "--format=%(refname)", snapshotRefs)
	if err != nil {
		return 0, err
	}
	var stale []string
	for _, ref := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		commit := strings.TrimPrefix(ref, snapshotRefs)
		if ref == "" || commit == ref || !objectID.MatchString(commit) || wanted[commit] {
			continue
		}
		stale = append(stale, ref)
	}
	if len(stale) == 0 {
		return 0, nil
	}
	before, _ := dirSize(dir)
	var input strings.Builder
	for _, ref := range stale {
		input.WriteString("delete " + ref + "\n")
	}
	if _, err = c.run(ctx, dir, "", 4096, []byte(input.String()), "update-ref", "--stdin"); err != nil {
		return 0, err
	}
	// gc also trims .git/shallow entries of the dropped commits. FETCH_HEAD
	// is not a ref, so it cannot keep a pruned commit alive.
	if _, err = c.run(ctx, dir, "", 4096, nil, "gc", "--prune=now", "--quiet"); err != nil {
		return 0, err
	}
	after, _ := dirSize(dir)
	if before > after {
		return before - after, nil
	}
	return 0, nil
}

const snapshotRefs = "refs/tidebot/snapshots/"

// dirSize measures a cache directory without cacheSize's limit check, so
// the size of an oversized repository can still be reported.
func dirSize(dir string) (int64, error) {
	var size int64
	err := filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			if info, e := d.Info(); e == nil {
				size += info.Size()
			}
		}
		return nil
	})
	return size, err
}
