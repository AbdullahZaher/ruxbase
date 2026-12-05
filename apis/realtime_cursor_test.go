package apis

import (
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
