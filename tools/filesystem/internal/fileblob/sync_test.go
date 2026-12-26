package fileblob

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/AbdullahZaher/ruxbase/tools/filesystem/blob"
)

func writeBlob(t *testing.T, dir string, metadata metadataOption) error {
	t.Helper()
	drv, err := New(dir, &Options{NoTempDir: true, Metadata: metadata})
	if err != nil {
		t.Fatal(err)
	}
	w, err := drv.NewTypedWriter(context.Background(), "a/b/file.txt", "text/plain", &blob.WriterOptions{})
	if err != nil {
		return err
	}
	if _, err := w.Write([]byte("content")); err != nil {
		t.Fatal(err)
	}
	return w.Close()
}

func stubSync(t *testing.T, fn func(f *os.File) error) {
	t.Helper()
	original := fsync
	fsync = fn
	t.Cleanup(func() { fsync = original })
}

var syncModes = map[string]metadataOption{"sidecar": MetadataInSidecar, "plain": MetadataDontWrite}

func TestWriterSyncsFilesAndDirs(t *testing.T) {
	for name, metadata := range syncModes {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			var synced []string
			stubSync(t, func(f *os.File) error {
				synced = append(synced, f.Name())
				return f.Sync()
			})

			if err := writeBlob(t, dir, metadata); err != nil {
				t.Fatal(err)
			}

			if !slices.ContainsFunc(synced, func(s string) bool { return strings.HasSuffix(s, ".tmp") }) {
				t.Errorf("the content wasn't synced: %v", synced)
			}
			attrs := filepath.Join(dir, "a", "b", "file.txt"+attrsExt)
			if metadata == MetadataInSidecar && !slices.Contains(synced, attrs) {
				t.Errorf("the attributes weren't synced: %v", synced)
			}
			if runtime.GOOS == "windows" {
				return
			}
			for _, d := range []string{filepath.Join(dir, "a", "b"), filepath.Join(dir, "a"), dir} {
				if !slices.Contains(synced, d) {
					t.Errorf("%s wasn't synced: %v", d, synced)
				}
			}
		})
	}
}

func TestWriterReturnsSyncErrors(t *testing.T) {
	errSync := errors.New("sync failed")

	targets := map[string]func(string) bool{
		"content": func(name string) bool { return strings.HasSuffix(name, ".tmp") },
		"dir":     func(name string) bool { return filepath.Base(name) == "b" },
	}

	for mode, metadata := range syncModes {
		for target, matches := range targets {
			t.Run(mode+" "+target, func(t *testing.T) {
				if target == "dir" && runtime.GOOS == "windows" {
					t.Skip("directories can't be synced on windows")
				}

				dir := t.TempDir()
				stubSync(t, func(f *os.File) error {
					if matches(f.Name()) {
						return errSync
					}
					return nil
				})

				if err := writeBlob(t, dir, metadata); !errors.Is(err, errSync) {
					t.Fatalf("expected the sync error, got %v", err)
				}

				// unsynced content must not replace the target
				_, err := os.Stat(filepath.Join(dir, "a", "b", "file.txt"))
				if target == "content" && !os.IsNotExist(err) {
					t.Fatalf("expected no target file, got %v", err)
				}
			})
		}
	}

	t.Run("attributes", func(t *testing.T) {
		stubSync(t, func(f *os.File) error {
			if strings.HasSuffix(f.Name(), attrsExt) {
				return errSync
			}
			return nil
		})

		if err := writeBlob(t, t.TempDir(), MetadataInSidecar); !errors.Is(err, errSync) {
			t.Fatalf("expected the sync error, got %v", err)
		}
	})
}
