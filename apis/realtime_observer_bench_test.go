package apis

import (
	"errors"
	"runtime"
	"testing"

	"github.com/AbdullahZaher/ruxbase/tools/subscriptions"
)

func newBareObserver() *RealtimeObserver {
	return &RealtimeObserver{cfg: RealtimeObserverConfig{MaxConnections: defaultObserverMaxConnections, MaxFramesPerConnection: defaultObserverMaxFrames}, conns: map[string]*observedConnection{}}
}

// BenchmarkRealtimeObserverPerFrame measures the observer's added cost for one delivered frame:
// queue admission plus the post-flush record, i.e. everything it adds on the hot path.
func BenchmarkRealtimeObserverPerFrame(b *testing.B) {
	o := newBareObserver()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		id := "client-" + string(rune('a'+i%26)) // many short connections keep the frame bound out of the way
		msg := &subscriptions.Message{Id: "1796488000000_abcdefghij", Name: "items/*",
			Provenance: &subscriptions.Provenance{Origin: RealtimeOriginLive, CollectionID: "c", RecordID: "r", Op: "update"}}
		o.admitted(id, o.queueAttempt(id, msg))
		o.written(id, msg, nil)
		if i%2000 == 1999 {
			o.mu.Lock()
			o.conns, o.order = map[string]*observedConnection{}, nil
			o.mu.Unlock()
		}
	}
}

// The observer's retained memory is bounded by construction: connections x frames. This pins the
// worst case so a change to either bound or to the frame size is noticed.
func TestRealtimeObserverWorstCaseMemoryIsBounded(t *testing.T) {
	o := newBareObserver()
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	for c := 0; c < defaultObserverMaxConnections+10; c++ { // overflow: evictions must keep it bounded
		id := "client-" + string(rune('A'+c%50)) + string(rune('a'+c/50))
		for f := 0; f < defaultObserverMaxFrames+10; f++ {
			msg := &subscriptions.Message{Id: "1796488000000_abcdefghij", Name: "obs_items/*",
				Provenance: &subscriptions.Provenance{Origin: RealtimeOriginLive, CollectionID: "pbc_0123456789", RecordID: "abcdefghijklmno", Op: "update"}}
			o.admitted(id, o.queueAttempt(id, msg))
			o.written(id, msg, errors.New("x"))
		}
		o.closed2(id)
	}
	runtime.GC()
	runtime.ReadMemStats(&after)
	held := int64(after.HeapAlloc) - int64(before.HeapAlloc)
	if len(o.conns) > defaultObserverMaxConnections {
		t.Fatalf("connections not bounded: %d", len(o.conns))
	}
	t.Logf("worst-case retained heap ~%d MiB for %d connections x %d frames", held>>20, len(o.conns), defaultObserverMaxFrames)
	if held > 128<<20 {
		t.Fatalf("observer worst-case memory %d MiB exceeds the 128 MiB budget", held>>20)
	}
}

// closed2 marks a connection closed without a database (journal position unavailable), for tests.
func (o *RealtimeObserver) closed2(clientID string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if c := o.conns[clientID]; c != nil {
		c.obs.Closed = true
	}
}
