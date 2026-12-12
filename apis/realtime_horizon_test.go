package apis_test

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/tests"
)

// The ordered release of the journal may only pass a row whose transaction can no longer commit
// below it. Many concurrent autocommit inserters on a loaded machine try to make the release skip a
// committed row: the horizon read before each batch must hold back every transaction that is still
// in flight. A skipped row is a delivery that never happens, so it must never occur.
func TestRealtimeJournalHorizonNeverSkipsACommittedRow(t *testing.T) {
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
	if _, err := pool.Exec(ctx, `DELETE FROM public._realtime_events`); err != nil {
		t.Fatal(err)
	}

	stop := make(chan struct{})
	var wg sync.WaitGroup
	burners := runtime.NumCPU() / 3
	if v, err := strconv.Atoi(os.Getenv("HORIZON_TEST_BURNERS")); err == nil {
		burners = v
	}
	writers, seconds := 32, 10
	if v, err := strconv.Atoi(os.Getenv("HORIZON_TEST_WRITERS")); err == nil {
		writers = v
	}
	for i := 0; i < burners; i++ { // make the backends compete for the CPU
		wg.Add(1)
		go func() {
			defer wg.Done()
			x := 0
			for {
				select {
				case <-stop:
					return
				default:
					for j := 0; j < 1e5; j++ {
						x += j
					}
				}
			}
		}()
	}
	var inserted atomic.Int64
	for w := 0; w < writers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; ; i++ {
				select {
				case <-stop:
					return
				default:
				}
				if _, err := pool.Exec(ctx, `INSERT INTO public._realtime_events (id, source, op, collection_id, record_id) VALUES ($1, 'hooks', 'create', 'horizon-test', 'r')`, fmt.Sprintf("rt.h%d-%d", w, i)); err == nil {
					inserted.Add(1)
				}
			}
		}()
	}

	released := map[string]bool{}
	var posX, posId = "0", ""
	var posC = "-infinity"
	deadline := time.Now().Add(time.Duration(seconds) * time.Second)
	for time.Now().Before(deadline) {
		horizon, xmax, err := apis.RealtimeJournalHorizons(app.ConcurrentDB())
		if err != nil {
			t.Fatal(err)
		}
		var rows []struct {
			Id       string `db:"id"`
			Xid      string `db:"x"`
			Created  string `db:"c"`
			Resolved bool   `db:"ok"`
		}
		if err := app.ConcurrentDB().NewQuery(`
			SELECT id, commit_xid::text AS x, created::text AS c, (commit_xid < {:h}::text::xid8) AS ok
			FROM _realtime_events
			WHERE source = 'hooks' AND commit_xid < {:m}::text::xid8 AND (commit_xid, created, id COLLATE "C") > ({:px}::text::xid8, {:pc}::timestamptz, {:pi})
			ORDER BY commit_xid, created, id COLLATE "C" LIMIT 200`).Bind(dbx.Params{"h": horizon, "m": xmax, "px": posX, "pc": posC, "pi": posId}).All(&rows); err != nil {
			t.Fatal(err)
		}
		for _, r := range rows {
			if !r.Resolved {
				break
			}
			released[r.Id] = true
			posX, posC, posId = r.Xid, r.Created, r.Id
		}
	}
	close(stop)
	wg.Wait()

	skipped := 0
	rows, err := pool.Query(ctx, `SELECT id FROM public._realtime_events WHERE (commit_xid, created, id COLLATE "C") <= ($1::text::xid8, $2::timestamptz, $3)`, posX, posC, posId)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		if !released[id] {
			skipped++
		}
	}
	rows.Close()
	if n, _ := strconv.Atoi(os.Getenv("HORIZON_TEST_LOG")); n > 0 {
		t.Logf("inserted=%d released=%d skipped=%d", inserted.Load(), len(released), skipped)
	}
	if len(released) < 1000 {
		t.Fatalf("too few rows (%d) to judge the horizon", len(released))
	}
	if skipped != 0 {
		t.Fatalf("%d committed journal rows were skipped by the ordered release (%d released, %d inserted)", skipped, len(released), inserted.Load())
	}
}

// A transaction that was assigned its id before it inserts a journal row takes that older id as the
// row's commit position. Until it commits it must hold the release back: the horizon may not depend on
// the transaction already holding a lock on the journal.
func TestRealtimeJournalHorizonHoldsATransactionWithAnEarlierId(t *testing.T) {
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

	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	var held string
	if err := tx.QueryRow(ctx, `SELECT pg_current_xact_id()::text`).Scan(&held); err != nil { // the id is assigned, no journal lock yet
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ { // later transactions commit journal rows above it
		if _, err := pool.Exec(ctx, `INSERT INTO public._realtime_events (id, source, op, collection_id, record_id) VALUES ($1, 'hooks', 'create', 'horizon-test', 'r')`, fmt.Sprintf("rt.later%d", i)); err != nil {
			t.Fatal(err)
		}
	}
	horizon, _, err := apis.RealtimeJournalHorizons(app.ConcurrentDB())
	if err != nil {
		t.Fatal(err)
	}
	h, _ := strconv.ParseUint(horizon, 10, 64)
	x, _ := strconv.ParseUint(held, 10, 64)
	if h > x {
		t.Fatalf("the release horizon %d passed the in-flight transaction %d: its journal row would be skipped", h, x)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO public._realtime_events (id, source, op, collection_id, record_id) VALUES ('rt.earlier', 'hooks', 'create', 'horizon-test', 'r')`); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	horizon, _, err = apis.RealtimeJournalHorizons(app.ConcurrentDB())
	if err != nil {
		t.Fatal(err)
	}
	if h, _ = strconv.ParseUint(horizon, 10, 64); h <= x {
		t.Fatalf("the horizon %d did not move past the committed transaction %d", h, x)
	}
}
