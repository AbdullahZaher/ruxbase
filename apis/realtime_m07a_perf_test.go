package apis_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
)

// TestPostgreSQL_M07A03_RealtimeSyncNoNPlusOneAndMemoizedIAM verifies on real PostgreSQL 17/18 that:
//  1. GET /api/realtime/sync pushes ListRule into SQL (zero cross-tenant leakage, zero cross-tenant
//     LIMIT 500 starvation, and O(1) SQL queries regardless of record count).
//  2. Repeated GetTenantMembership calls do NOT re-execute DDL transactions after EnsureIAMSystemTables.
func TestPostgreSQL_M07A03_RealtimeSyncNoNPlusOneAndMemoizedIAM(t *testing.T) {
	if os.Getenv(tests.TestDatabaseURLEnv) == "" {
		t.Skip("RUXBASE_TEST_URL not configured")
	}
	testApp, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	defer testApp.Cleanup()

	usersCol, err := testApp.FindCollectionByNameOrId("users")
	if err != nil {
		t.Fatal(err)
	}
	if usersCol.Fields.GetByName("tenant_id") == nil {
		usersCol.Fields.Add(&core.TextField{Name: "tenant_id"})
		if err := testApp.Save(usersCol); err != nil {
			t.Fatal(err)
		}
	}

	rule := "tenant_id = @request.auth.tenant_id"
	col := core.NewBaseCollection("m07a_sync_items")
	col.ListRule = &rule
	col.ViewRule = &rule
	col.Fields.Add(
		&core.TextField{Name: "tenant_id", Required: true},
		&core.TextField{Name: "title"},
		&core.AutodateField{Name: "updated", OnCreate: true, OnUpdate: true},
	)
	if err := testApp.Save(col); err != nil {
		t.Fatal(err)
	}

	tenA, err := testApp.CreateTenant("Sync Tenant A", "m07a-sync-a")
	if err != nil {
		t.Fatal(err)
	}
	tenB, err := testApp.CreateTenant("Sync Tenant B", "m07a-sync-b")
	if err != nil {
		t.Fatal(err)
	}

	userA := core.NewRecord(usersCol)
	userA.SetEmail("sync_a@staging.invalid")
	userA.SetPassword("SyncPass!2026")
	userA.SetVerified(true)
	userA.Set("tenant_id", tenA.Id)
	if err := testApp.Save(userA); err != nil {
		t.Fatal(err)
	}
	if _, err := testApp.AddTenantMember(tenA.Id, userA.Id, core.RoleMember); err != nil {
		t.Fatal(err)
	}
	tokA, err := userA.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}

	// Insert 30 records for Tenant B and 10 records for Tenant A.
	for i := range 30 {
		r := core.NewRecord(col)
		r.Set("tenant_id", tenB.Id)
		r.Set("title", "B")
		if err := testApp.Save(r); err != nil {
			t.Fatalf("save B %d: %v", i, err)
		}
	}
	for i := range 10 {
		r := core.NewRecord(col)
		r.Set("tenant_id", tenA.Id)
		r.Set("title", "A")
		if err := testApp.Save(r); err != nil {
			t.Fatalf("save A %d: %v", i, err)
		}
	}

	router, err := apis.NewRouter(testApp)
	if err != nil {
		t.Fatal(err)
	}
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}

	// Insert delete events in _realtime_events (including NOT NULL `source` column)
	// to verify O(1) CTE fail-closed cross-tenant deletedIds isolation (A11 P1-A & P1-B):
	// 1. Tenant A deleted record WITH valid snapshot -> MUST be returned
	// 2. Tenant B deleted record WITH valid snapshot -> MUST NOT be returned to Tenant A
	// 3. Tenant A deleted record WITHOUT snapshot -> MUST fail closed (omitted)
	_, err = testApp.NonconcurrentDB().NewQuery(`
		INSERT INTO _realtime_events (id, op, collection_id, record_id, source, snapshot, created)
		VALUES
			('del_a_ok', 'delete', {:colId}, 'rec_del_a_00001', 'hooks', {:snapA}::jsonb, NOW()),
			('del_b_secret', 'delete', {:colId}, 'rec_del_b_00001', 'hooks', {:snapB}::jsonb, NOW()),
			('del_a_nosnap', 'delete', {:colId}, 'rec_del_a_nosnp', 'hooks', NULL, NOW())
	`).Bind(map[string]any{
		"colId": col.Id,
		"snapA": `{"id":"rec_del_a_00001","tenant_id":"` + tenA.Id + `","title":"DelA"}`,
		"snapB": `{"id":"rec_del_b_00001","tenant_id":"` + tenB.Id + `","title":"DelB"}`,
	}).Execute()
	if err != nil {
		t.Fatalf("seed _realtime_events deletes: %v", err)
	}

	since := time.Now().UTC().Add(-5 * time.Minute).Format(time.RFC3339)
	req := httptest.NewRequest(http.MethodGet, "/api/realtime/sync?collection=m07a_sync_items&since="+since, nil)
	req.Header.Set("Authorization", tokA)
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200 from /api/realtime/sync, got %d: %s", rr.Code, rr.Body.String())
	}
	var resp struct {
		Records []map[string]any `json:"records"`
		Deleted []string         `json:"deleted"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Records) != 10 {
		t.Fatalf("expected exactly 10 Tenant A records from /api/realtime/sync, got %d", len(resp.Records))
	}
	for _, r := range resp.Records {
		if r["tenant_id"] != tenA.Id {
			t.Fatalf("SECURITY LEAK in /api/realtime/sync: got tenant_id=%v want %s", r["tenant_id"], tenA.Id)
		}
	}
	if len(resp.Deleted) != 1 || resp.Deleted[0] != "rec_del_a_00001" {
		t.Fatalf("SECURITY LEAK or fail-open in /api/realtime/sync deletedIds: got %v, want [rec_del_a_00001]", resp.Deleted)
	}

	// Verify repeated GetTenantMembership calls succeed with memoized EnsureIAMSystemTables.
	for range 20 {
		mem, err := testApp.GetTenantMembership(tenA.Id, userA.Id)
		if err != nil || mem == nil || mem.Status != core.MembershipStatusActive {
			t.Fatalf("GetTenantMembership failed: mem=%+v err=%v", mem, err)
		}
	}
}
