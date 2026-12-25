package apis_test

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
	"github.com/AbdullahZaher/ruxbase/tools/subscriptions"
	"github.com/AbdullahZaher/ruxbase/tools/types"
)

func TestTenantMemberIDLookupPreservesMembershipTableErrors(t *testing.T) {
	app, _, user, _, _, fault := tenantAuthorityFixture(t, "create", "allowed", true)

	member, err := core.CheckTenantMemberId(app, user.Id)
	if err != nil || !member {
		t.Fatalf("positive control must find the existing membership identity: member=%v error=%v", member, err)
	}

	fault.armed.Store(true)
	member, err = core.CheckTenantMemberId(app, user.Id)
	if member || !errors.Is(err, errSnapshotAccessBackend) || !fault.failed.Load() {
		t.Fatalf("membership table probe failure was lost: member=%v injected=%v error=%v", member, fault.failed.Load(), err)
	}

	fault.armed.Store(true)
	if !core.IsTenantMemberId(app, user.Id) || !fault.failed.Load() {
		t.Fatal("the compatibility predicate must treat an uncertain membership identity as reserved")
	}

	member, err = core.CheckTenantMemberId(app, user.Id)
	if err != nil || !member {
		t.Fatalf("a failed lookup must not be cached as an available identity: member=%v error=%v", member, err)
	}
}

func TestAuthRecordCreatePreservesTenantMembershipLookupFailure(t *testing.T) {
	app, _, user, _, _, fault := tenantAuthorityFixture(t, "create", "allowed", true)
	t.Cleanup(app.Cleanup)
	authCollection := core.NewAuthCollection("reserved_identity_targets")
	authCollection.CreateRule = types.Pointer("")
	if err := app.Save(authCollection); err != nil {
		t.Fatal(err)
	}

	request := func(name string, armFault bool, expectedStatus int) {
		t.Helper()
		scenario := tests.ApiScenario{
			Name:                  name,
			Method:                http.MethodPost,
			URL:                   "/api/collections/" + authCollection.Name + "/records",
			Body:                  strings.NewReader(`{"id":"` + user.Id + `","email":"new-reserved@example.test","password":"1234567890","passwordConfirm":"1234567890"}`),
			ExpectedStatus:        expectedStatus,
			ExpectedContent:       []string{`"data"`},
			TestAppFactory:        func(testing.TB) *tests.TestApp { return app },
			DisableTestAppCleanup: true,
			BeforeTestFunc: func(testing.TB, *tests.TestApp, *core.ServeEvent) {
				fault.armed.Store(armFault)
			},
		}
		scenario.Test(t)
	}

	request("database error", true, http.StatusInternalServerError)
	if !fault.failed.Load() {
		t.Fatal("the auth creation guard did not exercise the failed membership-table probe")
	}
	if _, err := app.FindRecordById(authCollection, user.Id); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("an uncertain reserved identity was created or read failed unexpectedly: %v", err)
	}

	fault.failed.Store(false)
	checksBefore := fault.checks.Load()
	request("active membership positive control", false, http.StatusBadRequest)
	if fault.failed.Load() || fault.checks.Load() <= checksBefore {
		t.Fatal("the positive control did not complete the membership lookup without injecting an error")
	}
	if _, err := app.FindRecordById(authCollection, user.Id); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("the active membership identity should remain uncreated: %v", err)
	}
}

func TestRealtimeTenantJoinAuthorityFailureStopsConnectedStream(t *testing.T) {
	app, scopedCollection, user, _, _, fault := tenantAuthorityFixture(t, "create", "allowed", false)
	target, err := app.FindRecordById(scopedCollection, "anchor")
	if err != nil {
		t.Fatal(err)
	}
	tenantID := target.GetString(core.TenantIdField)

	sourceCollection := core.NewBaseCollection("tenant_join_authority_sources")
	sourceCollection.Fields.Add(&core.RelationField{Name: "target", CollectionId: scopedCollection.Id, MaxSelect: 1})
	sourceCollection.ListRule = types.Pointer("target.tenant_id = '" + tenantID + "'")
	if err := app.Save(sourceCollection); err != nil {
		t.Fatal(err)
	}
	source := core.NewRecord(sourceCollection)
	source.Id = "source000001abc"
	source.Set("target", target.Id)
	if err := app.Save(source); err != nil {
		t.Fatal(err)
	}

	newRequestInfo := func() *core.RequestInfo {
		return &core.RequestInfo{
			Headers: map[string]string{"x_tenant_id": tenantID},
			Auth:    user,
		}
	}
	if allowed, err := app.CanAccessRecord(source, newRequestInfo(), sourceCollection.ListRule); err != nil || !allowed {
		t.Fatalf("positive control must authorize the joined tenant record: allowed=%v error=%v", allowed, err)
	}

	// The source collection is unscoped, so CanAccessRecord's direct record
	// guard is not the check under test. The access rule reaches the scoped
	// collection through the relation resolver.
	fault.armed.Store(true)
	allowed, err := app.CanAccessRecord(source, newRequestInfo(), sourceCollection.ListRule)
	if allowed || !errors.Is(err, errSnapshotAccessBackend) || !fault.failed.Load() {
		t.Fatalf("joined membership lookup failure was treated as a rule denial: allowed=%v injected=%v error=%v", allowed, fault.failed.Load(), err)
	}

	client := subscriptions.NewDefaultClient()
	t.Cleanup(client.Discard)
	topic := sourceCollection.Name + "/*?options=" + url.QueryEscape(`{"headers":{"X-Tenant-Id":"`+tenantID+`"}}`)
	client.Subscribe(topic)
	client.Set(apis.RealtimeClientAuthKey, user)
	fault.failed.Store(false)
	fault.armed.Store(true)

	if err := apis.RealtimeCurrentRecordForTest(app, source, "join-error-cursor", client); err != nil {
		t.Fatal(err)
	}
	if !fault.failed.Load() || !client.IsDiscarded() || len(snapshotAccessReceived(client)) != 0 {
		t.Fatalf("uncertain joined authorization must discard before cursor delivery: injected=%v discarded=%v", fault.failed.Load(), client.IsDiscarded())
	}
}

func TestRealtimeSnapshotJoinedAuthorityFailureStopsLaterCursor(t *testing.T) {
	app, scoped, user, _, _, fault := tenantAuthorityFixture(t, "create", "allowed", false)
	target, err := app.FindRecordById(scoped, "anchor")
	if err != nil {
		t.Fatal(err)
	}
	tenantID := target.GetString(core.TenantIdField)
	sourceCollection := core.NewBaseCollection("snapshot_join_authority_sources")
	sourceCollection.Fields.Add(&core.RelationField{Name: "target", CollectionId: scoped.Id, MaxSelect: 1})
	sourceCollection.ListRule = types.Pointer("target.tenant_id = '" + tenantID + "'")
	if err := app.Save(sourceCollection); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"snpfirst0000001", "snpsecond000001"} {
		record := core.NewRecord(sourceCollection)
		record.Id = id
		record.Set("target", target.Id)
		if err := app.Save(record); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := app.DB().NewQuery("DELETE FROM {{" + sourceCollection.Name + "}}").Execute(); err != nil {
		t.Fatal(err)
	}
	var snapshots []string
	if err := app.DB().NewQuery("SELECT snapshot::text FROM _realtime_events WHERE collection_id={:collection} AND op='delete' ORDER BY id").
		Bind(dbx.Params{"collection": sourceCollection.Id}).Column(&snapshots); err != nil || len(snapshots) != 2 {
		t.Fatalf("delete snapshot fixture failed: count=%d error=%v", len(snapshots), err)
	}
	client := subscriptions.NewDefaultClient()
	t.Cleanup(client.Discard)
	client.Set(apis.RealtimeClientAuthKey, user)
	client.Subscribe(sourceCollection.Name + "/*?options=" + url.QueryEscape(`{"headers":{"X-Tenant-Id":"`+tenantID+`"}}`))
	fault.armed.Store(true)
	for i, snapshot := range snapshots {
		cursor := "snapshot-first-cursor"
		if i == 1 {
			cursor = "snapshot-second-cursor"
		}
		if err := apis.RealtimeDeletedSnapshotForTest(app, sourceCollection, snapshot, cursor, client); err != nil {
			t.Fatal(err)
		}
	}
	// ruxbase: a rule with related data isn't evaluated for deleted records at
	// all: the client is only asked to resynchronize, without record or cursor
	received := 0
	for len(client.Channel()) > 0 {
		msg := <-client.Channel()
		text := fmt.Sprintf("%s %s %s", msg.Name, msg.Id, msg.Data)
		if msg.Name != "PB_RESYNC_REQUIRED" || msg.Id != "" || strings.Contains(text, "snpfirst") || strings.Contains(text, "snpsecond") {
			t.Fatalf("unverifiable delete leaked: %s", text)
		}
		received++
	}
	if fault.failed.Load() || received == 0 {
		t.Fatalf("expected a resynchronization request: injected=%v messages=%d", fault.failed.Load(), received)
	}
}
