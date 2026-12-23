package apis_test

import (
	"context"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/core"
)

// More simultaneous deletes than pool connections must all finish: a delete
// that runs inside a transaction may not wait for a second connection forever.
func TestRealtimeRelease_ConcurrentDeletesDoNotExhaustThePool(t *testing.T) {
	node := rtNodes(t, 1, false)[0]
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
