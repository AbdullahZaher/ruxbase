package apis_test

import (
	"context"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
	"github.com/AbdullahZaher/ruxbase/tools/subscriptions"
)

// More simultaneous deletes than pool connections must all finish: a delete
// that runs inside a transaction may not wait for a second connection forever.
func TestRealtimeRelease_ConcurrentDeletesDoNotExhaustThePool(t *testing.T) {
	for name, wrap := range map[string]func(*tests.TestApp) core.App{
		"test app": func(app *tests.TestApp) core.App { return app },
		// like ruxbase.PocketBase, which embeds only the core.App interface
		"embedded interface": func(app *tests.TestApp) core.App { return struct{ core.App }{app} },
	} {
		t.Run(name, func(t *testing.T) {
			rtConcurrentDeletes(t, rtNodesServing(t, 1, false, wrap)[0])
		})
	}
}

func rtConcurrentDeletes(t *testing.T, node rtNode) {
	app := node.app
	rule := "@request.auth.id != ''"
	col := rtCollection(t, app, "rt_pool", rule)
	col.DeleteRule = &rule
	if err := app.Save(col); err != nil {
		t.Fatal(err)
	}
	user, err := app.FindAuthRecordByEmail("users", "test@example.com")
	if err != nil {
		t.Fatal(err)
	}
	token, err := user.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}

	const deletes = 16 // the test pool has 4 connections
	records := make([]*core.Record, deletes)
	for i := range records {
		records[i] = rtSave(t, app, col, map[string]any{"title": "x"})
	}
	stream := rtConnect(t, node.url, "")
	if st, body, _ := rtSubscribe(t, node.url, stream.clientID, token, "", col.Name+"/*"); st != 204 {
		t.Fatalf("subscribe: %d %s", st, body)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	start := make(chan struct{})
	var wg sync.WaitGroup
	for _, record := range records {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req, err := http.NewRequestWithContext(ctx, http.MethodDelete, node.url+"/api/collections/"+col.Name+"/records/"+record.Id, nil)
			if err != nil {
				t.Error(err)
				return
			}
			req.Header.Set("Authorization", token)
			<-start
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Errorf("delete: %v", err)
				return
			}
			defer res.Body.Close()
			if res.StatusCode != http.StatusNoContent {
				t.Errorf("delete: status %d", res.StatusCode)
			}
		}()
	}
	began := time.Now()
	close(start)
	wg.Wait()
	t.Logf("%d deletes took %s", deletes, time.Since(began))

	stream.waitFor(t, 10*time.Second, func(e []rtEvent) bool { return len(e) >= deletes })
}

// A schema change that queues behind a transaction with deletes may not hang it.
func TestRealtimeRelease_DeleteBehindQueuedSchemaChangeFinishes(t *testing.T) {
	node := rtNodes(t, 1, false)[0]
	app := node.app
	col := rtCollection(t, app, "rt_ddl", "title != ''")
	first := rtSave(t, app, col, map[string]any{"title": "one"})
	second := rtSave(t, app, col, map[string]any{"title": "two"})
	stream := rtConnect(t, node.url, "")
	if st, body, _ := rtSubscribe(t, node.url, stream.clientID, "", "", col.Name+"/*"); st != 204 {
		t.Fatalf("subscribe: %d %s", st, body)
	}
	schema := make(chan error, 1)
	done := make(chan error, 1)
	go func() {
		done <- app.RunInTransaction(func(tx core.App) error {
			if err := rtDelete(tx, col, first.Id); err != nil {
				return err
			}
			go func() {
				// direct SQL has no lock timeout of its own
				_, err := app.NonconcurrentDB().NewQuery("ALTER TABLE rt_ddl ADD COLUMN extra text").Execute()
				schema <- err
			}()
			time.Sleep(2 * time.Second) // let the schema change queue behind this transaction
			return rtDelete(tx, col, second.Id)
		})
	}()

	for _, result := range []chan error{done, schema} {
		select {
		case err := <-result:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(45 * time.Second):
			t.Fatal("the transaction and the schema change did not finish")
		}
	}
}

func rtDelete(tx core.App, col *core.Collection, id string) error {
	record, err := tx.FindRecordById(col.Name, id)
	if err != nil {
		return err
	}
	return tx.Delete(record)
}

// The subscribers of a delete inside a transaction are prepared on one
// connection, also when there are more than fit in a single batch.
func TestRealtimeRelease_DeleteInTransactionWithManySubscribers(t *testing.T) {
	node := rtNodes(t, 1, false)[0]
	app := node.app
	col := rtCollection(t, app, "rt_many", "@request.auth.id != ''")
	record := rtSave(t, app, col, map[string]any{"title": "one"})
	user, err := app.FindAuthRecordByEmail("users", "test@example.com")
	if err != nil {
		t.Fatal(err)
	}

	const subscribers = 400 // several client batches
	received := make(chan struct{}, subscribers)
	for range subscribers {
		client := subscriptions.NewDefaultClient()
		client.Set(apis.RealtimeClientAuthKey, user)
		client.Subscribe(col.Name + "/*")
		app.SubscriptionsBroker().Register(client)
		t.Cleanup(func() { app.SubscriptionsBroker().Unregister(client.Id()) })
		go func() {
			if _, ok := <-client.Channel(); ok {
				received <- struct{}{}
			}
		}()
	}

	done := make(chan error, 1)
	go func() {
		done <- app.RunInTransaction(func(tx core.App) error { return rtDelete(tx, col, record.Id) })
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(60 * time.Second):
		t.Fatal("the delete did not finish")
	}

	deadline := time.After(20 * time.Second)
	for i := range subscribers {
		select {
		case <-received:
		case <-deadline:
			t.Fatalf("%d of %d subscribers received the delete", i, subscribers)
		}
	}
}
