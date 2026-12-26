package apis_test

import (
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/core/cluster"
	"github.com/AbdullahZaher/ruxbase/tools/subscriptions"
)

func expectDiscarded(t *testing.T, client subscriptions.Client) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for !client.IsDiscarded() {
		if time.Now().After(deadline) {
			t.Fatal("a client that may have missed events was not disconnected")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// With the replication source the events arrive only through notifications, so
// the ones published while the LISTEN connection was down are never delivered.
func TestRealtimeReplicationDisconnectsClientsAfterListenReconnect(t *testing.T) {
	app := newClusterTestApps(t, 1)[0]
	app.Cluster().SetRealtimeSource(cluster.RealtimeSourceReplication)
	client := subscriptions.NewDefaultClient()
	app.SubscriptionsBroker().Register(client)

	var killed int
	if err := app.DB().NewQuery(`SELECT count(pg_terminate_backend(pid))::int FROM pg_stat_activity
		WHERE datname = current_database() AND pid <> pg_backend_pid() AND query LIKE 'LISTEN %'`).Row(&killed); err != nil {
		t.Fatal(err)
	}
	if killed == 0 {
		t.Fatal("no LISTEN connection found")
	}
	expectDiscarded(t, client)
}

// Events that still can't be broadcast after the retries are lost for the
// connected clients.
func TestRealtimeReplicationDisconnectsClientsAfterFailedBroadcast(t *testing.T) {
	app := newClusterTestApps(t, 1)[0]
	app.Cluster().SetRealtimeSource(cluster.RealtimeSourceReplication)
	client := subscriptions.NewDefaultClient()
	app.SubscriptionsBroker().Register(client)

	db, ok := app.DB().(*dbx.DB)
	if !ok {
		t.Fatal("expected the main pool")
	}
	if err := app.Cluster().Publish(db, cluster.TopicRealtimeEvents, "rt.missing-event"); err != nil {
		t.Fatal(err)
	}
	expectDiscarded(t, client)
}
