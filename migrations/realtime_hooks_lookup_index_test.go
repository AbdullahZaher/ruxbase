package migrations_test

import (
	"os"
	"strings"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/core"
	_ "github.com/AbdullahZaher/ruxbase/migrations"
	"github.com/AbdullahZaher/ruxbase/tests"
)

func TestRealtimeHooksLookupIndexMigration(t *testing.T) {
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
					AND indexname = 'idx__realtime_events_hooks_lookup'
			)
		`).Row(&exists); err != nil {
			t.Fatal(err)
		}
		return exists
	}

	if !hasIndex() {
		t.Fatal("expected idx__realtime_events_hooks_lookup after RunAllMigrations")
	}

	// Verify the migration rolls back cleanly and reapplies cleanly. The newer
	// auth snapshot and capture pending index migrations are rolled back first.
	runner := core.NewMigrationsRunner(app, core.SystemMigrations)
	if _, err := runner.Down(3); err != nil {
		t.Fatal(err)
	}
	if hasIndex() {
		t.Fatal("expected idx__realtime_events_hooks_lookup to be dropped on Down(3)")
	}
	if _, err := runner.Up(); err != nil {
		t.Fatal(err)
	}
	if !hasIndex() {
		t.Fatal("expected idx__realtime_events_hooks_lookup after re-applying Up()")
	}

	// Populate enough rows that Postgres prefers the covering partial index.
	_, err = app.DB().NewQuery(`
		INSERT INTO public._realtime_events (id, source, op, collection_id, record_id, snapshot)
		SELECT 'rt.test.' || lpad(g::text, 10, '0'), 'hooks', 'create', 'col_a', 'rec_' || g, '{}'::jsonb
		FROM generate_series(1, 500) AS g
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
		WHERE source = 'hooks' AND op = {:op} AND collection_id = {:c} AND record_id = {:r}
		ORDER BY commit_xid DESC, created DESC, id COLLATE "C" DESC LIMIT 1
	`).Bind(dbx.Params{"op": "create", "c": "col_a", "r": "rec_42"}).Rows()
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
	if !strings.Contains(plan.String(), "idx__realtime_events_hooks_lookup") {
		t.Fatalf("expected query plan to use idx__realtime_events_hooks_lookup, got:\n%s", plan.String())
	}
}
