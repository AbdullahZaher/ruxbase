package core_test

import (
	"errors"
	"testing"

	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
)

// ruxbase: every password or email change of a partial save rotates the token
// key, also a second one on the same record instance
func TestRecordPartialSaveAlwaysRotatesTokenKey(t *testing.T) {
	changes := map[string]func(r *core.Record, n string){
		"password": func(r *core.Record, n string) { r.SetPassword("Rotation!2026-" + n) },
		"email":    func(r *core.Record, n string) { r.SetEmail("rotation-" + n + "@example.com") },
	}
	abort := errors.New("abort")

	for name, change := range changes {
		for _, scenario := range []string{"two saves", "one transaction", "rolled back and retried", "rolled back and changed again", "clone", "fresh"} {
			t.Run(name+"/"+scenario, func(t *testing.T) {
				app, err := tests.NewTestApp()
				if err != nil {
					t.Fatal(err)
				}
				defer app.Cleanup()

				record, err := app.FindAuthRecordByEmail("users", "test@example.com")
				if err != nil {
					t.Fatal(err)
				}
				record.IgnoreUnchangedFields(true)

				save := func(a core.App, r *core.Record) {
					t.Helper()
					if err := a.Save(r); err != nil {
						t.Fatal(err)
					}
				}
				// token returns an auth token of the currently stored record
				token := func(a core.App) string {
					t.Helper()
					stored, err := a.FindRecordById("users", record.Id)
					if err != nil {
						t.Fatal(err)
					}
					result, err := stored.NewAuthToken()
					if err != nil {
						t.Fatal(err)
					}
					return result
				}
				rejected := func(stage, value string) {
					t.Helper()
					if _, err := app.FindAuthRecordByToken(value, core.TokenTypeAuth); err == nil {
						t.Fatalf("the token %s is still accepted", stage)
					}
				}

				before := token(app)
				change(record, "1")
				save(app, record)
				rejected("from before the first change", before)
				between := token(app)

				switch scenario {
				case "two saves":
					change(record, "2")
					save(app, record)
				case "one transaction":
					var inside string
					err := app.RunInTransaction(func(txApp core.App) error {
						change(record, "2")
						save(txApp, record)
						inside = token(txApp)
						change(record, "3")
						save(txApp, record)
						return nil
					})
					if err != nil {
						t.Fatal(err)
					}
					rejected("from inside the transaction", inside)
				case "rolled back and retried", "rolled back and changed again":
					err := app.RunInTransaction(func(txApp core.App) error {
						change(record, "2")
						save(txApp, record)
						return abort
					})
					if !errors.Is(err, abort) {
						t.Fatal(err)
					}
					if scenario == "rolled back and changed again" {
						change(record, "3")
					}
					save(app, record)
				case "clone":
					clone := record.Clone()
					change(clone, "2")
					save(app, clone)
				case "fresh":
					fresh := record.Fresh()
					fresh.IgnoreUnchangedFields(true)
					change(fresh, "2")
					save(app, fresh)
				}

				rejected("from between the saves", between)

				// a save without a new change keeps the token
				last := token(app)
				if scenario != "clone" && scenario != "fresh" {
					save(app, record)
					if _, err := app.FindAuthRecordByToken(last, core.TokenTypeAuth); err != nil {
						t.Fatalf("expected the token to stay valid: %v", err)
					}
				}
			})
		}
	}
}
