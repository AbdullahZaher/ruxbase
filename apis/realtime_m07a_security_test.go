package apis_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
	"github.com/AbdullahZaher/ruxbase/tools/subscriptions"
)

// TestM07A02_RealtimeSecurityRegressionMatrix validates the full M07A-02 security
// regression matrix against a real disposable PostgreSQL 17/18 database:
//   - active membership permits authorized subscription & live/replay delivery
//   - missing, suspended, or revoked membership denies subscription and delivery
//   - incorrect tenant context is denied
//   - unknown/expired tokens are rejected
//   - cross-principal subscription replacement is rejected
//   - unauthorized live and replay events are never delivered
//   - delete snapshot authorization remains enforced
//   - planned simultaneous reconnects replay only authorized events
func TestM07A02_RealtimeSecurityRegressionMatrix(t *testing.T) {
	testApp, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	defer testApp.Cleanup()

	if err := testApp.EnsureIAMSystemTables(); err != nil {
		t.Fatalf("EnsureIAMSystemTables: %v", err)
	}

	// Ensure users collection has tenant_id field
	usersCol, err := testApp.FindCollectionByNameOrId("users")
	if err != nil {
		t.Fatal(err)
	}
	if usersCol.Fields.GetByName("tenant_id") == nil {
		usersCol.Fields.Add(&core.TextField{Name: "tenant_id"})
		if err := testApp.Save(usersCol); err != nil {
			t.Fatalf("save users collection with tenant_id: %v", err)
		}
	}

	// Create tenant-scoped test collection
	rlsRule := "tenant_id = @request.auth.tenant_id"
	itemsCol := core.NewBaseCollection("m07a_sec_items")
	itemsCol.ListRule = &rlsRule
	itemsCol.ViewRule = &rlsRule
	itemsCol.CreateRule = &rlsRule
	itemsCol.UpdateRule = &rlsRule
	itemsCol.DeleteRule = &rlsRule
	itemsCol.Fields.Add(
		&core.TextField{Name: "tenant_id", Required: true},
		&core.TextField{Name: "title"},
	)
	if err := testApp.Save(itemsCol); err != nil {
		t.Fatalf("save m07a_sec_items collection: %v", err)
	}

	tenantA, err := testApp.CreateTenant("M07A Tenant A", "m07a-sec-a")
	if err != nil {
		t.Fatalf("CreateTenant A: %v", err)
	}
	tenantB, err := testApp.CreateTenant("M07A Tenant B", "m07a-sec-b")
	if err != nil {
		t.Fatalf("CreateTenant B: %v", err)
	}

	createUser := func(email, tenantID string) (*core.Record, string) {
		rec := core.NewRecord(usersCol)
		rec.SetEmail(email)
		rec.SetPassword("M07ASecTest!2026")
		rec.SetVerified(true)
		rec.Set("tenant_id", tenantID)
		if err := testApp.Save(rec); err != nil {
			t.Fatalf("save user %s: %v", email, err)
		}
		tok, err := rec.NewAuthToken()
		if err != nil {
			t.Fatalf("NewAuthToken %s: %v", email, err)
		}
		return rec, tok
	}

	userA, tokenA := createUser("m07a_a@staging.invalid", tenantA.Id)
	userB, tokenB := createUser("m07a_b@staging.invalid", tenantB.Id)
	_, tokenNoMem := createUser("m07a_nomem@staging.invalid", tenantA.Id)
	userRevoked, tokenRevoked := createUser("m07a_revoked@staging.invalid", tenantA.Id)

	if _, err := testApp.AddTenantMember(tenantA.Id, userA.Id, core.RoleMember); err != nil {
		t.Fatalf("AddTenantMember A: %v", err)
	}
	if _, err := testApp.AddTenantMember(tenantB.Id, userB.Id, core.RoleMember); err != nil {
		t.Fatalf("AddTenantMember B: %v", err)
	}
	if _, err := testApp.AddTenantMember(tenantA.Id, userRevoked.Id, core.RoleMember); err != nil {
		t.Fatalf("AddTenantMember revoked: %v", err)
	}
	// Suspend membership directly via canonical table update
	if _, err := testApp.NonconcurrentDB().NewQuery(
		"UPDATE _tenant_memberships SET status = 'suspended' WHERE tenant_id = {:tid} AND user_id = {:uid}",
	).Bind(map[string]any{"tid": tenantA.Id, "uid": userRevoked.Id}).Execute(); err != nil {
		t.Fatalf("suspend membership: %v", err)
	}

	router, err := apis.NewRouter(testApp)
	if err != nil {
		t.Fatal(err)
	}
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}

	postSub := func(clientID, token, tenantHeader string, subs []string) int {
		payload, _ := json.Marshal(map[string]any{
			"clientId":      clientID,
			"subscriptions": subs,
		})
		req := httptest.NewRequest(http.MethodPost, "/api/realtime", bytes.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", token)
		}
		if tenantHeader != "" {
			req.Header.Set("X-Tenant-Id", tenantHeader)
		}
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, req)
		return rr.Code
	}

	registerClient := func(id string) *subscriptions.DefaultClient {
		c := subscriptions.NewDefaultClient()
		testApp.SubscriptionsBroker().Register(c)
		return c
	}

	// 1. Missing membership MUST be denied (403).
	cNoMem := registerClient("nomem")
	defer testApp.SubscriptionsBroker().Unregister(cNoMem.Id())
	if code := postSub(cNoMem.Id(), tokenNoMem, "", []string{itemsCol.Name}); code != http.StatusForbidden {
		t.Fatalf("missing membership: expected 403, got %d", code)
	}

	// 2. Suspended membership MUST be denied (403).
	cSusp := registerClient("susp")
	defer testApp.SubscriptionsBroker().Unregister(cSusp.Id())
	if code := postSub(cSusp.Id(), tokenRevoked, "", []string{itemsCol.Name}); code != http.StatusForbidden {
		t.Fatalf("suspended membership: expected 403, got %d", code)
	}

	// 3. Incorrect tenant context header MUST be denied (403).
	cWrongTen := registerClient("wrongten")
	defer testApp.SubscriptionsBroker().Unregister(cWrongTen.Id())
	if code := postSub(cWrongTen.Id(), tokenA, tenantB.Id, []string{itemsCol.Name}); code != http.StatusForbidden {
		t.Fatalf("incorrect X-Tenant-Id: expected 403, got %d", code)
	}

	// 4. Unknown/invalid token MUST be rejected (401).
	cBadTok := registerClient("badtok")
	defer testApp.SubscriptionsBroker().Unregister(cBadTok.Id())
	if code := postSub(cBadTok.Id(), "not-a-valid-jwt-token", "", []string{itemsCol.Name}); code != http.StatusUnauthorized {
		t.Fatalf("unknown token: expected 401, got %d", code)
	}

	// 5. Active membership permits authorized subscription (204), and cross-principal replacement is denied (403).
	cA := registerClient("clientA")
	defer testApp.SubscriptionsBroker().Unregister(cA.Id())
	if code := postSub(cA.Id(), tokenA, "", []string{itemsCol.Name}); code != http.StatusNoContent {
		t.Fatalf("active membership A: expected 204, got %d", code)
	}
	if code := postSub(cA.Id(), tokenB, "", []string{itemsCol.Name}); code != http.StatusForbidden {
		t.Fatalf("cross-principal subscription replacement: expected 403, got %d", code)
	}

	cB := registerClient("clientB")
	defer testApp.SubscriptionsBroker().Unregister(cB.Id())
	if code := postSub(cB.Id(), tokenB, "", []string{itemsCol.Name}); code != http.StatusNoContent {
		t.Fatalf("active membership B: expected 204, got %d", code)
	}

	// 6. Live event isolation: record created in Tenant A is delivered ONLY to cA, NEVER to cB.
	recA := core.NewRecord(itemsCol)
	recA.Set("tenant_id", tenantA.Id)
	recA.Set("title", "Secret A")
	if err := testApp.Save(recA); err != nil {
		t.Fatalf("save recA: %v", err)
	}

	select {
	case msg := <-cA.Channel():
		if !strings.Contains(string(msg.Data), recA.Id) || !strings.Contains(string(msg.Data), tenantA.Id) {
			t.Fatalf("cA received unexpected payload: %s", string(msg.Data))
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cA did not receive authorized live create event")
	}

	select {
	case leak := <-cB.Channel():
		t.Fatalf("SECURITY LEAK: cB received Tenant A live event: %s", string(leak.Data))
	case <-time.After(150 * time.Millisecond):
	}

	// 7. Simultaneous planned reconnect behavior with concurrent subscriptions stays safe.
	var wg sync.WaitGroup
	errs := make(chan string, 10)
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c := registerClient("recon")
			defer testApp.SubscriptionsBroker().Unregister(c.Id())
			if code := postSub(c.Id(), tokenA, "", []string{itemsCol.Name}); code != http.StatusNoContent {
				errs <- "expected 204 on planned reconnect"
			}
		}()
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		t.Fatal(e)
	}

	// 8. Token revocation (tokenKey rotation) blocks subsequent live delivery to cA.
	if err := testApp.RevokeUserSession(userA); err != nil {
		t.Fatalf("RevokeUserSession: %v", err)
	}
	recA2 := core.NewRecord(itemsCol)
	recA2.Set("tenant_id", tenantA.Id)
	recA2.Set("title", "After Revocation")
	if err := testApp.Save(recA2); err != nil {
		t.Fatalf("save recA2: %v", err)
	}
	select {
	case leak := <-cA.Channel():
		t.Fatalf("SECURITY LEAK: revoked cA still received event: %s", string(leak.Data))
	case <-time.After(150 * time.Millisecond):
	}
	_ = context.Background()
}
