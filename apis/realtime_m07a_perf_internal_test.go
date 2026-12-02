package apis

import (
	"testing"

	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tools/subscriptions"
)

// TestM07A03_RealtimeBroadcastShortCircuitsForeignTenantsAndDeduplicatesWithinBroadcast
// verifies without needing PostgreSQL that:
//  1. Unauthenticated guests and sessions explicitly bound to another tenant are
//     rejected in memory BEFORE any DB FindRecordById or GetTenantMembership query.
//  2. Identical user/tenant lookups within a single broadcast are deduplicated,
//     while a subsequent broadcast creates a fresh lookup cache (zero stale caching).
func TestM07A03_RealtimeBroadcastShortCircuitsForeignTenantsAndDeduplicatesWithinBroadcast(t *testing.T) {
	base := core.NewBaseApp(core.BaseAppConfig{})
	usersCol := core.NewAuthCollection("users")
	usersCol.Id = "col_users_00001"

	u0 := core.NewRecord(usersCol)
	u0.Id = "usr_00000000000"
	u0.SetTokenKey("tok_key_0")
	u0.Set("tenant_id", "tenant_00000000")

	cache := newRealtimeBroadcastLookupCache()

	// 1. Foreign-tenant clients MUST be rejected without calling membership lookup.
	cForeign := subscriptions.NewDefaultClient()
	cForeign.Set(RealtimeClientAuthKey, u0)
	cForeign.Set(RealtimeClientTenantKey, "tenant_00000001")
	if realtimeClientCanAccessTenantCached(base, cForeign, u0, "tenant_00000000", cache) {
		t.Fatal("expected foreign-tenant client to be denied in memory")
	}

	// 2. Guest client MUST be denied in memory without hitting DB.
	cGuest := subscriptions.NewDefaultClient()
	if realtimeClientCanAccessTenantCached(base, cGuest, nil, "tenant_00000000", cache) {
		t.Fatal("expected unauthenticated guest to be denied for tenant-scoped record")
	}

	// 3. Single-broadcast cache stores & returns cached membership within the same broadcast
	//    and a brand-new cache for the next broadcast starts empty (0ms cross-broadcast TTL).
	cache.memberships["tenant_00000000:"+u0.Id] = true
	cOwner := subscriptions.NewDefaultClient()
	cOwner.Set(RealtimeClientAuthKey, u0)
	cOwner.Set(RealtimeClientTenantKey, "tenant_00000000")
	if !realtimeClientCanAccessTenantCached(base, cOwner, u0, "tenant_00000000", cache) {
		t.Fatal("expected same-broadcast cached active membership to be allowed")
	}
	nextBroadcastCache := newRealtimeBroadcastLookupCache()
	if len(nextBroadcastCache.memberships) != 0 || len(nextBroadcastCache.authRecords) != 0 {
		t.Fatal("expected next broadcast lookup cache to start completely empty (no cross-broadcast stale cache)")
	}
}
