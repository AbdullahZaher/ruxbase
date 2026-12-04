package core_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/internal/syncjournal"
	"github.com/AbdullahZaher/ruxbase/tests"
	"github.com/jackc/pgx/v5/pgconn"
)

func newCaptureFixture(t *testing.T) (*tests.TestApp, *dbx.DB, context.Context) {
	t.Helper()
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Cleanup)
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	t.Cleanup(cancel)
	db, ok := app.ConcurrentDB().(*dbx.DB)
	if !ok {
		t.Fatal("expected PostgreSQL connection pool")
	}
	if err := db.TransactionalContext(ctx, nil, func(tx *dbx.Tx) error {
		if err := syncjournal.Install(ctx, tx); err != nil {
			return err
		}
		return syncjournal.InstallCapture(ctx, tx)
	}); err != nil {
		t.Fatal(err)
	}
	return app, db, ctx
}

func attachCaptureFixture(t *testing.T, ctx context.Context, db *dbx.DB, table, collection string) {
	t.Helper()
	if err := db.TransactionalContext(ctx, nil, func(tx *dbx.Tx) error {
		return syncjournal.AttachCapture(ctx, tx, table, collection)
	}); err != nil {
		t.Fatal(err)
	}
}

func captureFixtureExec(t *testing.T, ctx context.Context, db dbx.Builder, statement string) {
	t.Helper()
	if _, err := db.NewQuery(statement).WithContext(ctx).Execute(); err != nil {
		t.Fatal(err)
	}
}

func captureFixtureSnapshot(t *testing.T, ctx context.Context, db dbx.Builder) string {
	t.Helper()
	snapshot, err := syncjournal.Snapshot(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	return snapshot
}

func captureFixtureChanges(t *testing.T, ctx context.Context, db dbx.Builder, collection, lower string, want ...string) {
	t.Helper()
	upper := captureFixtureSnapshot(t, ctx, db)
	page, err := syncjournal.ReadPage(ctx, db, collection, lower, upper, syncjournal.Position{}, 100)
	if err != nil || page.More || len(page.Changes) != len(want) {
		t.Fatalf("unexpected %s changes: %+v, %v; want %v", collection, page, err, want)
	}
	for i, change := range page.Changes {
		if got := change.Operation + ":" + change.RecordID; got != want[i] {
			t.Fatalf("change %d: got %q, want %q", i, got, want[i])
		}
	}
}

func TestPostgreSQL_SyncJournalTransactionalCapture(t *testing.T) {
	app, db, ctx := newCaptureFixture(t)
	captureFixtureExec(t, ctx, db, `
		CREATE TABLE public.capture_parent (id text PRIMARY KEY, title text NOT NULL);
		CREATE TABLE public.capture_child (
			id text PRIMARY KEY, parent_id text NOT NULL REFERENCES public.capture_parent(id)
				ON UPDATE CASCADE ON DELETE CASCADE
		);
	`)
	attachCaptureFixture(t, ctx, db, "capture_parent", "parents")
	attachCaptureFixture(t, ctx, db, "capture_child", "children")

	// Ordinary app model writes and native SQL use exactly the same capture path.
	col := core.NewBaseCollection("capture_records")
	col.Fields.Add(&core.TextField{Name: "title"})
	if err := app.Save(col); err != nil {
		t.Fatal(err)
	}
	attachCaptureFixture(t, ctx, db, col.Name, col.Id)
	lower := captureFixtureSnapshot(t, ctx, db)
	rec := core.NewRecord(col)
	rec.Set("title", "first")
	if err := app.Save(rec); err != nil {
		t.Fatal(err)
	}
	rec.Set("title", "second")
	if err := app.Save(rec); err != nil {
		t.Fatal(err)
	}
	if err := app.Delete(rec); err != nil {
		t.Fatal(err)
	}

	captureFixtureExec(t, ctx, db, `
		INSERT INTO public.capture_parent VALUES ('p1', 'first');
		INSERT INTO public.capture_child VALUES ('c1', 'p1');
		UPDATE public.capture_parent SET title = 'second' WHERE id = 'p1';
		UPDATE public.capture_parent SET id = 'p2' WHERE id = 'p1';
		DELETE FROM public.capture_parent WHERE id = 'p2';
	`)
	rollback := errors.New("intentional capture rollback")
	err := db.TransactionalContext(ctx, nil, func(tx *dbx.Tx) error {
		if _, err := tx.NewQuery("INSERT INTO public.capture_parent VALUES ('rolled-back', 'x')").WithContext(ctx).Execute(); err != nil {
			return err
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("rollback failed: %v", err)
	}

	if err := app.RunInTransactionWithContext(ctx, func(txApp core.App) error {
		err := txApp.RunInTransactionWithContext(ctx, func(nested core.App) error {
			if _, err := nested.DB().NewQuery("INSERT INTO public.capture_parent VALUES ('nested-rollback', 'x')").WithContext(ctx).Execute(); err != nil {
				return err
			}
			return rollback
		})
		if !errors.Is(err, rollback) {
			return errors.New("expected nested rollback")
		}
		_, err = txApp.DB().NewQuery("INSERT INTO public.capture_parent VALUES ('kept', 'x')").WithContext(ctx).Execute()
		return err
	}); err != nil {
		t.Fatal(err)
	}

	// TRUNCATE is deliberately unsupported: it must fail without losing data.
	if _, err := db.NewQuery("TRUNCATE public.capture_parent CASCADE").WithContext(ctx).Execute(); err == nil {
		t.Fatal("captured table was truncated")
	}
	var count int
	if err := db.NewQuery("SELECT count(*) FROM public.capture_parent WHERE id = 'kept'").WithContext(ctx).Row(&count); err != nil || count != 1 {
		t.Fatalf("truncate or rollback corrupted source rows: %d %v", count, err)
	}

	captureFixtureChanges(t, ctx, db, col.Id, lower, "create:"+rec.Id, "update:"+rec.Id, "delete:"+rec.Id)
	captureFixtureChanges(t, ctx, db, "parents", lower, "create:p1", "update:p1", "delete:p1", "create:p2", "delete:p2", "create:kept")
	captureFixtureChanges(t, ctx, db, "children", lower, "create:c1", "update:c1", "delete:c1")
}

func TestPostgreSQL_SyncJournalCapturePrivileges(t *testing.T) {
	_, db, ctx := newCaptureFixture(t)
	captureFixtureExec(t, ctx, db, `
		CREATE TABLE public.capture_restricted (id text PRIMARY KEY, secret text NOT NULL);
		GRANT INSERT, UPDATE, DELETE, SELECT ON public.capture_restricted TO ruxbase_authenticated;
		CREATE TABLE public.capture_invalid (id text);
	`)
	attachCaptureFixture(t, ctx, db, "capture_restricted", "restricted")

	// Restricted source writers may cause a trigger to append, but may not
	// read or forge journal rows or attach the privileged trigger elsewhere.
	var forbidden bool
	if err := db.NewQuery(`
		SELECT has_table_privilege('ruxbase_authenticated', 'public._sync_journal', 'SELECT,INSERT,UPDATE,DELETE,TRUNCATE')
			OR has_table_privilege('ruxbase_authenticated', 'public._sync_capture_registry', 'SELECT,INSERT,UPDATE,DELETE')
			OR has_sequence_privilege('ruxbase_authenticated', 'public._sync_journal_sequence_seq', 'USAGE,SELECT,UPDATE')
			OR has_function_privilege('ruxbase_authenticated', 'public._sync_capture_row()', 'EXECUTE')
	`).WithContext(ctx).Row(&forbidden); err != nil || forbidden {
		t.Fatalf("restricted role can access internal journal: %v %v", forbidden, err)
	}
	lower := captureFixtureSnapshot(t, ctx, db)
	if err := db.TransactionalContext(ctx, nil, func(tx *dbx.Tx) error {
		if _, err := tx.NewQuery("SET LOCAL ROLE ruxbase_authenticated").WithContext(ctx).Execute(); err != nil {
			return err
		}
		// Temporary objects must not shadow the definer's qualified targets.
		if _, err := tx.NewQuery(`
			CREATE TEMP TABLE _sync_journal (record_id text) ON COMMIT DROP;
			CREATE TEMP TABLE _sync_capture_registry (relation_id oid, collection_id text) ON COMMIT DROP;
		`).WithContext(ctx).Execute(); err != nil {
			return err
		}
		if _, err := tx.NewQuery("INSERT INTO public.capture_restricted VALUES ('r1', 'not journaled')").WithContext(ctx).Execute(); err != nil {
			return err
		}
		_, err := tx.NewQuery("UPDATE public.capture_restricted SET secret = 'changed' WHERE id = 'r1'").WithContext(ctx).Execute()
		return err
	}); err != nil {
		t.Fatal(err)
	}
	captureFixtureChanges(t, ctx, db, "restricted", lower, "create:r1", "update:r1")

	// Verify actual denied SQL, not only the catalog ACL predicates.
	for _, statement := range []string{
		"SELECT record_id FROM public._sync_journal",
		"DELETE FROM public._sync_journal",
		"INSERT INTO public._sync_capture_registry VALUES (1, 'forged')",
	} {
		err := db.TransactionalContext(ctx, nil, func(tx *dbx.Tx) error {
			if _, err := tx.NewQuery("SET LOCAL ROLE ruxbase_authenticated").WithContext(ctx).Execute(); err != nil {
				return err
			}
			_, err := tx.NewQuery(statement).WithContext(ctx).Execute()
			return err
		})
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "42501" {
			t.Fatalf("expected insufficient privilege for journal access, got %v", err)
		}
	}

	// A failure to append must abort the source write, never silently lose it.
	captureFixtureExec(t, ctx, db, "ALTER TABLE public._sync_journal ADD CHECK (record_id <> 'blocked')")
	if _, err := db.NewQuery("INSERT INTO public.capture_restricted VALUES ('blocked', 'x')").WithContext(ctx).Execute(); err == nil {
		t.Fatal("source write succeeded without a valid journal row")
	}
	var count int
	if err := db.NewQuery("SELECT count(*) FROM public.capture_restricted WHERE id = 'blocked'").WithContext(ctx).Row(&count); err != nil || count != 0 {
		t.Fatalf("failed capture left a source row: %d %v", count, err)
	}
	for _, table := range []string{"capture_invalid", "_sync_journal", "capture_restricted"} {
		err := db.TransactionalContext(ctx, nil, func(tx *dbx.Tx) error {
			return syncjournal.AttachCapture(ctx, tx, table, "invalid")
		})
		if err == nil {
			t.Fatalf("unsafe or duplicate attachment accepted: %s", table)
		}
	}
}
