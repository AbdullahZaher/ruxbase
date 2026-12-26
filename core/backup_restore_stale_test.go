package core_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
)

func makeRestoreLeftover(t *testing.T, dataDir string) string {
	t.Helper()
	dir := filepath.Join(dataDir, ".ruxbase_restore_leftover")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "data.dump"), []byte("dump"), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestStaleRestoreDirsAreRemovedOnBootstrapUnlessInUse(t *testing.T) {
	app, err := tests.NewEmptyTestApp()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Cleanup)

	replaced := filepath.Join(app.DataDir(), ".ruxbase_replaced_kept")
	if err := os.MkdirAll(replaced, 0o700); err != nil {
		t.Fatal(err)
	}

	unlock, err := core.LockRestore(app.DataDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := makeRestoreLeftover(t, app.DataDir()) // of the running restore
	if err := app.Bootstrap(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("a directory of a running restore was removed: %v", err)
	}
	if err := core.RestoreBackupArchive(context.Background(), "missing.zip", app.DatabaseURL(), "", app.DataDir()); err == nil ||
		!strings.Contains(err.Error(), "another restore") {
		t.Fatalf("expected a concurrent restore to be refused, got %v", err)
	}
	unlock()

	if err := app.Bootstrap(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("the stale directory is still there: %v", err)
	}
	if _, err := os.Stat(replaced); err != nil {
		t.Fatalf("the previous files of a failed restore must be kept: %v", err)
	}
}

func TestRestoreRemovesStaleRestoreDirs(t *testing.T) {
	dataDir := t.TempDir()
	dir := makeRestoreLeftover(t, dataDir)

	_ = core.RestoreBackupArchive(context.Background(), "missing.zip", "postgres://localhost/x", "", dataDir)

	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("the stale directory is still there: %v", err)
	}
}
