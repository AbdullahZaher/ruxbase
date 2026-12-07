package apis_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tools/logger"
)

// A journal row written by another cluster (a restored backup) has a transaction
// id above anything this cluster has assigned. It must neither hold live
// delivery back nor be accepted as a replay anchor.
func TestRealtimeForeignClusterJournalRowsDoNotStallOrReorder(t *testing.T) {
	f, _ := newObserverFixture(t, false)
	topics := []string{f.collection.Name + "/*"}
	first := openObserverSSE(t, f.server.URL, "", f.tokenA, f.tenantA, topics)
	defer first.close()
	if _, err := f.app.DB().NewQuery(`INSERT INTO public._realtime_events (id, source, op, collection_id, record_id, commit_xid)
		VALUES ('rt.foreignrow00001', 'hooks', 'create', {:c}, 'foreignrec00001', '9000000000000000000'::xid8)`).
		Bind(map[string]any{"c": f.collection.Id}).Execute(); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	id := f.create(t, f.tenantA, "after foreign row")
	frames := first.waitFor(func(fr []observerSSEFrame) bool { return len(fr) >= 2 })
	if !strings.Contains(frames[1].data, id) {
		t.Fatalf("live delivery was held back by a foreign row: %+v", frames)
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("a foreign row delayed live delivery by %v", d)
	}
	first.close()
	// A cursor that names the foreign row cannot be ordered against this cluster's rows.
	second := openObserverSSE(t, f.server.URL, fmt.Sprintf("%d_j.rt.foreignrow00001", time.Now().UnixMilli()), f.tokenA, f.tenantA, topics)
	defer second.close()
	got := second.waitFor(func(fr []observerSSEFrame) bool { return len(fr) >= 2 })
	if got[1].event != "PB_RESYNC_REQUIRED" || !strings.Contains(got[1].data, "replay_unavailable") {
		t.Fatalf("a foreign anchor must require a resync, got %+v", got)
	}
}

func TestRealtimeExactReplayOrdersXIDsAcrossDecimalWidth(t *testing.T) {
	f, observer := newObserverFixture(t, true)
	var ids [4]string
	for i := range ids {
		ids[i] = f.create(t, f.tenantA, fmt.Sprintf("record-%d", i))
	}
	// Isolate the recorded mutation history from the fixture's own journal rows.
	if _, err := f.app.DB().NewQuery(`DELETE FROM public._realtime_events`).Execute(); err != nil {
		t.Fatal(err)
	}
	var cursor string
	for i, id := range ids {
		var ms int64
		journalID := fmt.Sprintf("rt.xid-width-%d", i)
		err := f.app.DB().NewQuery(`
			INSERT INTO public._realtime_events (id, source, op, collection_id, record_id, commit_xid)
			VALUES ({:id}, 'hooks', 'create', {:collection}, {:record}, {:xid}::text::xid8)
			RETURNING floor(extract(epoch FROM created) * 1000)::bigint
		`).Bind(map[string]any{"id": journalID, "collection": f.collection.Id, "record": id, "xid": fmt.Sprint(98 + i)}).Row(&ms)
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			cursor = fmt.Sprintf("%d_j.%s", ms, journalID)
		}
	}
	stream := openObserverSSE(t, f.server.URL, cursor, f.tokenA, f.tenantA, []string{f.collection.Name + "/*"})
	defer stream.close()
	obs, found := observer.Observation(stream.clientID, false)
	if !found || obs.BindJournal.Xid != "101" {
		t.Fatalf("replay fence = %+v; xid8 101 must sort after 99", obs.BindJournal)
	}
	frames := stream.waitFor(func(fr []observerSSEFrame) bool { return len(fr) >= len(ids) })
	for i := 1; i < len(ids); i++ {
		if !strings.Contains(frames[i].data, ids[i]) {
			t.Fatalf("replay frame %d is out of journal order: %+v", i, frames[i])
		}
	}
}

// The warning about a stalled journal write must reach the log table: a batch that the log writer
// cannot encode is dropped together with every other entry in it.
func TestRealtimeStallWarningIsPersisted(t *testing.T) {
	f, _ := newObserverFixture(t, false)
	settings, err := f.app.Settings().Clone()
	if err != nil {
		t.Fatal(err)
	}
	settings.Logs.MaxDays = 2
	if err := f.app.Save(settings); err != nil {
		t.Fatal(err)
	}
	apis.RealtimeWarnStalled(f.app, 6*time.Second)
	handler, ok := f.app.Logger().Handler().(*logger.BatchHandler)
	if !ok {
		t.Fatalf("unexpected logger handler %T", f.app.Logger().Handler())
	}
	if err := handler.WriteAll(context.Background()); err != nil {
		t.Fatal(err)
	}
	// the log writer persists the batch from its own goroutine
	var n int
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline) && n == 0; time.Sleep(20 * time.Millisecond) {
		if err := f.app.LogQuery().Select("count(*)").AndWhere(dbx.NewExp("message LIKE {:m}", dbx.Params{"m": "Realtime delivery is held%"})).Row(&n); err != nil {
			t.Fatal(err)
		}
	}
	if n != 1 {
		t.Fatalf("the stall warning was not persisted: count=%d", n)
	}
}

// A journal insert that never finishes holds later rows back (they are not
// delivered out of order), and its end by rollback or by the loss of its backend
// releases them. The writer whose insert failed records a gap and still delivers
// its own event on a cursor that can never be used to resume.
func TestRealtimeStalledJournalInsertIsHeldThenReleasedAfterRollbackOrTermination(t *testing.T) {
	for _, mode := range []string{"backend terminated", "transaction rolled back"} {
		t.Run(mode, func(t *testing.T) {
			f, _ := newObserverFixture(t, false)
			body := "PERFORM pg_advisory_xact_lock(825236);"
			if mode == "transaction rolled back" {
				body += " RAISE EXCEPTION 'journal insert rolled back';"
			}
			if _, err := f.app.DB().NewQuery(fmt.Sprintf(`
				CREATE FUNCTION stall_journal_insert() RETURNS trigger LANGUAGE plpgsql AS $$
				BEGIN
					IF NEW.record_id = 'stalledrecord01' THEN %s END IF;
					RETURN NEW;
				END $$;
				CREATE TRIGGER stall_journal_insert BEFORE INSERT ON public._realtime_events
				FOR EACH ROW EXECUTE FUNCTION stall_journal_insert();`, body)).Execute(); err != nil {
				t.Fatal(err)
			}
			topics := []string{f.collection.Name + "/*"}
			first := openObserverSSE(t, f.server.URL, "", f.tokenA, f.tenantA, topics)
			defer first.close()

			ready, release := make(chan struct{}), make(chan struct{})
			var once sync.Once
			unlock := func() { once.Do(func() { close(release) }) }
			defer unlock()
			holderDone := make(chan error, 1)
			go func() {
				holderDone <- f.app.RunInTransaction(func(tx core.App) error {
					if _, err := tx.DB().NewQuery("SELECT pg_advisory_xact_lock(825236)").Execute(); err != nil {
						return err
					}
					close(ready)
					<-release
					return nil
				})
			}()
			<-ready
			stalled := core.NewRecord(f.collection)
			stalled.Id = "stalledrecord01"
			stalled.Set(core.TenantIdField, f.tenantA)
			stalledDone := make(chan error, 1)
			go func() { stalledDone <- f.app.Save(stalled) }()
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			var pid int
			for {
				err := f.app.ConcurrentDB().NewQuery(`SELECT coalesce((SELECT pid FROM pg_locks WHERE locktype = 'advisory' AND objid = 825236 AND NOT granted LIMIT 1), 0)`).WithContext(ctx).Row(&pid)
				if err != nil {
					t.Fatal(err)
				}
				if pid != 0 {
					break
				}
				time.Sleep(time.Millisecond)
			}
			laterDone := make(chan string, 1)
			go func() { laterDone <- f.create(t, f.tenantA, "behind the stalled insert") }()
			time.Sleep(600 * time.Millisecond)
			if n := len(first.snapshot()); n != 1 {
				t.Fatalf("a later row crossed an unresolved journal insert (%d frames)", n)
			}
			if mode == "backend terminated" {
				if _, err := f.app.ConcurrentDB().NewQuery("SELECT pg_terminate_backend({:pid})").Bind(map[string]any{"pid": pid}).Execute(); err != nil {
					t.Fatal(err)
				}
			} else {
				unlock() // the lock is granted, the trigger raises, the insert rolls back
			}
			later := <-laterDone
			frames := first.waitFor(func(fr []observerSSEFrame) bool { return len(fr) >= 3 })
			joined := ""
			for _, fr := range frames {
				joined += fr.data
			}
			if !strings.Contains(joined, later) || !strings.Contains(joined, "stalledrecord01") {
				t.Fatalf("both records must be delivered after the stalled insert ended: %+v", frames)
			}
			unlock()
			<-holderDone
			if err := <-stalledDone; err != nil {
				t.Fatalf("a failed journal insert must not fail the committed write: %v", err)
			}
			var gaps int
			if err := f.app.DB().NewQuery("SELECT count(*) FROM public._realtime_replay_gaps WHERE collection_id = {:c}").Bind(map[string]any{"c": f.collection.Id}).Row(&gaps); err != nil || gaps != 1 {
				t.Fatalf("the failed journal insert must record a replay gap: %d %v", gaps, err)
			}
			// The stalled row's frame carries a cursor that cannot resume: resuming
			// from it is an explicit resync, never a silent skip.
			var unbacked string
			for _, fr := range frames {
				if strings.Contains(fr.data, "stalledrecord01") {
					unbacked = fr.id
				}
			}
			second := openObserverSSE(t, f.server.URL, unbacked, f.tokenA, f.tenantA, topics)
			defer second.close()
			got := second.waitFor(func(fr []observerSSEFrame) bool { return len(fr) >= 2 })
			if got[1].event != "PB_RESYNC_REQUIRED" {
				t.Fatalf("resuming from the unbacked cursor must require a resync: %+v", got)
			}
		})
	}
}

// Rolling the journal migration back keeps every journal row and a later upgrade
// restores the ordering column (existing rows keep transaction id 0).
func TestRealtimeCommitFenceMigrationRollbackPreservesRowsAndReapplies(t *testing.T) {
	f, _ := newObserverFixture(t, false)
	f.create(t, f.tenantA, "before rollback")
	count := func() (n int) {
		if err := f.app.DB().NewQuery("SELECT count(*) FROM public._realtime_events").Row(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := count()
	hasColumn := func() (ok bool) {
		if err := f.app.DB().NewQuery(`SELECT EXISTS (SELECT 1 FROM information_schema.columns WHERE table_name = '_realtime_events' AND column_name = 'commit_xid')`).Row(&ok); err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if !hasColumn() || before == 0 {
		t.Fatalf("precondition: column=%v rows=%d", hasColumn(), before)
	}
	runner := core.NewMigrationsRunner(f.app, core.SystemMigrations)
	if reverted, err := runner.Down(1); err != nil || len(reverted) != 1 || !strings.Contains(reverted[0], "1762500000") {
		t.Fatalf("expected to revert the commit fence migration, got %v %v", reverted, err)
	}
	if hasColumn() || count() != before {
		t.Fatalf("rollback must drop only the ordering column: column=%v rows %d -> %d", hasColumn(), before, count())
	}
	if _, err := runner.Up(); err != nil {
		t.Fatal(err)
	}
	var zero int
	if err := f.app.DB().NewQuery("SELECT count(*) FROM public._realtime_events WHERE commit_xid = '0'::xid8").Row(&zero); err != nil || !hasColumn() || zero != before {
		t.Fatalf("re-applied migration: column=%v legacy rows=%d of %d err=%v", hasColumn(), zero, before, err)
	}
	// New rows are ordered again.
	f.create(t, f.tenantA, "after reapply")
	var fenced int
	if err := f.app.DB().NewQuery("SELECT count(*) FROM public._realtime_events WHERE commit_xid > '0'::xid8").Row(&fenced); err != nil || fenced != 1 {
		t.Fatalf("new rows must carry a transaction id: %d %v", fenced, err)
	}
}

// A client that subscribes while a delete is between its commit and the release of its journal row
// had no pre-authorized message for that delete. It must still receive it.
func TestRealtimeDeleteReachesAClientThatSubscribedBeforeItsRelease(t *testing.T) {
	for _, variant := range []string{"connected after the delete committed", "connected before, subscribed after the delete was authorized"} {
		t.Run(variant, func(t *testing.T) {
			deleteReachesLateSubscriber(t, variant == "connected before, subscribed after the delete was authorized")
		})
	}
}

func deleteReachesLateSubscriber(t *testing.T, connectFirst bool) {
	f, _ := newObserverFixture(t, false)
	rid := f.create(t, f.tenantA, "to be deleted")
	if _, err := f.app.DB().NewQuery(fmt.Sprintf(`
		CREATE FUNCTION stall_delete_journal() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN IF NEW.op = 'delete' AND NEW.record_id = '%s' THEN PERFORM pg_advisory_xact_lock(825237); END IF; RETURN NEW; END $$;
		CREATE TRIGGER stall_delete_journal BEFORE INSERT ON public._realtime_events
		FOR EACH ROW EXECUTE FUNCTION stall_delete_journal();`, rid)).Execute(); err != nil {
		t.Fatal(err)
	}
	topics := []string{f.collection.Name + "/*"}
	early := openObserverSSE(t, f.server.URL, "", f.tokenA, f.tenantA, topics)
	defer early.close()
	var pre *observerSSEConn
	if connectFirst {
		pre = openObserverSSE(t, f.server.URL, "", f.tokenA, f.tenantA, nil) // registered, not yet subscribed
		defer pre.close()
	}
	ready, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	unlock := func() { once.Do(func() { close(release) }) }
	defer unlock()
	holderDone := make(chan error, 1)
	go func() {
		holderDone <- f.app.RunInTransaction(func(tx core.App) error {
			if _, err := tx.DB().NewQuery("SELECT pg_advisory_xact_lock(825237)").Execute(); err != nil {
				return err
			}
			close(ready)
			<-release
			return nil
		})
	}()
	<-ready
	record, err := f.app.FindRecordById(f.collection, rid)
	if err != nil {
		t.Fatal(err)
	}
	deleted := make(chan error, 1)
	go func() { deleted <- f.app.Delete(record) }()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for {
		var waiting bool
		if err := f.app.ConcurrentDB().NewQuery(`SELECT EXISTS (SELECT FROM pg_locks WHERE locktype = 'advisory' AND objid = 825237 AND NOT granted)`).WithContext(ctx).Row(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
		time.Sleep(time.Millisecond)
	}
	late := pre
	if connectFirst {
		body, _ := json.Marshal(map[string]any{"clientId": pre.clientID, "subscriptions": topics})
		req, _ := http.NewRequest(http.MethodPost, f.server.URL+"/api/realtime", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", f.tokenA)
		req.Header.Set("X-Tenant-Id", f.tenantA)
		if resp, err := http.DefaultClient.Do(req); err != nil || resp.StatusCode != http.StatusNoContent {
			t.Fatalf("late subscribe failed: %v %v", err, resp)
		}
	} else {
		late = openObserverSSE(t, f.server.URL, "", f.tokenA, f.tenantA, topics) // after the delete committed, before its release
		defer late.close()
	}
	unlock()
	<-holderDone
	if err := <-deleted; err != nil {
		t.Fatal(err)
	}
	hasDelete := func(fr []observerSSEFrame) bool {
		for _, frame := range fr {
			if strings.Contains(frame.data, `"action":"delete"`) && strings.Contains(frame.data, rid) {
				return true
			}
		}
		return false
	}
	early.waitFor(func(fr []observerSSEFrame) bool { return hasDelete(fr) })
	late.waitFor(func(fr []observerSSEFrame) bool { return hasDelete(fr) })
}
