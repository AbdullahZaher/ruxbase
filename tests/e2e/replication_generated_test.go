package e2e

import (
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/core"
)

// PostgreSQL 18 rejects the updates and deletes of a published table with
// REPLICA IDENTITY FULL unless its stored generated columns are published.
func TestReplicationSearchFieldUpdatesAndDeletes(t *testing.T) {
	t.Parallel()

	nodes, db := newReplicationCluster(t, 2)

	rule := "title != ''"
	collection := core.NewBaseCollection("replicated_search")
	collection.ListRule, collection.ViewRule = &rule, &rule
	collection.Fields.Add(
		&core.TextField{Name: "title"},
		&core.SearchField{Name: "content", Fields: []string{"title"}, Language: "english"},
	)
	if err := nodes[0].app.Save(collection); err != nil {
		t.Fatal(err)
	}

	client := connectRealtime(t, nodes[1].srv.URL)
	subscribe(t, nodes[1], client, "replicated_search/*")

	id := "searchrecord001"
	params := dbx.Params{"id": id}
	for _, step := range []struct{ action, query string }{
		{"create", "INSERT INTO {{replicated_search}} ([[id]], [[title]]) VALUES ({:id}, 'first')"},
		{"update", "UPDATE {{replicated_search}} SET [[title]] = 'second' WHERE [[id]] = {:id}"},
		{"delete", "DELETE FROM {{replicated_search}} WHERE [[id]] = {:id}"},
	} {
		if _, err := db.NewQuery(step.query).Bind(params).Execute(); err != nil {
			t.Fatalf("%s: %v", step.action, err)
		}
		expected := step.action + ":" + id
		if events := recordEvents(t, client, 1, 10*time.Second); len(events) != 1 || events[0] != expected {
			t.Fatalf("expected %q, got %v", expected, events)
		}
	}
}
