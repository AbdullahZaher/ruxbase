package apis_test

import (
	"errors"
	"testing"

	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
)

// A virtual generated column is captured as null, whether or not its field is
// marked as generated, and must not be judged on that value.
func TestRealtimeSnapshotGeneratedColumns(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()

	var version int
	if err := app.DB().NewQuery("SELECT current_setting('server_version_num')::int").Row(&version); err != nil {
		t.Fatal(err)
	}

	exec := func(query string) {
		t.Helper()
		if _, err := app.DB().NewQuery(query).Execute(); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
	}

	check := func(name, kind, expression string, markGenerated bool) (bool, error) {
		t.Helper()
		collection := core.NewBaseCollection(name)
		field := &core.BoolField{Name: "restricted"}
		collection.Fields.Add(&core.TextField{Name: "state"}, field)
		if err := app.Save(collection); err != nil {
			t.Fatal(err)
		}
		exec("ALTER TABLE {{" + name + "}} DROP COLUMN [[restricted]]")
		exec("ALTER TABLE {{" + name + "}} ADD COLUMN [[restricted]] boolean GENERATED ALWAYS AS (" + expression + ") " + kind)
		field.Generated = markGenerated

		exec("INSERT INTO {{" + name + "}} ([[id]], [[state]]) VALUES ('generatedrec001', 'secret')")
		record, err := app.FindRecordById(collection, "generatedrec001")
		if err != nil {
			t.Fatal(err)
		}
		exec("DELETE FROM {{" + name + "}}")
		var snapshot string
		if err := app.DB().NewQuery("SELECT snapshot::text FROM _realtime_events WHERE op='delete' AND collection_id='" + collection.Id + "'").Row(&snapshot); err != nil {
			t.Fatal(err)
		}

		rule := "restricted != true"
		info := &core.RequestInfo{Query: map[string]string{}, Headers: map[string]string{}}
		return apis.RealtimeCheckSnapshotAccess(app, record, snapshot, info, &rule)
	}

	// a stored column is captured with its value, including a null one
	if allowed, err := check("snapshot_stored", "STORED", "nullif(state = 'secret', true)", true); err != nil || !allowed {
		t.Fatalf("stored null: expected a plain evaluation, got %v %v", allowed, err)
	}

	if version < 180000 {
		return
	}
	for name, marked := range map[string]bool{"snapshot_unmarked": false, "snapshot_marked": true} {
		allowed, err := check(name, "VIRTUAL", "state = 'secret'", marked)
		if allowed || !errors.Is(err, apis.ErrRealtimeSnapshotIncomplete) {
			t.Fatalf("%s: expected an unverifiable snapshot, got %v %v", name, allowed, err)
		}
	}
}
