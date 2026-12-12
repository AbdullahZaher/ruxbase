package apis_test

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestRealtimeAtomicCaptureRetentionCannotSkipBlockedCapture(t *testing.T) {
	f, _ := newObserverFixture(t, false)
	if err := apis.RealtimePruneBaselineForTest(f.app, []string{f.collection.Name + "/*"}); err != nil {
		t.Fatal(err)
	}
	stream := openObserverSSE(t, f.server.URL, "", f.tokenA, f.tenantA, []string{f.collection.Name + "/*"})
	defer stream.close()
	f.create(t, f.tenantA, "retained anchor")
	anchor := stream.waitFor(func(fr []observerSSEFrame) bool { return len(fr) >= 2 })[1].id
	pool, err := pgxpool.New(context.Background(), f.app.(interface{ DatabaseURL() string }).DatabaseURL())
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	held, err := pool.Begin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer held.Rollback(context.Background())
	if _, err := held.Exec(context.Background(), "SELECT pg_current_xact_id()"); err != nil {
		t.Fatal(err)
	}
	victim := f.create(t, f.tenantA, "blocked capture")
	// The already committed victim is behind the unresolved transaction.
	time.Sleep(100 * time.Millisecond)
	if len(stream.snapshot()) != 2 {
		t.Fatal("frontier bypassed unresolved writer")
	}
	if _, err := f.app.DB().NewQuery("UPDATE _realtime_events SET capture_expires_at=clock_timestamp()-interval '1 second' WHERE record_id={:id}").Bind(dbx.Params{"id": victim}).Execute(); err != nil {
		t.Fatal(err)
	}
	if err := f.app.Cluster().DeleteExpired(); err != nil {
		t.Fatal(err)
	}
	// A fresh baseline after this prune must not inherit the old stream's gap.
	fresh := openObserverSSE(t, f.server.URL, "", f.tokenA, f.tenantA, []string{f.collection.Name + "/*"})
	defer fresh.close()
	if err := held.Commit(context.Background()); err != nil {
		t.Fatal(err)
	}
	later := f.create(t, f.tenantA, "after blocked capture")
	frames := stream.waitFor(func(fr []observerSSEFrame) bool {
		for _, frame := range fr {
			if frame.event == "PB_RESYNC_REQUIRED" {
				return true
			}
		}
		return false
	})
	for _, frame := range frames {
		if strings.Contains(frame.data, later) {
			t.Fatal("old stream advanced beyond pruned capture")
		}
	}
	freshFrames := fresh.waitFor(func(fr []observerSSEFrame) bool { return len(fr) >= 2 })
	if freshFrames[1].event == "PB_RESYNC_REQUIRED" || !strings.Contains(freshFrames[1].data, later) {
		t.Fatalf("fresh baseline inherited historical loss: %+v", freshFrames)
	}
	resumed := openObserverSSE(t, f.server.URL, anchor, f.tokenA, f.tenantA, []string{f.collection.Name + "/*"})
	defer resumed.close()
	resumedFrames := resumed.waitFor(func(fr []observerSSEFrame) bool { return len(fr) >= 2 })
	if resumedFrames[1].event != "PB_RESYNC_REQUIRED" {
		t.Fatalf("exact resume accepted pruned history: %+v", resumedFrames)
	}
}

func TestRealtimeAtomicCapturePruneFenceFailureRollsBackDeletion(t *testing.T) {
	app, col, pool, ctx := atomicRealtimeFixture(t)
	if _, err := pool.Exec(ctx, "INSERT INTO atomic_realtime_records (id) VALUES ('pruned')"); err != nil {
		t.Fatal(err)
	}
	if _, err := app.DB().NewQuery("UPDATE _realtime_events SET capture_expires_at=clock_timestamp()-interval '1 second'; ALTER TABLE _realtime_replay_gaps ADD CONSTRAINT reject_prune_fence CHECK (false)").Execute(); err != nil {
		t.Fatal(err)
	}
	if err := app.Cluster().DeleteExpired(); err == nil {
		t.Fatal("rejected durable fence did not reject pruning")
	}
	if rows := atomicRealtimeRows(t, app, col.Id); len(rows) != 1 {
		t.Fatal("failed fence discarded capture obligation")
	}
	if _, err := app.DB().NewQuery("ALTER TABLE _realtime_replay_gaps DROP CONSTRAINT reject_prune_fence").Execute(); err != nil {
		t.Fatal(err)
	}
	if err := app.Cluster().DeleteExpired(); err != nil {
		t.Fatal(err)
	}
	if rows := atomicRealtimeRows(t, app, col.Id); len(rows) != 0 {
		t.Fatal("successful fenced pruning retained expired payload")
	}
	var marker string
	if err := app.DB().NewQuery("SELECT pruned_id FROM _realtime_replay_gaps WHERE collection_id={:id}").Bind(dbx.Params{"id": col.Id}).Row(&marker); err != nil || marker == "" {
		t.Fatalf("successful pruning lacks durable invalidation: %q %v", marker, err)
	}
}

func TestRealtimeAtomicCaptureConcurrentPruneFencesMonotonic(t *testing.T) {
	app, col, pool, ctx := atomicRealtimeFixture(t)
	for _, id := range []string{"first", "second"} {
		if _, err := pool.Exec(ctx, "INSERT INTO atomic_realtime_records (id) VALUES ($1)", id); err != nil {
			t.Fatal(err)
		}
	}
	var expected string
	if err := app.DB().NewQuery("SELECT id FROM _realtime_events ORDER BY commit_xid DESC,created DESC,id COLLATE \"C\" DESC LIMIT 1").Row(&expected); err != nil {
		t.Fatal(err)
	}
	// Materialize a newer fence first, then prune the older capture through
	// concurrent workers. Neither late processing nor conflict updates may
	// move the recovery boundary backward.
	if _, err := app.DB().NewQuery("UPDATE _realtime_events SET capture_expires_at=clock_timestamp()-interval '1 second' WHERE record_id='second'").Execute(); err != nil {
		t.Fatal(err)
	}
	if err := app.Cluster().DeleteExpired(); err != nil {
		t.Fatal(err)
	}
	if _, err := app.DB().NewQuery("UPDATE _realtime_events SET capture_expires_at=clock_timestamp()-interval '1 second'").Execute(); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			if err := app.Cluster().DeleteExpired(); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	var actual string
	if err := app.DB().NewQuery("SELECT pruned_id FROM _realtime_replay_gaps WHERE collection_id={:id}").Bind(dbx.Params{"id": col.Id}).Row(&actual); err != nil || actual != expected {
		t.Fatalf("concurrent prune watermark regressed: got %q want %q error %v", actual, expected, err)
	}
}
