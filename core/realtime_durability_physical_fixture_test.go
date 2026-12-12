package core_test

import (
	"context"
	"crypto/sha256"
	"fmt"
	"slices"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/internal/realtimedurability"
)

// Use the same migration implementation as system bootstrap, starting from
// the legacy UNLOGGED table layout. This fixture is only used in the fresh
// disposable physical crash and promotion test databases.
func prepareRealtimeDurabilityFixture(t *testing.T, ctx context.Context, db *dbx.DB) {
	t.Helper()
	captureFixtureExec(t, ctx, db, `
		CREATE UNLOGGED TABLE public._realtime_events (
			id text PRIMARY KEY NOT NULL, source text NOT NULL,
			op text NOT NULL, collection_id text NOT NULL,
			record_id text NOT NULL, snapshot jsonb,
			created timestamptz DEFAULT now() NOT NULL
		);
		CREATE INDEX idx__realtime_events_created ON public._realtime_events (created);
		INSERT INTO public._realtime_events (id, source, op, collection_id, record_id)
		VALUES ('pre-migration', 'hooks', 'create', 'durability-fixture', 'legacy');
	`)
	// Force a late migration failure after SET LOGGED and creation of the
	// gap table. The transaction must restore the original persistence and
	// leave no partially installed table, including after a preexisting row.
	captureFixtureExec(t, ctx, db, "CREATE TABLE public._sync_delete_receipts (fixture_conflict text)")
	if err := db.TransactionalContext(ctx, nil, func(tx *dbx.Tx) error {
		return realtimedurability.Install(ctx, tx)
	}); err == nil {
		t.Fatal("conflicting migration unexpectedly succeeded")
	}
	var original bool
	if err := db.NewQuery(`SELECT
		(SELECT relpersistence = 'u' FROM pg_catalog.pg_class WHERE oid = 'public._realtime_events'::regclass)
		AND to_regclass('public._realtime_replay_gaps') IS NULL
		AND (SELECT count(*) = 1 FROM public._realtime_events WHERE id = 'pre-migration')`).WithContext(ctx).Row(&original); err != nil || !original {
		t.Fatalf("failed migration did not restore original state: %v %v", original, err)
	}
	captureFixtureExec(t, ctx, db, "DROP TABLE public._sync_delete_receipts")
	if err := db.TransactionalContext(ctx, nil, func(tx *dbx.Tx) error {
		return realtimedurability.Install(ctx, tx)
	}); err != nil {
		t.Fatal(err)
	}
	var tables int
	if err := db.NewQuery(`SELECT count(*) FROM pg_catalog.pg_class
		WHERE oid IN ('public._realtime_events'::regclass, 'public._realtime_replay_gaps'::regclass, 'public._sync_delete_receipts'::regclass)
		AND relpersistence = 'p'`).WithContext(ctx).Row(&tables); err != nil || tables != 3 {
		t.Fatalf("migration did not create three permanent tables: %d %v", tables, err)
	}
	var exposed bool
	if err := db.NewQuery(`SELECT EXISTS (
		SELECT 1 FROM unnest(ARRAY['ruxbase_anon','ruxbase_authenticated','ruxbase_api']) AS r(role_name)
		CROSS JOIN unnest(ARRAY['public._realtime_replay_gaps','public._sync_delete_receipts']) AS t(table_name)
		WHERE has_table_privilege(r.role_name, t.table_name, 'SELECT,INSERT,UPDATE,DELETE,TRUNCATE,REFERENCES,TRIGGER')
	)`).WithContext(ctx).Row(&exposed); err != nil || exposed {
		t.Fatalf("internal durability table exposed to API role: %v %v", exposed, err)
	}
	if err := db.TransactionalContext(ctx, nil, func(tx *dbx.Tx) error {
		return writeRealtimeDurabilityFixture(ctx, tx, "committed")
	}); err != nil {
		t.Fatal(err)
	}
	verifyRealtimeDurabilityFixture(t, ctx, db)
}

func durabilityFixtureHash(s string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(s)))
}

func writeRealtimeDurabilityFixture(ctx context.Context, tx *dbx.Tx, name string) error {
	params := dbx.Params{"name": name, "key": durabilityFixtureHash(name), "hash": durabilityFixtureHash("request:" + name)}
	for _, sql := range []string{
		"INSERT INTO public._realtime_events (id, source, op, collection_id, record_id, snapshot) VALUES ({:name}, 'hooks', 'delete', 'durability-fixture', {:name}, jsonb_build_object('id', CAST({:name} AS text)))",
		"INSERT INTO public._realtime_replay_gaps (collection_id, gap_at) VALUES ({:name}, '2026-01-01 00:00:00+00'::timestamptz)",
		"INSERT INTO public._sync_delete_receipts (receipt_key, request_hash, created) VALUES ({:key}, {:hash}, '2026-01-01 00:00:00+00'::timestamptz)",
	} {
		if _, err := tx.NewQuery(sql).Bind(params).WithContext(ctx).Execute(); err != nil {
			return err
		}
	}
	return nil
}

// Verify exact persisted values, not only cardinalities or successful queries.
func verifyRealtimeDurabilityFixture(t *testing.T, ctx context.Context, db *dbx.DB) {
	t.Helper()
	for _, check := range []struct {
		sql  string
		want []string
	}{
		{"SELECT id || ':' || op || ':' || record_id || ':' || COALESCE(snapshot->>'id', '') FROM public._realtime_events ORDER BY id", []string{"committed:delete:committed:committed", "pre-migration:create:legacy:"}},
		{"SELECT collection_id || ':' || extract(epoch FROM gap_at)::bigint::text FROM public._realtime_replay_gaps ORDER BY collection_id", []string{"committed:1767225600"}},
		{"SELECT receipt_key || ':' || request_hash || ':' || extract(epoch FROM created)::bigint::text FROM public._sync_delete_receipts ORDER BY receipt_key", []string{durabilityFixtureHash("committed") + ":" + durabilityFixtureHash("request:committed") + ":1767225600"}},
	} {
		var got []string
		if err := db.NewQuery(check.sql).WithContext(ctx).Column(&got); err != nil || !slices.Equal(got, check.want) {
			t.Fatalf("realtime durability fixture differs: %v want %v: %v", got, check.want, err)
		}
	}
}
