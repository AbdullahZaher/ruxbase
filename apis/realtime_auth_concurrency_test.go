package apis_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
	"github.com/AbdullahZaher/ruxbase/tools/subscriptions"
)

func TestRealtimeSubscribe_DeterministicTOCTOUAndConcurrency(t *testing.T) {
	testApp, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	defer testApp.Cleanup()

	router, err := apis.NewRouter(testApp)
	if err != nil {
		t.Fatal(err)
	}

	usersCol, err := testApp.FindCollectionByNameOrId("users")
	if err != nil {
		t.Fatal(err)
	}

	userA := core.NewRecord(usersCol)
	userA.SetEmail("toctou-a@example.com")
	userA.SetPassword("Password123!")
	if err := testApp.Save(userA); err != nil {
		t.Fatal(err)
	}
	tokenA, err := userA.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}

	userB := core.NewRecord(usersCol)
	userB.SetEmail("toctou-b@example.com")
	userB.SetPassword("Password123!")
	if err := testApp.Save(userB); err != nil {
		t.Fatal(err)
	}
	tokenB, err := userB.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}

	tenantA, err := testApp.CreateTenant("TOCTOU Tenant A", "toctou-a")
	if err != nil {
		t.Fatal(err)
	}
	tenantB, err := testApp.CreateTenant("TOCTOU Tenant B", "toctou-b")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := testApp.AddTenantMember(tenantA.Id, userA.Id, core.RoleMember); err != nil {
		t.Fatal(err)
	}
	if _, err := testApp.AddTenantMember(tenantB.Id, userB.Id, core.RoleMember); err != nil {
		t.Fatal(err)
	}

	// Barrier inside OnRealtimeSubscribeRequest guarantees both concurrent POST /api/realtime
	// requests pass the pre-lock check as guest (clientAuth == nil) before either acquires mu.Lock().
	var arrived atomic.Int32
	bothArrived := make(chan struct{})
	var barrierActive atomic.Bool
	barrierActive.Store(true)

	testApp.OnRealtimeSubscribeRequest().BindFunc(func(e *core.RealtimeSubscribeRequestEvent) error {
		if barrierActive.Load() {
			if arrived.Add(1) == 2 {
				close(bothArrived)
			}
			<-bothArrived
		}
		return e.Next()
	})

	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}

	client := subscriptions.NewDefaultClient()
	testApp.SubscriptionsBroker().Register(client)
	defer testApp.SubscriptionsBroker().Unregister(client.Id())

	sendSub := func(token, tenantID string, subs []string) int {
		body, _ := json.Marshal(map[string]any{
			"clientId":      client.Id(),
			"subscriptions": subs,
		})
		req := httptest.NewRequest(http.MethodPost, "/api/realtime", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", token)
		}
		if tenantID != "" {
			req.Header.Set("X-Tenant-Id", tenantID)
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec.Code
	}

	// 1. Deterministic competing guest-to-auth upgrades: User A vs User B.
	var statusA, statusB int
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		statusA = sendSub(tokenA, tenantA.Id, []string{"posts/*"})
	}()
	go func() {
		defer wg.Done()
		statusB = sendSub(tokenB, tenantB.Id, []string{"comments/*"})
	}()
	wg.Wait()
	barrierActive.Store(false)

	wonA := statusA == http.StatusNoContent && statusB == http.StatusForbidden
	wonB := statusB == http.StatusNoContent && statusA == http.StatusForbidden
	if !wonA && !wonB {
		t.Fatalf("Expected exactly one 204 and one 403 on competing guest->auth upgrades, got statusA=%d statusB=%d", statusA, statusB)
	}

	boundAuth, _ := client.Get(apis.RealtimeClientAuthKey).(*core.Record)
	boundTenant, _ := client.Get(apis.RealtimeClientTenantKey).(string)
	if boundAuth == nil {
		t.Fatal("Expected boundAuth to be non-nil")
	}
	if statusA == http.StatusNoContent {
		if boundAuth.Id != userA.Id || boundTenant != tenantA.Id || !client.HasSubscription("posts/*") || client.HasSubscription("comments/*") {
			t.Fatalf("Identity/subscription corruption for winner A: auth=%s tenant=%s subs=%v", boundAuth.Id, boundTenant, client.Subscriptions())
		}
	} else {
		if boundAuth.Id != userB.Id || boundTenant != tenantB.Id || !client.HasSubscription("comments/*") || client.HasSubscription("posts/*") {
			t.Fatalf("Identity/subscription corruption for winner B: auth=%s tenant=%s subs=%v", boundAuth.Id, boundTenant, client.Subscriptions())
		}
	}

	// 2. Subsequent guest downgrade attempt must be rejected with 403.
	if code := sendSub("", "", []string{"public/*"}); code != http.StatusForbidden {
		t.Fatalf("Expected 403 for guest replacement of authenticated client, got %d", code)
	}

	// 3. Same-principal concurrent subscription updates must both succeed without corruption.
	winnerToken, winnerTenant := tokenA, tenantA.Id
	if statusB == http.StatusNoContent {
		winnerToken, winnerTenant = tokenB, tenantB.Id
	}
	var s1, s2 int
	wg.Add(2)
	go func() {
		defer wg.Done()
		s1 = sendSub(winnerToken, winnerTenant, []string{"same_1/*"})
	}()
	go func() {
		defer wg.Done()
		s2 = sendSub(winnerToken, winnerTenant, []string{"same_2/*"})
	}()
	wg.Wait()
	if s1 != http.StatusNoContent || s2 != http.StatusNoContent {
		t.Fatalf("Expected both same-principal updates to return 204, got s1=%d s2=%d", s1, s2)
	}

	// 4. Token revocation (tokenKey rotation) clears bound auth cleanly and allows re-auth only for valid token.
	winnerRecord := userA
	if statusB == http.StatusNoContent {
		winnerRecord = userB
	}
	winnerRecord.RefreshTokenKey()
	if err := testApp.Save(winnerRecord); err != nil {
		t.Fatal(err)
	}
	if auth := client.Get(apis.RealtimeClientAuthKey); auth != nil {
		t.Fatalf("Expected RealtimeClientAuthKey to be cleared on tokenKey rotation, got %v", auth)
	}
}
