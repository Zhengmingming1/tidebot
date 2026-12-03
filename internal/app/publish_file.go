package app

import (
	"errors"
	"os"
)

// publishNoReplace moves the finished temp file tmp to dst without ever
// replacing an existing dst (a backup / export path is chosen by the caller and
// may name a file that is not ours). It hard-links first, which fails atomically
// with os.ErrExist on every platform; filesystems without hard links (FAT /
// exFAT drives, some network shares) fall back to check-then-rename.
// On os.ErrExist tmp is left for the caller to remove.
func publishNoReplace(tmp, dst string) error {
	err := os.Link(tmp, dst)
	if err == nil {
		_ = os.Remove(tmp) // a leftover .part is swept by backup reconcile
		return nil
	}
	if errors.Is(err, os.ErrExist) {
		return os.ErrExist
	}
	if _, serr := os.Lstat(dst); serr == nil {
		return os.ErrExist
	} else if !errors.Is(serr, os.ErrNotExist) {
		return serr
	}
	return os.Rename(tmp, dst)
}

// outExists reports whether something (file, directory, link) is already at p.
func outExists(p string) (bool, error) {
	_, err := os.Lstat(p)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return false, err
}

// writeReplace writes b to dst via dst+".part" (fsync, rename), replacing dst.
func writeReplace(dst string, b []byte) error {
	tmp := dst + ".part"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, werr := f.Write(b)
	if werr == nil {
		werr = f.Sync()
	}
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Rename(tmp, dst)
	}
	if werr != nil {
		os.Remove(tmp)
	}
	return werr
}
