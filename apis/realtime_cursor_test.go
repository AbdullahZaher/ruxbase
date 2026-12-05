package apis

import (
	"crypto/sha256"
	"testing"

	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/core/cluster"
	"github.com/AbdullahZaher/ruxbase/tools/subscriptions"
)

func TestRealtimeQueueSuppressesOnlySameJournalFrameInBoundedWindow(t *testing.T) {
	app := core.NewBaseApp(core.BaseAppConfig{})
	client := subscriptions.NewDefaultClient()
	client.Set(realtimeClientRecentJournalKey, cluster.NewEventsDeduplicator(2))
	first := subscriptions.Message{Id: "123_j.one", Name: "items/*"}
	alias := subscriptions.Message{Id: first.Id, Name: "items/one"}
	later := subscriptions.Message{Id: "123_j.two", Name: first.Name}
	if !realtimeQueueRecord(app, client, &first) || realtimeQueueRecord(app, client, &first) ||
		!realtimeQueueRecord(app, client, &alias) || !realtimeQueueRecord(app, client, &later) ||
		!realtimeQueueRecord(app, client, &first) {
		t.Fatal("expected deduplication by event and topic within the configured bound only")
	}
	if got := len(client.Channel()); got != 4 {
		t.Fatalf("queued %d frames, want 4", got)
	}
}

func TestRealtimeQueueDoesNotCreditRejectedReservation(t *testing.T) {
	app := core.NewBaseApp(core.BaseAppConfig{})
	client := subscriptions.NewDefaultClient()
	recent := cluster.NewEventsDeduplicator(2)
	client.Set(realtimeClientRecentJournalKey, recent)
	observer, err := BindRealtimeQualificationObserver(app, nil, RealtimeObserverConfig{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(observer.Unbind)
	ch := client.Channel()
	for range cap(ch) {
		client.Send(subscriptions.Message{Name: "already queued"})
	}
	msg := subscriptions.Message{Id: "123_j.not_admitted", Name: "items/*"}
	realtimeTagLive(app, &msg, "items", "record", "create")
	if realtimeQueueRecord(app, client, &msg) {
		t.Fatal("queue exhaustion was reported as admission")
	}
	if !client.IsDiscarded() {
		t.Fatal("overflow did not close the client")
	}
	obs, ok := observer.Observation(client.Id(), false)
	if !ok || len(obs.Frames) != 1 || obs.Frames[0].Enqueued || obs.Frames[0].Written {
		t.Fatalf("the observer must record only the rejected attempt: %+v", obs.Frames)
	}
	key := sha256.Sum256([]byte(msg.Id + "\x00" + msg.Name))
	if len(recent.Filter([]string{string(key[:])})) != 1 {
		t.Fatal("rejected admission retained a deduplication reservation")
	}
	for frame := range ch {
		if frame.Id == msg.Id {
			t.Fatal("the rejected frame was queued")
		}
	}
}
