package apis

import (
	"errors"
	"testing"

	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tools/types"
)

var errCollectionLookup = errors.New("collection lookup failed")

// lookupFailureApp is a bootstrapped app whose collection lookups fail.
type lookupFailureApp struct{ *r05cApp }

func (a *lookupFailureApp) IsBootstrapped() bool { return true }

func (a *lookupFailureApp) FindCachedCollectionByNameOrId(string) (*core.Collection, error) {
	return nil, errCollectionLookup
}

func TestRealtimeCollectionLookupFailureStopsTheStream(t *testing.T) {
	base, items, clients := newR05CFixture(t)
	app := &lookupFailureApp{base}
	record := core.NewRecord(items)
	record.Id = "rec_lookup00001"
	record.Set(core.TenantIdField, r05cTenant)
	failures := app.Cluster().RealtimeFailures()

	d, err := realtimeRecordDeliverer(app, "create", record, false, func(*core.Record, *core.RequestInfo, *string) (bool, error) {
		return true, nil
	}, "1_j.rt.lookup", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := realtimeFanOut(app, []realtimeClientDelivery{d}, true); err != nil {
		t.Fatal(err)
	}

	for _, client := range clients {
		if got := r05cReceived(client); len(got) != 0 || !client.IsDiscarded() {
			t.Fatalf("expected a closed stream without messages, got %v (closed=%t)", got, client.IsDiscarded())
		}
	}
	if app.Cluster().RealtimeFailures() <= failures {
		t.Fatal("the failure was not recorded")
	}
}

// The release loop already holds the current collection and needs no further lookup.
func TestRealtimeReleaseNeedsNoCollectionLookup(t *testing.T) {
	base, items, clients := newR05CFixture(t)
	items.ListRule = types.Pointer("")
	app := &lookupFailureApp{base}
	record := core.NewRecord(items)
	record.Id = "rec_lookup00002"
	record.Set(core.TenantIdField, r05cTenant)
	op := &realtimeLocalOp{}
	op.rec.Store(record)

	f := &realtimeFrontier{app: app}
	d := f.prepare(
		realtimeReplayStoredEvent{Op: "create", CollectionId: items.Id, RecordId: record.Id},
		op, map[string]*core.Collection{items.Id: items}, nil, nil, nil, false,
	)
	if d.commit == nil {
		t.Fatal("the released event was dropped")
	}
	if err := realtimeFanOut(app, []realtimeClientDelivery{d}, true); err != nil {
		t.Fatal(err)
	}
	for _, client := range clients {
		if got := r05cReceived(client); len(got) != 1 {
			t.Fatalf("expected one message, got %v", got)
		}
	}
}

func TestRealtimeBindRecordKeepsRecordState(t *testing.T) {
	old := core.NewBaseCollection("bind_items")
	old.Fields.Add(&core.TextField{Name: "label"})
	current := core.NewBaseCollection("bind_items")
	current.Id = old.Id
	current.Fields = core.NewFieldsList(old.Fields...)
	current.Fields.Add(&core.BoolField{Name: "added"})

	record := core.NewRecord(old)
	record.Id = "rec_bind0000001"
	record.Set("label", "before")
	if err := record.PostScan(); err != nil {
		t.Fatal(err)
	}
	record.Set("label", "after")

	bound := realtimeBindRecord(record, current)

	if got := bound.Original().GetString("label"); got != "before" {
		t.Fatalf("original label: %q", got)
	}
	if got := bound.GetString("label"); got != "after" {
		t.Fatalf("label: %q", got)
	}
	if bound.IsNew() || bound.Collection() != current {
		t.Fatal("expected an existing record of the current collection")
	}
}
