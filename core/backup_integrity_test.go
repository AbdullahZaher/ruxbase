package core_test

import (
	"archive/zip"
	"context"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
	"github.com/AbdullahZaher/ruxbase/tools/filesystem"
)

func newIntegrityApp(t *testing.T) *tests.TestApp {
	t.Helper()
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Cleanup)
	return app
}

// newFileRecord saves a record with one uploaded file and returns it with
// the slash separated path of the file relative to the data dir.
func newFileRecord(t *testing.T, app core.App) (*core.Record, string) {
	t.Helper()
	c := core.NewBaseCollection("integrity_files")
	c.Fields.Add(&core.FileField{Name: "doc", MaxSelect: 1, MaxSize: 1 << 20})
	if err := app.Save(c); err != nil {
		t.Fatal(err)
	}
	r := core.NewRecord(c)
	r.Set("doc", newTestFile(t, "old-content"))
	if err := app.Save(r); err != nil {
		t.Fatal(err)
	}
	return r, path.Join(core.LocalStorageDirName, r.BaseFilesPath(), r.GetString("doc"))
}

func newTestFile(t *testing.T, content string) *filesystem.File {
	t.Helper()
	f, err := filesystem.NewFileFromBytes([]byte(content), "a.txt")
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// once runs fn the first time the backup is about to copy the named file.
func onceBeforeCopy(t *testing.T, name string, fn func()) {
	t.Helper()
	done := false
	reset := core.SetBackupBeforeCopy(func(current string) {
		if current == name && !done {
			done = true
			fn()
		}
	})
	t.Cleanup(func() {
		reset()
		if !done {
			t.Errorf("the backup never reached %q", name)
		}
	})
}

func waitForRemoval(t *testing.T, app core.App, name string) {
	t.Helper()
	full := filepath.Join(app.DataDir(), filepath.FromSlash(name))
	for range 100 {
		if _, err := os.Stat(full); os.IsNotExist(err) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("%q wasn't deleted", name)
}

func backupEntries(t *testing.T, app core.App, backup string) map[string]string {
	t.Helper()
	zr, err := zip.OpenReader(filepath.Join(app.DataDir(), core.LocalBackupsDirName, backup))
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()

	result := map[string]string{}
	for _, f := range zr.File {
		if _, ok := result[f.Name]; ok {
			t.Errorf("duplicated archive entry %q", f.Name)
		}
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		raw, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		result[f.Name] = string(raw)
	}
	return result
}

func assertEntry(t *testing.T, entries map[string]string, name, content string) {
	t.Helper()
	if got, ok := entries[name]; !ok {
		t.Errorf("%q is missing from the backup", name)
	} else if content != "" && got != content {
		t.Errorf("%q: expected %q, got %q", name, content, got)
	}
}

func TestBackupKeepsFilesDeletedDuringTheCopy(t *testing.T) {
	scenarios := []struct {
		name string
		// the data file before whose copy the record is changed (empty means the deleted file itself)
		gate   string
		change func(t *testing.T, app core.App, r *core.Record) error
	}{
		{"deleted after the dump", ".gitignore", func(t *testing.T, app core.App, r *core.Record) error {
			return app.Delete(r)
		}},
		{"deleted after being listed", "", func(t *testing.T, app core.App, r *core.Record) error {
			return app.Delete(r)
		}},
		{"replaced after being listed", "", func(t *testing.T, app core.App, r *core.Record) error {
			r.Set("doc", newTestFile(t, "new-content"))
			return app.Save(r)
		}},
	}

	for _, s := range scenarios {
		t.Run(s.name, func(t *testing.T) {
			app := newIntegrityApp(t)
			record, file := newFileRecord(t, app)

			gate := s.gate
			if gate == "" {
				gate = file
			}
			onceBeforeCopy(t, gate, func() {
				fresh, err := app.FindRecordById(record.Collection(), record.Id)
				if err != nil {
					t.Error(err)
					return
				}
				if err := s.change(t, app, fresh); err != nil {
					t.Error(err)
					return
				}
				waitForRemoval(t, app, file)
			})

			if err := app.CreateBackup("test.zip"); err != nil {
				t.Fatalf("backup failed: %v", err)
			}

			entries := backupEntries(t, app, "test.zip")
			assertEntry(t, entries, file, "old-content")
			assertEntry(t, entries, file+".attrs", "")
		})
	}
}

// a long running delete may use a filesystem opened before the backup started
func TestBackupKeepsFilesDeletedByAnOlderFilesystem(t *testing.T) {
	app := newIntegrityApp(t)
	_, file := newFileRecord(t, app)

	fsys, err := app.NewFilesystem()
	if err != nil {
		t.Fatal(err)
	}
	defer fsys.Close()

	onceBeforeCopy(t, file, func() {
		if err := fsys.Delete(strings.TrimPrefix(file, core.LocalStorageDirName+"/")); err != nil {
			t.Error(err)
		}
	})

	if err := app.CreateBackup("test.zip"); err != nil {
		t.Fatalf("backup failed: %v", err)
	}

	assertEntry(t, backupEntries(t, app, "test.zip"), file, "old-content")
}

func TestBackupKeepsOverwrittenStorageObjects(t *testing.T) {
	app := newIntegrityApp(t)
	ctx := context.Background()

	bucket := &core.StorageBucket{Id: "bkt_integrity_1", Name: "integrity", Public: true}
	if _, err := app.Storage().CreateBucket(bucket); err != nil {
		t.Fatal(err)
	}
	upload := func(content string) {
		_, err := app.Storage().UploadObject(ctx, bucket.Name, "a.txt", "o", "text/plain", []byte(content), nil)
		if err != nil {
			t.Error(err)
		}
	}
	upload("old-content")

	onceBeforeCopy(t, ".gitignore", func() { upload("new-content") })

	if err := app.CreateBackup("test.zip"); err != nil {
		t.Fatal(err)
	}

	name := path.Join(core.LocalStorageDirName, "_storage", bucket.Id, "a.txt")
	assertEntry(t, backupEntries(t, app, "test.zip"), name, "old-content")
}

// an upload in progress has a temp file next to its target
func TestBackupIgnoresFinishedUploadTempFiles(t *testing.T) {
	app := newIntegrityApp(t)
	_, file := newFileRecord(t, app)

	temp := file + ".18e1f2a3b4c5d6e7.tmp"
	full := filepath.Join(app.DataDir(), filepath.FromSlash(temp))
	if err := os.WriteFile(full, []byte("partial"), 0o600); err != nil {
		t.Fatal(err)
	}
	onceBeforeCopy(t, temp, func() {
		if err := os.Remove(full); err != nil {
			t.Error(err)
		}
	})

	if err := app.CreateBackup("test.zip"); err != nil {
		t.Fatalf("backup failed: %v", err)
	}
}

// only the files saved by the delete listener may disappear
func TestBackupFailsOnUnknownMissingFile(t *testing.T) {
	app := newIntegrityApp(t)
	_, file := newFileRecord(t, app)

	onceBeforeCopy(t, file, func() {
		if err := os.Remove(filepath.Join(app.DataDir(), filepath.FromSlash(file))); err != nil {
			t.Error(err)
		}
	})

	if err := app.CreateBackup("test.zip"); err == nil {
		t.Fatal("expected the backup to fail")
	}
}

func TestBackupFailureLeavesNoTempFiles(t *testing.T) {
	app := newIntegrityApp(t)
	t.Setenv(core.PgDumpEnv, "false")

	if err := app.CreateBackup("test.zip"); err == nil {
		t.Fatal("expected the backup to fail")
	}

	entries, err := os.ReadDir(filepath.Join(app.DataDir(), core.LocalTempDirName))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected an empty temp dir, got %v", getEntryNames(entries))
	}
}

// the record folder is removed after its parent was listed but before it was read
func TestBackupKeepsFilesOfRemovedFolders(t *testing.T) {
	app := newIntegrityApp(t)
	first, firstFile := newFileRecord(t, app)

	second := core.NewRecord(first.Collection())
	second.Set("doc", newTestFile(t, "old-content"))
	if err := app.Save(second); err != nil {
		t.Fatal(err)
	}
	secondFile := path.Join(core.LocalStorageDirName, second.BaseFilesPath(), second.GetString("doc"))

	gate, victim, victimFile := firstFile, second, secondFile
	if secondFile < firstFile {
		gate, victim, victimFile = secondFile, first, firstFile
	}

	onceBeforeCopy(t, gate, func() {
		if err := app.Delete(victim); err != nil {
			t.Error(err)
			return
		}
		waitForRemoval(t, app, path.Dir(victimFile))
	})

	if err := app.CreateBackup("test.zip"); err != nil {
		t.Fatalf("backup failed: %v", err)
	}

	assertEntry(t, backupEntries(t, app, "test.zip"), victimFile, "old-content")
}

func TestBackupSkipsUnfinishedRestoreDirs(t *testing.T) {
	app := newIntegrityApp(t)

	dir := filepath.Join(app.DataDir(), ".ruxbase_replaced_123")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "f"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := app.CreateBackup("test.zip"); err != nil {
		t.Fatal(err)
	}

	for name := range backupEntries(t, app, "test.zip") {
		if strings.HasPrefix(name, ".ruxbase_") {
			t.Fatalf("unexpected entry %q", name)
		}
	}
}
