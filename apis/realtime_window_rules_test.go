package apis_test

import (
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
	"github.com/AbdullahZaher/ruxbase/tools/subscriptions"
)

// hookedClient runs fn before its n-th subscription lookup once armed.
type hookedClient struct {
	*subscriptions.DefaultClient
	mu sync.Mutex
	n  int
	fn func()
}

func (c *hookedClient) arm(n int, fn func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.n, c.fn = n, fn
}

func (c *hookedClient) Subscriptions(prefixes ...string) map[string]subscriptions.SubscriptionOptions {
	c.mu.Lock()
	var fn func()
	if c.fn != nil {
		if c.n--; c.n == 0 {
			fn, c.fn = c.fn, nil
		}
	}
	c.mu.Unlock()
	if fn != nil {
		fn()
	}
	return c.DefaultClient.Subscriptions(prefixes...)
}

func windowApp(t *testing.T) (*tests.TestApp, *core.Record, *hookedClient) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Cleanup)
	if _, err := apis.NewRouter(app); err != nil {
		t.Fatal(err)
	}
	collection := core.NewBaseCollection("window_docs")
	rule := "visible = true"
	collection.ListRule, collection.ViewRule = &rule, &rule
	collection.Fields.Add(&core.BoolField{Name: "visible"}, &core.TextField{Name: "note"})
	if err := app.Save(collection); err != nil {
		t.Fatal(err)
	}
	record := core.NewRecord(collection)
	record.Set("note", "start")
	if err := app.Save(record); err != nil {
		t.Fatal(err)
	}
	client := &hookedClient{DefaultClient: subscriptions.NewDefaultClient()}
	client.Subscribe("window_docs/*")
	app.SubscriptionsBroker().Register(client)
	t.Cleanup(func() { app.SubscriptionsBroker().Unregister(client.Id()) })

	return app, record, client
}

func drainMessages(client subscriptions.Client, wait time.Duration) string {
	all := ""
	timeout := time.After(wait)
	for {
		select {
		case message := <-client.Channel():
			all += string(message.Data) + "\n"
		case <-timeout:
			return all
		}
	}
}

func setRow(t *testing.T, app core.App, id, assignment string) {
	if _, err := app.DB().NewQuery("UPDATE window_docs SET " + assignment + " WHERE id='" + id + "'").Execute(); err != nil {
		t.Error(err)
	}
}

// The row is published between the moment the content is read and the rule check.
func TestRealtimeDeletePublishedWhileAuthorizing(t *testing.T) {
	t.Parallel()

	for _, inTx := range []bool{false, true} {
		app, record, client := windowApp(t)
		setRow(t, app, record.Id, "note='excluded'")
		drainMessages(client, time.Second)
		stored, err := app.FindRecordById("window_docs", record.Id)
		if err != nil {
			t.Fatal(err)
		}

		// the 1st lookup is the subscriber gate, the 2nd follows the row read
		client.arm(2, func() { setRow(t, app, record.Id, "visible=true, note='published'") })
		if inTx {
			err = app.RunInTransaction(func(tx core.App) error { return tx.Delete(stored) })
		} else {
			err = app.Delete(stored)
		}
		if err != nil {
			t.Fatal(err)
		}
		if got := drainMessages(client, 3*time.Second); strings.Contains(got, "excluded") {
			t.Fatalf("tx=%v: unexpected content: %s", inTx, got)
		}
	}
}

// The row is published after one subscriber of an event was served and before another one.
func TestRealtimeUpdatePublishedBetweenSubscribers(t *testing.T) {
	t.Parallel()

	// the fan-out order is random: run until the slow subscriber certainly came second
	for range 6 {
		app, record, client := windowApp(t)
		superuser, err := app.FindAuthRecordByEmail(core.CollectionNameSuperusers, "test@example.com")
		if err != nil {
			t.Fatal(err)
		}
		user, err := app.FindAuthRecordByEmail("users", "test@example.com")
		if err != nil {
			t.Fatal(err)
		}
		first := subscriptions.NewDefaultClient()
		first.Set(apis.RealtimeClientAuthKey, superuser)
		first.Subscribe("window_docs/*")
		app.SubscriptionsBroker().Register(first)
		client.Set(apis.RealtimeClientAuthKey, user)

		client.arm(1, func() {
			select {
			case <-first.Channel():
			case <-time.After(2 * time.Second):
			}
			setRow(t, app, record.Id, "visible=true, note='published'")
		})
		record.Set("note", "excluded")
		if err := app.Save(record); err != nil {
			t.Fatal(err)
		}
		got := drainMessages(client, 4*time.Second)
		app.SubscriptionsBroker().Unregister(first.Id())
		if strings.Contains(got, "excluded") {
			t.Fatalf("unexpected content: %s", got)
		}
	}
}
