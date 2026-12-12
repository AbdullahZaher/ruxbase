package core_test

import (
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/internal/syncjournal"
)

// This bounded load regression verifies correctness at the configured limits.
// Timings are diagnostic, not a production latency or throughput gate.
func TestPostgreSQL_SyncJournalBoundedLoad(t *testing.T) {
	app, db, ctx := newCaptureFixture(t)
	peer, err := dbx.Open("pgx", app.DatabaseURL())
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()

	captureFixtureExec(t, ctx, db, `
		CREATE TABLE public.capture_load_control (id text PRIMARY KEY);
		CREATE TABLE public.capture_load (id text PRIMARY KEY);
	`)
	attachCaptureFixture(t, ctx, db, "capture_load", "load")
	empty, err := syncjournal.ReadBaselineIDs(ctx, db, "load", syncjournal.MaxBaselineIDs)
	if err != nil {
		t.Fatal(err)
	}

	// Identical bulk inserts, one without and one with capture.
	// The order is fixed for regression purposes, not a matched benchmark.
	start := time.Now()
	captureFixtureExec(t, ctx, db, "INSERT INTO public.capture_load_control SELECT lpad(n::text, 5, '0') FROM generate_series(1, 5000) AS n")
	controlTime := time.Since(start)
	start = time.Now()
	captureFixtureExec(t, ctx, db, "INSERT INTO public.capture_load SELECT lpad(n::text, 5, '0') FROM generate_series(1, 5000) AS n")
	captureTime := time.Since(start)
	start = time.Now()
	baseline, err := syncjournal.ReadBaselineIDs(ctx, db, "load", syncjournal.MaxBaselineIDs)
	if err != nil {
		t.Fatal(err)
	}
	baselineTime := time.Since(start)
	want := make([]string, syncjournal.MaxBaselineIDs)
	for i := range want {
		want[i] = fmt.Sprintf("%05d", i+1)
	}
	if !slices.Equal(baseline.IDs, want) || baseline.Generation != empty.Generation {
		t.Fatal("baseline at configured capacity is incomplete")
	}

	// Traverse the entire fixed MVCC window. Each ID must occur once.
	state, err := (syncjournal.CursorState{Lower: empty.Snapshot}).BeginWindow(baseline.Snapshot)
	if err != nil {
		t.Fatal(err)
	}
	seen := make(map[string]bool, len(want))
	var pageTimes []time.Duration
	for state.Upper != "" {
		if len(pageTimes) >= len(want)/syncjournal.MaxPageSize {
			t.Fatal("pagination did not terminate at expected bound")
		}
		start := time.Now()
		page, err := syncjournal.ReadGenerationPage(ctx, peer, "load", baseline.Generation, state, syncjournal.MaxPageSize)
		pageTimes = append(pageTimes, time.Since(start))
		if err != nil {
			t.Fatal(err)
		}
		if len(page.Changes) != syncjournal.MaxPageSize {
			t.Fatalf("unexpected page length: %d", len(page.Changes))
		}
		for _, change := range page.Changes {
			if change.Operation != "create" || seen[change.RecordID] {
				t.Fatal("unexpected or duplicate journal change")
			}
			seen[change.RecordID] = true
		}
		state, err = state.Advance(page)
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range want {
		if !seen[id] {
			t.Fatalf("missing journal identifier %s", id)
		}
	}
	if len(seen) != len(want) || len(pageTimes) != len(want)/syncjournal.MaxPageSize || state.Lower != baseline.Snapshot {
		t.Fatal("incorrect window completion")
	}

	// Competing admissions for one principal, alternating independent pools,
	// must respect the global database-backed per-principal quota.
	scope := syncjournal.CursorScope{Generation: baseline.Generation, Principal: "load-user", Tenant: "load-tenant", Collection: "load", PolicyRevision: "policy"}
	type opened struct {
		id  string
		err error
	}
	admissions := make(chan opened, 2*syncjournal.MaxPrincipalStreams)
	for i := range 2 * syncjournal.MaxPrincipalStreams {
		pool := db
		if i%2 == 1 {
			pool = peer
		}
		go func() {
			id, err := syncjournal.OpenManifestStream(ctx, pool, scope)
			admissions <- opened{id: id, err: err}
		}()
	}
	var streams []string
	rejected := 0
	openedResults := make([]opened, 0, 2*syncjournal.MaxPrincipalStreams)
	for range 2 * syncjournal.MaxPrincipalStreams {
		openedResults = append(openedResults, <-admissions)
	}
	for _, result := range openedResults {
		if errors.Is(result.err, syncjournal.ErrManifestCapacity) {
			rejected++
		} else if result.err != nil || result.id == "" || slices.Contains(streams, result.id) {
			t.Fatalf("unexpected stream admission: %v", result.err)
		} else {
			streams = append(streams, result.id)
		}
	}
	if len(streams) != syncjournal.MaxPrincipalStreams || rejected != syncjournal.MaxPrincipalStreams {
		t.Fatalf("quota mismatch: accepted=%d rejected=%d", len(streams), rejected)
	}

	// Synthetic, trusted fixture IDs exercise the store, not HTTP auth.
	current, err := syncjournal.NewVisibility(scope, baseline.Snapshot, baseline.IDs)
	if err != nil {
		t.Fatal(err)
	}
	type deliveryResult struct {
		index  int
		ack    string
		stage  time.Duration
		commit time.Duration
		err    error
	}
	acks := make([]string, len(streams))
	var stageTimes, ackTimes []time.Duration
	for round := range 2 {
		expectedRemoved := []string{}
		if round == 1 {
			captureFixtureExec(t, ctx, db, "DELETE FROM public.capture_load WHERE id = '00001'; INSERT INTO public.capture_load VALUES ('replacement')")
			fresh, err := syncjournal.ReadBaselineIDs(ctx, peer, "load", syncjournal.MaxBaselineIDs)
			if err != nil {
				t.Fatal(err)
			}
			want = append(want[1:], "replacement")
			if !slices.Equal(fresh.IDs, want) {
				t.Fatal("replacement baseline mismatch")
			}
			current, err = syncjournal.NewVisibility(scope, fresh.Snapshot, fresh.IDs)
			if err != nil {
				t.Fatal(err)
			}
			expectedRemoved = []string{"00001"}
		}
		results := make(chan deliveryResult, len(streams))
		for i, stream := range streams {
			go func() {
				result := deliveryResult{index: i}
				start := time.Now()
				delivery, err := syncjournal.StageManifest(ctx, db, stream, acks[i], current)
				result.stage = time.Since(start)
				if err == nil && (delivery.AckID == "" || delivery.AckID == acks[i] ||
					!slices.Equal(delivery.Delta.Visible, want) || !slices.Equal(delivery.Delta.Removed, expectedRemoved)) {
					err = errors.New("incorrect staged visibility")
				}
				if err == nil {
					result.ack = delivery.AckID
					start = time.Now()
					err = syncjournal.AcknowledgeManifest(ctx, peer, scope, stream, delivery.AckID)
					result.commit = time.Since(start)
				}
				result.err = err
				results <- result
			}()
		}
		// Join all workers before changing shared round inputs.
		collected := make([]deliveryResult, 0, len(streams))
		for range streams {
			collected = append(collected, <-results)
		}
		for _, result := range collected {
			if result.err != nil {
				t.Fatal(result.err)
			}
			acks[result.index] = result.ack
			stageTimes = append(stageTimes, result.stage)
			ackTimes = append(ackTimes, result.commit)
		}
	}

	var committed int
	if err := db.NewQuery("SELECT count(*) FROM public._sync_manifest_streams WHERE ack_id <> '' AND pending_id = ''").
		WithContext(ctx).Row(&committed); err != nil || committed != len(streams) {
		t.Fatalf("committed manifest count: %d %v", committed, err)
	}
	report := func(name string, samples []time.Duration) {
		t.Helper()
		slices.Sort(samples)
		p95 := (95*len(samples)+99)/100 - 1
		t.Logf("sync_load_metric name=%s samples=%d p50_us=%d p95_us=%d max_us=%d",
			name, len(samples), samples[(len(samples)-1)/2].Microseconds(), samples[p95].Microseconds(), samples[len(samples)-1].Microseconds())
	}
	t.Logf("sync_load_fixture rows=%d control_insert_us=%d captured_insert_us=%d baseline_us=%d streams=%d rejected=%d",
		len(want), controlTime.Microseconds(), captureTime.Microseconds(), baselineTime.Microseconds(), len(streams), rejected)
	report("generation_page", pageTimes)
	report("stage", stageTimes)
	report("ack", ackTimes)
}
