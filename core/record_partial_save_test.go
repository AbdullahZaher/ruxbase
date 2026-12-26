package core_test

import (
	"errors"
	"testing"

	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
)

// ruxbase: a partial save writes only what differs from the values that the
// instance loaded or wrote last
func TestRecordPartialSaveAfterFullSave(t *testing.T) {
	abort := errors.New("abort")

	for _, mode := range []string{"plain", "transaction"} {
		t.Run(mode, func(t *testing.T) {
			app, err := tests.NewTestApp()
			if err != nil {
				t.Fatal(err)
			}
			defer app.Cleanup()

			save := func(a core.App, r *core.Record) {
				t.Helper()
				if err := a.Save(r); err != nil {
					t.Fatal(err)
				}
			}
			find := func(id string) *core.Record {
				t.Helper()
				r, err := app.FindRecordById("users", id)
				if err != nil {
					t.Fatal(err)
				}
				return r
			}

			record, err := app.FindAuthRecordByEmail("users", "test@example.com")
			if err != nil {
				t.Fatal(err)
			}
			record.Set("name", "one")
			if mode == "transaction" {
				if err := app.RunInTransaction(func(txApp core.App) error {
					save(txApp, record)
					return nil
				}); err != nil {
					t.Fatal(err)
				}
			} else {
				save(app, record)
			}

			other := find(record.Id)
			other.SetPassword("Changed!2026-abc")
			other.Set("username", "changed_meanwhile")
			save(app, other)

			record.IgnoreUnchangedFields(true)
			record.Set("name", "two")
			save(app, record)

			stored := find(record.Id)
			if !stored.ValidatePassword("Changed!2026-abc") || stored.TokenKey() != other.TokenKey() {
				t.Fatal("the later save restored the old password or token key")
			}
			if stored.GetString("username") != "changed_meanwhile" || stored.GetString("name") != "two" {
				t.Fatalf("unexpected values %q %q", stored.GetString("username"), stored.GetString("name"))
			}

			// a reverted value is written
			record.Set("name", "one")
			save(app, record)
			if v := find(record.Id).GetString("name"); v != "one" {
				t.Fatalf("expected the reverted name, got %q", v)
			}

			// a rolled back value is written again
			record.Set("name", "three")
			err = app.RunInTransaction(func(txApp core.App) error {
				save(txApp, record)
				return abort
			})
			if !errors.Is(err, abort) {
				t.Fatal(err)
			}
			save(app, record)
			if v := find(record.Id).GetString("name"); v != "three" {
				t.Fatalf("expected the rolled back name to be written, got %q", v)
			}
		})
	}
}

// after a rolled back save only the columns that it changed are written again
func TestRecordPartialSaveAfterRolledBackSaves(t *testing.T) {
	abort := errors.New("abort")

	saves := map[string]func(t *testing.T, app core.App, record *core.Record){
		"full save": func(t *testing.T, app core.App, record *core.Record) {
			record.IgnoreUnchangedFields(false)
			if err := app.Save(record); err != nil {
				t.Fatal(err)
			}
		},
		"nested rollback": func(t *testing.T, app core.App, record *core.Record) {
			record.IgnoreUnchangedFields(true)
			if err := app.Save(record); err != nil {
				t.Fatal(err)
			}
			err := app.RunInTransaction(func(txApp core.App) error {
				record.Set("emailVisibility", true)
				if err := txApp.Save(record); err != nil {
					t.Fatal(err)
				}
				return abort
			})
			if !errors.Is(err, abort) {
				t.Fatal(err)
			}
		},
	}

	for name, saveInTx := range saves {
		t.Run(name, func(t *testing.T) {
			app, err := tests.NewTestApp()
			if err != nil {
				t.Fatal(err)
			}
			defer app.Cleanup()

			record, err := app.FindAuthRecordByEmail("users", "test@example.com")
			if err != nil {
				t.Fatal(err)
			}
			record.Set("name", "rolled back")
			err = app.RunInTransaction(func(txApp core.App) error {
				saveInTx(t, txApp, record)
				return abort
			})
			if !errors.Is(err, abort) {
				t.Fatal(err)
			}

			other, err := app.FindRecordById("users", record.Id)
			if err != nil {
				t.Fatal(err)
			}
			other.SetPassword("Changed!2026-abc")
			if err := app.Save(other); err != nil {
				t.Fatal(err)
			}

			record.IgnoreUnchangedFields(true)
			if err := app.Save(record); err != nil {
				t.Fatal(err)
			}

			stored, err := app.FindRecordById("users", record.Id)
			if err != nil {
				t.Fatal(err)
			}
			if stored.GetString("name") != "rolled back" {
				t.Fatalf("expected the rolled back name to be written, got %q", stored.GetString("name"))
			}
			if !stored.ValidatePassword("Changed!2026-abc") {
				t.Fatal("the later save restored the old password")
			}
		})
	}
}
