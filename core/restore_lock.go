package core

// ruxbase: leftovers of interrupted restores

import (
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
)

// restoreLockFilename is locked for the whole duration of a restore. The
// operating system releases the lock when the restore process ends.
const restoreLockFilename = ".restore.lock"

var errRestoreRunning = errors.New("another restore is running for this data directory")

// lockRestore locks the restore of dataDir and removes the extraction dirs of
// interrupted restores (they hold a database dump).
func lockRestore(dataDir string) (func(), error) {
	unlock, err := tryLockFile(filepath.Join(dataDir, restoreLockFilename))
	if err != nil {
		return nil, err
	}
	removeRestoreExtractDirs(dataDir)
	return unlock, nil
}

// removeStaleRestoreDirs removes the leftovers unless a restore is running.
func removeStaleRestoreDirs(dataDir string) {
	leftovers, err := filepath.Glob(filepath.Join(dataDir, restoreExtractDirPrefix+"*"))
	if err != nil || len(leftovers) == 0 {
		return // nothing to do (don't create the lock file)
	}
	unlock, err := lockRestore(dataDir)
	if err != nil {
		slog.Debug("The restore directories were not removed", slog.Any("error", err))
		return
	}
	unlock()
}

// removeRestoreExtractDirs must be called only with the restore lock held. The
// "restoreReplacedDirPrefix" dirs are kept, they may hold the only copy of files.
func removeRestoreExtractDirs(dataDir string) {
	entries, err := os.ReadDir(dataDir)
	if err != nil {
		slog.Warn("Failed to list the data directory", slog.Any("error", err))
		return
	}
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), restoreExtractDirPrefix) {
			continue
		}
		dir := filepath.Join(dataDir, entry.Name())
		if err := os.RemoveAll(dir); err != nil {
			slog.Warn("Failed to remove the directory of an interrupted restore",
				slog.String("dir", dir), slog.Any("error", err))
		}
	}
}
