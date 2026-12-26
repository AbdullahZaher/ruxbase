package core_test

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/internal/dbproxy"
	"github.com/AbdullahZaher/ruxbase/tests"
	"github.com/AbdullahZaher/ruxbase/tools/filesystem"
)

func newOutcomeApp(t *testing.T) (*tests.TestApp, *dbproxy.Proxy, *core.Collection) {
	t.Helper()

	db, err := tests.NewTestDatabase()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tests.DropTestDatabase(db.Name) })

	proxy, proxiedURL := dbproxy.New(t, db.URL)
	app, err := tests.NewTestAppWithConfig(core.BaseAppConfig{DataDir: t.TempDir(), DatabaseURL: proxiedURL, EncryptionEnv: "pb_test_env"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Cleanup)
	if err := app.RunAllMigrations(); err != nil {
		t.Fatal(err)
	}

	collection := core.NewBaseCollection("outcome")
	collection.Fields.Add(
		&core.TextField{Name: "title"},
		&core.FileField{Name: "doc", MaxSelect: 1, MaxSize: 1 << 20},
	)
	collection.AddIndex("idx_outcome_title", true, "title", "")
	if err := app.Save(collection); err != nil {
		t.Fatal(err)
	}

	return app, proxy, collection
}

func setDoc(t *testing.T, record *core.Record, content string) *filesystem.File {
	t.Helper()
	file, err := filesystem.NewFileFromBytes([]byte(content), content+".txt")
	if err != nil {
		t.Fatal(err)
	}
	record.Set("doc", file)
	return file
}

func storedFileExists(app core.App, record *core.Record, name string) bool {
	_, err := os.Stat(filepath.Join(app.DataDir(), "storage", record.BaseFilesPath(), name))
	return err == nil
}

func TestFileFieldKeepsFilesOfUnknownOutcome(t *testing.T) {
	for _, s := range []struct {
		name         string
		inTx, update bool
		reply        string
	}{
		{"create autocommit", false, false, "INSERT 0 1\x00"},
		{"create tx", true, false, "COMMIT\x00"},
		{"update autocommit", false, true, "UPDATE 1\x00"},
		{"update tx", true, true, "COMMIT\x00"},
	} {
		t.Run(s.name, func(t *testing.T) {
			app, proxy, collection := newOutcomeApp(t)

			record := core.NewRecord(collection)
			record.Set("title", "a")
			file := setDoc(t, record, "first")
			if s.update {
				if err := app.Save(record); err != nil {
					t.Fatal(err)
				}
				file = setDoc(t, record, "second")
			}

			proxy.DropOnReply(s.reply)
			var err error
			if s.inTx {
				err = app.RunInTransaction(func(tx core.App) error { return tx.Save(record) })
			} else {
				err = app.Save(record)
			}
			if err == nil || !proxy.Dropped() {
				t.Fatalf("expected a lost reply, got %v", err)
			}

			var stored string
			if err := app.DB().NewQuery("SELECT doc FROM outcome WHERE id={:id}").Bind(dbx.Params{"id": record.Id}).Row(&stored); err != nil {
				t.Fatalf("expected the record to be committed: %v", err)
			}
			if stored != file.Name || !storedFileExists(app, record, stored) {
				t.Fatalf("the committed record references a missing file %q", stored)
			}
		})
	}
}

func TestFileFieldCleansUpDefiniteFailures(t *testing.T) {
	for _, inTx := range []bool{false, true} {
		app, _, collection := newOutcomeApp(t)

		first := core.NewRecord(collection)
		first.Set("title", "taken")
		if err := app.Save(first); err != nil {
			t.Fatal(err)
		}

		duplicate := core.NewRecord(collection)
		duplicate.Set("title", "taken")
		file := setDoc(t, duplicate, "rejected")

		save := func(a core.App) error { return a.SaveNoValidate(duplicate) }
		var err error
		if inTx {
			err = app.RunInTransaction(save)
		} else {
			err = save(app)
		}
		if err == nil {
			t.Fatal("expected a constraint failure")
		}
		if storedFileExists(app, duplicate, file.Name) {
			t.Fatalf("inTx=%v: the file of the rejected record was not removed", inTx)
		}

		// a rollback before any commit is a definite failure too
		rolledBack := core.NewRecord(collection)
		rolledBack.Set("title", "rolled back")
		file = setDoc(t, rolledBack, "rolled")
		err = app.RunInTransaction(func(tx core.App) error {
			if err := tx.Save(rolledBack); err != nil {
				return err
			}
			return errors.New("abort")
		})
		if err == nil || storedFileExists(app, rolledBack, file.Name) {
			t.Fatalf("inTx=%v: the file of the rolled back record was not removed (%v)", inTx, err)
		}
	}
}
