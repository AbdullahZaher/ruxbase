package apis_test

import (
	"testing"

	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
)

// The row version shortcut only accepts the content that the rule query judged.
func TestRealtimeCommittedContentAccessFollowsTheSentContent(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()

	rule := "title != 'restricted'"
	collection := core.NewBaseCollection("committed_content")
	collection.ViewRule = &rule
	collection.Fields.Add(&core.TextField{Name: "title"})
	if err := app.Save(collection); err != nil {
		t.Fatal(err)
	}

	record := core.NewRecord(collection)
	record.Set("title", "open")
	if err := app.Save(record); err != nil {
		t.Fatal(err)
	}

	snapshotOf := func() string {
		t.Helper()
		var snapshot string
		if err := app.DB().NewQuery("SELECT to_jsonb(t.*)::text FROM committed_content t WHERE t.id = '" + record.Id + "'").Row(&snapshot); err != nil {
			t.Fatal(err)
		}
		return snapshot
	}
	setTitle := func(title string) {
		t.Helper()
		if _, err := app.DB().NewQuery("UPDATE committed_content SET title = '" + title + "'").Execute(); err != nil {
			t.Fatal(err)
		}
	}

	info := &core.RequestInfo{Query: map[string]string{}, Headers: map[string]string{}}
	decide := func(snapshot string, expected bool) {
		t.Helper()
		check := apis.RealtimeCommittedContentAccessCheck(app, snapshot, app.CanAccessRecord)
		// twice: the second client reuses the version of the first one
		for range 2 {
			allowed, err := check(record, info, &rule)
			if err != nil || allowed != expected {
				t.Fatalf("expected %v, got %v %v", expected, allowed, err)
			}
			if info.RowVersionSink != nil {
				t.Fatal("the request info must be left unchanged")
			}
		}
	}

	open := snapshotOf()
	decide(open, true)

	setTitle("restricted")
	restricted := snapshotOf()
	decide(restricted, false)
	decide(open, false) // the row itself is not permitted anymore

	setTitle("open again")
	decide(restricted, false) // permitted row, excluded content
	decide(open, true)        // permitted row and content
}
