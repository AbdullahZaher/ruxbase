package apis_test

// ruxbase: PocketBase v0.43.2 lets superuser subscription filters use hidden fields.

import (
	"net/url"
	"testing"

	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tools/subscriptions"
	"github.com/AbdullahZaher/ruxbase/tools/types"
)

func TestRealtimeHiddenFieldFilterIsSuperuserOnly(t *testing.T) {
	t.Parallel()

	apps := newClusterTestApps(t, 2)
	nodeA, nodeB := apps[0], apps[1]

	collection := core.NewBaseCollection("hidden_filter")
	collection.ListRule = types.Pointer("")
	collection.ViewRule = types.Pointer("")
	collection.Fields.Add(&core.TextField{Name: "secret", Hidden: true})
	if err := nodeB.Save(collection); err != nil {
		t.Fatal(err)
	}

	superuser, err := nodeB.FindAuthRecordByEmail(core.CollectionNameSuperusers, "test@example.com")
	if err != nil {
		t.Fatal(err)
	}

	topic := collection.Name + "/*?options=" + url.QueryEscape(`{"query":{"filter":"secret='match'"}}`)
	register := func(app core.App, auth *core.Record) *subscriptions.DefaultClient {
		client := subscriptions.NewDefaultClient()
		if auth != nil {
			client.Set(apis.RealtimeClientAuthKey, auth)
		}
		client.Subscribe(topic)
		app.SubscriptionsBroker().Register(client)
		return client
	}
	// the node that writes and the node that only receives the event
	superusers := []*subscriptions.DefaultClient{register(nodeB, superuser), register(nodeA, superuser)}
	guests := []*subscriptions.DefaultClient{register(nodeB, nil), register(nodeA, nil)}

	create := func(secret string) *core.Record {
		record := core.NewRecord(collection)
		record.Set("secret", secret)
		if err := nodeB.Save(record); err != nil {
			t.Fatal(err)
		}
		return record
	}
	expect := func(action string, record *core.Record) {
		t.Helper()
		for _, client := range superusers {
			expectRealtimeMessage(t, client, action, record.Id)
		}
		for _, client := range guests {
			expectNoRealtimeMessage(t, client)
		}
	}

	matching := create("match")
	expect("create", matching)

	other := create("other")
	for _, client := range append(superusers, guests...) {
		expectNoRealtimeMessage(t, client)
	}
	if err := nodeB.Delete(other); err != nil {
		t.Fatal(err)
	}
	for _, client := range append(superusers, guests...) {
		expectNoRealtimeMessage(t, client)
	}

	// deletes are checked against the record snapshot
	if err := nodeB.Delete(matching); err != nil {
		t.Fatal(err)
	}
	expect("delete", matching)
}
