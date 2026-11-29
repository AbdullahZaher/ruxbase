package fileblob

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func TestListedFileInfoAfterConcurrentDelete(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "part")
	if err := os.WriteFile(path, []byte("part"), 0600); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("read list entry: %v", err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if info, err := listedFileInfo(entries[0]); err != nil || info != nil {
		t.Fatalf("missing entry must be skipped, got %v, %v", info, err)
	}
	if _, err := listedFileInfo(permissionDeniedEntry{entries[0]}); !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("permission error was suppressed: %v", err)
	}
}

type permissionDeniedEntry struct{ fs.DirEntry }

func (permissionDeniedEntry) Info() (fs.FileInfo, error) { return nil, fs.ErrPermission }
