package fileblob

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
)

// ruxbase: a written blob is synced to the disk before it is reported as stored,
// otherwise it could be empty or missing after a host crash.

// fsync is a test seam.
var fsync = (*os.File).Sync

// syncClose flushes the file content to the disk and closes the file.
func syncClose(f *os.File) error {
	return errors.Join(fsync(f), f.Close())
}

// SyncDir flushes the entries of the directory to the disk.
//
// It is a no-op on Windows and on filesystems that can't sync directories.
func SyncDir(dir string) error {
	if runtime.GOOS == "windows" {
		return nil
	}

	f, err := os.Open(dir)
	if err != nil {
		return err
	}

	err = fsync(f)
	if errors.Is(err, syscall.EINVAL) {
		err = nil
	}

	return errors.Join(err, f.Close())
}

// syncParents syncs the parent directories of path up to root (inclusive).
func syncParents(path string, root string) error {
	for dir := filepath.Dir(path); ; dir = filepath.Dir(dir) {
		if err := SyncDir(dir); err != nil {
			return err
		}

		if len(dir) <= len(root) {
			return nil
		}
	}
}
