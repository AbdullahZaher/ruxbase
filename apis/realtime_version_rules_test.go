package apis_test

import (
	"strings"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
	"github.com/AbdullahZaher/ruxbase/tools/subscriptions"
)

// Events carry only content that the access rules allow.
func TestRealtimeEventContentFollowsRules(t *testing.T) {
	t.Parallel()

	save := func(app core.App, record *core.Record, visible bool, note string) error {
		record.Set("visible", visible)
		record.Set("note", note)
		return app.Save(record)
	}

	for _, s := range []struct {
		name string
		run  func(app core.App, collection *core.Collection, record *core.Record) error
		last string // the content that must still arrive
	}{
		{"update superseded in one transaction", func(app core.App, _ *core.Collection, record *core.Record) error {
			return app.RunInTransaction(func(tx core.App) error {
				if err := save(tx, record, false, "excluded"); err != nil {
					return err
				}
				return save(tx, record, true, "allowed")
			})
		}, "allowed"},
		{"create superseded in one transaction", func(app core.App, collection *core.Collection, _ *core.Record) error {
			return app.RunInTransaction(func(tx core.App) error {
				created := core.NewRecord(collection)
				if err := save(tx, created, false, "excluded"); err != nil {
					return err
				}
				return save(tx, created, true, "allowed")
			})
		}, "allowed"},
		{"delete of a stale object", func(app core.App, collection *core.Collection, record *core.Record) error {
			if err := save(app, record, false, "excluded"); err != nil {
				return err
			}
			stale, err := app.FindRecordById(collection, record.Id)
			if err != nil {
				return err
			}
			if err := save(app, record, true, "allowed"); err != nil {
				return err
			}
			return app.Delete(stale)
		}, `"action":"delete"`},
		{"delete of an object with unsaved values", func(app core.App, _ *core.Collection, record *core.Record) error {
			record.Set("note", "excluded")
			return app.Delete(record)
		}, `"action":"delete"`},
		{"delete of an object with unsaved values in a transaction", func(app core.App, _ *core.Collection, record *core.Record) error {
			record.Set("note", "excluded")
			return app.RunInTransaction(func(tx core.App) error { return tx.Delete(record) })
		}, `"action":"delete"`},
	} {
		t.Run(s.name, func(t *testing.T) {
			app, err := tests.NewTestApp()
			if err != nil {
				t.Fatal(err)
			}
			defer app.Cleanup()
			if _, err := apis.NewRouter(app); err != nil {
				t.Fatal(err)
			}

			collection := core.NewBaseCollection("event_content")
			rule := "visible = true"
			collection.ListRule, collection.ViewRule = &rule, &rule
			collection.Fields.Add(&core.BoolField{Name: "visible"}, &core.TextField{Name: "note"})
			if err := app.Save(collection); err != nil {
				t.Fatal(err)
			}
			record := core.NewRecord(collection)
			if err := save(app, record, true, "before"); err != nil {
				t.Fatal(err)
			}

			client := subscriptions.NewDefaultClient()
			client.Subscribe("event_content/*")
			app.SubscriptionsBroker().Register(client)
			defer app.SubscriptionsBroker().Unregister(client.Id())

			if err := s.run(app, collection, record); err != nil {
				t.Fatal(err)
			}

			all := ""
			timeout := time.After(3 * time.Second)
			for done := false; !done; {
				select {
				case message := <-client.Channel():
					all += string(message.Data) + "\n"
				case <-timeout:
					done = true
				}
			}
			if strings.Contains(all, "excluded") {
				t.Fatalf("Unexpected content: %s", all)
			}
			if !strings.Contains(all, s.last) {
				t.Fatalf("Missing %q in: %s", s.last, all)
			}
		})
	}
}

// Rules over back relations keep delivering the events of records that did not change since.
func TestRealtimeEventsWithBackRelationRule(t *testing.T) {
	t.Parallel()

	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()
	if _, err := apis.NewRouter(app); err != nil {
		t.Fatal(err)
	}

	docs := core.NewBaseCollection("backrel_docs")
	docs.Fields.Add(&core.TextField{Name: "note"})
	if err := app.Save(docs); err != nil {
		t.Fatal(err)
	}
	children := core.NewBaseCollection("backrel_children")
	children.Fields.Add(&core.RelationField{Name: "doc", CollectionId: docs.Id, MaxSelect: 1})
	if err := app.Save(children); err != nil {
		t.Fatal(err)
	}
	rule := `backrel_children_via_doc.id != ""`
	docs.ListRule, docs.ViewRule = &rule, &rule
	if err := app.Save(docs); err != nil {
		t.Fatal(err)
	}
	record := core.NewRecord(docs)
	if err := app.Save(record); err != nil {
		t.Fatal(err)
	}
	child := core.NewRecord(children)
	child.Set("doc", record.Id)
	if err := app.Save(child); err != nil {
		t.Fatal(err)
	}

	client := subscriptions.NewDefaultClient()
	client.Subscribe("backrel_docs/*")
	app.SubscriptionsBroker().Register(client)
	defer app.SubscriptionsBroker().Unregister(client.Id())

	expect := func(action string) {
		t.Helper()
		timeout := time.After(5 * time.Second)
		for {
			select {
			case message := <-client.Channel():
				if strings.Contains(string(message.Data), `"action":"`+action+`"`) {
					return
				}
			case <-timeout:
				t.Fatalf("Missing %s event", action)
			}
		}
	}

	record.Set("note", "changed")
	if err := app.Save(record); err != nil {
		t.Fatal(err)
	}
	expect("update")
	if err := app.Delete(record); err != nil {
		t.Fatal(err)
	}
	expect("delete")
}
