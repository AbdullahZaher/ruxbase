package apis_test

import (
	"strings"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/tests"
	"github.com/AbdullahZaher/ruxbase/tools/subscriptions"
)

// The release loop must outlive a long run of errors (e.g. a database outage)
// and deliver the retained rows once reads work again.
func TestRealtimeReleaseRecoversAfterRepeatedReadErrors(t *testing.T) {
	f, _ := newObserverFixture(t, false)
	stream := openObserverSSE(t, f.server.URL, "", f.tokenA, f.tenantA, []string{f.collection.Name + "/*"})
	defer stream.close()

	rename := func(from, to string) {
		t.Helper()
		if _, err := f.app.DB().NewQuery("ALTER TABLE public." + from + " RENAME TO " + to).Execute(); err != nil {
			t.Fatal(err)
		}
	}
	// only the release loop reads the pruned-history markers on this path
	rename("_realtime_replay_gaps", "_realtime_replay_gaps_broken")
	time.Sleep(13 * time.Second) // longer than the former 20 errors limit

	start := time.Now()
	missed := f.create(t, f.tenantA, "written while failing")
	if d := time.Since(start); d > time.Second {
		t.Errorf("a write waited %v for a failing release loop", d)
	}
	rename("_realtime_replay_gaps_broken", "_realtime_replay_gaps")

	later := f.create(t, f.tenantA, "written after recovery")
	frames := stream.waitFor(func(fr []observerSSEFrame) bool { return len(fr) >= 3 })
	if !strings.Contains(frames[1].data, missed) || !strings.Contains(frames[2].data, later) {
		t.Fatalf("expected both records in order, got %+v", frames)
	}
}

// A release loop that could not start (database unavailable at bind) starts by
// itself later, and disconnects the clients that may have missed events.
func TestRealtimeReleaseStartsAfterFailedBind(t *testing.T) {
	app, err := tests.NewEmptyTestApp()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Cleanup)
	rename := func(from, to string) {
		t.Helper()
		if _, err := app.DB().NewQuery("ALTER TABLE public." + from + " RENAME TO " + to).Execute(); err != nil {
			t.Fatal(err)
		}
	}
	rename("_realtime_replay_gaps", "_realtime_replay_gaps_broken")
	if _, err := apis.NewRouter(app); err != nil {
		t.Fatal(err)
	}
	client := subscriptions.NewDefaultClient()
	app.SubscriptionsBroker().Register(client)
	rename("_realtime_replay_gaps_broken", "_realtime_replay_gaps")

	deadline := time.Now().Add(10 * time.Second)
	for !client.IsDiscarded() {
		if time.Now().After(deadline) {
			t.Fatal("the client connected before the release started was not disconnected")
		}
		time.Sleep(20 * time.Millisecond)
	}
}
