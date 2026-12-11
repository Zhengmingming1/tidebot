package app

import (
	"os"
	"path/filepath"
)

// scratchRoot holds short-lived working folders (backup snapshots, dry-run
// copies, plugin upload extraction). They used to go to the system temp dir,
// where a crash or forced quit left them behind and nothing removed them later
// (Windows does not clear %TEMP% by itself). Here they belong to this data dir,
// whose core is single-instance, so startup can drop whatever is left.
func (a *App) scratchRoot() string { return filepath.Join(a.Cfg.DataDir, "scratch") }

// mkdirScratch creates a temporary folder under scratchRoot. If the data dir
// cannot hold it, it falls back to the system temp dir so the operation still runs.
func (a *App) mkdirScratch(pattern string) (string, error) {
	root := a.scratchRoot()
	if err := os.MkdirAll(root, 0o700); err == nil {
		if dir, err := os.MkdirTemp(root, pattern); err == nil {
			return dir, nil
		}
	}
	return os.MkdirTemp("", pattern)
}

// purgeScratch removes scratch folders a crashed or quit core left behind.
// Called at startup, before any backup, dry run or upload can start.
func (a *App) purgeScratch() {
	_ = os.RemoveAll(a.scratchRoot())
}
