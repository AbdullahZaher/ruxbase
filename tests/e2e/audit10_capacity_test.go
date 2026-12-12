package e2e_test

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/internal/syncjournal"
	"github.com/AbdullahZaher/ruxbase/tests"
)

type capacityRelation struct {
	Rows  int64 `db:"rows"`
	Heap  int64 `db:"heap"`
	Index int64 `db:"indexes"`
	Total int64 `db:"total"`
}

func capacityRSS() (int64, error) {
	raw, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return 0, err
	}
	for _, line := range strings.Split(string(raw), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 3 && fields[0] == "VmRSS:" && fields[2] == "kB" {
			n, err := strconv.ParseInt(fields[1], 10, 64)
			if err != nil || n <= 0 {
				return 0, errors.New("invalid process RSS")
			}
			return n * 1024, nil
		}
	}
	return 0, errors.New("missing process RSS")
}

// A sampled process RSS maximum, not an exact peak and not database RSS.
func capacityPhase(t *testing.T, name string, work func()) {
	t.Helper()
	initial, err := capacityRSS()
	if err != nil {
		t.Fatal(err)
	}
	type observation struct {
		maximum int64
		samples int
		err     error
	}
	stop := make(chan struct{})
	result := make(chan observation, 1)
	start := time.Now()
	go func() {
		ticker := time.NewTicker(10 * time.Millisecond)
		defer ticker.Stop()
		o := observation{maximum: initial, samples: 1}
		read := func() {
			n, err := capacityRSS()
			if err != nil {
				o.err = err
				return
			}
			o.maximum = max(o.maximum, n)
			o.samples++
		}
		for {
			select {
			case <-ticker.C:
				read()
			case <-stop:
				read()
				result <- o
				return
			}
		}
	}()
	defer func() {
		close(stop)
		o := <-result
		if o.err != nil {
			t.Error(o.err)
			return
		}
		t.Logf("audit10_capacity_phase phase=%s process_rss_sampled_max_bytes=%d rss_samples=%d elapsed_us=%d", name, o.maximum, o.samples, time.Since(start).Microseconds())
	}()
	work()
}

// Limits are campaign guards, never runtime quotas.
const (
	lifecycleMiB  = int64(1 << 20)
	lifecycleRows = int64(100000)
)

func lifecycleRowAdmission(current, additional int64) bool {
	return current >= 0 && additional >= 0 && current <= lifecycleRows && additional <= lifecycleRows-current
}

func TestAudit10LifecycleRowAdmission(t *testing.T) {
	for _, c := range []struct {
		current, additional int64
		allowed             bool
	}{
		{90000, 10000, true}, {100000, 0, true}, {100000, 1, false},
		{90001, 10000, false}, {-1, 1, false}, {1, -1, false},
		{9223372036854775807, 1, false},
	} {
		if lifecycleRowAdmission(c.current, c.additional) != c.allowed {
			t.Fatalf("incorrect row admission: %+v", c)
		}
	}
}

func TestAudit10CapacityAccounting(t *testing.T) {
	profile := os.Getenv("RUXBASE_AUDIT10_CAPACITY_PROFILE")
	if profile == "" {
		t.Skip("opt-in capacity diagnostic")
	}
	u, err := url.Parse(os.Getenv(tests.TestDatabaseURLEnv))
	if err != nil || u == nil || u.Scheme != "postgres" || u.User == nil ||
		u.User.Username() != "ruxbase_app" || u.Hostname() != "127.0.0.1" ||
		u.Path != "/ruxbase_test" || os.Getenv("AUDIT10_DISPOSABLE_HOST") != "YES" {
		t.Fatal("explicit disposable loopback fixture database required")
	}
	rounds, rows := 2, 1000
	if profile == "extended" {
		rounds, rows = 10, 10000
	} else if profile != "smoke" {
		t.Fatal("unknown capacity profile")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()
	db := app.ConcurrentDB().(*dbx.DB)
	monitor := newCapacityMonitor(t, app.DatabaseURL())
	defer monitor.db.Close()
	runPhase := func(name string, work func()) {
		monitor.phase(t, ctx, name, func() { capacityPhase(t, name, work) })
	}
	// A dedicated fixture-only cleanup connection with server-side timeouts.
	cleanupURL, err := url.Parse(app.DatabaseURL())
	if err != nil {
		t.Fatal(err)
	}
	options := cleanupURL.Query()
	options.Del("options")
	options.Set("lock_timeout", "2000")
	options.Set("statement_timeout", "30000")
	cleanupURL.RawQuery = options.Encode()
	cleanupDB, err := dbx.Open("pgx", cleanupURL.String())
	if err != nil {
		t.Fatal(err)
	}
	defer cleanupDB.Close()
	var lockTimeout, statementTimeout int
	if err := cleanupDB.NewQuery("SELECT (extract(epoch FROM current_setting('lock_timeout')::interval)*1000)::int").WithContext(ctx).Row(&lockTimeout); err != nil || lockTimeout != 2000 {
		t.Fatalf("cleanup lock timeout not applied: %d %v", lockTimeout, err)
	}
	if err := cleanupDB.NewQuery("SELECT (extract(epoch FROM current_setting('statement_timeout')::interval)*1000)::int").WithContext(ctx).Row(&statementTimeout); err != nil || statementTimeout != 30000 {
		t.Fatalf("cleanup statement timeout not applied: %d %v", statementTimeout, err)
	}
	t.Log("audit10_cleanup_timeouts lock_ms=2000 statement_ms=30000")
	if err := db.TransactionalContext(ctx, nil, func(tx *dbx.Tx) error {
		return syncjournal.Provision(ctx, tx)
	}); err != nil {
		t.Fatal(err)
	}
	col := core.NewBaseCollection("audit10_capacity_source")
	col.Fields.Add(&core.TextField{Name: "title"})
	if err := app.Save(col); err != nil {
		t.Fatal(err)
	}
	if err := db.TransactionalContext(ctx, nil, func(tx *dbx.Tx) error {
		return syncjournal.AttachCapture(ctx, tx, col.Name, col.Id)
	}); err != nil {
		t.Fatal(err)
	}
	relationNames := []string{"audit10_capacity_source", "_sync_journal", "_sync_capture_registry", "_sync_manifest_streams", "_sync_delete_receipts", "_realtime_events", "_realtime_replay_gaps"}
	measure := func(phase string) map[string]capacityRelation {
		t.Helper()
		out := make(map[string]capacityRelation, len(relationNames))
		for _, name := range relationNames {
			// Identifiers are from the fixed internal inventory above.
			var r capacityRelation
			query := fmt.Sprintf("SELECT (SELECT count(*) FROM public.%s) AS rows, pg_table_size('public.%s') AS heap, pg_indexes_size('public.%s') AS indexes, pg_total_relation_size('public.%s') AS total", name, name, name, name)
			if err := db.NewQuery(query).WithContext(ctx).One(&r); err != nil || r.Rows < 0 || r.Heap < 0 || r.Index < 0 || r.Total != r.Heap+r.Index {
				t.Fatalf("invalid relation accounting %s: %+v %v", name, r, err)
			}
			out[name] = r
			t.Logf("audit10_capacity_relation phase=%s relation=%s rows=%d table_bytes=%d index_bytes=%d total_bytes=%d", phase, name, r.Rows, r.Heap, r.Index, r.Total)
		}
		// Atomic realtime capture must retain exactly this fixture's inserts,
		// including their original snapshots, through unrelated sync cleanup.
		var invalidCaptures, capturedRecords int64
		if err := db.NewQuery(`SELECT count(*) FILTER (WHERE e.id NOT LIKE 'rt.capture.%'
			OR e.source <> 'hooks' OR e.op <> 'create' OR e.collection_id <> {:collection}
			OR s.id IS NULL OR e.snapshot IS DISTINCT FROM to_jsonb(s)), count(DISTINCT e.record_id)
			FROM public._realtime_events e LEFT JOIN public.audit10_capacity_source s ON s.id=e.record_id`).
			Bind(dbx.Params{"collection": col.Id}).WithContext(ctx).Row(&invalidCaptures, &capturedRecords); err != nil {
			t.Fatal(err)
		}
		if invalidCaptures != 0 || capturedRecords != out["audit10_capacity_source"].Rows || out["_realtime_events"].Rows != capturedRecords {
			t.Fatal("atomic realtime capture inventory mismatch")
		}
		var databaseBytes, payloadBytes int64
		if err := db.NewQuery("SELECT pg_database_size(current_database())").WithContext(ctx).Row(&databaseBytes); err != nil {
			t.Fatal(err)
		}
		if err := db.NewQuery("SELECT COALESCE(sum(octet_length(ack_payload)::bigint+octet_length(pending_payload)::bigint),0)::bigint FROM public._sync_manifest_streams").WithContext(ctx).Row(&payloadBytes); err != nil {
			t.Fatal(err)
		}
		var aggregate int64
		for _, name := range relationNames[1:] {
			aggregate += out[name].Total
		}
		gapRegistry := out["_realtime_replay_gaps"].Total + out["_sync_capture_registry"].Total
		if databaseBytes <= 0 || databaseBytes > 1024*lifecycleMiB ||
			payloadBytes < 0 || payloadBytes > 32*lifecycleMiB ||
			aggregate > 512*lifecycleMiB || gapRegistry > 16*lifecycleMiB ||
			out["_sync_journal"].Rows > lifecycleRows || out["_sync_delete_receipts"].Rows > lifecycleRows ||
			out["_sync_journal"].Total > 128*lifecycleMiB || out["_sync_delete_receipts"].Total > 128*lifecycleMiB ||
			out["_sync_manifest_streams"].Rows > 64 || out["_sync_manifest_streams"].Total > 128*lifecycleMiB ||
			out["_realtime_events"].Total > 128*lifecycleMiB {
			t.Fatalf("capacity envelope exceeded phase=%s database=%d payload=%d internal=%d", phase, databaseBytes, payloadBytes, aggregate)
		}
		warning := databaseBytes >= 768*lifecycleMiB || payloadBytes >= 24*lifecycleMiB ||
			aggregate >= 384*lifecycleMiB || gapRegistry >= 8*lifecycleMiB ||
			out["_sync_journal"].Rows >= 80000 || out["_sync_delete_receipts"].Rows >= 80000 ||
			out["_sync_journal"].Total >= 64*lifecycleMiB || out["_sync_delete_receipts"].Total >= 64*lifecycleMiB ||
			out["_sync_manifest_streams"].Rows >= 48 || out["_realtime_events"].Total >= 64*lifecycleMiB
		t.Logf("audit10_lifecycle_capacity_guard phase=%s database_bytes=%d payload_bytes=%d internal_bytes=%d gap_registry_bytes=%d warning=%t within_limits=true", phase, databaseBytes, payloadBytes, aggregate, gapRegistry, warning)
		return out
	}
	before := measure("before")
	previous := before
	var lower string
	if err := db.NewQuery("SELECT pg_current_wal_insert_lsn()::text").WithContext(ctx).Row(&lower); err != nil {
		t.Fatal(err)
	}
	checkWAL := func(phase string) int64 {
		t.Helper()
		var wal int64
		if err := db.NewQuery("SELECT pg_wal_lsn_diff(pg_current_wal_insert_lsn(), CAST({:lower} AS pg_lsn))::bigint").
			Bind(dbx.Params{"lower": lower}).WithContext(ctx).Row(&wal); err != nil || wal < 0 || wal > 512*lifecycleMiB {
			t.Fatalf("WAL envelope exceeded phase=%s bytes=%d error=%v", phase, wal, err)
		}
		t.Logf("audit10_lifecycle_wal_guard phase=%s wal_bytes=%d warning=%t within_limits=true", phase, wal, wal >= 384*lifecycleMiB)
		return wal
	}
	for round := range rounds {
		phase := fmt.Sprintf("growth_%d", round)
		if !lifecycleRowAdmission(previous["_sync_journal"].Rows, int64(rows)) ||
			!lifecycleRowAdmission(previous["_sync_delete_receipts"].Rows, int64(rows)) {
			t.Fatal("next growth batch would exceed approved row cap")
		}
		runPhase(phase, func() {
			if err := db.TransactionalContext(ctx, nil, func(tx *dbx.Tx) error {
				// Direct SQL source inserts exercise the real capture trigger.
				if _, err := tx.NewQuery(`INSERT INTO public.audit10_capacity_source (id, title)
					SELECT 'c' || lpad(n::text,14,'0'), repeat('x',128)
					FROM generate_series(CAST({:start} AS integer), CAST({:end} AS integer)) AS n`).
					Bind(dbx.Params{"start": round * rows, "end": (round+1)*rows - 1}).WithContext(ctx).Execute(); err != nil {
					return err
				}
				// Synthetic receipt rows measure schema storage only, not
				// the delete endpoint's transaction or replay semantics.
				_, err := tx.NewQuery(`INSERT INTO public._sync_delete_receipts (receipt_key, request_hash)
					SELECT lpad(n::text,64,'0'), repeat('a',64)
					FROM generate_series(CAST({:start} AS integer), CAST({:end} AS integer)) AS n`).
					Bind(dbx.Params{"start": round * rows, "end": (round+1)*rows - 1}).WithContext(ctx).Execute()
				return err
			}); err != nil {
				t.Fatal(err)
			}
		})
		observed := measure(phase)
		checkWAL(phase)
		previous = observed
		expected := int64((round + 1) * rows)
		if observed["audit10_capacity_source"].Rows != expected || observed["_sync_journal"].Rows != expected ||
			observed["_sync_delete_receipts"].Rows != before["_sync_delete_receipts"].Rows+expected {
			t.Fatal("growth cardinality mismatch")
		}
	}
	wal := checkWAL("growth_complete")
	if wal <= 0 {
		t.Fatal("missing growth WAL")
	}
	// Model the maximum supported visible identifier set with an internal
	// synthetic scope, not an authenticated HTTP performance measurement.
	snapshot, err := syncjournal.Snapshot(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]string, syncjournal.MaxBaselineIDs)
	for i := range ids {
		ids[i] = fmt.Sprintf("c%014d", i)
	}
	var streams []string
	runPhase("manifests", func() {
		for i := range syncjournal.MaxManifestStreams {
			scope := syncjournal.CursorScope{Generation: "capacity-generation", Principal: fmt.Sprintf("capacity-principal-%d", i),
				Tenant: "capacity-tenant", Collection: col.Id, PolicyRevision: "capacity-policy"}
			visible, err := syncjournal.NewVisibility(scope, snapshot, ids)
			if err != nil {
				t.Fatal(err)
			}
			stream, err := syncjournal.OpenManifestStream(ctx, db, scope)
			if err != nil {
				t.Fatal(err)
			}
			streams = append(streams, stream)
			first, err := syncjournal.StageManifest(ctx, db, stream, "", visible)
			if err != nil {
				t.Fatal(err)
			}
			if err := syncjournal.AcknowledgeManifest(ctx, db, scope, stream, first.AckID); err != nil {
				t.Fatal(err)
			}
			second, err := syncjournal.StageManifest(ctx, db, stream, first.AckID, visible)
			if err != nil || second.AckID == first.AckID {
				t.Fatalf("pending manifest not staged: %v", err)
			}
		}
	})
	full := measure("full")
	checkWAL("full")
	if full["_sync_manifest_streams"].Rows != int64(syncjournal.MaxManifestStreams) {
		t.Fatal("manifest capacity inventory mismatch")
	}
	extra := syncjournal.CursorScope{Generation: "capacity-generation", Principal: "extra", Tenant: "capacity-tenant", Collection: col.Id, PolicyRevision: "capacity-policy"}
	if _, err := syncjournal.OpenManifestStream(ctx, db, extra); !errors.Is(err, syncjournal.ErrManifestCapacity) {
		t.Fatalf("global manifest quota not enforced: %v", err)
	}
	var payloadBytes int64
	if err := db.NewQuery("SELECT COALESCE(sum(octet_length(ack_payload)::bigint+octet_length(pending_payload)::bigint),0)::bigint FROM public._sync_manifest_streams").WithContext(ctx).Row(&payloadBytes); err != nil || payloadBytes <= 0 {
		t.Fatalf("invalid payload accounting: %d %v", payloadBytes, err)
	}
	// Exact source, receipt, active-stream and retained journal inventory
	// must survive maintenance. Hash canonical JSON rather than logging IDs.
	fingerprint := func(query string) string {
		t.Helper()
		var raw string
		if err := db.NewQuery(query).Bind(dbx.Params{"first": streams[0], "second": streams[1]}).WithContext(ctx).Row(&raw); err != nil {
			t.Fatal(err)
		}
		return fmt.Sprintf("%x", sha256.Sum256([]byte(raw)))
	}
	sourceQuery := "SELECT COALESCE(jsonb_agg(to_jsonb(t) ORDER BY id)::text,'[]') FROM public.audit10_capacity_source t"
	receiptQuery := "SELECT COALESCE(jsonb_agg(to_jsonb(t) ORDER BY receipt_key)::text,'[]') FROM public._sync_delete_receipts t"
	sourceHash, receiptHash := fingerprint(sourceQuery), fingerprint(receiptQuery)
	activeQuery := "SELECT COALESCE(jsonb_agg(to_jsonb(t) ORDER BY stream_id)::text,'[]') FROM public._sync_manifest_streams t WHERE stream_id NOT IN ({:first},{:second})"
	activeHash := fingerprint(activeQuery)
	retainedQuery := "SELECT COALESCE(jsonb_agg(to_jsonb(t) ORDER BY sequence)::text,'[]') FROM (SELECT * FROM public._sync_journal ORDER BY sequence OFFSET 1000) t"
	retainedHash := fingerprint(retainedQuery)
	// Artificially expire two streams; one remains locked while bounded
	// cleanup skips it. All other streams must remain unchanged.
	if _, err := db.NewQuery("UPDATE public._sync_manifest_streams SET expires_at = clock_timestamp()-interval '1 second' WHERE stream_id IN ({:a},{:b})").
		Bind(dbx.Params{"a": streams[0], "b": streams[1]}).WithContext(ctx).Execute(); err != nil {
		t.Fatal(err)
	}
	runPhase("cleanup", func() {
		cleanupCtx, cancelCleanup := context.WithTimeout(ctx, 30*time.Second)
		defer cancelCleanup()
		if _, err := syncjournal.CleanupExpiredManifestStreams(cleanupCtx, cleanupDB, syncjournal.MaxManifestCleanup+1); err == nil {
			t.Fatal("oversized cleanup limit accepted")
		}
		if err := db.TransactionalContext(cleanupCtx, nil, func(tx *dbx.Tx) error {
			var locked string
			if err := tx.NewQuery("SELECT stream_id FROM public._sync_manifest_streams WHERE stream_id = {:id} FOR UPDATE").
				Bind(dbx.Params{"id": streams[0]}).WithContext(cleanupCtx).Row(&locked); err != nil {
				return err
			}
			n, err := syncjournal.CleanupExpiredManifestStreams(cleanupCtx, cleanupDB, 1)
			if err != nil || n != 1 {
				return fmt.Errorf("SKIP LOCKED cleanup count %d: %v", n, err)
			}
			var remaining int
			if err := tx.NewQuery("SELECT count(*) FROM public._sync_manifest_streams WHERE stream_id = {:id}").
				Bind(dbx.Params{"id": streams[0]}).WithContext(cleanupCtx).Row(&remaining); err != nil || remaining != 1 {
				return fmt.Errorf("locked stream removed: %d %v", remaining, err)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		n, err := syncjournal.CleanupExpiredManifestStreams(cleanupCtx, cleanupDB, 1)
		if err != nil || n != 1 {
			t.Fatalf("released stream cleanup: %d %v", n, err)
		}
	})
	// Observe an actual blocking relation on two independent connections.
	// Use a harmless row lock and rollback the competing transaction.
	waitCtx, stopWait := context.WithTimeout(ctx, 10*time.Second)
	defer stopWait()
	ready := make(chan int, 1)
	done := make(chan error, 1)
	lockStart := time.Now()
	if err := db.TransactionalContext(waitCtx, nil, func(tx *dbx.Tx) error {
		var locked string
		if err := tx.NewQuery("SELECT stream_id FROM public._sync_manifest_streams WHERE stream_id = {:id} FOR UPDATE").
			Bind(dbx.Params{"id": streams[2]}).WithContext(waitCtx).Row(&locked); err != nil {
			return err
		}
		go func() {
			done <- db.TransactionalContext(waitCtx, nil, func(peer *dbx.Tx) error {
				var pid int
				if err := peer.NewQuery("SELECT pg_backend_pid()").WithContext(waitCtx).Row(&pid); err != nil {
					return err
				}
				ready <- pid
				var id string
				return peer.NewQuery("SELECT stream_id FROM public._sync_manifest_streams WHERE stream_id = {:id} FOR UPDATE").
					Bind(dbx.Params{"id": streams[2]}).WithContext(waitCtx).Row(&id)
			})
		}()
		var pid int
		select {
		case pid = <-ready:
		case <-waitCtx.Done():
			return waitCtx.Err()
		}
		for {
			var blocked bool
			if err := tx.NewQuery("SELECT pg_backend_pid() = ANY(pg_blocking_pids(CAST({:pid} AS integer)))").
				Bind(dbx.Params{"pid": pid}).WithContext(waitCtx).Row(&blocked); err != nil {
				return err
			}
			if blocked {
				var waitUS int64
				if err := tx.NewQuery("SELECT COALESCE(max(GREATEST(0,extract(epoch FROM clock_timestamp()-waitstart)*1000000))::bigint,0) FROM pg_locks WHERE NOT granted AND pid = {:pid}").
					Bind(dbx.Params{"pid": pid}).WithContext(waitCtx).Row(&waitUS); err != nil {
					return err
				}
				if waitUS <= 0 {
					continue
				}
				t.Logf("audit10_capacity_lock blocked_by_fixture=true observed_after_us=%d sampled_server_wait_us=%d", time.Since(lockStart).Microseconds(), waitUS)
				return nil
			}
			select {
			case <-waitCtx.Done():
				return waitCtx.Err()
			case <-time.After(10 * time.Millisecond):
			}
		}
	}); err != nil {
		stopWait()
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-waitCtx.Done():
		t.Fatal(waitCtx.Err())
	}
	t.Logf("audit10_capacity_lock_release elapsed_us=%d", time.Since(lockStart).Microseconds())
	var oldGeneration string
	if err := db.NewQuery("SELECT generation::text FROM public._sync_capture_registry WHERE collection_id = {:id}").
		Bind(dbx.Params{"id": col.Id}).WithContext(ctx).Row(&oldGeneration); err != nil {
		t.Fatal(err)
	}
	runPhase("history_reset", func() {
		if err := db.TransactionalContext(ctx, nil, func(tx *dbx.Tx) error {
			if _, err := tx.NewQuery("SET LOCAL lock_timeout = '2s'; SET LOCAL statement_timeout = '30s'").WithContext(ctx).Execute(); err != nil {
				return err
			}
			_, _, err := syncjournal.ResetCaptureHistory(ctx, tx, col.Id, syncjournal.MaxHistoryResetRows+1)
			if err == nil {
				return errors.New("oversized history reset accepted")
			}
			generation, removed, err := syncjournal.ResetCaptureHistory(ctx, tx, col.Id, 1000)
			if err != nil || removed != 1000 || generation == oldGeneration {
				return fmt.Errorf("invalid bounded history reset: %d %v", removed, err)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	})
	after := measure("after_cleanup")
	checkWAL("after_cleanup")
	if fingerprint(sourceQuery) != sourceHash || fingerprint(receiptQuery) != receiptHash ||
		fingerprint(activeQuery) != activeHash ||
		fingerprint("SELECT COALESCE(jsonb_agg(to_jsonb(t) ORDER BY sequence)::text,'[]') FROM public._sync_journal t") != retainedHash {
		t.Fatal("maintenance changed exact retained inventory")
	}
	t.Log("audit10_lifecycle_inventory source_preserved=true receipts_preserved=true active_manifests_preserved=true retained_journal_verified=true")
	if after["_sync_manifest_streams"].Rows != int64(syncjournal.MaxManifestStreams-2) ||
		after["_sync_journal"].Rows != int64(rounds*rows-1000) ||
		after["audit10_capacity_source"].Rows != int64(rounds*rows) ||
		after["_sync_delete_receipts"].Rows != full["_sync_delete_receipts"].Rows {
		t.Fatal("cleanup altered unrelated inventory")
	}
	t.Logf("audit10_capacity_observation profile=%s growth_rounds=%d source_rows=%d journal_rows_before_cleanup=%d journal_rows_after_cleanup=%d receipts_added=%d manifest_full=64 manifest_after_cleanup=62 expired_removed=2 locked_stream_skipped=true quota_verified=true lock_observed=true generation_rotated=true manifest_payload_bytes=%d growth_wal_bytes=%d scope=fixture_capacity_diagnostic",
		profile, rounds, rounds*rows, full["_sync_journal"].Rows, after["_sync_journal"].Rows, rounds*rows, payloadBytes, wal)
}
