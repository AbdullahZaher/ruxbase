package apis_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tools/subscriptions"
)

// newPlainDeletedFixture is a fixture without enrich hooks: the test app binds a
// counting one to every collection.
func newPlainDeletedFixture(t *testing.T) *deletedFixture {
	t.Helper()
	f := newDeletedFixture(t)
	f.app.OnRecordEnrich().UnbindAll()
	return f
}

type heldNote struct {
	notes        *core.Collection
	person, note *core.Record
}

// heldNoteFixture has a note of a person with a hold. A delete of the person
// cascades to both, the hold first.
func heldNoteFixture(f *deletedFixture) heldNote {
	f.t.Helper()
	open := ""
	people := f.collection("zz_people")
	holds := f.collection("zz_holds", relation("by", people, true))
	notes := core.NewBaseCollection("zz_notes")
	notes.ListRule, notes.ViewRule = &open, &open
	notes.Fields.Add(relation("by", people, true), &core.TextField{Name: "title"}, &core.BoolField{Name: "private"})
	f.save(notes)
	person := f.record(people, nil)
	f.record(holds, map[string]any{"by": person.Id})
	note := f.record(notes, map[string]any{"by": person.Id, "title": "secret title", "private": true})
	return heldNote{notes: notes, person: person, note: note}
}

// hideHeldTitles hides the title while the person of the note has a hold.
func hideHeldTitles(f *deletedFixture) {
	f.app.OnRecordEnrich("zz_notes").BindFunc(func(e *core.RecordEnrichEvent) error {
		_, err := e.App.FindFirstRecordByData("zz_holds", "by", e.Record.GetString("by"))
		if err == nil {
			e.Record.Hide("title")
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		return e.Next()
	})
}

func identifiersOnly(r *core.Record) string {
	return fmt.Sprintf(`{"record":{"collectionId":%q,"collectionName":%q,"id":%q},"action":"delete"}`,
		r.Collection().Id, r.Collection().Name, r.Id)
}

// releaseDeleted delivers the delete the way an instance without prepared
// messages of it does, to a client that subscribed after the commit.
func releaseDeleted(f *deletedFixture, record *core.Record, topic string) []string {
	f.t.Helper()
	snapshot := f.snapshot(record)
	received := f.listen(topic)
	if err := apis.RealtimeReleaseDeletedRow(f.app, record.Collection(), record.Id, snapshot); err != nil {
		f.t.Fatal(err)
	}
	messages, _ := received()
	events := deleteEvents(messages)
	if len(events) == 0 {
		f.t.Fatalf("expected the delete event, got %v", dataOf(messages))
	}
	return events
}

func assertEvents(t *testing.T, events []string, want string) {
	t.Helper()
	for _, event := range events {
		// the order of the keys is not fixed
		var got, expected any
		if err := json.Unmarshal([]byte(event), &got); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal([]byte(want), &expected); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, expected) {
			t.Fatalf("unexpected delete event:\n got %s\nwant %s", event, want)
		}
	}
}

// deleteChanged changes the record and deletes it in one transaction.
func deleteChanged(f *deletedFixture, record *core.Record, field string, value any) {
	f.t.Helper()
	err := f.app.RunInTransaction(func(tx core.App) error {
		r, err := tx.FindRecordById(record.Collection(), record.Id)
		if err != nil {
			return err
		}
		r.Set(field, value)
		if err := tx.Save(r); err != nil {
			return err
		}
		return tx.Delete(r)
	})
	if err != nil {
		f.t.Fatal(err)
	}
}

func singleDeleteEvent(t *testing.T, messages []subscriptions.Message) string {
	t.Helper()
	events := deleteEvents(messages)
	if len(events) != 1 {
		t.Fatalf("expected one delete event, got %v", dataOf(messages))
	}
	return events[0]
}

// The hooks of a cascading delete see the data committed before it.
func TestRealtimeDeleteEnrichSeesCommittedRecords(t *testing.T) {
	t.Parallel()

	f := newDeletedFixture(t)
	held := heldNoteFixture(f)
	hideHeldTitles(f)
	received := f.listen("zz_notes/*")

	held.note.Set("private", false)
	f.save(held.note)
	messages, _ := received()
	if len(messages) != 1 || strings.Contains(string(messages[0].Data), "secret title") {
		t.Fatalf("unexpected update events: %v", dataOf(messages))
	}

	if err := f.app.Delete(held.person); err != nil {
		t.Fatal(err)
	}
	messages, _ = received()
	event := singleDeleteEvent(t, messages)
	if strings.Contains(event, "secret title") || !strings.Contains(event, `"private":false`) {
		t.Fatalf("expected the delete event without the title: %s", event)
	}
}

// After the commit the state before the delete is gone.
func TestRealtimeDeleteEnrichAfterCommitSendsIdentifiers(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		topic string
		want  func(*core.Record) string
	}{
		"all fields": {"zz_notes/*", identifiersOnly},
		"picked fields": {`zz_notes/*?options={"query":{"fields":"id,title"}}`, func(r *core.Record) string {
			return fmt.Sprintf(`{"record":{"id":%q},"action":"delete"}`, r.Id)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newDeletedFixture(t)
			held := heldNoteFixture(f)
			hideHeldTitles(f)
			if err := f.app.Delete(held.person); err != nil {
				t.Fatal(err)
			}

			assertEvents(t, releaseDeleted(f, held.note, test.topic), test.want(held.note))
		})
	}
}

func TestRealtimeDeleteEnrichReplaySendsIdentifiers(t *testing.T) {
	t.Parallel()

	f := newDeletedFixture(t)
	held := heldNoteFixture(f)
	hideHeldTitles(f)
	live := f.listen("zz_notes/*")
	held.note.Set("private", false)
	f.save(held.note)
	messages, _ := live()
	if len(messages) != 1 {
		t.Fatalf("expected the update event, got %v", dataOf(messages))
	}
	lastEventId := messages[0].Id
	if err := f.app.Delete(held.person); err != nil {
		t.Fatal(err)
	}

	client := subscriptions.NewDefaultClient()
	t.Cleanup(client.Discard)
	client.Subscribe("zz_notes/*")
	if err := apis.RealtimeReplayForTest(f.app, client, lastEventId); err != nil {
		t.Fatal(err)
	}
	var replayed []subscriptions.Message
	for len(client.Channel()) > 0 {
		replayed = append(replayed, <-client.Channel())
	}
	assertEvents(t, []string{singleDeleteEvent(t, replayed)}, identifiersOnly(held.note))
}

// Without a hook of the collection the delete events keep their content.
func TestRealtimeDeleteWithoutEnrichHookKeepsContent(t *testing.T) {
	t.Parallel()

	for name, hookedCollection := range map[string]string{"no hook": "", "hook of another collection": "zz_holds"} {
		t.Run(name, func(t *testing.T) {
			f := newPlainDeletedFixture(t)
			held := heldNoteFixture(f)
			if hookedCollection != "" {
				f.app.OnRecordEnrich(hookedCollection).BindFunc(func(e *core.RecordEnrichEvent) error {
					return e.Next()
				})
			}
			live := f.listen("zz_notes/*")
			if err := f.app.Delete(held.person); err != nil {
				t.Fatal(err)
			}
			messages, _ := live()
			if event := singleDeleteEvent(t, messages); !strings.Contains(event, "secret title") {
				t.Fatalf("expected the content on the deleting server: %s", event)
			}

			for _, event := range releaseDeleted(f, held.note, "zz_notes/*") {
				if !strings.Contains(event, "secret title") {
					t.Fatalf("expected the content after the commit: %s", event)
				}
			}
		})
	}
}

// The hooks can't judge values that were never committed.
func TestRealtimeDeleteEnrichOfChangedRecordSendsIdentifiers(t *testing.T) {
	t.Parallel()

	f := newDeletedFixture(t)
	held := heldNoteFixture(f)
	f.app.OnRecordEnrich("zz_notes").BindFunc(func(e *core.RecordEnrichEvent) error {
		if e.Record.GetBool("private") {
			e.Record.Hide("title")
		}
		return e.Next()
	})
	received := f.listen("zz_notes/*")

	deleteChanged(f, held.note, "private", false)

	messages, _ := received()
	assertNone(t, messages, "secret title")
	assertEvents(t, []string{singleDeleteEvent(t, messages)}, identifiersOnly(held.note))
}

func TestRealtimeDeleteEmailVisibilityOfChangedRecord(t *testing.T) {
	t.Parallel()

	for _, hooked := range []bool{false, true} {
		for _, changed := range []bool{false, true} {
			t.Run(fmt.Sprintf("hooked=%v/changed=%v", hooked, changed), func(t *testing.T) {
				f := newDeletedFixture(t)
				if !hooked {
					f.app.OnRecordEnrich().UnbindAll()
				}
				open := ""
				members := core.NewAuthCollection("visible_members")
				members.ListRule, members.ViewRule = &open, &open
				f.save(members)
				member := f.authRecord(members, map[string]any{"emailVisibility": !changed})
				live := f.listen("visible_members/*")

				if changed {
					deleteChanged(f, member, "emailVisibility", true)
				} else if err := f.app.Delete(member); err != nil {
					t.Fatal(err)
				}

				messages, _ := live()
				if changed {
					assertNone(t, messages, "member@example.com")
				}
				events := []string{singleDeleteEvent(t, messages)}
				events = append(events, releaseDeleted(f, member, "visible_members/*")...)
				for i, event := range events {
					switch {
					case changed:
						assertEvents(t, []string{event}, identifiersOnly(member))
					case hooked && i > 0:
						assertEvents(t, []string{event}, identifiersOnly(member))
					case !strings.Contains(event, "member@example.com"):
						t.Fatalf("expected the visible email: %s", event)
					}
				}
			})
		}
	}
}

// A hook can swallow the failure of a read after the check of the delete timed out.
func TestRealtimeDeleteEnrichAfterCanceledCheckIsNotDelivered(t *testing.T) {
	t.Parallel()

	f := newDeletedFixture(t)
	held := heldNoteFixture(f)
	f.app.OnRecordEnrich("zz_notes").BindFunc(func(e *core.RecordEnrichEvent) error {
		if _, err := e.App.FindFirstRecordByData("zz_holds", "by", e.Record.GetString("by")); err == nil {
			e.Record.Hide("title")
		}
		return e.Next()
	})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	canceled := f.app.WithContext(ctx)
	allow := func(*core.Record, *core.RequestInfo, *string) (bool, error) { return true, nil }

	msg, ok, err := apis.RealtimeBuildRecordMessageForTest(f.app, held.notes, held.note, nil, "zz_notes/*",
		subscriptions.SubscriptionOptions{}, held.notes.ListRule, "delete", "cursor", allow,
		func(read func(core.App)) { read(canceled) }, "")

	if ok || !errors.Is(err, context.Canceled) {
		t.Fatalf("expected no delivery, got %v %v %s", ok, err, msg.Data)
	}
}
