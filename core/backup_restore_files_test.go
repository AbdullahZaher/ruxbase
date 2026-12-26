package core_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
)

// restoreTarget backs up an app with one file record and restores it once
// into a new database and data dir.
func restoreTarget(t *testing.T) (zipPath, dbURL, dataDir, file string) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("the file permissions don't apply to root")
	}

	app := newIntegrityApp(t)
	_, file = newFileRecord(t, app)
	if err := app.CreateBackup("test.zip"); err != nil {
		t.Fatal(err)
	}
	zipPath = filepath.Join(app.DataDir(), core.LocalBackupsDirName, "test.zip")

	db, err := tests.NewTestDatabase()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tests.DropTestDatabase(db.Name) })

	dataDir = t.TempDir()
	if err := core.RestoreBackupArchive(context.Background(), zipPath, db.URL, "", dataDir); err != nil {
		t.Fatal(err)
	}

	return zipPath, db.URL, dataDir, filepath.FromSlash(file)
}

// lock makes the dir read-only until the returned func or the test cleanup.
func lock(t *testing.T, dir string) func() {
	t.Helper()
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	unlock := func() { _ = os.Chmod(dir, 0o700) }
	t.Cleanup(unlock)
	return unlock
}

func assertContent(t *testing.T, path, content string) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Error(err)
	} else if string(raw) != content {
		t.Errorf("%s: expected %q, got %q", path, content, raw)
	}
}

func assertNoRestoreDirs(t *testing.T, dataDir string) {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(dataDir, ".ruxbase_*"))
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 0 {
		t.Errorf("unexpected restore dirs: %v", matches)
	}
}

func TestRestoreKeepsOldFilesWhenTheSwapFails(t *testing.T) {
	zipPath, dbURL, dataDir, file := restoreTarget(t)

	// newer local files that the restore is about to replace
	ignore := filepath.Join(dataDir, ".gitignore")
	if err := os.WriteFile(ignore, []byte("newer"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, file), []byte("newer"), 0o600); err != nil {
		t.Fatal(err)
	}

	// the storage dir can't be moved or emptied
	unlock := lock(t, filepath.Join(dataDir, core.LocalStorageDirName))

	err := core.RestoreBackupArchive(context.Background(), zipPath, dbURL, "", dataDir)
	if err == nil {
		t.Fatal("expected the restore to fail")
	}

	assertContent(t, filepath.Join(dataDir, file), "newer")
	assertContent(t, ignore, "newer")
	assertNoRestoreDirs(t, dataDir)

	// the same archive again
	unlock()
	if err := core.RestoreBackupArchive(context.Background(), zipPath, dbURL, "", dataDir); err != nil {
		t.Fatal(err)
	}
	assertContent(t, filepath.Join(dataDir, file), "old-content")
	assertNoRestoreDirs(t, dataDir)
}

// old files that can't be deleted don't affect the restored ones
func TestRestoreSucceedsWithUndeletableOldFiles(t *testing.T) {
	zipPath, dbURL, dataDir, file := restoreTarget(t)

	locked := filepath.Join(dataDir, core.LocalStorageDirName, "zz_locked")
	if err := os.Mkdir(locked, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(locked, "f"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	lock(t, locked)
	t.Cleanup(func() {
		matches, _ := filepath.Glob(filepath.Join(dataDir, ".ruxbase_replaced_*", core.LocalStorageDirName, "zz_locked"))
		for _, m := range matches {
			_ = os.Chmod(m, 0o700)
		}
	})

	if err := core.RestoreBackupArchive(context.Background(), zipPath, dbURL, "", dataDir); err != nil {
		t.Fatal(err)
	}
	assertContent(t, filepath.Join(dataDir, file), "old-content")
}
