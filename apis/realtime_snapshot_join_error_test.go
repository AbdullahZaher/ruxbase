package apis_test

import (
	"net/url"
	"strings"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tools/subscriptions"
	"github.com/AbdullahZaher/ruxbase/tools/types"
)

func TestA11SnapshotJoinedAuthorityErrorStopsCursor(t *testing.T) {
	app, scoped, user, _, _, fault := tenantAuthorityFixture(t, "create", "allowed", false)
	target, err := app.FindRecordById(scoped, "anchor")
	if err != nil {
		t.Fatal(err)
	}
	tenant := target.GetString(core.TenantIdField)
	source := core.NewBaseCollection("a11_snapshot_join_sources")
	source.Fields.Add(&core.RelationField{Name: "target", CollectionId: scoped.Id, MaxSelect: 1})
	source.ListRule = types.Pointer("target.tenant_id = '" + tenant + "'")
	if err := app.Save(source); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"a11first0000001", "a11second000001"} {
		rec := core.NewRecord(source)
		rec.Id = id
		rec.Set("target", target.Id)
		if err := app.Save(rec); err != nil {
			t.Fatal(err)
		}
	}
	first, err := app.FindRecordById(source, "a11first0000001")
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := app.CanAccessRecord(first, &core.RequestInfo{Auth: user, Headers: map[string]string{"x_tenant_id": tenant}}, source.ListRule); err != nil || !ok {
		t.Fatalf("positive control: allowed=%v err=%v", ok, err)
	}
	if _, err := app.DB().NewQuery("DELETE FROM a11_snapshot_join_sources").Execute(); err != nil {
		t.Fatal(err)
	}
	var snapshots []string
	if err := app.DB().NewQuery("SELECT snapshot::text FROM _realtime_events WHERE collection_id={:c} AND op='delete' ORDER BY id").Bind(dbx.Params{"c": source.Id}).Column(&snapshots); err != nil || len(snapshots) != 2 {
		t.Fatalf("capture fixture failed: %v count=%d", err, len(snapshots))
	}
	client := subscriptions.NewDefaultClient()
	defer client.Discard()
	client.Set(apis.RealtimeClientAuthKey, user)
	client.Subscribe(source.Name + "/*?options=" + url.QueryEscape(`{"headers":{"X-Tenant-Id":"`+tenant+`"}}`))
	fault.failed.Store(false)
	fault.armed.Store(true)
	for i, snapshot := range snapshots {
		cursor := "first-cursor"
		if i == 1 {
			cursor = "second-cursor"
		}
		if err := apis.RealtimeDeletedSnapshotForTest(app, source, snapshot, cursor, client); err != nil {
			t.Fatal(err)
		}
	}
	// ruxbase: a rule with related data isn't evaluated for deleted records at
	// all: the client is only asked to resynchronize, without record or cursor
	received := 0
	for len(client.Channel()) > 0 {
		msg := <-client.Channel()
		if msg.Name != "PB_RESYNC_REQUIRED" || msg.Id != "" || strings.Contains(string(msg.Data), "a11first") || strings.Contains(string(msg.Data), "a11second") {
			t.Fatalf("unverifiable delete leaked: %s %s %s", msg.Name, msg.Id, msg.Data)
		}
		received++
	}
	if fault.failed.Load() || received == 0 {
		t.Fatalf("expected a resynchronization request: injected=%v messages=%d", fault.failed.Load(), received)
	}
}

func TestA11SnapshotJoinedAuthorityNoFaultControl(t *testing.T) {
	app, scoped, user, _, _, fault := tenantAuthorityFixture(t, "create", "allowed", false)
	target, err := app.FindRecordById(scoped, "anchor")
	if err != nil {
		t.Fatal(err)
	}
	tenant := target.GetString(core.TenantIdField)
	source := core.NewBaseCollection("a11_snapshot_join_sources")
	source.Fields.Add(&core.RelationField{Name: "target", CollectionId: scoped.Id, MaxSelect: 1})
	source.ListRule = types.Pointer("target.tenant_id = '" + tenant + "'")
	if err := app.Save(source); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"a11first0000001", "a11second000001"} {
		rec := core.NewRecord(source)
		rec.Id = id
		rec.Set("target", target.Id)
		if err := app.Save(rec); err != nil {
			t.Fatal(err)
		}
	}
	first, err := app.FindRecordById(source, "a11first0000001")
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := app.CanAccessRecord(first, &core.RequestInfo{Auth: user, Headers: map[string]string{"x_tenant_id": tenant}}, source.ListRule); err != nil || !ok {
		t.Fatalf("positive control: allowed=%v err=%v", ok, err)
	}
	if _, err := app.DB().NewQuery("DELETE FROM a11_snapshot_join_sources").Execute(); err != nil {
		t.Fatal(err)
	}
	var snapshots []string
	if err := app.DB().NewQuery("SELECT snapshot::text FROM _realtime_events WHERE collection_id={:c} AND op='delete' ORDER BY id").Bind(dbx.Params{"c": source.Id}).Column(&snapshots); err != nil || len(snapshots) != 2 {
		t.Fatalf("capture fixture failed: %v count=%d", err, len(snapshots))
	}
	client := subscriptions.NewDefaultClient()
	defer client.Discard()
	client.Set(apis.RealtimeClientAuthKey, user)
	client.Subscribe(source.Name + "/*?options=" + url.QueryEscape(`{"headers":{"X-Tenant-Id":"`+tenant+`"}}`))
	fault.failed.Store(false)
	fault.armed.Store(false)
	for i, snapshot := range snapshots {
		cursor := "first-cursor"
		if i == 1 {
			cursor = "second-cursor"
		}
		if err := apis.RealtimeDeletedSnapshotForTest(app, source, snapshot, cursor, client); err != nil {
			t.Fatal(err)
		}
	}
	got := snapshotAccessReceived(client)
	t.Logf("positive authorization=true; joined lookup interrupted=%v; received=%v; discarded=%v", fault.failed.Load(), got, client.IsDiscarded())
	if fault.failed.Load() {
		t.Fatal("unexpected injection")
	}
	if client.IsDiscarded() || len(got) != 2 {
		t.Fatal("no-fault control did not receive both authorized snapshots")
	}
}
