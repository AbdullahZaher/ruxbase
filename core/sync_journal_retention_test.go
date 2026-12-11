package core_test

import (
	"errors"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/internal/syncjournal"
)

func TestPostgreSQL_SyncJournalHistoryReset(t *testing.T) {
	_, db, ctx := newCaptureFixture(t)
	captureFixtureExec(t, ctx, db, `
		CREATE TABLE public.capture_retention (id text PRIMARY KEY);
		CREATE TABLE public.capture_retention_other (id text PRIMARY KEY);
	`)
	attachCaptureFixture(t, ctx, db, "capture_retention", "retention")
	attachCaptureFixture(t, ctx, db, "capture_retention_other", "other")
	baseline, err := syncjournal.ReadBaselineIDs(ctx, db, "retention", 10)
	if err != nil || baseline.Generation == "" {
		t.Fatalf("missing generation-bound baseline: %+v %v", baseline, err)
	}
	captureFixtureExec(t, ctx, db, `
		INSERT INTO public.capture_retention VALUES ('a'), ('b'), ('c');
		INSERT INTO public.capture_retention_other VALUES ('other');
	`)
	state, err := (syncjournal.CursorState{Lower: baseline.Snapshot}).BeginWindow(captureFixtureSnapshot(t, ctx, db))
	if err != nil {
		t.Fatal(err)
	}
	read := func() (syncjournal.Page, error) {
		return syncjournal.ReadGenerationPage(ctx, db, "retention", baseline.Generation, state, 10)
	}
	if page, err := read(); err != nil || len(page.Changes) != 3 {
		t.Fatalf("initial history: %+v %v", page, err)
	}

	abort := errors.New("reset rollback")
	err = db.TransactionalContext(ctx, nil, func(tx *dbx.Tx) error {
		_, count, err := syncjournal.ResetCaptureHistory(ctx, tx, "retention", 2)
		if err != nil {
			return err
		}
		if count != 2 {
			return errors.New("incorrect rollback deletion bound")
		}
		return abort
	})
	if !errors.Is(err, abort) {
		t.Fatal(err)
	}
	if page, err := read(); err != nil || len(page.Changes) != 3 {
		t.Fatalf("rollback invalidated history: %+v %v", page, err)
	}

	var generation string
	err = db.TransactionalContext(ctx, nil, func(tx *dbx.Tx) error {
		var count int64
		var err error
		generation, count, err = syncjournal.ResetCaptureHistory(ctx, tx, "retention", 2)
		if err == nil && count != 2 {
			return errors.New("incorrect deletion bound")
		}
		return err
	})
	if err != nil || generation == "" || generation == baseline.Generation {
		t.Fatalf("reset failed: %s %v", generation, err)
	}
	if page, err := read(); !errors.Is(err, syncjournal.ErrGenerationReset) || len(page.Changes) != 0 {
		t.Fatalf("old generation accepted: %+v %v", page, err)
	}
	var remaining, other int
	if err := db.NewQuery("SELECT count(*) FROM public._sync_journal WHERE collection_id = 'retention'").WithContext(ctx).Row(&remaining); err != nil || remaining != 1 {
		t.Fatalf("incorrect retained rows: %d %v", remaining, err)
	}
	if err := db.NewQuery("SELECT count(*) FROM public._sync_journal WHERE collection_id = 'other'").WithContext(ctx).Row(&other); err != nil || other != 1 {
		t.Fatalf("unrelated collection changed: %d %v", other, err)
	}
	fresh, err := syncjournal.ReadBaselineIDs(ctx, db, "retention", 10)
	if err != nil || fresh.Generation != generation || len(fresh.IDs) != 3 {
		t.Fatalf("reset affected source rows: %+v %v", fresh, err)
	}
	captureFixtureExec(t, ctx, db, "INSERT INTO public.capture_retention VALUES ('d')")
	newState, err := (syncjournal.CursorState{Lower: fresh.Snapshot}).BeginWindow(captureFixtureSnapshot(t, ctx, db))
	if err != nil {
		t.Fatal(err)
	}
	page, err := syncjournal.ReadGenerationPage(ctx, db, "retention", fresh.Generation, newState, 10)
	if err != nil || len(page.Changes) != 1 || page.Changes[0].RecordID != "d" {
		t.Fatalf("fresh window incorrect: %+v %v", page, err)
	}
	err = db.TransactionalContext(ctx, nil, func(tx *dbx.Tx) error {
		next, count, err := syncjournal.ResetCaptureHistory(ctx, tx, "retention", 0)
		if err == nil && (next == generation || count != 0) {
			return errors.New("rotation-only reset changed history or reused generation")
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := syncjournal.ReadGenerationPage(ctx, db, "retention", fresh.Generation, newState, 10); !errors.Is(err, syncjournal.ErrGenerationReset) {
		t.Fatalf("rotation-only reset did not invalidate old history: %v", err)
	}
}
