package apis_test

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/tests"
)

// The release loop reads the newest retained journal position below the horizon
// across hooks rows and replay gaps. Rows at or above the horizon, rows from other
// sources and gaps without a pruned id never qualify, and ties on the commit id are
// resolved by the newer created time.
func TestRealtimeCurrentEndPositionReturnsNewestRetainedRowBelowHorizon(t *testing.T) {
	if os.Getenv(tests.TestDatabaseURLEnv) == "" {
		t.Skip("RUXBASE_TEST_URL not configured")
	}
	app, err := tests.NewEmptyTestApp()
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()

	ctx := context.Background()
	pool, err := pgxpool.New(ctx, app.DatabaseURL())
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	insertEvent := func(id, source, xid string, at time.Time) {
		t.Helper()
		exec(`INSERT INTO public._realtime_events (id, source, op, collection_id, record_id, snapshot, commit_xid, created)
			VALUES ($1, $2, 'update', 'col_end', 'rec_end', '{}'::jsonb, $3::text::xid8, $4)`, id, source, xid, at)
	}
	insertGap := func(collection, id, xid string, at time.Time) {
		t.Helper()
		exec(`INSERT INTO public._realtime_replay_gaps (collection_id, gap_at, pruned_xid, pruned_created, pruned_id)
			VALUES ($1, $2, $3::text::xid8, $2, $4)`, collection, at, xid, id)
	}
	expect := func(wantID, wantXid string) {
		t.Helper()
		pos, err := apis.RealtimeCurrentEndPosition(app)
		if err != nil {
			t.Fatal(err)
		}
		if pos.Empty || pos.ID != wantID || pos.Xid != wantXid {
			t.Fatalf("end position = {empty:%v id:%q xid:%q}, want id %q xid %q", pos.Empty, pos.ID, pos.Xid, wantID, wantXid)
		}
	}

	exec(`DELETE FROM public._realtime_events`)
	exec(`DELETE FROM public._realtime_replay_gaps`)

	base := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	insertEvent("rt.end.a", "hooks", "100", base)
	insertEvent("rt.end.b", "hooks", "120", base.Add(1*time.Second))
	insertEvent("rt.end.c", "hooks", "130", base.Add(2*time.Second))
	insertEvent("rt.end.d", "hooks", "130", base.Add(3*time.Second))
	insertEvent("rt.end.future", "hooks", "9000000000000000000", base.Add(9*time.Second))
	insertEvent("rt.end.other", "replication", "900", base.Add(10*time.Second))
	insertGap("col_gap_x", "rt.gap.x", "125", base.Add(4*time.Second))
	insertGap("col_gap_empty", "", "950", base.Add(11*time.Second))

	expect("rt.end.d", "130")

	insertGap("col_gap_y", "rt.gap.y", "131", base.Add(5*time.Second))
	expect("rt.gap.y", "131")
}
