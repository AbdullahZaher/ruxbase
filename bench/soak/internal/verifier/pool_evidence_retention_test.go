package verifier

import (
	"context"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/bench/soak/internal/recovery"
)

// The product retention job can prune a whole idle journal. A position read before that must then
// be refused by the independent verifier, never silently treated as a verifiable inventory.
func TestPostgreSQL_SSEVerifierFailsClosedAfterRetentionPrunesTheJournal(t *testing.T) {
	rt := newPoolRuntime(t)
	rt.seed(5)
	ctx := context.Background()
	tenant := rt.users[0].TenantID
	exec := func(query string) {
		if _, err := rt.app.DB().NewQuery(query).Execute(); err != nil {
			t.Fatal(err)
		}
	}
	prune := func() {
		if err := rt.app.Cluster().DeleteExpired(); err != nil {
			t.Fatal(err)
		}
	}

	// Head only reports rows below the database's oldest open transaction, which other
	// tests on a shared server can hold back for a moment: wait for the seeded rows.
	var before recovery.ObsJournalPosition
	var err error
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		if before, err = rt.source.Head(ctx); err != nil || !before.Empty || time.Now().After(deadline) {
			break
		}
	}
	if err != nil || before.Empty {
		t.Fatalf("expected a journal head, got %+v, %v", before, err)
	}
	if _, _, err := rt.source.Journal(ctx, tenant, before, before); err != nil {
		t.Fatalf("a retained position must be readable: %v", err)
	}

	prune() // starts the capture deadlines
	// Only the retention deadlines are aged; the deletion is the product job's own.
	exec("UPDATE public._realtime_events SET capture_expires_at = clock_timestamp() - interval '1 second' WHERE capture_expires_at IS NOT NULL")
	exec("UPDATE public._realtime_events SET created = created - interval '10 minutes' WHERE id NOT LIKE 'rt.capture.%'")
	prune()

	var left int
	if err := rt.app.DB().NewQuery("SELECT count(*) FROM public._realtime_events WHERE source = 'hooks'").Row(&left); err != nil || left != 0 {
		t.Fatalf("expected retention to remove every journal row, left %d, %v", left, err)
	}
	after, err := rt.source.Head(ctx)
	if err != nil || !after.Empty {
		t.Fatalf("expected an empty journal after retention, got %+v, %v", after, err)
	}
	if rows, _, err := rt.source.Journal(ctx, tenant, before, before); err == nil {
		t.Fatalf("a pruned position must be refused, got %d rows", len(rows))
	}
}
