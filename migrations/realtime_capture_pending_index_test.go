package migrations_test

import (
	"os"
	"strings"
	"testing"

	"github.com/AbdullahZaher/ruxbase/core"
	_ "github.com/AbdullahZaher/ruxbase/migrations"
	"github.com/AbdullahZaher/ruxbase/tests"
)

// The observation stamp reads the next batch of pending captures in journal order.
// Without an ordered index over the pending rows, every batch sorts all pending
// captures, which grows with the unstamped backlog.
func TestRealtimeCapturePendingIndexMigration(t *testing.T) {
	if os.Getenv(tests.TestDatabaseURLEnv) == "" {
		t.Skip("RUXBASE_TEST_URL not configured")
	}

	testDB, err := tests.NewTestDatabase()
	if err != nil {
		t.Fatal(err)
	}
	app := core.NewBaseApp(core.BaseAppConfig{
		DataDir:       t.TempDir(),
		DatabaseURL:   testDB.URL,
		EncryptionEnv: "pb_test_env",
	})
	if err := app.Bootstrap(); err != nil {
		_ = tests.DropTestDatabase(testDB.Name)
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = app.ClearBootstrap()
		_ = tests.DropTestDatabase(testDB.Name)
	})

	if err := app.RunAllMigrations(); err != nil {
		t.Fatal(err)
	}

	hasIndex := func() bool {
		var exists bool
		if err := app.DB().NewQuery(`
			SELECT EXISTS (
				SELECT 1 FROM pg_catalog.pg_indexes
				WHERE schemaname = 'public'
					AND tablename = '_realtime_events'
					AND indexname = 'idx__realtime_events_capture_pending'
			)
		`).Row(&exists); err != nil {
			t.Fatal(err)
		}
		return exists
	}

	if !hasIndex() {
		t.Fatal("expected idx__realtime_events_capture_pending after RunAllMigrations")
	}

	// The migration rolls back cleanly and reapplies cleanly. The newer
	// auth snapshot migration is rolled back first.
	runner := core.NewMigrationsRunner(app, core.SystemMigrations)
	if _, err := runner.Down(2); err != nil {
		t.Fatal(err)
	}
	if hasIndex() {
		t.Fatal("expected idx__realtime_events_capture_pending to be dropped on Down(2)")
	}
	if _, err := runner.Up(); err != nil {
		t.Fatal(err)
	}
	if !hasIndex() {
		t.Fatal("expected idx__realtime_events_capture_pending after re-applying Up()")
	}

	// A large stamped history must not change which pending captures the batch reads.
	_, err = app.DB().NewQuery(`
		INSERT INTO public._realtime_events (id, source, op, collection_id, record_id, snapshot, capture_expires_at)
		SELECT 'rt.capture.' || lpad(g::text, 20, '0'), 'hooks', 'create', 'col_a', 'rec_' || g, '{}'::jsonb,
			CASE WHEN g <= 5000 THEN clock_timestamp() END
		FROM generate_series(1, 6000) AS g
	`).Execute()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.DB().NewQuery("ANALYZE public._realtime_events").Execute(); err != nil {
		t.Fatal(err)
	}

	rows, err := app.DB().NewQuery(`
		EXPLAIN
		SELECT id FROM public._realtime_events
		WHERE id LIKE 'rt.capture.%' AND capture_expires_at IS NULL
		ORDER BY commit_xid, created, id COLLATE "C" LIMIT 100
	`).Rows()
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var plan strings.Builder
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatal(err)
		}
		plan.WriteString(line)
		plan.WriteByte('\n')
	}
	if !strings.Contains(plan.String(), "idx__realtime_events_capture_pending") {
		t.Fatalf("expected the observation stamp to read the pending capture index, got:\n%s", plan.String())
	}
}
