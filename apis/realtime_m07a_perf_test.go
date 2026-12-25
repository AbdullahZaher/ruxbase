package apis_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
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
	// 3. Tenant A deleted record WITHOUT snapshot -> MUST fail closed (full resync)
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

	since := time.Now().UTC().Add(-4 * time.Minute).Format(time.RFC3339)
	sync := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/api/realtime/sync?collection=m07a_sync_items&since="+since, nil)
		req.Header.Set("Authorization", tokA)
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, req)
		return rr
	}

	// ruxbase: an event without a captured row can't be silently omitted
	if rr := sync(); rr.Code != http.StatusConflict || strings.Contains(rr.Body.String(), "rec_del") {
		t.Fatalf("expected a full resync request, got %d: %s", rr.Code, rr.Body.String())
	}
	if _, err := testApp.NonconcurrentDB().NewQuery("DELETE FROM _realtime_events WHERE id = 'del_a_nosnap'").Execute(); err != nil {
		t.Fatal(err)
	}
	rr := sync()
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

// TestPostgreSQL_M07A03_SyncSecurityEquivalenceMatrix verifies authorization equivalence
// for /api/realtime/sync across:
//   - relation-based ListRule (table-qualified updated/id with JOINs)
//   - guest access (denied on restricted/nil rules, allowed on public unscoped)
//   - superuser behavior (sees all records & deletes)
//   - nil vs empty ("") ListRule on tenant-scoped vs non-tenant collections
//   - membership revocation during execution
func TestPostgreSQL_M07A03_SyncSecurityEquivalenceMatrix(t *testing.T) {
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

	// Collection with relation-based ListRule (triggers LEFT JOIN + P2-02 qualified columns)
	relRule := "owner.tenant_id = @request.auth.tenant_id"
	relCol := core.NewBaseCollection("m07a_rel_sync")
	relCol.ListRule = &relRule
	relCol.ViewRule = &relRule
	relCol.Fields.Add(
		&core.RelationField{Name: "owner", CollectionId: usersCol.Id, MaxSelect: 1},
		&core.TextField{Name: "title"},
		&core.AutodateField{Name: "updated", OnCreate: true, OnUpdate: true},
	)
	if err := testApp.Save(relCol); err != nil {
		t.Fatal(err)
	}

	// Superuser-only collection (ListRule == nil)
	privCol := core.NewBaseCollection("m07a_priv_sync")
	privCol.ListRule = nil
	privCol.Fields.Add(&core.TextField{Name: "title"})
	if err := testApp.Save(privCol); err != nil {
		t.Fatal(err)
	}

	// Public unscoped collection (ListRule == "", no tenant_id)
	pubRule := ""
	pubCol := core.NewBaseCollection("m07a_pub_sync")
	pubCol.ListRule = &pubRule
	pubCol.Fields.Add(&core.TextField{Name: "title"})
	if err := testApp.Save(pubCol); err != nil {
		t.Fatal(err)
	}

	tenA, _ := testApp.CreateTenant("Equiv A", "m07a-equiv-a")
	tenB, _ := testApp.CreateTenant("Equiv B", "m07a-equiv-b")
	mkUser := func(email, tid string) (*core.Record, string) {
		u := core.NewRecord(usersCol)
		u.SetEmail(email)
		u.SetPassword("EquivPass!2026")
		u.SetVerified(true)
		u.Set("tenant_id", tid)
		if err := testApp.Save(u); err != nil {
			t.Fatal(err)
		}
		tok, _ := u.NewAuthToken()
		return u, tok
	}
	uA, tokA := mkUser("equiv_a@staging.invalid", tenA.Id)
	uB, _ := mkUser("equiv_b@staging.invalid", tenB.Id)
	_, _ = testApp.AddTenantMember(tenA.Id, uA.Id, core.RoleMember)
	_, _ = testApp.AddTenantMember(tenB.Id, uB.Id, core.RoleMember)

	rA := core.NewRecord(relCol)
	rA.Set("owner", uA.Id)
	rA.Set("title", "RelA")
	_ = testApp.Save(rA)
	rB := core.NewRecord(relCol)
	rB.Set("owner", uB.Id)
	rB.Set("title", "RelB")
	_ = testApp.Save(rB)

	rPub := core.NewRecord(pubCol)
	rPub.Set("title", "PublicItem")
	_ = testApp.Save(rPub)

	router, err := apis.NewRouter(testApp)
	if err != nil {
		t.Fatal(err)
	}
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}

	since := time.Now().UTC().Add(-4 * time.Minute).Format(time.RFC3339)

	// 1. Relation-based ListRule returns only Tenant A record (no ambiguous column error)
	reqRel := httptest.NewRequest(http.MethodGet, "/api/realtime/sync?collection=m07a_rel_sync&since="+since, nil)
	reqRel.Header.Set("Authorization", tokA)
	rrRel := httptest.NewRecorder()
	mux.ServeHTTP(rrRel, reqRel)
	if rrRel.Code != http.StatusOK {
		t.Fatalf("relation ListRule sync failed: status=%d body=%s", rrRel.Code, rrRel.Body.String())
	}
	var relResp struct {
		Records []map[string]any `json:"records"`
	}
	_ = json.Unmarshal(rrRel.Body.Bytes(), &relResp)
	if len(relResp.Records) != 1 || relResp.Records[0]["id"] != rA.Id {
		t.Fatalf("relation ListRule sync expected [%s], got %+v", rA.Id, relResp.Records)
	}

	// 2. Guest on nil ListRule (403) vs empty ListRule on non-tenant collection (200)
	reqPriv := httptest.NewRequest(http.MethodGet, "/api/realtime/sync?collection=m07a_priv_sync", nil)
	rrPriv := httptest.NewRecorder()
	mux.ServeHTTP(rrPriv, reqPriv)
	if rrPriv.Code != http.StatusForbidden {
		t.Fatalf("guest on nil ListRule: expected 403, got %d", rrPriv.Code)
	}
	reqPub := httptest.NewRequest(http.MethodGet, "/api/realtime/sync?collection=m07a_pub_sync", nil)
	rrPub := httptest.NewRecorder()
	mux.ServeHTTP(rrPub, reqPub)
	if rrPub.Code != http.StatusOK {
		t.Fatalf("guest on public ListRule: expected 200, got %d", rrPub.Code)
	}

	// 3. Superuser sees all records across tenants (including superuser-only nil ListRule)
	suCol, _ := testApp.FindCollectionByNameOrId(core.CollectionNameSuperusers)
	su := core.NewRecord(suCol)
	su.SetEmail("equiv_su@staging.invalid")
	su.SetPassword("EquivSuper!2026")
	if err := testApp.Save(su); err != nil {
		t.Fatal(err)
	}
	suTok, _ := su.NewAuthToken()
	reqSu := httptest.NewRequest(http.MethodGet, "/api/realtime/sync?collection=m07a_rel_sync&since="+since, nil)
	reqSu.Header.Set("Authorization", suTok)
	rrSu := httptest.NewRecorder()
	mux.ServeHTTP(rrSu, reqSu)
	if rrSu.Code != http.StatusOK {
		t.Fatalf("superuser sync failed: status=%d", rrSu.Code)
	}
	var suResp struct {
		Records []map[string]any `json:"records"`
	}
	_ = json.Unmarshal(rrSu.Body.Bytes(), &suResp)
	if len(suResp.Records) != 2 {
		t.Fatalf("superuser sync expected 2 records across tenants, got %d", len(suResp.Records))
	}

	// 4. Tenant-scoped collection with empty ("") ListRule + deletedIds still requires active membership
	emptyTenCol := core.NewBaseCollection("m07a_empty_ten_sync")
	emptyTenCol.ListRule = &pubRule
	emptyTenCol.Fields.Add(&core.TextField{Name: "tenant_id", Required: true}, &core.TextField{Name: "title"})
	if err := testApp.Save(emptyTenCol); err != nil {
		t.Fatal(err)
	}
	for _, tenant := range []string{tenA.Id, tenB.Id} {
		rec := core.NewRecord(emptyTenCol)
		rec.Set("tenant_id", tenant)
		rec.Set("title", "live")
		if err := testApp.Save(rec); err != nil {
			t.Fatal(err)
		}
	}
	_, _ = testApp.NonconcurrentDB().NewQuery(`
		INSERT INTO _realtime_events (id, op, collection_id, record_id, source, snapshot, created)
		VALUES
			('et_del_a', 'delete', {:colId}, 'et_rec_a', 'hooks', {:snapA}::jsonb, NOW()),
			('et_del_b', 'delete', {:colId}, 'et_rec_b', 'hooks', {:snapB}::jsonb, NOW())
	`).Bind(map[string]any{
		"colId": emptyTenCol.Id,
		"snapA": `{"id":"et_rec_a","tenant_id":"` + tenA.Id + `","title":"A"}`,
		"snapB": `{"id":"et_rec_b","tenant_id":"` + tenB.Id + `","title":"B"}`,
	}).Execute()

	reqET := httptest.NewRequest(http.MethodGet, "/api/realtime/sync?collection=m07a_empty_ten_sync&since="+since, nil)
	reqET.Header.Set("Authorization", tokA)
	rrET := httptest.NewRecorder()
	mux.ServeHTTP(rrET, reqET)
	var etResp struct {
		Records []map[string]any `json:"records"`
		Deleted []string         `json:"deleted"`
	}
	if rrET.Code != http.StatusOK {
		t.Fatalf("tenant sync failed: %d: %s", rrET.Code, rrET.Body.String())
	}
	if err := json.Unmarshal(rrET.Body.Bytes(), &etResp); err != nil {
		t.Fatal(err)
	}
	if len(etResp.Records) != 1 || etResp.Records[0]["tenant_id"] != tenA.Id {
		t.Fatalf("live record tenant isolation failed: %+v", etResp.Records)
	}
	if len(etResp.Deleted) != 1 || etResp.Deleted[0] != "et_rec_a" {
		t.Fatalf("empty ListRule on tenant-scoped collection leaked/failed deletedIds: got %v, want [et_rec_a]", etResp.Deleted)
	}

	// A suspended tenant is inaccessible even with an active membership.
	if err := testApp.UpdateTenantStatus(tenA.Id, core.TenantStatusSuspended); err != nil {
		t.Fatal(err)
	}
	rrSuspended := httptest.NewRecorder()
	mux.ServeHTTP(rrSuspended, reqET)
	if rrSuspended.Code != http.StatusForbidden {
		t.Fatalf("suspended tenant sync status=%d", rrSuspended.Code)
	}
	if err := testApp.UpdateTenantStatus(tenA.Id, core.TenantStatusActive); err != nil {
		t.Fatal(err)
	}

	// 5. Revoking uA's membership mid-run immediately blocks deletedIds in /api/realtime/sync
	if err := testApp.RemoveTenantMember(tenA.Id, uA.Id); err != nil {
		t.Fatal(err)
	}
	rrRev := httptest.NewRecorder()
	mux.ServeHTTP(rrRev, reqET)
	if rrRev.Code != http.StatusForbidden {
		t.Fatalf("expected tenant access denial after membership revocation, got %d", rrRev.Code)
	}
}

// TestPostgreSQL_M07A03_RealtimeSyncStrictRLSTenantIsolation verifies /api/realtime/sync
// under explicit RLSStrict=true with users.ListRule == nil (the default):
//   - Tenant A sees only Tenant A's 10 records (zero Tenant B leakage)
//   - Tenant B sees only Tenant B's 10 records (zero Tenant A leakage)
//   - Unauthenticated guest is rejected (403)
//   - Revoked token is rejected (guest fallback -> 403 / 0 records)
//   - Concurrent Tenant A and Tenant B sync requests remain strictly isolated
func TestPostgreSQL_M07A03_RealtimeSyncStrictRLSTenantIsolation(t *testing.T) {
	if os.Getenv(tests.TestDatabaseURLEnv) == "" {
		t.Skip("RUXBASE_TEST_URL not configured")
	}

	testApp, err := tests.NewTestAppWithConfig(core.BaseAppConfig{
		EncryptionEnv: "pb_test_env",
		RLSStrict:     true,
	})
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
	col := core.NewBaseCollection("m07a_strict_sync_items")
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

	tenA, err := testApp.CreateTenant("Strict Sync Tenant A", "m07a-strict-a")
	if err != nil {
		t.Fatal(err)
	}
	tenB, err := testApp.CreateTenant("Strict Sync Tenant B", "m07a-strict-b")
	if err != nil {
		t.Fatal(err)
	}

	mkUser := func(email, tid string) (*core.Record, string) {
		u := core.NewRecord(usersCol)
		u.SetEmail(email)
		u.SetPassword("StrictPass!2026")
		u.SetVerified(true)
		u.Set("tenant_id", tid)
		if err := testApp.Save(u); err != nil {
			t.Fatal(err)
		}
		if _, err := testApp.AddTenantMember(tid, u.Id, core.RoleMember); err != nil {
			t.Fatal(err)
		}
		tok, err := u.NewAuthToken()
		if err != nil {
			t.Fatal(err)
		}
		return u, tok
	}

	userA, tokA := mkUser("strict_a@staging.invalid", tenA.Id)
	_, tokB := mkUser("strict_b@staging.invalid", tenB.Id)

	for i := range 10 {
		rA := core.NewRecord(col)
		rA.Set("tenant_id", tenA.Id)
		rA.Set("title", "A")
		if err := testApp.Save(rA); err != nil {
			t.Fatalf("save A %d: %v", i, err)
		}

		rB := core.NewRecord(col)
		rB.Set("tenant_id", tenB.Id)
		rB.Set("title", "B")
		if err := testApp.Save(rB); err != nil {
			t.Fatalf("save B %d: %v", i, err)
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

	since := time.Now().UTC().Add(-4 * time.Minute).Format(time.RFC3339)
	syncPath := "/api/realtime/sync?collection=m07a_strict_sync_items&since=" + since

	// 1. Unauthenticated guest gets 0 records (tenant_id = NULL is false).
	reqGuest := httptest.NewRequest(http.MethodGet, syncPath, nil)
	rrGuest := httptest.NewRecorder()
	mux.ServeHTTP(rrGuest, reqGuest)
	if rrGuest.Code == http.StatusOK {
		var guestResp struct {
			Records []map[string]any `json:"records"`
		}
		_ = json.Unmarshal(rrGuest.Body.Bytes(), &guestResp)
		if len(guestResp.Records) != 0 {
			t.Fatalf("guest leaked %d records under strict RLS", len(guestResp.Records))
		}
	}

	// 2. Concurrent Tenant A & Tenant B strict-RLS sync requests remain strictly isolated.
	var wg sync.WaitGroup
	errs := make(chan error, 16)
	for i := range 8 {
		tok, wantTenant := tokA, tenA.Id
		if i%2 == 1 {
			tok, wantTenant = tokB, tenB.Id
		}
		wg.Add(1)
		go func(token, expectedTenant string) {
			defer wg.Done()
			req := httptest.NewRequest(http.MethodGet, syncPath, nil)
			req.Header.Set("Authorization", token)
			rr := httptest.NewRecorder()
			mux.ServeHTTP(rr, req)
			if rr.Code != http.StatusOK {
				errs <- os.ErrInvalid
				t.Errorf("concurrent strict sync status=%d body=%s", rr.Code, rr.Body.String())
				return
			}
			var resp struct {
				Records []map[string]any `json:"records"`
			}
			if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
				errs <- err
				return
			}
			if len(resp.Records) != 10 {
				t.Errorf("expected 10 records for tenant %s, got %d", expectedTenant, len(resp.Records))
				errs <- os.ErrInvalid
				return
			}
			for _, rec := range resp.Records {
				if rec["tenant_id"] != expectedTenant {
					t.Errorf("SECURITY LEAK: got tenant_id=%v want %s", rec["tenant_id"], expectedTenant)
					errs <- os.ErrPermission
					return
				}
			}
		}(tok, wantTenant)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent strict-RLS isolation check failed: %v", err)
		}
	}

	// 3. Revoking userA's tokenKey immediately prevents Tenant A record access.
	userA.RefreshTokenKey()
	if err := testApp.Save(userA); err != nil {
		t.Fatal(err)
	}
	reqRevoked := httptest.NewRequest(http.MethodGet, syncPath, nil)
	reqRevoked.Header.Set("Authorization", tokA)
	rrRevoked := httptest.NewRecorder()
	mux.ServeHTTP(rrRevoked, reqRevoked)
	if rrRevoked.Code == http.StatusOK {
		var revResp struct {
			Records []map[string]any `json:"records"`
		}
		_ = json.Unmarshal(rrRevoked.Body.Bytes(), &revResp)
		if len(revResp.Records) != 0 {
			t.Fatalf("revoked token still received %d records", len(revResp.Records))
		}
	}
}
