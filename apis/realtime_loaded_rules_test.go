package apis_test

import (
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/core/cluster"
	"github.com/AbdullahZaher/ruxbase/tools/subscriptions"
)

// The delivery paths that load the current row send only content that passes the rules,
// even when the row changes before the check.
func TestRealtimeLoadedRowFollowsRules(t *testing.T) {
	t.Parallel()

	for _, s := range []struct {
		name    string
		deliver func(app core.App, collection *core.Collection, id string) error
	}{
		{"cluster message", func(app core.App, collection *core.Collection, id string) error {
			return apis.RealtimeHandleClusterRecordMessage(app, "update|"+collection.Id+"|"+collection.Name+"|"+id)
		}},
		{"replication event", func(app core.App, collection *core.Collection, id string) error {
			return apis.RealtimeBroadcastReplication(app, &cluster.RealtimeEvent{Id: "rt.test", Op: "update", CollectionId: collection.Id, RecordId: id, Created: time.Now()})
		}},
		{"journal row without a captured version", func(app core.App, collection *core.Collection, id string) error {
			return apis.RealtimeReleaseStoredRow(app, collection, "update", id)
		}},
	} {
		t.Run(s.name, func(t *testing.T) {
			app, record, client := windowApp(t)
			setRow(t, app, record.Id, "note='excluded'")
			drainMessages(client, time.Second)

			client.arm(1, func() { setRow(t, app, record.Id, "visible=true, note='published'") })
			if err := s.deliver(app, record.Collection(), record.Id); err != nil {
				t.Fatal(err)
			}
			if got := drainMessages(client, 2*time.Second); strings.Contains(got, "excluded") {
				t.Fatalf("Unexpected content: %s", got)
			}

			// the row that did not change is delivered
			if err := s.deliver(app, record.Collection(), record.Id); err != nil {
				t.Fatal(err)
			}
			if got := drainMessages(client, 2*time.Second); !strings.Contains(got, "published") {
				t.Fatalf("Missing event, got: %s", got)
			}
		})
	}
}

// A row that changes while earlier events are replayed is not sent in a state the rules exclude.
func TestRealtimeReplayFollowsRules(t *testing.T) {
	node := rtNodes(t, 1, true)[0]
	col := rtCollection(t, node.app, "rt_replayed", "visible = true", &core.BoolField{Name: "visible"})

	var armed sync.Once
	var publish func()
	node.app.OnRecordEnrich("rt_replayed").BindFunc(func(e *core.RecordEnrichEvent) error {
		if publish != nil && e.Record.GetString("title") == "first" {
			armed.Do(publish)
		}
		return e.Next()
	})

	first := rtConnect(t, node.url, "")
	if status, body, _ := rtSubscribe(t, node.url, first.clientID, "", "", col.Name+"/*"); status != 204 {
		t.Fatalf("initial subscribe: %d %s", status, body)
	}
	rtSave(t, node.app, col, map[string]any{"title": "anchor", "visible": true})
	anchor := first.waitFor(t, 5*time.Second, func(e []rtEvent) bool { return len(e) > 0 })
	if len(anchor) == 0 {
		t.Fatal("no anchor event")
	}
	first.cancel()

	rtSave(t, node.app, col, map[string]any{"title": "first", "visible": true})
	hidden := rtSave(t, node.app, col, map[string]any{"title": "excluded", "visible": false})
	publish = func() {
		if _, err := node.app.DB().NewQuery("UPDATE rt_replayed SET visible=true, title='published' WHERE id='" + hidden.Id + "'").Execute(); err != nil {
			t.Error(err)
		}
	}

	resumed := rtConnect(t, node.url, anchor[0].id)
	defer resumed.cancel()
	if status, body, _ := rtSubscribe(t, node.url, resumed.clientID, "", "", col.Name+"/*"); status != 204 {
		t.Fatalf("resume subscribe: %d %s", status, body)
	}
	events := resumed.waitFor(t, 3*time.Second, func([]rtEvent) bool { return false })
	got := ""
	for _, e := range events {
		got += e.data + "\n"
	}
	if !strings.Contains(got, `"first"`) {
		t.Fatalf("Missing replayed event: %s", got)
	}
	if strings.Contains(got, "excluded") {
		t.Fatalf("Unexpected content: %s", got)
	}
}

// The same paths keep tenants apart and do not send hidden fields.
func TestRealtimeLoadedRowKeepsTenantAndHiddenFields(t *testing.T) {
	f := rtTenantFixture(t)
	app := f.node.app
	f.col.Fields.Add(&core.TextField{Name: "secret", Hidden: true})
	if err := app.Save(f.col); err != nil {
		t.Fatal(err)
	}
	own := rtSave(t, app, f.col, map[string]any{"title": "own-title", "tenant_id": f.tenantA, "secret": "hidden-value"})
	other := rtSave(t, app, f.col, map[string]any{"title": "other-title", "tenant_id": f.tenantB, "secret": "hidden-value"})
	user, err := app.FindAuthRecordByEmail("users", "rt-a@example.invalid")
	if err != nil {
		t.Fatal(err)
	}
	client := subscriptions.NewDefaultClient()
	client.Set(apis.RealtimeClientAuthKey, user)
	client.Set(apis.RealtimeClientTenantKey, f.tenantA)
	client.Subscribe(f.col.Name + "/*")
	app.SubscriptionsBroker().Register(client)
	defer app.SubscriptionsBroker().Unregister(client.Id())
	drainMessages(client, time.Second)

	for name, deliver := range map[string]func(id string) error{
		"cluster message": func(id string) error {
			return apis.RealtimeHandleClusterRecordMessage(app, "update|"+f.col.Id+"|"+f.col.Name+"|"+id)
		},
		"replication event": func(id string) error {
			return apis.RealtimeBroadcastReplication(app, &cluster.RealtimeEvent{Id: "rt.test", Op: "update", CollectionId: f.col.Id, RecordId: id, Created: time.Now()})
		},
		"journal row without a captured version": func(id string) error {
			return apis.RealtimeReleaseStoredRow(app, f.col, "update", id)
		},
	} {
		for _, id := range []string{own.Id, other.Id} {
			if err := deliver(id); err != nil {
				t.Fatal(name, err)
			}
		}
		got := drainMessages(client, 2*time.Second)
		if !strings.Contains(got, "own-title") || strings.Contains(got, "other-title") || strings.Contains(got, "hidden-value") {
			t.Fatalf("%s: unexpected events: %q", name, got)
		}
	}
}
