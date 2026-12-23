package core_test

import (
	"testing"

	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
)

// The reserved pool is closed and reopened together with the other pools.
func TestReservedPoolFollowsThePoolLifecycle(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()

	open := func() core.App {
		t.Helper()
		reserved, err := app.ReservedReadApp()
		if err != nil {
			t.Fatal(err)
		}
		return reserved
	}
	query := func(a core.App) error {
		_, err := a.ConcurrentDB().NewQuery("SELECT 1").Execute()
		return err
	}

	before := open()
	if err := query(before); err != nil {
		t.Fatal(err)
	}
	if err := app.ResetDBPool(); err != nil {
		t.Fatal(err)
	}
	if query(before) == nil {
		t.Fatal("the reserved pool survived the reset")
	}
	after := open()
	if err := query(after); err != nil {
		t.Fatal(err)
	}
	if err := app.CloseDBPool(); err != nil {
		t.Fatal(err)
	}
	if query(after) == nil {
		t.Fatal("the reserved pool survived the close")
	}
	if _, err := app.ReservedReadApp(); err == nil {
		t.Fatal("expected an error for a closed app database")
	}
}
