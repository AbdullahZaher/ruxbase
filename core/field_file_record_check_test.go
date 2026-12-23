package core_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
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

// A failed insert aborts a PostgreSQL transaction, so the cleanup of the
// uploaded files must not depend on a query in it.
func TestFileFieldCleansUploadsOfFailedCreateInTransaction(t *testing.T) {
	t.Parallel()

	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()

	collection := core.NewBaseCollection("uploads_in_tx")
	collection.Fields.Add(&core.TextField{Name: "title"}, &core.FileField{Name: "file"})
	collection.AddIndex("idx_uploads_in_tx_title", true, "title", "")
	if err := app.Save(collection); err != nil {
		t.Fatal(err)
	}

	existing := core.NewRecord(collection)
	existing.Set("title", "taken")
	if err := app.Save(existing); err != nil {
		t.Fatal(err)
	}

	file, err := filesystem.NewFileFromBytes([]byte("test"), "new.txt")
	if err != nil {
		t.Fatal(err)
	}

	err = app.RunInTransaction(func(txApp core.App) error {
		record := core.NewRecord(collection)
		record.Set("title", "taken")
		record.Set("file", file)
		return txApp.SaveNoValidate(record)
	})
	if err == nil {
		t.Fatal("expected the save to fail")
	}
	if strings.Contains(err.Error(), "id: ") {
		t.Fatalf("expected only the original error, got %v", err)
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
		if strings.Contains(object.Key, file.Name) {
			t.Fatalf("expected the uploaded file to be removed, found %q", object.Key)
		}
	}
}

// The cleanup after a rolled back nested transaction runs while the outer
// transaction still holds its connection, so it must not need another one.
func TestFileFieldNestedRollbackCleanupNeedsNoConnection(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()

	collection, err := app.FindCollectionByNameOrId("demo1")
	if err != nil {
		t.Fatal(err)
	}
	file, err := filesystem.NewFileFromBytes([]byte("test"), "new.txt")
	if err != nil {
		t.Fatal(err)
	}

	for _, builder := range []dbx.Builder{app.ConcurrentDB(), app.NonconcurrentDB()} {
		db, ok := builder.(*dbx.DB)
		if !ok {
			t.Fatalf("expected *dbx.DB, got %T", builder)
		}
		db.DB().SetMaxOpenConns(1)
	}

	rollback := errors.New("rollback")
	done := make(chan error, 1)
	go func() {
		done <- app.RunInTransaction(func(txApp core.App) error {
			nested := txApp.RunInTransaction(func(nestedApp core.App) error {
				record := core.NewRecord(collection)
				record.Set("file_one", file)
				if err := nestedApp.Save(record); err != nil {
					return err
				}
				return rollback
			})
			if !errors.Is(nested, rollback) {
				return nested
			}
			return nil
		})
	}()

	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the cleanup waits for a second connection")
	}
}
