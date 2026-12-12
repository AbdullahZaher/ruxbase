package apis_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
	"github.com/jackc/pgx/v5/pgproto3"
	"github.com/jackc/pgx/v5/pgxpool"
)

// SQL deliberately bypasses Go's after-success hooks. A committed mutation must
// already have durable history even if its writer disappears before any hook or
// notification runs. These tests exercise the same database boundary used by
// API, synchronization, bulk, RPC and extension writes to collection tables.
func atomicRealtimeFixture(t *testing.T) (*tests.TestApp, *core.Collection, *pgxpool.Pool, context.Context) {
	t.Helper()
	if os.Getenv(tests.TestDatabaseURLEnv) == "" {
		t.Skip("RUXBASE_TEST_URL not configured")
	}
	app, err := tests.NewEmptyTestApp()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Cleanup)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	pool, err := pgxpool.New(ctx, app.DatabaseURL())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	col := core.NewBaseCollection("atomic_realtime_records")
	col.Fields.Add(&core.TextField{Name: "label"})
	if err := app.Save(col); err != nil {
		t.Fatal(err)
	}
	return app, col, pool, ctx
}

type atomicRealtimeRow struct {
	Operation string `db:"op"`
	RecordID  string `db:"record_id"`
	Snapshot  string `db:"snapshot"`
	Xid       string `db:"xid"`
}

func atomicRealtimeRows(t *testing.T, app core.App, collection string) []atomicRealtimeRow {
	t.Helper()
	var rows []atomicRealtimeRow
	err := app.ConcurrentDB().NewQuery(`SELECT op, record_id,
		coalesce(snapshot::text, '') AS snapshot, commit_xid::text AS xid
		FROM public._realtime_events WHERE collection_id = {:c} AND source = 'hooks'
		ORDER BY commit_xid, created, id COLLATE "C"`).Bind(dbx.Params{"c": collection}).All(&rows)
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

func TestRealtimeAtomicCaptureSurvivesWriterLossWithoutPublication(t *testing.T) {
	app, col, pool, ctx := atomicRealtimeFixture(t)
	// No realtime router is bound. There is no hook publisher or local frontier
	// available to repair history after this writer connection has closed.
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	_, err = conn.Exec(ctx, `INSERT INTO public.atomic_realtime_records (id, label) VALUES ('committed', 'before crash')`)
	if err != nil {
		conn.Release()
		t.Fatal(err)
	}
	if err := conn.Hijack().Close(ctx); err != nil {
		t.Fatal(err)
	}
	rows := atomicRealtimeRows(t, app, col.Id)
	if len(rows) != 1 || rows[0].Operation != "create" || rows[0].RecordID != "committed" || rows[0].Xid == "0" {
		t.Fatalf("record commit lacked atomic durable history before publication: %+v", rows)
	}
	if _, err := pool.Exec(ctx, `UPDATE public.atomic_realtime_records SET label = 'after restart' WHERE id = 'committed';
		DELETE FROM public.atomic_realtime_records WHERE id = 'committed'`); err != nil {
		t.Fatal(err)
	}
	rows = atomicRealtimeRows(t, app, col.Id)
	if len(rows) != 3 || rows[1].Operation != "update" || rows[2].Operation != "delete" {
		t.Fatalf("SQL mutations were missing or captured more than once: %+v", rows)
	}
	var deleted map[string]any
	if err := json.Unmarshal([]byte(rows[2].Snapshot), &deleted); err != nil || deleted["id"] != "committed" || deleted["label"] != "after restart" {
		t.Fatalf("delete capture lacks the final authorized snapshot: %s (%v)", rows[2].Snapshot, err)
	}
}

func TestRealtimeAtomicCaptureFailureRollsBackSourceMutation(t *testing.T) {
	app, col, pool, ctx := atomicRealtimeFixture(t)
	if _, err := pool.Exec(ctx, `ALTER TABLE public._realtime_events ADD CONSTRAINT reject_atomic_capture CHECK (record_id <> 'blocked')`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO public.atomic_realtime_records (id, label) VALUES ('blocked', 'must roll back')`); err == nil {
		t.Fatal("source write committed despite rejected durable journal insert")
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM public.atomic_realtime_records WHERE id = 'blocked'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("failed capture left a committed source row: count=%d error=%v", n, err)
	}
	if got := atomicRealtimeRows(t, app, col.Id); len(got) != 0 {
		t.Fatalf("failed transaction left history: %+v", got)
	}
	if _, err := pool.Exec(ctx, `ALTER TABLE public._realtime_events DROP CONSTRAINT reject_atomic_capture;
		INSERT INTO public.atomic_realtime_records (id, label) VALUES ('blocked', 'recovered')`); err != nil {
		t.Fatal(err)
	}
	if got := atomicRealtimeRows(t, app, col.Id); len(got) != 1 {
		t.Fatalf("retry did not create one durable obligation: %+v", got)
	}
}

func TestRealtimeAtomicCaptureTransactionAndSavepointRollback(t *testing.T) {
	app, col, pool, ctx := atomicRealtimeFixture(t)
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if _, err := tx.Exec(ctx, `INSERT INTO public.atomic_realtime_records (id, label) VALUES ('aborted', 'uncommitted')`); err != nil {
		t.Fatal(err)
	}
	if got := atomicRealtimeRows(t, app, col.Id); len(got) != 0 {
		t.Fatalf("uncommitted obligation escaped: %+v", got)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `BEGIN;
		INSERT INTO public.atomic_realtime_records (id, label) VALUES ('kept', 'committed');
		SAVEPOINT mutation;
		INSERT INTO public.atomic_realtime_records (id, label) VALUES ('savepoint_abort', 'must disappear');
		UPDATE public.atomic_realtime_records SET label = 'must disappear' WHERE id = 'kept';
		ROLLBACK TO SAVEPOINT mutation;
		COMMIT`); err != nil {
		t.Fatal(err)
	}
	rows := atomicRealtimeRows(t, app, col.Id)
	if len(rows) != 1 || rows[0].RecordID != "kept" || rows[0].Operation != "create" {
		t.Fatalf("rolled-back mutation produced a committed obligation: %+v", rows)
	}
}

func TestRealtimeAtomicCaptureOutOfOrderCommitsRespectHorizon(t *testing.T) {
	app, col, pool, ctx := atomicRealtimeFixture(t)
	early, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer early.Rollback(ctx) //nolint:errcheck
	if _, err := early.Exec(ctx, `INSERT INTO public.atomic_realtime_records (id, label) VALUES ('early', 'not yet committed')`); err != nil {
		t.Fatal(err)
	}
	var earlyXid string
	if err := early.QueryRow(ctx, `SELECT pg_current_xact_id()::text`).Scan(&earlyXid); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO public.atomic_realtime_records (id, label) VALUES ('later', 'committed first')`); err != nil {
		t.Fatal(err)
	}
	rows := atomicRealtimeRows(t, app, col.Id)
	if len(rows) != 1 || rows[0].RecordID != "later" {
		t.Fatalf("unexpected visibility before early commit: %+v", rows)
	}
	horizon, _, err := apis.RealtimeJournalHorizons(app.ConcurrentDB())
	if err != nil {
		t.Fatal(err)
	}
	h, err := strconv.ParseUint(horizon, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	x, err := strconv.ParseUint(earlyXid, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	if h > x {
		t.Fatalf("horizon %d crossed unresolved mutation transaction %d", h, x)
	}
	if err := early.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	rows = atomicRealtimeRows(t, app, col.Id)
	if len(rows) != 2 || rows[0].RecordID != "early" || rows[1].RecordID != "later" || rows[0].Xid != earlyXid {
		t.Fatalf("capture was ordered independently from its source transaction: %+v", rows)
	}
}

func TestRealtimeAtomicCaptureBulkAndNativeCascade(t *testing.T) {
	app, col, pool, ctx := atomicRealtimeFixture(t)
	child := core.NewBaseCollection("atomic_realtime_children")
	child.Fields.Add(&core.TextField{Name: "parent_id"})
	if err := app.Save(child); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `ALTER TABLE public.atomic_realtime_children ADD CONSTRAINT atomic_parent_fk
		FOREIGN KEY (parent_id) REFERENCES public.atomic_realtime_records(id) ON DELETE CASCADE;
		INSERT INTO public.atomic_realtime_records (id, label) VALUES ('p1', 'one'), ('p2', 'two');
		INSERT INTO public.atomic_realtime_children (id, parent_id) VALUES ('c1', 'p1'), ('c2', 'p2');
		DELETE FROM public.atomic_realtime_records`); err != nil {
		t.Fatal(err)
	}
	for _, c := range []*core.Collection{col, child} {
		rows := atomicRealtimeRows(t, app, c.Id)
		if len(rows) != 4 {
			t.Fatalf("bulk/cascade capture count for %s: %+v", c.Name, rows)
		}
		counts := map[string]int{}
		for _, row := range rows {
			counts[row.Operation+":"+row.RecordID]++
		}
		for _, row := range rows {
			if counts[row.Operation+":"+row.RecordID] != 1 || (row.Operation != "create" && row.Operation != "delete") {
				t.Fatalf("missing or duplicate cascade obligation: %+v", rows)
			}
		}
	}
}

func TestRealtimeAtomicCaptureUnhookedSQLConnectedAndReconnect(t *testing.T) {
	f, _ := newObserverFixture(t, false)
	f.app.OnRecordEnrich(f.collection.Name).BindFunc(func(e *core.RecordEnrichEvent) error {
		if e.RequestInfo != nil && e.RequestInfo.Context == core.RequestInfoContextRealtime && e.Record.IsNew() {
			return fmt.Errorf("committed capture reconstructed an unsaved record")
		}
		return e.Next()
	})
	topics := []string{f.collection.Name + "/*"}
	first := openObserverSSE(t, f.server.URL, "", f.tokenA, f.tenantA, topics)
	defer first.close()
	seed := f.create(t, f.tenantA, "replay seed")
	cursor := first.waitFor(func(rows []observerSSEFrame) bool { return len(rows) >= 2 && strings.Contains(rows[1].data, seed) })[1].id
	// These writes never execute a Go publication callback or register a local
	// frontier entry. Discovery and recovery must use the committed journal.
	if _, err := f.app.DB().NewQuery(`INSERT INTO public.obs_items (id, tenant_id, label)
		VALUES ('sql_own', {:own}, 'own SQL mutation'), ('sql_foreign', {:foreign}, 'foreign SQL mutation')`).
		Bind(dbx.Params{"own": f.tenantA, "foreign": f.tenantB}).Execute(); err != nil {
		t.Fatal(err)
	}
	frames := first.waitFor(func(rows []observerSSEFrame) bool {
		for _, row := range rows {
			if strings.Contains(row.data, "sql_own") {
				return true
			}
		}
		return false
	})
	for _, row := range frames {
		if strings.Contains(row.data, "sql_foreign") {
			t.Fatal("unhooked SQL delivery crossed tenant boundary")
		}
	}
	second := openObserverSSE(t, f.server.URL, cursor, f.tokenA, f.tenantA, topics)
	defer second.close()
	frames = second.waitFor(func(rows []observerSSEFrame) bool {
		for _, row := range rows {
			if strings.Contains(row.data, "sql_own") {
				return true
			}
		}
		return false
	})
	for _, row := range frames {
		if strings.Contains(row.data, "sql_foreign") || row.event == "PB_RESYNC_REQUIRED" {
			t.Fatalf("durable unhooked SQL mutation could not be safely replayed: %s", fmt.Sprint(frames))
		}
	}
}

func TestRealtimeAtomicCaptureRetentionStartsAfterCommitDiscovery(t *testing.T) {
	app, col, pool, ctx := atomicRealtimeFixture(t)
	if _, err := pool.Exec(ctx, `INSERT INTO public.atomic_realtime_records (id, label) VALUES ('long_tx', 'committed');
 UPDATE public._realtime_events SET created = now() - interval '1 day' WHERE record_id = 'long_tx'`); err != nil {
		t.Fatal(err)
	}
	if err := app.Cluster().DeleteExpired(); err != nil {
		t.Fatal(err)
	}
	rows := atomicRealtimeRows(t, app, col.Id)
	if len(rows) != 1 {
		t.Fatal("newly observed committed capture expired by transaction start time")
	}
	var retained bool
	if err := app.DB().NewQuery("SELECT capture_expires_at > now() FROM _realtime_events WHERE record_id = 'long_tx'").Row(&retained); err != nil || !retained {
		t.Fatalf("capture retention not initialized: %v %v", retained, err)
	}
}

// Enabled only in a fresh, isolated PostgreSQL runner owned by this test.
func TestRealtimeAtomicCapturePostgreSQLImmediateCrash(t *testing.T) {
	data := os.Getenv("RUXBASE_TEST_ATOMIC_CRASH_DATA")
	if data != "/scratch/pgdata" {
		t.Skip("isolated PostgreSQL crash runner required")
	}
	app, col, pool, ctx := atomicRealtimeFixture(t)
	pool.Close()
	for i := 0; i < 2; i++ {
		id := fmt.Sprintf("crash_%d", i)
		writer, err := pgxpool.New(ctx, app.DatabaseURL())
		if err != nil {
			t.Fatal(err)
		}
		_, err = writer.Exec(ctx, "INSERT INTO public.atomic_realtime_records(id,label) VALUES ($1,'before publication')", id)
		writer.Close()
		if err != nil {
			t.Fatal(err)
		}
		for _, args := range [][]string{{"-D", data, "-m", "immediate", "-w", "stop"}, {"-D", data, "-l", "/scratch/restart.log", "-o", "-c listen_addresses='' -c unix_socket_directories=/tmp -c wal_level=logical -c max_replication_slots=32 -c max_wal_senders=32", "-w", "start"}} {
			command := exec.CommandContext(ctx, "pg_ctl", args...)
			command.Env = []string{"PATH=" + filepath.Dir(command.Path) + ":/usr/bin:/bin", "HOME=/scratch/home"}
			if output, err := command.CombinedOutput(); err != nil {
				restartLog, _ := os.ReadFile("/scratch/restart.log")
				t.Fatalf("database crash/recovery: %v %s %s", err, output, restartLog)
			}
		}
		// The old sockets were reset; re-open a connection without any publisher.
		peer, err := pgxpool.New(ctx, app.DatabaseURL())
		if err != nil {
			t.Fatal(err)
		}
		var captured bool
		err = peer.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM public.atomic_realtime_records r JOIN public._realtime_events e ON e.record_id=r.id WHERE r.id=$1 AND e.collection_id=$2 AND e.snapshot->>'label'='before publication')`, id, col.Id).Scan(&captured)
		peer.Close()
		if err != nil || !captured {
			t.Fatalf("commit lost source or recovery information after crash: %v %v", captured, err)
		}
	}
}

func TestRealtimeAtomicCapturePruneFenceSurvivesCrash(t *testing.T) {
	data := os.Getenv("RUXBASE_TEST_ATOMIC_CRASH_DATA")
	if data != "/scratch/pgdata" {
		t.Skip("isolated PostgreSQL crash runner required")
	}
	app, col, pool, ctx := atomicRealtimeFixture(t)
	if _, err := pool.Exec(ctx, "INSERT INTO atomic_realtime_records(id,label) VALUES ('pruned','retained source')"); err != nil {
		t.Fatal(err)
	}
	rows := atomicRealtimeRows(t, app, col.Id)
	if len(rows) != 1 {
		t.Fatal("missing pre-prune capture")
	}
	if _, err := app.DB().NewQuery("UPDATE _realtime_events SET capture_expires_at=clock_timestamp()-interval '1 second'").Execute(); err != nil {
		t.Fatal(err)
	}
	if err := app.Cluster().DeleteExpired(); err != nil {
		t.Fatal(err)
	}
	pool.Close()
	for _, args := range [][]string{{"-D", data, "-m", "immediate", "-w", "stop"}, {"-D", data, "-l", "/scratch/restart.log", "-o", "-c listen_addresses='' -c unix_socket_directories=/tmp -c wal_level=logical -c max_replication_slots=32 -c max_wal_senders=32", "-w", "start"}} {
		command := exec.CommandContext(ctx, "pg_ctl", args...)
		command.Env = []string{"PATH=" + filepath.Dir(command.Path) + ":/usr/bin:/bin", "HOME=/scratch/home"}
		if output, err := command.CombinedOutput(); err != nil {
			t.Fatalf("prune crash/recovery: %v %s", err, output)
		}
	}
	peer, err := pgxpool.New(ctx, app.DatabaseURL())
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	var safe bool
	err = peer.QueryRow(ctx, `SELECT
 EXISTS (SELECT 1 FROM atomic_realtime_records WHERE id='pruned') AND
 NOT EXISTS (SELECT 1 FROM _realtime_events WHERE collection_id=$1) AND
 EXISTS (SELECT 1 FROM _realtime_replay_gaps WHERE collection_id=$1 AND pruned_id<>'' AND pruned_xid=$2::text::xid8)`, col.Id, rows[0].Xid).Scan(&safe)
	if err != nil || !safe {
		t.Fatalf("crash lost atomic pruning recovery fence: safe=%v error=%v", safe, err)
	}
}

func TestRealtimeAtomicCaptureLostCommitAcknowledgement(t *testing.T) {
	app, col, pool, ctx := atomicRealtimeFixture(t)
	writer, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	connection := writer.Hijack()
	defer connection.Close(ctx)
	if _, err := connection.Exec(ctx, "BEGIN; INSERT INTO public.atomic_realtime_records(id,label) VALUES ('lost_ack','committed without client acknowledgement')"); err != nil {
		t.Fatal(err)
	}
	// Send COMMIT, then deliberately never consume its server acknowledgement.
	// An independent reader proves the database commit happened before loss.
	frontend := connection.PgConn().Frontend()
	frontend.Send(&pgproto3.Query{String: "COMMIT"})
	if err := frontend.Flush(); err != nil {
		t.Fatal(err)
	}
	for {
		var committed bool
		if err := pool.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM public.atomic_realtime_records WHERE id='lost_ack')").Scan(&committed); err != nil {
			t.Fatal(err)
		}
		if committed {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(time.Millisecond):
		}
	}
	if err := connection.PgConn().Conn().Close(); err != nil {
		t.Fatal(err)
	}
	rows := atomicRealtimeRows(t, app, col.Id)
	if len(rows) != 1 || rows[0].RecordID != "lost_ack" || rows[0].Operation != "create" {
		t.Fatalf("lost acknowledgement lost committed recovery information: %+v", rows)
	}
}

// A source transaction can begin before a legacy baseline and commit after it.
// The next delta must contain its deletion or explicitly require a baseline.
func TestRealtimeAtomicCaptureLateCommitLegacyDelta(t *testing.T) {
	for _, delayed := range []bool{false, true} {
		t.Run(fmt.Sprintf("observation_delayed=%t", delayed), func(t *testing.T) { atomicLateCommitLegacyDelta(t, delayed) })
	}
}

func atomicLateCommitLegacyDelta(t *testing.T, delayed bool) {
	app, col, _, _ := atomicRealtimeFixture(t)
	rule := ""
	col.ListRule = &rule
	col.ViewRule = &rule
	if err := app.Save(col); err != nil {
		t.Fatal(err)
	}
	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}
	record := core.NewRecord(col)
	record.Id = "latedelete00000"
	if err := app.Save(record); err != nil {
		t.Fatal(err)
	}
	var baseline time.Time
	if delayed {
		if _, err := app.DB().NewQuery(`ALTER TABLE public._realtime_events ADD CONSTRAINT delay_capture_observation CHECK(capture_expires_at IS NULL) NOT VALID`).Execute(); err != nil {
			t.Fatal(err)
		}
	}
	err = app.RunInTransaction(func(tx core.App) error {
		if err := tx.Delete(record); err != nil {
			return err
		}
		var present bool
		if err := app.ConcurrentDB().NewQuery("SELECT EXISTS(SELECT 1 FROM atomic_realtime_records WHERE id='latedelete00000')").Row(&present); err != nil {
			return err
		}
		if !present {
			t.Fatal("uncommitted deletion escaped baseline snapshot")
		}
		return app.ConcurrentDB().NewQuery("SELECT clock_timestamp()").Row(&baseline)
	})
	if err != nil {
		t.Fatal(err)
	}
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/realtime/sync?collection="+col.Id+"&since="+url.QueryEscape(baseline.UTC().Format(time.RFC3339Nano)), nil))
	if response.Code == http.StatusConflict {
		return
	}
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "latedelete00000") {
		t.Fatalf("late committed deletion silently crossed timestamp baseline: status=%d body=%s", response.Code, response.Body.String())
	}
}

func TestRealtimeAtomicCapturePendingTimestampRecovery(t *testing.T) {
	app, col, pool, ctx := atomicRealtimeFixture(t)
	rule := ""
	col.ListRule = &rule
	col.ViewRule = &rule
	if err := app.Save(col); err != nil {
		t.Fatal(err)
	}
	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}
	var since time.Time
	if err := pool.QueryRow(ctx, "SELECT clock_timestamp()").Scan(&since); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `ALTER TABLE public._realtime_events ADD CONSTRAINT delay_capture_observation CHECK(capture_expires_at IS NULL) NOT VALID`); err != nil {
		t.Fatal(err)
	}
	record := core.NewRecord(col)
	record.Set("label", "pending capture")
	if err := app.Save(record); err != nil {
		t.Fatal(err)
	}
	response := httptest.NewRecorder()
	path := "/api/realtime/sync?collection=" + col.Id + "&since=" + url.QueryEscape(since.UTC().Format(time.RFC3339Nano))
	mux.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), record.Id) {
		t.Fatalf("bounded pending capture was not covered by delta: %d %s", response.Code, response.Body.String())
	}
	var acknowledged struct {
		SyncedAt string `json:"syncedAt"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &acknowledged); err != nil {
		t.Fatal(err)
	}
	advancedPath := "/api/realtime/sync?collection=" + col.Id + "&since=" + url.QueryEscape(acknowledged.SyncedAt)
	covered := httptest.NewRecorder()
	mux.ServeHTTP(covered, httptest.NewRequest(http.MethodGet, advancedPath, nil))
	if covered.Code != http.StatusOK || !strings.Contains(covered.Body.String(), record.Id) {
		t.Fatalf("cursor advanced unsafely past pending capture: %d %s", covered.Code, covered.Body.String())
	}
	if _, err := pool.Exec(ctx, "ALTER TABLE public._realtime_events DROP CONSTRAINT delay_capture_observation"); err != nil {
		t.Fatal(err)
	}
	// Retrying the existing wake path materializes its durable row. No receipt
	// from the failed observation is treated as successful publication.
	record.Set("label", "recovered capture")
	if err := app.Save(record); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		response = httptest.NewRecorder()
		mux.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		if response.Code == http.StatusOK {
			break
		}
		if response.Code != http.StatusConflict || time.Now().After(deadline) {
			t.Fatalf("capture did not recover: %d %s", response.Code, response.Body.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.Contains(response.Body.String(), record.Id) {
		t.Fatal("recovered capture missing from delta")
	}
}

func TestRealtimeAtomicCaptureIdleBacklogDrainsInBoundedBatches(t *testing.T) {
	app, _, pool, ctx := atomicRealtimeFixture(t)
	if _, err := pool.Exec(ctx, `INSERT INTO public.atomic_realtime_records(id,label) SELECT 'bulk_'||i::text,'captured' FROM generate_series(1,1000) AS i`); err != nil {
		t.Fatal(err)
	}
	if _, err := apis.NewRouter(app); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		var pending int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM public._realtime_events WHERE id LIKE 'rt.capture.%' AND capture_expires_at IS NULL`).Scan(&pending); err != nil {
			t.Fatal(err)
		}
		if pending == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("idle node did not drain bounded capture cohorts: %d remain", pending)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
