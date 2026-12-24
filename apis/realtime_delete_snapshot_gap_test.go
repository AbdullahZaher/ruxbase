package apis_test

import (
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"

	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/tests"
)

// A subscriber without prepared messages is served the delete from the row
// snapshot. When that fails it must be told to resynchronize on resume.
func TestRealtimeUnloadableDeleteSnapshotRecordsReplayGap(t *testing.T) {
	t.Parallel()

	for name, snapshot := range map[string]string{"unloadable": "not json", "missing": ""} {
		t.Run(name, func(t *testing.T) {
			app, err := tests.NewTestApp()
			if err != nil {
				t.Fatal(err)
			}
			defer app.Cleanup()

			collection, err := app.FindCollectionByNameOrId("demo2")
			if err != nil {
				t.Fatal(err)
			}

			if err := apis.RealtimeReleaseDeletedRow(app, collection, "gone", snapshot); err != nil {
				t.Fatal(err)
			}

			var gaps int
			err = app.DB().NewQuery("SELECT count(*) FROM public._realtime_replay_gaps WHERE collection_id={:id}").
				Bind(dbx.Params{"id": collection.Id}).Row(&gaps)
			if err != nil {
				t.Fatal(err)
			}
			if gaps != 1 {
				t.Fatalf("Expected a replay gap for the collection, got %d", gaps)
			}
		})
	}
}
