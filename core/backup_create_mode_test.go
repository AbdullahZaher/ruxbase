package core_test

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
	"github.com/AbdullahZaher/ruxbase/tools/filesystem"
)

// The backup archives contain the database dump (incl. the signing keys),
// so only the app's user must be able to read them.
func TestBackupArchiveFileMode(t *testing.T) {
	t.Parallel()

	if runtime.GOOS == "windows" {
		t.Skip("unix file permissions are not available")
	}

	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()

	assertMode := func(name string) {
		t.Helper()

		// the archive and its attributes sidecar
		for _, file := range []string{name, name + ".attrs"} {
			info, err := os.Stat(filepath.Join(app.DataDir(), core.LocalBackupsDirName, file))
			if err != nil {
				t.Fatal(err)
			}
			if mode := info.Mode().Perm(); mode != 0o600 {
				t.Fatalf("Expected %q mode 0600, got %04o", file, mode)
			}
		}
	}

	if err := app.CreateBackup("created.zip"); err != nil {
		t.Fatal(err)
	}
	assertMode("created.zip")

	// archives stored through the backups filesystem (eg. the upload API)
	fsys, err := app.NewBackupsFilesystem()
	if err != nil {
		t.Fatal(err)
	}
	defer fsys.Close()

	file, err := filesystem.NewFileFromBytes([]byte("test"), "uploaded.zip")
	if err != nil {
		t.Fatal(err)
	}
	if err := fsys.UploadFile(file, "uploaded.zip"); err != nil {
		t.Fatal(err)
	}
	assertMode("uploaded.zip")

	if err := fsys.Copy("uploaded.zip", "copied.zip"); err != nil {
		t.Fatal(err)
	}
	assertMode("copied.zip")
}
