package apis_test

import (
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
	"github.com/AbdullahZaher/ruxbase/tools/subscriptions"
)

// Deletes inside a transaction follow the access rules like on other instances.
func TestRealtimeDeleteRulesInTransaction(t *testing.T) {
	t.Parallel()

	for _, s := range []struct {
		name     string
		rule     string
		visible  bool // the record own column after the transaction
		open     bool // the related record column after the transaction
		expected bool
	}{
		{"rule no longer matches", "visible = true", false, true, false},
		{"rule still matches", "visible = true", true, true, true},
		{"relation rule no longer matches", "project.open = true", true, false, false},
		// related data can't be established for a row changed by the transaction
		{"relation rule with a changed row", "project.open = true", true, true, false},
		{"collection rule no longer matches", "@collection.delete_projects.open ?= true", true, false, false},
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

			projects := core.NewBaseCollection("delete_projects")
			projects.Fields.Add(&core.BoolField{Name: "open"})
			if err := app.Save(projects); err != nil {
				t.Fatal(err)
			}
			project := core.NewRecord(projects)
			project.Set("open", true)
			if err := app.Save(project); err != nil {
				t.Fatal(err)
			}

			collection := core.NewBaseCollection("delete_content")
			collection.ListRule, collection.ViewRule = &s.rule, &s.rule
			collection.Fields.Add(&core.BoolField{Name: "visible"}, &core.TextField{Name: "note"},
				&core.RelationField{Name: "project", CollectionId: projects.Id, MaxSelect: 1})
			if err := app.Save(collection); err != nil {
				t.Fatal(err)
			}
			record := core.NewRecord(collection)
			record.Set("visible", true)
			record.Set("note", "before")
			record.Set("project", project.Id)
			if err := app.Save(record); err != nil {
				t.Fatal(err)
			}

			client := subscriptions.NewDefaultClient()
			client.Subscribe("delete_content/*")
			app.SubscriptionsBroker().Register(client)
			defer app.SubscriptionsBroker().Unregister(client.Id())

			err = app.RunInTransaction(func(tx core.App) error {
				related, err := tx.FindRecordById(projects, project.Id)
				if err != nil {
					return err
				}
				related.Set("open", s.open)
				if err := tx.Save(related); err != nil {
					return err
				}
				pending, err := tx.FindRecordById(collection, record.Id)
				if err != nil {
					return err
				}
				pending.Set("visible", s.visible)
				pending.Set("note", "pending")
				if err := tx.Save(pending); err != nil {
					return err
				}
				return tx.Delete(pending)
			})
			if err != nil {
				t.Fatal(err)
			}

			deleted := false
			timeout := time.After(3 * time.Second)
			for done := false; !done; {
				select {
				case message := <-client.Channel():
					data := string(message.Data)
					if !s.expected && strings.Contains(data, "pending") {
						t.Fatalf("Unexpected event: %s", data)
					}
					deleted = deleted || strings.Contains(data, `"action":"delete"`)
				case <-timeout:
					done = true
				}
			}
			if deleted != s.expected {
				t.Fatalf("Expected delete event %v, got %v", s.expected, deleted)
			}
		})
	}
}

// lateSubscriber subscribes right after its first subscription lookup once armed.
type lateSubscriber struct {
	*subscriptions.DefaultClient
	armed atomic.Bool
}

func (c *lateSubscriber) Subscriptions(prefixes ...string) map[string]subscriptions.SubscriptionOptions {
	result := c.DefaultClient.Subscriptions(prefixes...)
	if c.armed.CompareAndSwap(true, false) {
		c.Subscribe("delete_late/*")
	}
	return result
}

func TestRealtimeDeleteRulesForLateSubscriber(t *testing.T) {
	t.Parallel()

	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()
	if _, err := apis.NewRouter(app); err != nil {
		t.Fatal(err)
	}

	collection := core.NewBaseCollection("delete_late")
	rule := "visible = true"
	collection.ListRule, collection.ViewRule = &rule, &rule
	collection.Fields.Add(&core.BoolField{Name: "visible"}, &core.TextField{Name: "note"})
	if err := app.Save(collection); err != nil {
		t.Fatal(err)
	}
	record := core.NewRecord(collection)
	record.Set("visible", true)
	record.Set("note", "before")
	if err := app.Save(record); err != nil {
		t.Fatal(err)
	}

	client := &lateSubscriber{DefaultClient: subscriptions.NewDefaultClient()}
	app.SubscriptionsBroker().Register(client)
	defer app.SubscriptionsBroker().Unregister(client.Id())

	err = app.RunInTransaction(func(tx core.App) error {
		pending, err := tx.FindRecordById(collection, record.Id)
		if err != nil {
			return err
		}
		pending.Set("visible", false)
		pending.Set("note", "pending")
		if err := tx.Save(pending); err != nil {
			return err
		}
		client.armed.Store(true)
		return tx.Delete(pending)
	})
	if err != nil {
		t.Fatal(err)
	}

	// a late subscriber can't be judged for a changed row: no content, only the
	// request to resynchronize
	select {
	case message := <-client.Channel():
		if message.Name != "PB_RESYNC_REQUIRED" || strings.Contains(string(message.Data), record.Id) {
			t.Fatalf("Unexpected event: %s %s", message.Name, message.Data)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Expected a resynchronization request")
	}
}
