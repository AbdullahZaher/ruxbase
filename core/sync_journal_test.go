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
)

// Reproduce a transaction with a lower xid and lower sequence that commits
// after a later writer and after the first page has already been delivered.
func TestPostgreSQL_SyncJournalSnapshotWindows(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	db, ok := app.ConcurrentDB().(*dbx.DB)
	if !ok {
		t.Fatal("expected PostgreSQL connection pool")
	}
	if err := syncjournal.Install(ctx, db); err != nil {
		t.Fatal(err)
	}
	if _, err := db.NewQuery("CREATE TABLE {{sync_journal_fixture}} ([[id]] text PRIMARY KEY)").WithContext(ctx).Execute(); err != nil {
		t.Fatal(err)
	}
	var persistence string
	if err := db.NewQuery("SELECT relpersistence::text FROM pg_class WHERE oid = '_sync_journal'::regclass").WithContext(ctx).Row(&persistence); err != nil || persistence != "p" {
		t.Fatalf("journal is not a permanent logged table: %q %v", persistence, err)
	}

	appendRecord := func(tx *dbx.Tx, collection, id string) error {
		if _, err := tx.NewQuery("INSERT INTO {{sync_journal_fixture}} ([[id]]) VALUES ({:id})").Bind(dbx.Params{"id": id}).WithContext(ctx).Execute(); err != nil {
			return err
		}
		return syncjournal.Append(ctx, tx, collection, id, "create")
	}

	write := func(ids ...string) error {
		return db.TransactionalContext(ctx, nil, func(tx *dbx.Tx) error {
			for _, id := range ids {
				if err := appendRecord(tx, "docs", id); err != nil {
					return err
				}
			}
			return nil
		})
	}
	if err := write("baseline"); err != nil {
		t.Fatal(err)
	}

	ready := make(chan struct{})
	release := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- app.RunInTransactionWithContext(ctx, func(txApp core.App) error {
			tx := txApp.DB().Unwrap().(*dbx.Tx)
			if err := appendRecord(tx, "docs", "late"); err != nil {
				return err
			}
			close(ready)
			select {
			case <-release:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})
	}()
	joined := false
	defer func() {
		cancel()
		if !joined {
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Error("late transaction did not finish")
			}
		}
	}()

	select {
	case <-ready:
	case err := <-done:
		joined = true
		t.Fatalf("late transaction did not reach barrier: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	lower, err := syncjournal.Snapshot(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	if err := write("fast-one", "fast-two"); err != nil {
		t.Fatal(err)
	}
	upper, err := syncjournal.Snapshot(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	first, err := syncjournal.ReadPage(ctx, db, "docs", lower, upper, syncjournal.Position{}, 1)
	if err != nil || !first.More || len(first.Changes) != 1 || first.Changes[0].RecordID != "fast-one" {
		t.Fatalf("incorrect first page: %+v %v", first, err)
	}

	close(release)
	select {
	case err := <-done:
		joined = true
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := write("after-upper"); err != nil {
		t.Fatal(err)
	}
	rollback := errors.New("intentional rollback")
	err = db.TransactionalContext(ctx, nil, func(tx *dbx.Tx) error {
		if err := appendRecord(tx, "docs", "rolled-back"); err != nil {
			return err
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("expected rollback: %v", err)
	}
	if err := db.TransactionalContext(ctx, nil, func(tx *dbx.Tx) error {
		return appendRecord(tx, "other", "unrelated")
	}); err != nil {
		t.Fatal(err)
	}

	second, err := syncjournal.ReadPage(ctx, db, "docs", lower, upper, first.Next, 1)
	if err != nil || second.More || len(second.Changes) != 1 || second.Changes[0].RecordID != "fast-two" {
		t.Fatalf("fixed window changed after concurrent commit: %+v %v", second, err)
	}
	nextUpper, err := syncjournal.Snapshot(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	next, err := syncjournal.ReadPage(ctx, db, "docs", upper, nextUpper, syncjournal.Position{}, 10)
	if err != nil || next.More || len(next.Changes) != 2 || next.Changes[0].RecordID != "late" || next.Changes[1].RecordID != "after-upper" {
		t.Fatalf("late commit omitted or unrelated/rolled-back event exposed: %+v %v", next, err)
	}
	if next.Changes[0].Sequence >= first.Changes[0].Sequence {
		t.Fatal("fixture did not reproduce lower-sequence late commit")
	}
	empty, err := syncjournal.ReadPage(ctx, db, "docs", nextUpper, nextUpper, syncjournal.Position{}, 10)
	if err != nil || empty.More || len(empty.Changes) != 0 {
		t.Fatalf("completed window replayed entries: %+v %v", empty, err)
	}
	var rolledBack int
	if err := db.NewQuery("SELECT count(*) FROM {{sync_journal_fixture}} WHERE [[id]] = 'rolled-back'").WithContext(ctx).Row(&rolledBack); err != nil || rolledBack != 0 {
		t.Fatalf("source mutation did not roll back: %d %v", rolledBack, err)
	}
}

// Exercise the production-sized page boundary, deletion identifiers, and
// subtransaction rollback in one disposable PostgreSQL fixture.
func TestPostgreSQL_SyncJournalPageBoundary(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	db, ok := app.ConcurrentDB().(*dbx.DB)
	if !ok {
		t.Fatal("expected PostgreSQL connection pool")
	}
	if err := syncjournal.Install(ctx, db); err != nil {
		t.Fatal(err)
	}
	lower, err := syncjournal.Snapshot(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	if err := app.RunInTransactionWithContext(ctx, func(txApp core.App) error {
		// All 501 changes share the top-level xid, so page ordering must use
		// the secondary sequence key and not only transaction identity.
		if _, err := txApp.DB().NewQuery(`
			INSERT INTO {{_sync_journal}} ([[transaction_id]], [[collection_id]], [[record_id]], [[operation]])
			SELECT pg_current_xact_id(), 'docs', series.n::text, 'update'
			FROM generate_series(1, 501) AS series(n)
			ORDER BY series.n
		`).WithContext(ctx).Execute(); err != nil {
			return err
		}
		return syncjournal.Append(ctx, txApp.DB().Unwrap().(*dbx.Tx), "docs", "deleted-record", "delete")
	}); err != nil {
		t.Fatal(err)
	}
	rollback := errors.New("nested rollback")
	if err := app.RunInTransactionWithContext(ctx, func(txApp core.App) error {
		err := txApp.RunInTransactionWithContext(ctx, func(nested core.App) error {
			if err := syncjournal.Append(ctx, nested.DB().Unwrap().(*dbx.Tx), "docs", "nested-rollback", "delete"); err != nil {
				return err
			}
			return rollback
		})
		if !errors.Is(err, rollback) {
			return errors.New("expected nested rollback")
		}
		return syncjournal.Append(ctx, txApp.DB().Unwrap().(*dbx.Tx), "docs", "after-rollback", "create")
	}); err != nil {
		t.Fatal(err)
	}
	upper, err := syncjournal.Snapshot(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	first, err := syncjournal.ReadPage(ctx, db, "docs", lower, upper, syncjournal.Position{}, syncjournal.MaxPageSize)
	if err != nil || len(first.Changes) != 500 || !first.More {
		t.Fatalf("first page: count=%d more=%v err=%v", len(first.Changes), first.More, err)
	}
	second, err := syncjournal.ReadPage(ctx, db, "docs", lower, upper, first.Next, syncjournal.MaxPageSize)
	if err != nil || len(second.Changes) != 3 || second.More {
		t.Fatalf("second page: count=%d more=%v err=%v", len(second.Changes), second.More, err)
	}
	if second.Changes[0].RecordID != "501" ||
		second.Changes[1].RecordID != "deleted-record" ||
		second.Changes[1].Operation != "delete" ||
		second.Changes[2].RecordID != "after-rollback" {
		t.Fatalf("unexpected page contents: %+v", second.Changes)
	}
	seen := make(map[string]bool)
	for _, page := range []syncjournal.Page{first, second} {
		for _, change := range page.Changes {
			if seen[change.RecordID] {
				t.Fatalf("duplicate record in test window: %s", change.RecordID)
			}
			seen[change.RecordID] = true
		}
	}
	if seen["nested-rollback"] || len(seen) != 503 {
		t.Fatal("missing change or rolled-back journal entry")
	}
	if _, err := syncjournal.ReadPage(ctx, db, "docs", lower, upper, syncjournal.Position{}, syncjournal.MaxPageSize+1); err == nil {
		t.Fatal("oversized page was accepted")
	}
}
