package apis_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"

	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tools/subscriptions"
)

func assertNone(t *testing.T, messages []subscriptions.Message, content string) {
	t.Helper()
	for _, msg := range messages {
		if strings.Contains(string(msg.Data), content) {
			t.Fatalf("%q must not be sent: %v", content, dataOf(messages))
		}
	}
}

// assertAll checks that there is at least one message and that each has the parts.
func assertAll(t *testing.T, messages []subscriptions.Message, parts ...string) {
	t.Helper()
	if len(messages) == 0 {
		t.Fatalf("expected a message with %v", parts)
	}
	for _, msg := range messages {
		for _, part := range parts {
			if !strings.Contains(string(msg.Data), part) {
				t.Fatalf("expected %v in all messages: %v", parts, dataOf(messages))
			}
		}
	}
}

// captured returns the latest captured row of the record.
func captured(f *deletedFixture, op string, record *core.Record) (snapshot string) {
	f.t.Helper()
	err := f.app.DB().NewQuery("SELECT snapshot::text FROM _realtime_events WHERE op={:op} AND record_id={:id} ORDER BY commit_xid DESC, id DESC LIMIT 1").
		Bind(dbx.Params{"op": op, "id": record.Id}).Row(&snapshot)
	if err != nil {
		f.t.Fatal(err)
	}
	return snapshot
}

// lateRelease delivers the captured version to a client that received the
// earlier events already.
func lateRelease(f *deletedFixture, record *core.Record, op, snapshot string, beforeRelease func()) []subscriptions.Message {
	f.t.Helper()
	received := f.listen(record.Collection().Name + "/*")
	received()
	if beforeRelease != nil {
		beforeRelease()
	}
	if err := apis.RealtimeReleaseCapturedRow(f.app, record.Collection(), op, record.Id, snapshot); err != nil {
		f.t.Fatal(err)
	}
	messages, _ := received()
	return messages
}

// onceOnEnrich runs fn inside the first enrichment after it is armed.
func onceOnEnrich(f *deletedFixture, fn func() error) (arm func()) {
	var armed atomic.Bool
	f.app.OnRecordEnrich("zz_notes").BindFunc(func(e *core.RecordEnrichEvent) error {
		if armed.CompareAndSwap(true, false) {
			if err := fn(); err != nil {
				return err
			}
		}
		return e.Next()
	})
	return func() { armed.Store(true) }
}

func hidePrivateTitles(f *deletedFixture) {
	f.app.OnRecordEnrich("zz_notes").BindFunc(func(e *core.RecordEnrichEvent) error {
		if e.Record.GetBool("private") {
			e.Record.Hide("title")
		}
		return e.Next()
	})
}

func TestRealtimeUpdateOfCascadeIsNotEnrichedAfterIt(t *testing.T) {
	t.Parallel()

	for _, updateFirst := range []bool{false, true} {
		t.Run(map[bool]string{false: "delete", true: "update and delete"}[updateFirst], func(t *testing.T) {
			f := newDeletedFixture(t)
			held := heldNoteFixture(f)
			people, err := f.app.FindCollectionByNameOrId("zz_people")
			if err != nil {
				t.Fatal(err)
			}
			held.notes.Fields.AddAt(0, relation("editor", people, false))
			f.save(held.notes)
			held.note.Set("editor", held.person.Id)
			f.save(held.note)
			hideHeldTitles(f)
			received := f.listen("zz_notes/*")
			received()

			err = f.app.RunInTransaction(func(tx core.App) error {
				if updateFirst {
					note, err := tx.FindRecordById(held.notes, held.note.Id)
					if err != nil {
						return err
					}
					note.Set("private", false)
					if err := tx.Save(note); err != nil {
						return err
					}
				}
				person, err := tx.FindRecordById(people, held.person.Id)
				if err != nil {
					return err
				}
				return tx.Delete(person)
			})
			if err != nil {
				t.Fatal(err)
			}

			messages, _ := received()
			assertNone(t, messages, "secret title")
			singleDeleteEvent(t, messages)
		})
	}
}

func TestRealtimeChangedAuthEmailIsNotSentAfterDelete(t *testing.T) {
	t.Parallel()

	f := newPlainDeletedFixture(t)
	open := ""
	members := core.NewAuthCollection("visible_members")
	members.ListRule, members.ViewRule = &open, &open
	f.save(members)
	member := f.authRecord(members, nil)
	received := f.listen("visible_members/*")
	received()

	deleteChanged(f, member, "emailVisibility", true)

	messages, _ := received()
	assertNone(t, messages, "member@example.com")
	singleDeleteEvent(t, messages)
}

// Only the version that is stored is sent.
func TestRealtimeReplacedVersionIsNotEnriched(t *testing.T) {
	t.Parallel()

	f := newDeletedFixture(t)
	held := heldNoteFixture(f)
	hidePrivateTitles(f)
	received := f.listen("zz_notes/*")
	received()

	err := f.app.RunInTransaction(func(tx core.App) error {
		note, err := tx.FindRecordById(held.notes, held.note.Id)
		if err != nil {
			return err
		}
		for _, private := range []bool{false, true} {
			note.Set("private", private)
			if err := tx.Save(note); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	messages, _ := received()
	assertNone(t, messages, "secret title")
	assertAll(t, messages, `"action":"update"`, `"private":true`)
}

func TestRealtimeLateUpdateAfterCascadeDeleteIsSkipped(t *testing.T) {
	t.Parallel()

	f := newDeletedFixture(t)
	held := heldNoteFixture(f)
	hideHeldTitles(f)
	held.note.Set("private", false)
	f.save(held.note)
	snapshot := captured(f, "update", held.note)
	if err := f.app.Delete(held.person); err != nil {
		t.Fatal(err)
	}

	if messages := lateRelease(f, held.note, "update", snapshot, nil); len(messages) != 0 {
		t.Fatalf("expected no message, got %v", dataOf(messages))
	}
}

// The cascade commits after the access check and before the message is sent.
func TestRealtimeCascadeDuringEnrichIsNotDisclosed(t *testing.T) {
	t.Parallel()

	f := newDeletedFixture(t)
	held := heldNoteFixture(f)
	arm := onceOnEnrich(f, func() error { return f.app.Delete(held.person) })
	hideHeldTitles(f)
	held.note.Set("private", false)
	f.save(held.note)

	messages := lateRelease(f, held.note, "update", captured(f, "update", held.note), arm)

	assertNone(t, messages, "secret title")
	assertNone(t, messages, `"action":"update"`)
}

func TestRealtimeLateCreateCarriesCurrentContent(t *testing.T) {
	t.Parallel()

	for _, hooked := range []bool{true, false} {
		t.Run(map[bool]string{true: "hooked", false: "no hook"}[hooked], func(t *testing.T) {
			f := newDeletedFixture(t)
			if !hooked {
				f.app.OnRecordEnrich().UnbindAll()
			}
			held := heldNoteFixture(f)
			snapshot := captured(f, "create", held.note)
			held.note.Set("title", "second")
			f.save(held.note)

			messages := lateRelease(f, held.note, "create", snapshot, nil)

			// without hooks every version keeps its own content
			want := map[bool]string{true: `"title":"second"`, false: `"title":"secret title"`}[hooked]
			assertAll(t, messages, `"action":"create"`, want)
		})
	}
}

func TestRealtimeRebuiltContentIsAuthorizedAgain(t *testing.T) {
	t.Parallel()

	f := newDeletedFixture(t)
	held := heldNoteFixture(f)
	rule := "private != true"
	held.notes.ListRule, held.notes.ViewRule = &rule, &rule
	f.save(held.notes)
	arm := onceOnEnrich(f, func() error {
		_, err := f.app.DB().NewQuery("UPDATE zz_notes SET private=true WHERE id={:id}").
			Bind(dbx.Params{"id": held.note.Id}).Execute()
		return err
	})
	held.note.Set("private", false)
	f.save(held.note)

	messages := lateRelease(f, held.note, "update", captured(f, "update", held.note), arm)

	if len(messages) != 0 {
		t.Fatalf("expected no message, got %v", dataOf(messages))
	}
}

func TestRealtimeReplayOfUpdateCarriesCurrentContent(t *testing.T) {
	t.Parallel()

	f := newDeletedFixture(t)
	held := heldNoteFixture(f)
	hideHeldTitles(f)
	live := f.listen("zz_notes/*")
	live()
	held.note.Set("private", false)
	f.save(held.note)
	messages, _ := live()
	if len(messages) != 1 {
		t.Fatalf("expected the update event, got %v", dataOf(messages))
	}
	lastEventId := messages[0].Id
	held.note.Set("private", true)
	f.save(held.note)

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
	assertNone(t, replayed, "secret title")
	assertAll(t, replayed, `"action":"update"`, `"private":true`)
}

// A failed read of the stored row is not a skipped event.
func TestRealtimeUnreadableCurrentRowIsAnError(t *testing.T) {
	t.Parallel()

	f := newDeletedFixture(t)
	held := heldNoteFixture(f)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	allow := func(*core.Record, *core.RequestInfo, *string) (bool, error) { return true, nil }

	msg, ok, err := apis.RealtimeBuildRecordMessageForTest(f.app.WithContext(ctx), held.notes, held.note, nil, "zz_notes/*",
		subscriptions.SubscriptionOptions{}, held.notes.ListRule, "update", "cursor", allow, nil, "")

	if ok || !errors.Is(err, context.Canceled) {
		t.Fatalf("expected an error, got %v %v %s", ok, err, msg.Data)
	}
}

// The table of a renamed collection is missing under its old name, but its records
// still exist: the update must not be skipped as if they were deleted.
func TestRealtimeCurrentContentOfRenamedOrDroppedCollection(t *testing.T) {
	t.Parallel()

	for _, renamed := range []bool{true, false} {
		t.Run(fmt.Sprintf("renamed=%v", renamed), func(t *testing.T) {
			f := newDeletedFixture(t)
			held := heldNoteFixture(f)
			f.app.OnRecordEnrich("zz_notes").BindFunc(func(e *core.RecordEnrichEvent) error {
				changed, err := f.app.FindCollectionByNameOrId(held.notes.Id)
				if err != nil {
					return err
				}
				if renamed {
					changed.Name = "zz_notes_renamed"
					err = f.app.Save(changed)
				} else {
					err = f.app.Delete(changed)
				}
				if err != nil {
					return err
				}
				return e.Next()
			})
			allow := func(*core.Record, *core.RequestInfo, *string) (bool, error) { return true, nil }

			_, ok, err := apis.RealtimeBuildRecordMessageForTest(f.app, held.notes, held.note, nil, held.notes.Id+"/*",
				subscriptions.SubscriptionOptions{}, held.notes.ListRule, "update", "cursor", allow, nil, "")

			if ok || (err != nil) != renamed {
				t.Fatalf("unexpected result: sent=%v error=%v", ok, err)
			}
		})
	}
}
