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
