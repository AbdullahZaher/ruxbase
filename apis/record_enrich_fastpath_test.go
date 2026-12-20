package apis

import (
	"errors"
	"testing"

	"github.com/AbdullahZaher/ruxbase/core"
)

func TestTriggerRecordEnrichHooksFastPath(t *testing.T) {
	app := core.NewBaseApp(core.BaseAppConfig{DataDir: t.TempDir()})
	col := core.NewBaseCollection("enrich_fastpath")
	records := []*core.Record{core.NewRecord(col), core.NewRecord(col), core.NewRecord(col)}

	// Empty records must return nil without invoking finalizer (matches prior behavior).
	called := 0
	if err := triggerRecordEnrichHooks(app, nil, nil, func() error { called++; return nil }); err != nil {
		t.Fatal(err)
	}
	if called != 0 {
		t.Fatalf("expected finalizer not to run for empty records, got %d", called)
	}

	// Empty hook runs finalizer once and propagates its error.
	sentinel := errors.New("finalizer error")
	err := triggerRecordEnrichHooks(app, nil, records, func() error { called++; return sentinel })
	if !errors.Is(err, sentinel) || called != 1 {
		t.Fatalf("expected sentinel error and 1 finalizer call, got err=%v called=%d", err, called)
	}

	// Nil finalizer with empty hook returns nil.
	if err := triggerRecordEnrichHooks(app, nil, records, nil); err != nil {
		t.Fatal(err)
	}

	// Empty hook avoids per-record event and closure allocations even for 30 records.
	many := make([]*core.Record, 30)
	for i := range many {
		many[i] = core.NewRecord(col)
	}
	emptyAllocs := testing.AllocsPerRun(100, func() {
		_ = triggerRecordEnrichHooks(app, nil, many, nil)
	})
	if emptyAllocs > 1 {
		t.Fatalf("expected <=1 alloc for empty enrich hook with 30 records, got %v", emptyAllocs)
	}

	// Bound hook still invokes per record before finalizer.
	seen := 0
	called = 0
	app.OnRecordEnrich().BindFunc(func(e *core.RecordEnrichEvent) error {
		seen++
		return e.Next()
	})
	if err := triggerRecordEnrichHooks(app, nil, records, func() error { called++; return nil }); err != nil {
		t.Fatal(err)
	}
	if seen != len(records) || called != 1 {
		t.Fatalf("expected seen=%d called=1, got seen=%d called=%d", len(records), seen, called)
	}
	boundAllocs := testing.AllocsPerRun(100, func() {
		_ = triggerRecordEnrichHooks(app, nil, many, nil)
	})
	t.Logf("triggerRecordEnrichHooks 30 records: emptyAllocs=%v boundAllocs=%v", emptyAllocs, boundAllocs)
	if boundAllocs <= emptyAllocs {
		t.Fatalf("expected empty enrich hook to allocate less than bound hook (empty=%v bound=%v)", emptyAllocs, boundAllocs)
	}
}
