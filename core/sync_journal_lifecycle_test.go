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

func TestPostgreSQL_SyncJournalProvisionRollback(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	db := app.ConcurrentDB().(*dbx.DB)
	abort := errors.New("migration rollback")
	err = db.TransactionalContext(ctx, nil, func(tx *dbx.Tx) error {
		if err := syncjournal.Provision(ctx, tx); err != nil {
			return err
		}
		return abort
	})
	if !errors.Is(err, abort) {
		t.Fatalf("expected migration rollback: %v", err)
	}
	var exists bool
	if err := db.NewQuery("SELECT to_regclass('public._sync_journal') IS NOT NULL OR to_regclass('public._sync_capture_registry') IS NOT NULL OR to_regprocedure('public._sync_capture_row()') IS NOT NULL OR to_regclass('public._sync_manifest_streams') IS NOT NULL").WithContext(ctx).Row(&exists); err != nil || exists {
		t.Fatalf("partial provisioning remained after rollback: %v %v", exists, err)
	}
	col := core.NewBaseCollection("ordinary_after_rollback")
	if err := app.Save(col); err != nil {
		t.Fatal(err)
	}
}

func TestPostgreSQL_SyncJournalSchemaLifecycle(t *testing.T) {
	app, db, ctx := newCaptureFixture(t)
	col := core.NewBaseCollection("capture_lifecycle")
	col.Fields.Add(&core.TextField{Name: "title"})
	if err := app.Save(col); err != nil {
		t.Fatal(err)
	}
	attachCaptureFixture(t, ctx, db, col.Name, col.Id)
	generation := func() string {
		t.Helper()
		var value string
		if err := db.NewQuery("SELECT generation::text FROM public._sync_capture_registry WHERE collection_id = {:id}").
			Bind(dbx.Params{"id": col.Id}).WithContext(ctx).Row(&value); err != nil {
			t.Fatal(err)
		}
		return value
	}
	firstGeneration := generation()
	lower := captureFixtureSnapshot(t, ctx, db)
	record := core.NewRecord(col)
	record.Set("title", "before")
	if err := app.Save(record); err != nil {
		t.Fatal(err)
	}

	reload := func() *core.Collection {
		t.Helper()
		fresh, err := app.FindCollectionByNameOrId(col.Id)
		if err != nil {
			t.Fatal(err)
		}
		return fresh
	}
	edited := reload()
	edited.Name = "capture_lifecycle_renamed"
	if err := app.Save(edited); !errors.Is(err, syncjournal.ErrCaptureAttached) {
		t.Fatalf("rename bypassed capture guard: %v", err)
	}
	edited = reload()
	edited.Fields.Add(&core.TextField{Name: "extra"})
	if err := app.Save(edited); !errors.Is(err, syncjournal.ErrCaptureAttached) {
		t.Fatalf("schema update bypassed capture guard: %v", err)
	}
	if err := app.Delete(reload()); !errors.Is(err, syncjournal.ErrCaptureAttached) {
		t.Fatalf("delete bypassed capture guard: %v", err)
	}
	if err := app.SyncRecordTableSchema(edited, reload()); !errors.Is(err, syncjournal.ErrCaptureAttached) {
		t.Fatalf("direct schema synchronization bypassed capture guard: %v", err)
	}

	abort := errors.New("detach rollback")
	err := db.TransactionalContext(ctx, nil, func(tx *dbx.Tx) error {
		if err := syncjournal.DetachCapture(ctx, tx, col.Id); err != nil {
			return err
		}
		return abort
	})
	if !errors.Is(err, abort) || generation() != firstGeneration {
		t.Fatalf("detachment rollback changed generation: %v", err)
	}
	record.Set("title", "after rollback")
	if err := app.Save(record); err != nil {
		t.Fatal(err)
	}
	captureFixtureChanges(t, ctx, db, col.Id, lower, "create:"+record.Id, "update:"+record.Id)

	// Detach, alter and reattach under the same physical transaction.
	if err := app.RunInTransactionWithContext(ctx, func(txApp core.App) error {
		tx := txApp.DB().Unwrap().(*dbx.Tx)
		if err := syncjournal.DetachCapture(ctx, tx, col.Id); err != nil {
			return err
		}
		fresh, err := txApp.FindCollectionByNameOrId(col.Id)
		if err != nil {
			return err
		}
		fresh.Name = "capture_lifecycle_renamed"
		fresh.Fields.Add(&core.TextField{Name: "extra"})
		if err := txApp.Save(fresh); err != nil {
			return err
		}
		return syncjournal.AttachCapture(ctx, tx, fresh.Name, fresh.Id)
	}); err != nil {
		t.Fatal(err)
	}
	if generation() == firstGeneration {
		t.Fatal("reattachment reused the old capture generation")
	}
	col = reload()
	if col.Name != "capture_lifecycle_renamed" || col.Fields.GetByName("extra") == nil {
		t.Fatal("controlled schema change did not commit")
	}
	lower = captureFixtureSnapshot(t, ctx, db)
	captureFixtureExec(t, ctx, db, "UPDATE public.capture_lifecycle_renamed SET title = 'renamed'")
	captureFixtureChanges(t, ctx, db, col.Id, lower, "update:"+record.Id)
	if err := app.RunInTransactionWithContext(ctx, func(txApp core.App) error {
		if err := syncjournal.DetachCapture(ctx, txApp.DB().Unwrap().(*dbx.Tx), col.Id); err != nil {
			return err
		}
		return txApp.Delete(col)
	}); err != nil {
		t.Fatal(err)
	}
	var exists bool
	if err := db.NewQuery("SELECT EXISTS (SELECT 1 FROM public._sync_capture_registry WHERE collection_id = {:id})").
		Bind(dbx.Params{"id": col.Id}).WithContext(ctx).Row(&exists); err != nil || exists {
		t.Fatalf("deleted collection retained capture registration: %v %v", exists, err)
	}
}
