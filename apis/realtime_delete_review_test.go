package apis_test

import (
	"strings"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/core/cluster"
	"github.com/AbdullahZaher/ruxbase/tools/subscriptions"
)

// listen registers a client and returns what it receives until quiet.
func (f *deletedFixture) listen(topics ...string) func() (messages []subscriptions.Message, open bool) {
	f.t.Helper()
	if _, err := apis.NewRouter(f.app); err != nil {
		f.t.Fatal(err)
	}
	client := subscriptions.NewDefaultClient()
	client.Subscribe(topics...)
	f.app.SubscriptionsBroker().Register(client)
	f.t.Cleanup(func() { f.app.SubscriptionsBroker().Unregister(client.Id()) })

	return func() (messages []subscriptions.Message, open bool) {
		for {
			select {
			case msg, ok := <-client.Channel():
				if !ok {
					return messages, false
				}
				messages = append(messages, msg)
			case <-time.After(2 * time.Second):
				return messages, !client.IsDiscarded()
			}
		}
	}
}

// The request to resynchronize reaches a subscriber that didn't subscribe to it,
// once per deleting transaction.
func TestRealtimeDeleteResyncIsSentOnce(t *testing.T) {
	t.Parallel()

	f := newDeletedFixture(t)
	parents := f.collection("once_parents", &core.BoolField{Name: "hidden"})
	children := core.NewBaseCollection("once_children")
	rule := "post.hidden != true"
	children.ListRule, children.ViewRule = &rule, &rule
	children.Fields.Add(relation("post", parents, false), relation("owner", parents, true))
	f.save(children)
	parent := f.record(parents, nil)
	for range 5 {
		f.record(children, map[string]any{"post": parent.Id, "owner": parent.Id})
	}
	received := f.listen("once_children/*")

	if err := f.app.Delete(parent); err != nil {
		t.Fatal(err)
	}

	messages, _ := received()
	resyncs := 0
	for _, msg := range messages {
		if msg.Name != "PB_RESYNC_REQUIRED" {
			continue
		}
		if !strings.Contains(string(msg.Data), `"collection":"once_children"`) || msg.Id != "" {
			t.Fatalf("unexpected resync message: %q %s", msg.Id, msg.Data)
		}
		resyncs++
	}
	if resyncs != 1 {
		t.Fatalf("expected one resync request, got %d of %d messages", resyncs, len(messages))
	}
}

// An older content that names a removed row must not close the stream.
func TestRealtimeSupersededContentOfRemovedRelationKeepsStream(t *testing.T) {
	t.Parallel()

	f := newDeletedFixture(t)
	parents := f.collection("keep_parents", &core.BoolField{Name: "hidden"})
	children := core.NewBaseCollection("keep_children")
	rule := "post.hidden != true"
	children.ListRule, children.ViewRule = &rule, &rule
	children.Fields.Add(&core.TextField{Name: "note"}, relation("post", parents, false))
	f.save(children)
	parent := f.record(parents, nil)
	child := f.record(children, map[string]any{"post": parent.Id})
	received := f.listen("keep_children/*")

	err := f.app.RunInTransaction(func(tx core.App) error {
		x, err := tx.FindRecordById(children, child.Id)
		if err != nil {
			return err
		}
		x.Set("note", "changed")
		if err := tx.Save(x); err != nil {
			return err
		}
		p, err := tx.FindRecordById(parents, parent.Id)
		if err != nil {
			return err
		}
		return tx.Delete(p)
	})
	if err != nil {
		t.Fatal(err)
	}

	if messages, open := received(); !open || len(messages) == 0 {
		t.Fatalf("expected the current content on an open stream, got %d messages, open=%v", len(messages), open)
	}
}

// A record moved to another tenant and deleted by one transaction never belonged
// to that tenant.
func TestRealtimeDeleteMovedTenantIsNotDelivered(t *testing.T) {
	t.Parallel()

	for _, rule := range []string{"", "title != ''"} {
		f := newDeletedFixture(t)
		users, err := f.app.FindCollectionByNameOrId("users")
		if err != nil {
			t.Fatal(err)
		}
		users.Fields.Add(&core.TextField{Name: core.TenantIdField})
		f.save(users)
		from, err := f.app.CreateTenant("moved-from", "moved-from")
		if err != nil {
			t.Fatal(err)
		}
		to, err := f.app.CreateTenant("moved-to", "moved-to")
		if err != nil {
			t.Fatal(err)
		}
		member, err := f.app.FindAuthRecordByEmail("users", "test@example.com")
		if err != nil {
			t.Fatal(err)
		}
		member.Set(core.TenantIdField, to.Id)
		f.save(member)
		if _, err := f.app.AddTenantMember(to.Id, member.Id, core.RoleMember); err != nil {
			t.Fatal(err)
		}

		items := core.NewBaseCollection("moved_items")
		items.ListRule, items.ViewRule = &rule, &rule
		items.Fields.Add(&core.TextField{Name: core.TenantIdField}, &core.TextField{Name: "title"})
		f.save(items)
		item := f.record(items, map[string]any{core.TenantIdField: from.Id, "title": "secret"})

		if _, err := apis.NewRouter(f.app); err != nil {
			t.Fatal(err)
		}
		client := subscriptions.NewDefaultClient()
		client.Subscribe("moved_items/*")
		client.Set(apis.RealtimeClientAuthKey, member)
		client.Set(apis.RealtimeClientTenantKey, to.Id)
		f.app.SubscriptionsBroker().Register(client)
		defer f.app.SubscriptionsBroker().Unregister(client.Id())

		err = f.app.RunInTransaction(func(tx core.App) error {
			x, err := tx.FindRecordById(items, item.Id)
			if err != nil {
				return err
			}
			x.Set(core.TenantIdField, to.Id)
			if err := tx.Save(x); err != nil {
				return err
			}
			return tx.Delete(x)
		})
		if err != nil {
			t.Fatal(err)
		}

		timeout := time.After(2 * time.Second)
		for done := false; !done; {
			select {
			case msg := <-client.Channel():
				if strings.Contains(string(msg.Data), `"action":"delete"`) {
					t.Fatalf("rule %q: delete of the other tenant delivered: %s", rule, msg.Data)
				}
			case <-timeout:
				done = true
			}
		}
	}
}

// A comment can't hide a part of the rule.
func TestRealtimeDeletedCommentedRule(t *testing.T) {
	f := newDeletedFixture(t)
	items := f.collection("comment_items", &core.BoolField{Name: "public"}, &core.TextField{Name: "owner"})
	item := f.record(items, map[string]any{"public": true, "owner": "someone"})
	if err := f.app.Delete(item); err != nil {
		t.Fatal(err)
	}
	f.assertNotPermitted(item, "(public = true // ) && (owner = 'nobody'\n)")
}

// The capture of a changed row is marked also when its id is changed.
func TestRealtimeDeletedChangedIdIsMarked(t *testing.T) {
	f := newDeletedFixture(t)
	items := f.collection("id_items", &core.BoolField{Name: "visible"})
	item := f.record(items, nil)
	err := f.app.RunInTransaction(func(tx core.App) error {
		if _, err := tx.DB().NewQuery("UPDATE id_items SET visible = true WHERE id='" + item.Id + "'").Execute(); err != nil {
			return err
		}
		_, err := tx.DB().NewQuery("UPDATE id_items SET id = 'movedmovedmoved' WHERE id='" + item.Id + "'").Execute()
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	f.assertNotPermitted(item, "visible = true")
}

// The manage rule only decides the email visibility, a rule that reads related
// data doesn't keep back the delete.
func TestRealtimeDeleteWithRelationalManageRule(t *testing.T) {
	f := newDeletedFixture(t)
	orgs := f.collection("manage_orgs", &core.TextField{Name: "name"})
	members := core.NewAuthCollection("manage_members")
	open, manage := "", "org.name = 'x'"
	members.ListRule, members.ViewRule, members.ManageRule = &open, &open, &manage
	members.Fields.Add(relation("org", orgs, false))
	f.save(members)
	org := f.record(orgs, map[string]any{"name": "x"})
	member := core.NewRecord(members)
	member.SetEmail("member@example.com")
	member.SetPassword("1234567890")
	member.Set("org", org.Id)
	f.save(member)

	if err := f.app.Delete(member); err != nil {
		t.Fatal(err)
	}
	received := f.listen("manage_members/*")
	if err := apis.RealtimeReleaseDeletedRow(f.app, members, member.Id, f.snapshot(member)); err != nil {
		t.Fatal(err)
	}

	messages, _ := received()
	for _, msg := range messages {
		if strings.Contains(string(msg.Data), `"action":"delete"`) {
			if strings.Contains(string(msg.Data), "member@example.com") {
				t.Fatalf("the hidden email must stay hidden: %s", msg.Data)
			}
			return
		}
	}
	t.Fatalf("expected the delete event, got %d messages", len(messages))
}

// The replication source asks once per source transaction to reload.
func TestRealtimeReplicationResyncIsSentOncePerTransaction(t *testing.T) {
	f := newDeletedFixture(t)
	parents := f.collection("repl_parents", &core.BoolField{Name: "hidden"})
	children := f.collection("repl_children", relation("post", parents, false))
	rule := "post.hidden != true"
	children.ListRule, children.ViewRule = &rule, &rule
	f.save(children)
	received := f.listen("repl_children/*")

	event := func(id, record string) *cluster.RealtimeEvent {
		return &cluster.RealtimeEvent{Id: id, Op: "delete", CollectionId: children.Id, RecordId: record,
			Snapshot: `{"id":"` + record + `","post":"missingmissing1"}`}
	}
	err := apis.RealtimeBroadcastReplication(f.app,
		event("00000000000000A1_000001", "childaaaaaaaaa1"),
		event("00000000000000A1_000002", "childaaaaaaaaa2"),
		event("00000000000000B2_000001", "childaaaaaaaaa3"),
	)
	if err != nil {
		t.Fatal(err)
	}

	if messages, _ := received(); len(messages) != 2 || messages[0].Name != "PB_RESYNC_REQUIRED" {
		t.Fatalf("expected one resync request per transaction, got %d messages", len(messages))
	}
}
