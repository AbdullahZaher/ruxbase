package core_test

import (
	"testing"

	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
)

// TestRecordsQueryAfterFieldChange checks that a records query prepared on a
// connection before a collection field change is retried after the change
// ("cached plan must not change result type").
func TestRecordsQueryAfterFieldChange(t *testing.T) {
	app, _ := tests.NewTestApp()
	defer app.Cleanup()

	collection := core.NewBaseCollection("cached_plan")
	collection.Fields.Add(&core.TextField{Name: "title"})
	if err := app.Save(collection); err != nil {
		t.Fatal(err)
	}

	for i := 0; i < 3; i++ {
		if _, err := app.FindRecordsByFilter("cached_plan", "title = 'a'", "", 0, 0); err != nil {
			t.Fatal(err)
		}
	}

	collection.Fields.Add(&core.TextField{Name: "extra"})
	if err := app.Save(collection); err != nil {
		t.Fatal(err)
	}

	for i := 0; i < 3; i++ {
		if _, err := app.FindRecordsByFilter("cached_plan", "title = 'a'", "", 0, 0); err != nil {
			t.Fatalf("[%d] Expected the query to succeed after the field change, got %v", i, err)
		}
	}
}

// TestPostgreSQL_QUAL05_CachedPlanTxDoesNotDuplicateMutations verifies that
// when a prepared statement hits SQLSTATE 0A000 inside a transaction after a
// schema change, the transaction rolls back cleanly without duplicating
// mutations, whereas non-transactional queries recover transparently.
func TestPostgreSQL_QUAL05_CachedPlanTxDoesNotDuplicateMutations(t *testing.T) {
	app, _ := tests.NewTestApp()
	defer app.Cleanup()

	collection := core.NewBaseCollection("cached_plan_tx")
	collection.Fields.Add(&core.TextField{Name: "title"})
	if err := app.Save(collection); err != nil {
		t.Fatal(err)
	}

	// Warm prepared statements on the pool.
	for range 3 {
		if _, err := app.FindRecordsByFilter("cached_plan_tx", "title = 'seed'", "", 0, 0); err != nil {
			t.Fatal(err)
		}
	}

	// Mutate schema to invalidate cached plans.
	collection.Fields.Add(&core.TextField{Name: "extra"})
	if err := app.Save(collection); err != nil {
		t.Fatal(err)
	}

	// Inside a transaction, perform a write followed by a SELECT *.
	// Even if 0A000 occurs on the SELECT *, the transaction must not duplicate the write.
	txErr := app.RunInTransaction(func(txApp core.App) error {
		rec := core.NewRecord(collection)
		rec.Set("title", "tx-item")
		if err := txApp.Save(rec); err != nil {
			return err
		}
		_, err := txApp.FindRecordsByFilter("cached_plan_tx", "title = 'tx-item'", "", 0, 0)
		return err
	})

	records, err := app.FindRecordsByFilter("cached_plan_tx", "title = 'tx-item'", "", 0, 0)
	if err != nil {
		t.Fatalf("post-tx non-transactional query failed: %v", err)
	}

	if txErr != nil {
		if len(records) != 0 {
			t.Fatalf("expected 0 committed records on rolled-back tx (%v), got %d", txErr, len(records))
		}
	} else if len(records) != 1 {
		t.Fatalf("expected exactly 1 committed record on succeeded tx, got %d", len(records))
	}
}
