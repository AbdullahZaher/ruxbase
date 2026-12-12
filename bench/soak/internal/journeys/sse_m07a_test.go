package journeys

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/core"
)

func TestSSEPoolDoesNotResumeFromAnUnterminatedFrame(t *testing.T) {
	const completeID = "123_complete"
	const incompleteID = "124_incomplete"
	pool := NewSSEPool("", &Fixtures{Users: []SyntheticUser{{TenantID: "tenant1", UserID: "user1", Token: "token1"}}}, 1)
	resume := make(chan string, 1)
	var opened atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if opened.Add(1) != 1 {
			resume <- r.Header.Get("Last-Event-ID")
			<-r.Context().Done()
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "event:PB_CONNECT\ndata:{\"clientId\":\"client-1\"}\n\n")
		w.(http.Flusher).Flush()
		// A server-side WriteHeader is not proof that the pool received the 204.
		for pool.ActiveClients.Load() == 0 {
			select {
			case <-r.Context().Done():
				return
			case <-time.After(time.Millisecond):
			}
		}
		const record = `{"action":"create","record":{"id":"item1","tenant_id":"tenant1"}}`
		_, _ = fmt.Fprintf(w, "id:%s\nevent:%s\ndata:%s\n\nid:%s\nevent:%s\ndata:%s\n", completeID, SoakItemsCollection, record, incompleteID, SoakItemsCollection, record)
	}))
	defer srv.Close()
	pool.baseURL = srv.URL
	pool.BackoffBase = time.Millisecond
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	done := make(chan struct{})
	go func() { defer close(done); pool.Run(ctx) }()
	defer func() { cancel(); <-done }()
	select {
	case got := <-resume:
		if got != completeID || pool.EventsRecv.Load() != 1 {
			t.Fatalf("reconnect used %q after %d received events; want only the terminated frame", got, pool.EventsRecv.Load())
		}
	case <-ctx.Done():
		t.Fatal("subscriber did not reconnect")
	}
}

type fakeTenantProvisioner struct {
	mu           sync.Mutex
	tenantsByID  map[string]*core.Tenant
	tenantsSlug  map[string]*core.Tenant
	memberships  map[string]*core.TenantMembership // tenantId + ":" + userId
	failOnAdd    bool
	failOnCreate bool
	nextID       int
}

func newFakeTenantProvisioner() *fakeTenantProvisioner {
	return &fakeTenantProvisioner{
		tenantsByID: make(map[string]*core.Tenant),
		tenantsSlug: make(map[string]*core.Tenant),
		memberships: make(map[string]*core.TenantMembership),
	}
}

func (f *fakeTenantProvisioner) EnsureIAMSystemTables() error { return nil }

func (f *fakeTenantProvisioner) GetTenant(idOrSlug string) (*core.Tenant, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if t, ok := f.tenantsByID[idOrSlug]; ok {
		return t, nil
	}
	if t, ok := f.tenantsSlug[strings.ToLower(idOrSlug)]; ok {
		return t, nil
	}
	return nil, core.ErrTenantNotFound
}

func (f *fakeTenantProvisioner) CreateTenant(name, slug string) (*core.Tenant, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failOnCreate {
		return nil, errors.New("injected tenant creation failure")
	}
	f.nextID++
	t := &core.Tenant{
		Id:     fmt.Sprintf("ten%012d", f.nextID),
		Name:   name,
		Slug:   strings.ToLower(slug),
		Status: core.TenantStatusActive,
	}
	f.tenantsByID[t.Id] = t
	f.tenantsSlug[t.Slug] = t
	return t, nil
}

func (f *fakeTenantProvisioner) AddTenantMember(tenantId, userId, role string) (*core.TenantMembership, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failOnAdd {
		return nil, errors.New("injected membership creation failure")
	}
	t, ok := f.tenantsByID[tenantId]
	if !ok {
		return nil, core.ErrTenantNotFound
	}
	key := t.Id + ":" + userId
	if _, exists := f.memberships[key]; exists {
		return nil, errors.New("duplicate membership")
	}
	m := &core.TenantMembership{
		Id:       fmt.Sprintf("mem%012d", len(f.memberships)+1),
		TenantId: t.Id,
		UserId:   userId,
		Role:     role,
		Status:   core.MembershipStatusActive,
	}
	f.memberships[key] = m
	return m, nil
}

func (f *fakeTenantProvisioner) GetTenantMembership(tenantId, userId string) (*core.TenantMembership, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if m, ok := f.memberships[tenantId+":"+userId]; ok {
		return m, nil
	}
	return nil, core.ErrMembershipNotFound
}

func TestM07A02_EnsureFixturesProvisionsCanonicalTenantsAndActiveMemberships(t *testing.T) {
	var mu sync.Mutex
	usersByEmail := make(map[string]map[string]any)
	usersByID := make(map[string]map[string]any)
	authCalls := make(map[string]int)
	var userSeq int

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/collections/_superusers/auth-with-password":
			_, _ = w.Write([]byte(`{"token":"super-tok"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/collections/users":
			_, _ = w.Write([]byte(`{"name":"users","fields":[{"name":"tenant_id","type":"text"}]}`))
		case r.Method == http.MethodGet && (r.URL.Path == "/api/collections/soak_items" || r.URL.Path == "/api/collections/soak_vectors"):
			_, _ = w.Write([]byte(`{"name":"ok"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/collections/users/records":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			email, _ := body["email"].(string)
			mu.Lock()
			if _, exists := usersByEmail[email]; exists {
				mu.Unlock()
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"data":{"email":{"code":"validation_not_unique"}}}`))
				return
			}
			userSeq++
			id := fmt.Sprintf("usr%012d", userSeq)
			rec := map[string]any{
				"id":        id,
				"email":     email,
				"tenant_id": body["tenant_id"],
			}
			// Simulate legacy drifted user on first user of tenant 0 to verify reconciliation + re-auth.
			if email == "soak_t00_u00@staging.invalid" {
				rec["tenant_id"] = "stale_tenant_slug"
			}
			usersByEmail[email] = rec
			usersByID[id] = rec
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(rec)
		case r.Method == http.MethodPatch && strings.HasPrefix(r.URL.Path, "/api/collections/users/records/"):
			id := strings.TrimPrefix(r.URL.Path, "/api/collections/users/records/")
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			rec := usersByID[id]
			if rec != nil {
				rec["tenant_id"] = body["tenant_id"]
			}
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(rec)
		case r.Method == http.MethodPost && r.URL.Path == "/api/collections/users/auth-with-password":
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			rec := usersByEmail[body["identity"]]
			authCalls[body["identity"]]++
			callN := authCalls[body["identity"]]
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"token":  fmt.Sprintf("tok-%s-%d", rec["id"], callN),
				"record": rec,
			})
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/collections/soak_items/records"):
			_, _ = w.Write([]byte(`{"items":[]}`))
		case r.Method == http.MethodPost && (strings.HasSuffix(r.URL.Path, "/soak_items/records") || strings.HasSuffix(r.URL.Path, "/soak_vectors/records")):
			_, _ = w.Write([]byte(`{"id":"seed_rec_1"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	ctx := context.Background()

	// 1. Nil provisioner MUST fail closed.
	if _, err := EnsureFixtures(ctx, srv.Client(), srv.URL, "admin@staging.invalid", "pass", 2, nil); err == nil {
		t.Fatal("expected EnsureFixtures with nil provisioner to fail closed")
	}

	// 2. Membership creation failure MUST fail closed.
	failProv := newFakeTenantProvisioner()
	failProv.failOnAdd = true
	if _, err := EnsureFixtures(ctx, srv.Client(), srv.URL, "admin@staging.invalid", "pass", 2, failProv); err == nil {
		t.Fatal("expected EnsureFixtures to fail closed when membership creation fails")
	}

	// 3. Canonical provisioning succeeds, reconciles drifted tenant_id + re-authenticates, and creates active memberships.
	prov := newFakeTenantProvisioner()
	fx, err := EnsureFixtures(ctx, srv.Client(), srv.URL, "admin@staging.invalid", "pass", 2, prov)
	if err != nil {
		t.Fatalf("EnsureFixtures failed: %v", err)
	}
	if len(fx.TenantIDs) != 2 || len(fx.Users) != 4 {
		t.Fatalf("expected 2 tenants and 4 users, got tenants=%d users=%d", len(fx.TenantIDs), len(fx.Users))
	}
	for _, u := range fx.Users {
		mem, err := prov.GetTenantMembership(u.TenantID, u.UserID)
		if err != nil || mem == nil || mem.Status != core.MembershipStatusActive {
			t.Fatalf("missing active membership for user %s in tenant %s: mem=%+v err=%v", u.Email, u.TenantID, mem, err)
		}
	}
	// Verify drifted user was reconciled and re-authenticated.
	if authCalls["soak_t00_u00@staging.invalid"] < 2 {
		t.Fatalf("expected drifted user to be re-authenticated after tenant_id patch, authCalls=%d", authCalls["soak_t00_u00@staging.invalid"])
	}

	// 4. Re-running EnsureFixtures is idempotent (same tenant IDs and memberships, no duplicates).
	fx2, err := EnsureFixtures(ctx, srv.Client(), srv.URL, "admin@staging.invalid", "pass", 2, prov)
	if err != nil {
		t.Fatalf("second EnsureFixtures failed: %v", err)
	}
	if fx2.TenantIDs[0] != fx.TenantIDs[0] || fx2.TenantIDs[1] != fx.TenantIDs[1] {
		t.Fatalf("expected idempotent tenant IDs across re-runs: %v vs %v", fx.TenantIDs, fx2.TenantIDs)
	}
}

func TestM07A02_SSEPoolObservabilityBackoffAndReplayCoverage(t *testing.T) {
	t.Run("403_subscription_rejection_never_counts_active_and_uses_backoff", func(t *testing.T) {
		var postCalls atomic.Int64
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet && r.URL.Path == "/api/realtime" {
				w.Header().Set("Content-Type", "text/event-stream")
				flusher, _ := w.(http.Flusher)
				_, _ = fmt.Fprintf(w, "id:c1\nevent:PB_CONNECT\ndata:{\"clientId\":\"c1\"}\n\n")
				if flusher != nil {
					flusher.Flush()
				}
				<-r.Context().Done()
				return
			}
			if r.Method == http.MethodPost && r.URL.Path == "/api/realtime" {
				postCalls.Add(1)
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"message":"Invalid or unauthorized tenant context."}`))
				return
			}
		}))
		defer srv.Close()

		fx := &Fixtures{
			Users: []SyntheticUser{{TenantID: "ten000000000001", UserID: "usr1", Token: "tok1"}},
		}
		pool := NewSSEPool(srv.URL, fx, 1)
		pool.BackoffBase = 20 * time.Millisecond
		pool.BackoffMax = 80 * time.Millisecond

		ctx, cancel := context.WithTimeout(context.Background(), 180*time.Millisecond)
		defer cancel()
		pool.Run(ctx)

		snap := pool.Snapshot()
		if snap.ActiveClients != 0 || snap.SubSuccess != 0 || snap.EventsRecv != 0 {
			t.Fatalf("rejected SSE stream must never count as subscribed or receiving events: %+v", snap)
		}
		if snap.SubFailures == 0 || snap.SubFailuresByClass["403_forbidden"] == 0 {
			t.Fatalf("expected 403_forbidden subscription failure classification, got %+v", snap)
		}
		if snap.DisconnectCauses["subscription_rejected"] == 0 || snap.UnexpectedReconnects == 0 {
			t.Fatalf("expected subscription_rejected disconnect cause & unexpected reconnects, got %+v", snap)
		}
		if snap.ConsecutiveAuthErrors == 0 {
			t.Fatalf("expected persistent ConsecutiveAuthErrors > 0, got %+v", snap)
		}
	})

	t.Run("authenticated_events_control_filtering_and_planned_reconnect_unknown_origin", func(t *testing.T) {
		var connNum atomic.Int64
		var sawLastEventID atomic.Bool
		var subDoneCh = make(chan string, 4)

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet && r.URL.Path == "/api/realtime" {
				n := connNum.Add(1)
				lastID := r.Header.Get("Last-Event-ID")
				if lastID != "" {
					sawLastEventID.Store(true)
				}
				w.Header().Set("Content-Type", "text/event-stream")
				flusher, _ := w.(http.Flusher)
				cid := fmt.Sprintf("client-%d", n)
				_, _ = fmt.Fprintf(w, "id:%s\nevent:PB_CONNECT\ndata:{\"clientId\":%q}\n\n", cid, cid)
				if flusher != nil {
					flusher.Flush()
				}
				// Wait for POST /api/realtime for this connection
				select {
				case <-subDoneCh:
				case <-r.Context().Done():
					return
				}
				if n == 1 {
					// Emit a control event (must NOT count as record event) + one valid live record event.
					liveID := fmt.Sprintf("%d_live000001", time.Now().UnixMilli()+50)
					_, _ = fmt.Fprintf(w, "event:PB_CONTROL_NOOP\ndata:{\"hello\":\"world\"}\n\n")
					_, _ = fmt.Fprintf(w, "id:%s\nevent:%s\ndata:{\"action\":\"create\",\"record\":{\"id\":\"rec1\",\"tenant_id\":\"ten000000000001\"}}\n\n", liveID, SoakItemsCollection)
					if flusher != nil {
						flusher.Flush()
					}
				} else {
					// Reconnect with Last-Event-ID: an older timestamp is not proof of replay.
					replayID := fmt.Sprintf("%d_repl000001", time.Now().UnixMilli()-500)
					_, _ = fmt.Fprintf(w, "id:%s\nevent:%s\ndata:{\"action\":\"update\",\"record\":{\"id\":\"rec2\",\"tenant_id\":\"ten000000000001\"}}\n\n", replayID, SoakItemsCollection)
					if flusher != nil {
						flusher.Flush()
					}
				}
				<-r.Context().Done()
				return
			}
			if r.Method == http.MethodPost && r.URL.Path == "/api/realtime" {
				w.WriteHeader(http.StatusNoContent)
				select {
				case subDoneCh <- "ok":
				default:
				}
				return
			}
		}))
		defer srv.Close()

		fx := &Fixtures{
			Users: []SyntheticUser{{TenantID: "ten000000000001", UserID: "usr1", Token: "tok1"}},
		}
		pool := NewSSEPool(srv.URL, fx, 1)
		pool.PlannedReconnectBaseTTL = 120 * time.Millisecond
		pool.BackoffBase = 10 * time.Millisecond

		ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
		defer cancel()
		pool.Run(ctx)

		snap := pool.Snapshot()
		if snap.SubSuccess < 2 || snap.DistinctSubscribersBound != 1 {
			t.Fatalf("expected >=2 authenticated subscriptions and DistinctSubscribersBound=1, got %+v", snap)
		}
		if snap.PlannedReconnects < 1 || !sawLastEventID.Load() {
			t.Fatalf("expected planned reconnect with Last-Event-ID header, got snap=%+v sawLastEventID=%v", snap, sawLastEventID.Load())
		}
		if snap.EventsRecv < 2 || snap.ReplayEventsRecv != 0 || snap.UnknownOriginEvents != snap.EventsRecv || snap.DistinctSubscribersDeliv != 1 || snap.DistinctTenantsDeliv != 1 {
			t.Fatalf("expected >=2 valid unknown-origin record events, zero confirmed replay, and per-subscriber/tenant delivery=1, got %+v", snap)
		}
		if snap.SubFailures != 0 || snap.MalformedEvents != 0 || pool.Leaks.Load() != 0 || snap.ActiveClients != 0 {
			t.Fatalf("expected 0 subFailures, 0 malformed events, 0 leaks, and 0 active clients after shutdown, got %+v", snap)
		}
	})
}
