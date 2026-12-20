package core

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// The temporary archive is written inside pb_data before being stored.
func TestNewZipWriterFileMode(t *testing.T) {
	t.Parallel()

	if runtime.GOOS == "windows" {
		t.Skip("unix file permissions are not available")
	}

	path := filepath.Join(t.TempDir(), "test.zip")

	zipper, err := newZipWriter(path)
	if err != nil {
		t.Fatal(err)
	}
	defer zipper.close()

	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if mode := info.Mode().Perm(); mode != 0o600 {
		t.Fatalf("Expected mode 0600, got %04o", mode)
	}
}
