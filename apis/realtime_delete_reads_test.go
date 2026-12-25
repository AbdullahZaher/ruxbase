package apis_test

import (
	"context"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tools/subscriptions"
)

func expandTopic(collection, expand string) string {
	return collection + "/*?options=" + url.QueryEscape(`{"query":{"expand":"`+expand+`"}}`)
}

func deleteEvents(messages []subscriptions.Message) (events []string) {
	for _, msg := range messages {
		if strings.Contains(string(msg.Data), `"action":"delete"`) {
			events = append(events, string(msg.Data))
		}
	}
	return events
}

// listenAs is listen for a signed-in client.
func (f *deletedFixture) listenAs(auth *core.Record, topic string) func() []subscriptions.Message {
	f.t.Helper()
	if _, err := apis.NewRouter(f.app); err != nil {
		f.t.Fatal(err)
	}
	client := subscriptions.NewDefaultClient()
	client.Subscribe(topic)
	client.Set(apis.RealtimeClientAuthKey, auth)
	f.app.SubscriptionsBroker().Register(client)
	f.t.Cleanup(func() { f.app.SubscriptionsBroker().Unregister(client.Id()) })

	return func() (messages []subscriptions.Message) {
		for {
			select {
			case msg, ok := <-client.Channel():
				if !ok {
					return messages
				}
				messages = append(messages, msg)
			case <-time.After(2 * time.Second):
				return messages
			}
		}
	}
}

func (f *deletedFixture) authRecord(c *core.Collection, data map[string]any) *core.Record {
	f.t.Helper()
	r := core.NewRecord(c)
	r.Load(data)
	r.SetEmail("member@example.com")
	r.SetPassword("1234567890")
	f.save(r)
	return r
}

// A related record that was never readable doesn't show up in the expand of a
// delete while the cascade is half done.
func TestRealtimeDeleteExpandUsesCommittedState(t *testing.T) {
	t.Parallel()

	f := newDeletedFixture(t)
	people := f.collection("zz_people")
	posts := f.collection("zz_posts", relation("owner", people, true), &core.TextField{Name: "text"})
	holds := f.collection("zz_holds", relation("by", people, true), relation("post", posts, false))
	notes := core.NewBaseCollection("zz_notes")
	open := ""
	notes.ListRule, notes.ViewRule = &open, &open
	notes.Fields.Add(relation("by", people, true), relation("post", posts, false), &core.TextField{Name: "title"})
	f.save(notes)
	held := "zz_holds_via_post.id = ''"
	posts.ViewRule = &held
	f.save(posts)

	person := f.record(people, nil)
	post := f.record(posts, map[string]any{"owner": person.Id, "text": "secret"})
	f.record(holds, map[string]any{"by": person.Id, "post": post.Id})
	note := f.record(notes, map[string]any{"by": person.Id, "post": post.Id})
	received := f.listen(expandTopic("zz_notes", "post"))

	note.Set("title", "changed")
	f.save(note)
	messages, _ := received()
	if len(messages) != 1 || strings.Contains(string(messages[0].Data), "secret") {
		t.Fatalf("unexpected update events: %v", dataOf(messages))
	}

	if err := f.app.Delete(person); err != nil {
		t.Fatal(err)
	}
	messages, _ = received()
	events := deleteEvents(messages)
	if len(events) != 1 {
		t.Fatalf("expected one delete event, got %v", dataOf(messages))
	}
	if strings.Contains(events[0], "secret") || strings.Contains(events[0], `"expand":{"post"`) {
		t.Fatalf("the unreadable post is expanded: %s", events[0])
	}
}

// What was readable before the delete is expanded, also when the cascade
// removed it, or what made it readable, first.
func TestRealtimeDeleteExpandKeepsReadableRelations(t *testing.T) {
	t.Parallel()

	f := newDeletedFixture(t)
	open := ""
	people := f.collection("zz_people")
	posts := f.collection("zz_posts", relation("owner", people, true), &core.TextField{Name: "text"})
	notes := f.collection("zz_notes", relation("by", people, true), relation("post", posts, false))
	// sorted before the notes, so that the cascade removes the marks first
	marks := f.collection("aa_marks", relation("by", people, true), relation("note", notes, false),
		relation("post", posts, false), &core.TextField{Name: "text"})
	for _, col := range []*core.Collection{posts, notes, marks} {
		col.ListRule, col.ViewRule = &open, &open
		f.save(col)
	}
	marked := "aa_marks_via_post.id != ''"
	posts.ViewRule = &marked
	f.save(posts)
	person := f.record(people, nil)
	post := f.record(posts, map[string]any{"owner": person.Id, "text": "readable post"})
	note := f.record(notes, map[string]any{"by": person.Id, "post": post.Id})
	f.record(marks, map[string]any{"by": person.Id, "note": note.Id, "post": post.Id, "text": "readable mark"})
	received := f.listen(expandTopic("zz_notes", "post,aa_marks_via_note"))

	if err := f.app.Delete(person); err != nil {
		t.Fatal(err)
	}
	messages, _ := received()
	events := deleteEvents(messages)
	if len(events) != 1 || !strings.Contains(events[0], "readable post") || !strings.Contains(events[0], "readable mark") {
		t.Fatalf("expected the delete event with the post and the mark, got %v", dataOf(messages))
	}
}

// A role given by the deleting transaction doesn't open its delete events.
func TestRealtimeDeleteUsesCommittedAuth(t *testing.T) {
	t.Parallel()

	f := newDeletedFixture(t)
	members := core.NewAuthCollection("role_members")
	members.Fields.Add(&core.TextField{Name: "role"})
	f.save(members)
	items := core.NewBaseCollection("role_items")
	rule := "@request.auth.role = 'admin'"
	items.ListRule, items.ViewRule = &rule, &rule
	f.save(items)
	member := f.authRecord(members, map[string]any{"role": "user"})
	item := f.record(items, nil)
	received := f.listenAs(member, "role_items/*")

	err := f.app.RunInTransaction(func(tx core.App) error {
		m, err := tx.FindRecordById(members, member.Id)
		if err != nil {
			return err
		}
		m.Set("role", "admin")
		if err := tx.Save(m); err != nil {
			return err
		}
		x, err := tx.FindRecordById(items, item.Id)
		if err != nil {
			return err
		}
		return tx.Delete(x)
	})
	if err != nil {
		t.Fatal(err)
	}

	for _, msg := range received() {
		if strings.Contains(string(msg.Data), item.Id) {
			t.Fatalf("the record was delivered: %s", msg.Data)
		}
	}
}

// The enrich hooks see the identity that the subscriber had before the delete.
func TestRealtimeDeleteEnrichSeesCommittedAuth(t *testing.T) {
	t.Parallel()

	f := newDeletedFixture(t)
	members := core.NewAuthCollection("enrich_members")
	members.Fields.Add(&core.TextField{Name: "role"})
	f.save(members)
	items := core.NewBaseCollection("enrich_items")
	rule := "@request.auth.id != ''"
	items.ListRule, items.ViewRule = &rule, &rule
	items.Fields.Add(&core.TextField{Name: "internal", Hidden: true})
	f.save(items)
	member := f.authRecord(members, map[string]any{"role": "user"})
	item := f.record(items, map[string]any{"internal": "admins only"})
	f.app.OnRecordEnrich("enrich_items").BindFunc(func(e *core.RecordEnrichEvent) error {
		if auth := e.RequestInfo.Auth; auth != nil && auth.GetString("role") == "admin" {
			e.Record.Unhide("internal")
		}
		return e.Next()
	})
	received := f.listenAs(member, "enrich_items/*")

	err := f.app.RunInTransaction(func(tx core.App) error {
		m, err := tx.FindRecordById(members, member.Id)
		if err != nil {
			return err
		}
		m.Set("role", "admin")
		if err := tx.Save(m); err != nil {
			return err
		}
		x, err := tx.FindRecordById(items, item.Id)
		if err != nil {
			return err
		}
		return tx.Delete(x)
	})
	if err != nil {
		t.Fatal(err)
	}

	messages := received()
	events := deleteEvents(messages)
	if len(events) != 1 || strings.Contains(events[0], "admins only") {
		t.Fatalf("expected the delete event without the hidden field, got %v", dataOf(messages))
	}
}

// A subscriber whose own relation is unset by the delete still learns about it.
func TestRealtimeDeleteUnsettingAuthRelationIsNotSilent(t *testing.T) {
	t.Parallel()

	f := newDeletedFixture(t)
	teams := f.collection("zz_teams")
	members := core.NewAuthCollection("aa_members")
	members.Fields.Add(relation("team", teams, false))
	f.save(members)
	items := core.NewBaseCollection("zz_items")
	rule := "@request.auth.team = team"
	items.ListRule, items.ViewRule = &rule, &rule
	items.Fields.Add(relation("team", teams, true))
	f.save(items)
	team := f.record(teams, nil)
	member := f.authRecord(members, map[string]any{"team": team.Id})
	item := f.record(items, map[string]any{"team": team.Id})
	received := f.listenAs(member, "zz_items/*")

	if err := f.app.Delete(team); err != nil {
		t.Fatal(err)
	}

	messages := received()
	for _, msg := range messages {
		if msg.Name == "PB_RESYNC_REQUIRED" {
			return
		}
	}
	if events := deleteEvents(messages); len(events) != 1 || !strings.Contains(events[0], item.Id) {
		t.Fatalf("expected the delete event or a resync request, got %v", dataOf(messages))
	}
}

// Each subscription gets its own request, once per deleting transaction.
func TestRealtimeDeleteResyncIsSentPerSubscription(t *testing.T) {
	t.Parallel()

	f := newDeletedFixture(t)
	parents := f.collection("sub_parents", &core.BoolField{Name: "hidden"})
	children := core.NewBaseCollection("sub_children")
	rule := "post.hidden != true"
	children.ListRule, children.ViewRule = &rule, &rule
	children.Fields.Add(relation("post", parents, false), relation("owner", parents, true))
	f.save(children)
	parent := f.record(parents, nil)
	var child *core.Record
	for range 3 {
		child = f.record(children, map[string]any{"post": parent.Id, "owner": parent.Id})
	}
	received := f.listen("sub_children/*", "sub_children/"+child.Id)

	if err := f.app.Delete(parent); err != nil {
		t.Fatal(err)
	}

	messages, _ := received()
	resyncs := 0
	for _, msg := range messages {
		if msg.Name == "PB_RESYNC_REQUIRED" {
			resyncs++
		}
	}
	if resyncs != 2 {
		t.Fatalf("expected one resync request per subscription, got %d: %v", resyncs, dataOf(messages))
	}
}

// After the checks of a delete timed out, each remaining subscriber fails at once.
func TestRealtimeCanceledIdentityReadIsNotRetried(t *testing.T) {
	t.Parallel()

	f := newDeletedFixture(t)
	members := core.NewAuthCollection("canceled_members")
	f.save(members)
	client := subscriptions.NewDefaultClient()
	client.Set(apis.RealtimeClientAuthKey, f.authRecord(members, nil))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	start := time.Now()
	_, authorized := apis.RealtimeRefreshClientAuthForTenantForTest(f.app.WithContext(ctx), client, "")
	elapsed := time.Since(start)

	if authorized || !client.IsDiscarded() {
		t.Fatalf("expected a closed stream, authorized %v", authorized)
	}
	if elapsed >= 100*time.Millisecond {
		t.Fatalf("the canceled read was retried, it took %s", elapsed)
	}
}

func dataOf(messages []subscriptions.Message) (data []string) {
	for _, msg := range messages {
		data = append(data, msg.Name+" "+string(msg.Data))
	}
	return data
}
