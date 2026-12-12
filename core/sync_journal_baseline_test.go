package core_test

import (
	"context"
	"errors"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/internal/syncjournal"
)

func TestPostgreSQL_SyncJournalConsistentBaseline(t *testing.T) {
	_, db, ctx := newCaptureFixture(t)
	captureFixtureExec(t, ctx, db, "CREATE TABLE public.capture_baseline (id text PRIMARY KEY)")
	attachCaptureFixture(t, ctx, db, "capture_baseline", "baseline")
	captureFixtureExec(t, ctx, db, "INSERT INTO public.capture_baseline VALUES ('before')")

	lower, err := syncjournal.WithBaselineSnapshot(ctx, db, func(tx *dbx.Tx, snapshot string) error {
		var isolation, readOnly string
		if err := tx.NewQuery("SHOW transaction_isolation").WithContext(ctx).Row(&isolation); err != nil {
			return err
		}
		if err := tx.NewQuery("SHOW transaction_read_only").WithContext(ctx).Row(&readOnly); err != nil {
			return err
		}
		if isolation != "repeatable read" || readOnly != "on" {
			return errors.New("baseline transaction is not read-only repeatable read")
		}
		// The boundary already exists. Commit on a different connection
		// before the baseline read; the new row must not enter the baseline.
		if _, err := db.NewQuery("INSERT INTO public.capture_baseline VALUES ('after')").WithContext(ctx).Execute(); err != nil {
			return err
		}
		var count int
		if err := tx.NewQuery("SELECT count(*) FROM public.capture_baseline").WithContext(ctx).Row(&count); err != nil {
			return err
		}
		if count != 1 || snapshot == "" {
			return errors.New("concurrent write entered baseline snapshot")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	captureFixtureChanges(t, ctx, db, "baseline", lower, "create:after")
	result, err := syncjournal.ReadBaselineIDs(ctx, db, "baseline", 2)
	if err != nil || result.Snapshot == "" || len(result.IDs) != 2 ||
		result.IDs[0] != "after" || result.IDs[1] != "before" {
		t.Fatalf("unexpected baseline: %+v %v", result, err)
	}
	if result, err := syncjournal.ReadBaselineIDs(ctx, db, "baseline", 1); !errors.Is(err, syncjournal.ErrBaselineLimit) || result.Snapshot != "" || len(result.IDs) != 0 {
		t.Fatalf("overflow returned a partial checkpoint: %+v %v", result, err)
	}
	abort := errors.New("intentional baseline reader error")
	if got, err := syncjournal.WithBaselineSnapshot(ctx, db, func(*dbx.Tx, string) error {
		return abort
	}); !errors.Is(err, abort) || got != "" {
		t.Fatal("failed baseline returned a checkpoint")
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if result, err := syncjournal.ReadBaselineIDs(canceled, db, "baseline", 2); err == nil || result.Snapshot != "" {
		t.Fatal("canceled baseline returned a checkpoint")
	}
}
