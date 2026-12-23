package apis

import (
	"sync"

	"github.com/AbdullahZaher/ruxbase/tools/subscriptions"
)

// ruxbase: the prepared delete messages of a client are read, changed and
// written back by concurrent deletes, the sealing and the release, so every such
// sequence holds this lock. The work under it is in memory only.
var realtimeDryCacheMu sync.Mutex

// realtimeInitDryCache creates the entry of the client, if it has none.
func realtimeInitDryCache(client subscriptions.Client, key string) {
	realtimeDryCacheMu.Lock()
	defer realtimeDryCacheMu.Unlock()
	if client.Get(key) == nil {
		client.Set(key, []realtimePendingDelivery{})
	}
}

// realtimeAppendDryCache adds a prepared delete message to the client.
func realtimeAppendDryCache(client subscriptions.Client, key string, delivery realtimePendingDelivery) {
	realtimeDryCacheMu.Lock()
	defer realtimeDryCacheMu.Unlock()
	messages, _ := client.Get(key).([]realtimePendingDelivery)
	client.Set(key, append(messages, delivery))
}

// realtimeTakeDryCache removes the entry of the client and returns its messages.
// It reports false if there are none, including for a collision marker.
func realtimeTakeDryCache(client subscriptions.Client, key string) ([]realtimePendingDelivery, bool) {
	realtimeDryCacheMu.Lock()
	defer realtimeDryCacheMu.Unlock()
	messages, ok := client.Get(key).([]realtimePendingDelivery)
	client.Unset(key) // the collision marker has also done its work once a release row has seen it
	return messages, ok
}

// realtimeMoveDryCache moves the entry of the client to its transaction key and
// reports whether there was one.
func realtimeMoveDryCache(client subscriptions.Client, key, sealed string) bool {
	realtimeDryCacheMu.Lock()
	defer realtimeDryCacheMu.Unlock()
	pending := client.Get(key)
	if pending == nil {
		return false
	}
	client.Unset(key)
	if client.Get(sealed) != nil {
		client.Set(sealed, realtimeSealCollision{})
		return true
	}
	client.Set(sealed, pending)
	return true
}
