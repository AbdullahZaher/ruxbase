package core_test

import (
	"strings"
	"testing"

	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
	"github.com/AbdullahZaher/ruxbase/tools/filesystem"
)

// File operations of a new record must not run for an id that the record
// is not allowed to have, even when the record validations are skipped.
func TestFileFieldRejectsFileOperationsForUnusableRecordID(t *testing.T) {
	t.Parallel()

	scenarios := []struct {
		name string
		id   func(existing *core.Record) string
	}{
		{"id of an existing record", func(existing *core.Record) string { return existing.Id }},
		{"id that is not a valid record id", func(*core.Record) string { return "../outside" }},
	}

	for _, s := range scenarios {
		t.Run(s.name, func(t *testing.T) {
			app, err := tests.NewTestApp()
			if err != nil {
				t.Fatal(err)
			}
			defer app.Cleanup()

			collection, err := app.FindCollectionByNameOrId("demo1")
			if err != nil {
				t.Fatal(err)
			}
			existing, err := app.FindFirstRecordByFilter(collection, "file_one != ''")
			if err != nil {
				t.Fatal(err)
			}

			file, err := filesystem.NewFileFromBytes([]byte("test"), "new.txt")
			if err != nil {
				t.Fatal(err)
			}

			record := core.NewRecord(collection)
			record.Id = s.id(existing)
			record.Set("file_one", file)

			err = app.SaveNoValidate(record)
			if err == nil {
				t.Fatal("expected the save to fail")
			}
			if !strings.HasPrefix(err.Error(), "id: ") {
				t.Fatalf("expected an id validation error, got %v", err)
			}

			fsys, err := app.NewFilesystem()
			if err != nil {
				t.Fatal(err)
			}
			defer fsys.Close()

			objects, err := fsys.List("")
			if err != nil {
				t.Fatal(err)
			}
			for _, object := range objects {
				if strings.HasSuffix(object.Key, file.Name) {
					t.Fatalf("expected the file to not be stored, found %q", object.Key)
				}
			}
			if ok, _ := fsys.Exists(existing.BaseFilesPath() + "/" + existing.GetString("file_one")); !ok {
				t.Fatal("expected the file of the existing record to remain")
			}
		})
	}
}
