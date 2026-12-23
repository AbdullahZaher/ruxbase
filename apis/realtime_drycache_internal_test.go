package apis

import (
	"sync"
	"testing"

	"github.com/AbdullahZaher/ruxbase/tools/subscriptions"
)

// Concurrent deletes of one record id append to the same client entry.
func TestRealtimeDryCacheKeepsConcurrentAppends(t *testing.T) {
	const writers = 200
	client := subscriptions.NewDefaultClient()

	start := make(chan struct{})
	var wg sync.WaitGroup
	for range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			realtimeAppendDryCache(client, "delete/x/1", realtimePendingDelivery{})
		}()
	}
	close(start)
	wg.Wait()

	if got := len(client.Get("delete/x/1").([]realtimePendingDelivery)); got != writers {
		t.Fatalf("kept %d of %d messages", got, writers)
	}
}
