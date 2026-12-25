package apis

import (
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tools/subscriptions"
)

// A request held by the replay gate is dropped with its subscription; the other
// subscription of the collection still gets one.
func TestRealtimeHeldDeleteResyncSurvivesUnsubscribe(t *testing.T) {
	app := core.NewBaseApp(core.BaseAppConfig{})
	collection := core.NewBaseCollection("held_items")
	open := ""
	collection.ListRule, collection.ViewRule = &open, &open
	record := core.NewRecord(collection)
	record.Id = "helditemaaaaaa1"

	client := subscriptions.NewDefaultClient()
	app.SubscriptionsBroker().Register(client)
	defer app.SubscriptionsBroker().Unregister(client.Id())
	gate := &realtimeGate{holding: true, deadline: time.Now().Add(time.Minute)}
	client.Set(realtimeClientGateKey, gate)
	client.Subscribe(collection.Name+"/*", collection.Name+"/"+record.Id)

	delivery, err := realtimeRecordDeliverer(app, "delete", record, false,
		func(*core.Record, *core.RequestInfo, *string) (bool, error) {
			return false, errRealtimeSnapshotIncomplete
		}, "", &realtimeJournalKey{Xid: 7}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := realtimeFanOut(app, []realtimeClientDelivery{delivery}, false); err != nil {
		t.Fatal(err)
	}

	if len(gate.held) == 0 {
		t.Fatal("expected held requests")
	}
	client.Unsubscribe(gate.held[0].sub)
	gate.release(app, client)

	if got := len(client.Channel()); got != 1 {
		t.Fatalf("expected the request of the remaining subscription, got %d", got)
	}
}
