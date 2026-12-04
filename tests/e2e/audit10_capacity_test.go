package e2e_test

import (
	"context"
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
		return out
	}
	before := measure("before")
	var lower string
	if err := db.NewQuery("SELECT pg_current_wal_insert_lsn()::text").WithContext(ctx).Row(&lower); err != nil {
		t.Fatal(err)
	}
	for round := range rounds {
		phase := fmt.Sprintf("growth_%d", round)
		capacityPhase(t, phase, func() {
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
		expected := int64((round + 1) * rows)
		if observed["audit10_capacity_source"].Rows != expected || observed["_sync_journal"].Rows != expected ||
			observed["_sync_delete_receipts"].Rows != before["_sync_delete_receipts"].Rows+expected {
			t.Fatal("growth cardinality mismatch")
		}
	}
	var wal int64
	if err := db.NewQuery("SELECT pg_wal_lsn_diff(pg_current_wal_insert_lsn(), CAST({:lower} AS pg_lsn))::bigint").
		Bind(dbx.Params{"lower": lower}).WithContext(ctx).Row(&wal); err != nil || wal <= 0 {
		t.Fatalf("invalid WAL observation: %d %v", wal, err)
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
	capacityPhase(t, "manifests", func() {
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
	// Artificially expire two streams; one remains locked while bounded
	// cleanup skips it. All other streams must remain unchanged.
	if _, err := db.NewQuery("UPDATE public._sync_manifest_streams SET expires_at = clock_timestamp()-interval '1 second' WHERE stream_id IN ({:a},{:b})").
		Bind(dbx.Params{"a": streams[0], "b": streams[1]}).WithContext(ctx).Execute(); err != nil {
		t.Fatal(err)
	}
	capacityPhase(t, "cleanup", func() {
		if _, err := syncjournal.CleanupExpiredManifestStreams(ctx, db, syncjournal.MaxManifestCleanup+1); err == nil {
			t.Fatal("oversized cleanup limit accepted")
		}
		if err := db.TransactionalContext(ctx, nil, func(tx *dbx.Tx) error {
			var locked string
			if err := tx.NewQuery("SELECT stream_id FROM public._sync_manifest_streams WHERE stream_id = {:id} FOR UPDATE").
				Bind(dbx.Params{"id": streams[0]}).WithContext(ctx).Row(&locked); err != nil {
				return err
			}
			n, err := syncjournal.CleanupExpiredManifestStreams(ctx, db, 1)
			if err != nil || n != 1 {
				return fmt.Errorf("SKIP LOCKED cleanup count %d: %v", n, err)
			}
			var remaining int
			if err := tx.NewQuery("SELECT count(*) FROM public._sync_manifest_streams WHERE stream_id = {:id}").
				Bind(dbx.Params{"id": streams[0]}).WithContext(ctx).Row(&remaining); err != nil || remaining != 1 {
				return fmt.Errorf("locked stream removed: %d %v", remaining, err)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		n, err := syncjournal.CleanupExpiredManifestStreams(ctx, db, 1)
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
				t.Logf("audit10_capacity_lock blocked_by_fixture=true observed_after_us=%d", time.Since(lockStart).Microseconds())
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
	capacityPhase(t, "history_reset", func() {
		if err := db.TransactionalContext(ctx, nil, func(tx *dbx.Tx) error {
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
	if after["_sync_manifest_streams"].Rows != int64(syncjournal.MaxManifestStreams-2) ||
		after["_sync_journal"].Rows != int64(rounds*rows-1000) ||
		after["audit10_capacity_source"].Rows != int64(rounds*rows) ||
		after["_sync_delete_receipts"].Rows != full["_sync_delete_receipts"].Rows {
		t.Fatal("cleanup altered unrelated inventory")
	}
	t.Logf("audit10_capacity_observation profile=%s growth_rounds=%d source_rows=%d journal_rows_before_cleanup=%d journal_rows_after_cleanup=%d receipts_added=%d manifest_full=64 manifest_after_cleanup=62 expired_removed=2 locked_stream_skipped=true quota_verified=true lock_observed=true generation_rotated=true manifest_payload_bytes=%d growth_wal_bytes=%d scope=fixture_capacity_diagnostic",
		profile, rounds, rounds*rows, full["_sync_journal"].Rows, after["_sync_journal"].Rows, rounds*rows, payloadBytes, wal)
}
