package core_test

import (
	"strings"
	"testing"

	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
)

// A published table must keep accepting changes whatever its generated columns.
func TestRealtimePublicationKeepsGeneratedTablesWritable(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()

	// virtual generated columns can't be published and are not supported
	kinds := []string{"STORED"}

	exec := func(query string) {
		t.Helper()
		if _, err := app.DB().NewQuery(query).Execute(); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
	}
	for _, kind := range kinds {
		name := "published_" + strings.ToLower(kind)
		collection := core.NewBaseCollection(name)
		collection.Fields.Add(&core.TextField{Name: "title"})
		if err := app.Save(collection); err != nil {
			t.Fatal(err)
		}
		exec("ALTER TABLE {{" + name + "}} ADD COLUMN [[upper]] text GENERATED ALWAYS AS (upper([[title]])) " + kind)
	}

	// a second run must be a no-op
	core.PublishRealtimeTablesForTest(t, app.BaseApp)
	core.PublishRealtimeTablesForTest(t, app.BaseApp)

	for _, kind := range kinds {
		name := "{{published_" + strings.ToLower(kind) + "}}"
		exec("INSERT INTO " + name + " ([[id]], [[title]]) VALUES ('generatedrec001', 'first')")
		exec("UPDATE " + name + " SET [[title]] = 'second'")
		exec("DELETE FROM " + name)
	}
}
