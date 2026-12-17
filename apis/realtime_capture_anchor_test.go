package apis_test

import (
	"testing"

	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/core"
)

// The post-commit lookup of a committed capture only reads the journal row. The
// observation stamp stays with the frontier observer, so the commit path does
// not write a second durable journal transaction (the observer still stamps it).
func TestRealtimeCaptureLookupLeavesObservationToObserver(t *testing.T) {
	app, col, pool, ctx := atomicRealtimeFixture(t)

	record := core.NewRecord(col)
	record.Id = "lookupnostamp01"
	record.Set("label", "lookup")
	if err := app.Save(record); err != nil {
		t.Fatal(err)
	}

	// no router is bound, so the post-commit hook has not stamped the capture
	var unstampedBefore bool
	if err := pool.QueryRow(ctx, `SELECT bool_and(capture_expires_at IS NULL) FROM public._realtime_events WHERE record_id = $1`, record.Id).Scan(&unstampedBefore); err != nil {
		t.Fatal(err)
	}
	if !unstampedBefore {
		t.Fatal("precondition failed: the capture row was observed before the lookup")
	}

	id, err := apis.RealtimeCaptureAnchorForTest(app, col.Id, "create", record.Id)
	if err != nil {
		t.Fatal(err)
	}

	var unstampedAfter bool
	if err := pool.QueryRow(ctx, `SELECT capture_expires_at IS NULL FROM public._realtime_events WHERE id = $1`, id).Scan(&unstampedAfter); err != nil {
		t.Fatal(err)
	}
	if !unstampedAfter {
		t.Fatal("the post-commit lookup stamped the capture row; observation must stay with the observer")
	}
}
