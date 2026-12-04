package apis

import (
	"sync/atomic"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
	"github.com/AbdullahZaher/ruxbase/tools/subscriptions"
)

// A controlled authoritative state change avoids sleeps, subscriber ordering
// assumptions and reliance on asynchronous local or cluster invalidation hooks.
type realtimeAuthorizationFixture struct {
	core.App
	active  atomic.Bool
	rotated atomic.Bool
	auth    *core.Record
	newAuth *core.Record
	lookups atomic.Int32
	members atomic.Int32
}

func (a *realtimeAuthorizationFixture) FindRecordById(collection any, id string, filters ...func(*dbx.SelectQuery) error) (*core.Record, error) {
	a.lookups.Add(1)
	if len(filters) != 0 {
		a.members.Add(1)
		if !a.active.Load() {
			return nil, core.ErrTenantAccessDenied
		}
	}
	if a.rotated.Load() {
		return a.newAuth, nil
	}
	return a.auth, nil
}

func (a *realtimeAuthorizationFixture) GetTenantMembership(tenantID, userID string) (*core.TenantMembership, error) {
	a.members.Add(1)
	if !a.active.Load() {
		return nil, core.ErrTenantAccessDenied
	}
	return &core.TenantMembership{Status: core.MembershipStatusActive}, nil
}

type realtimeAuthorizationClient struct {
	*subscriptions.DefaultClient
	onSend func()
}

func (c *realtimeAuthorizationClient) Send(msg subscriptions.Message) {
	c.DefaultClient.Send(msg)
	if c.onSend != nil {
		c.onSend()
	}
}

func newRealtimeAuthorizationFixture() (*realtimeAuthorizationFixture, *core.Record) {
	base := core.NewBaseApp(core.BaseAppConfig{})
	users := core.NewAuthCollection("users")
	users.Id = "col_users_00001"
	auth := core.NewRecord(users)
	auth.Id = "usr_00000000000"
	auth.SetTokenKey("tok_key_0")
	rotated := core.NewRecord(users)
	rotated.Id = auth.Id
	rotated.SetTokenKey("tok_key_1")
	app := &realtimeAuthorizationFixture{App: base, auth: auth, newAuth: rotated}
	app.active.Store(true)

	items := core.NewBaseCollection("items")
	items.Id = "col_items_00001"
	items.Fields.Add(&core.TextField{Name: core.TenantIdField})
	record := core.NewRecord(items)
	record.Id = "rec_00000000000"
	record.Set(core.TenantIdField, "tenant_00000000")
	return app, record
}

func newRealtimeAuthorizationClient(app *realtimeAuthorizationFixture, record *core.Record) *realtimeAuthorizationClient {
	client := &realtimeAuthorizationClient{DefaultClient: subscriptions.NewDefaultClient()}
	client.Set(RealtimeClientAuthKey, app.auth)
	client.Set(RealtimeClientTenantKey, record.GetString(core.TenantIdField))
	client.Subscribe(record.Collection().Name + "/*")
	app.SubscriptionsBroker().Register(client)
	return client
}

func TestRealtimeAuthorizationShortCircuitsForeignTenants(t *testing.T) {
	app, record := newRealtimeAuthorizationFixture()
	tenant := record.GetString(core.TenantIdField)
	foreign := subscriptions.NewDefaultClient()
	foreign.Set(RealtimeClientAuthKey, app.auth)
	foreign.Set(RealtimeClientTenantKey, "tenant_00000001")
	guest := subscriptions.NewDefaultClient()
	_, foreignAllowed := realtimeRefreshClientAuthForTenant(app, foreign, tenant)
	_, guestAllowed := realtimeRefreshClientAuthForTenant(app, guest, tenant)
	if foreignAllowed || guestAllowed {
		t.Fatal("foreign or guest tenant access was allowed")
	}
	if app.lookups.Load() != 0 || app.members.Load() != 0 {
		t.Fatal("in-memory rejection performed an authoritative lookup")
	}
}

func TestRealtimeAuthorizationRevocationWithinBroadcast(t *testing.T) {
	for _, kind := range []string{"membership", "token"} {
		t.Run(kind, func(t *testing.T) {
			app, record := newRealtimeAuthorizationFixture()
			first := newRealtimeAuthorizationClient(app, record)
			second := newRealtimeAuthorizationClient(app, record)
			var sent atomic.Int32
			revoke := func() {
				if sent.Add(1) == 1 {
					if kind == "membership" {
						app.active.Store(false)
					} else {
						app.rotated.Store(true)
					}
				}
			}
			first.onSend, second.onSend = revoke, revoke
			allow := func(*core.Record, *core.RequestInfo, *string) bool { return true }
			if err := realtimeBroadcastRecordWithAccessCheck(app, "update", record, false, allow); err != nil {
				t.Fatal(err)
			}
			// Both subscribers are in one chunk. The first actual send changes
			// authoritative state before the next subscriber is processed.
			if got := sent.Load(); got != 1 {
				t.Fatalf("expected one authorized send before %s revocation, got %d", kind, got)
			}
			if got := len(first.Channel()) + len(second.Channel()); got != 1 {
				t.Fatalf("expected exactly one queued message, got %d", got)
			}
		})
	}
}

func TestRealtimeAuthorizationRechecksPreparedDelivery(t *testing.T) {
	for _, kind := range []string{"active", "membership", "token", "unsubscribed"} {
		t.Run(kind, func(t *testing.T) {
			app, record := newRealtimeAuthorizationFixture()
			client := newRealtimeAuthorizationClient(app, record)
			allow := func(*core.Record, *core.RequestInfo, *string) bool { return true }
			if err := realtimeBroadcastRecordWithAccessCheck(app, "delete", record, true, allow); err != nil {
				t.Fatal(err)
			}
			key := getDryCacheKey("delete", record)
			if client.Get(key) == nil || len(client.Channel()) != 0 {
				t.Fatal("expected staged delete without an early send")
			}
			switch kind {
			case "membership":
				app.active.Store(false)
			case "token":
				app.rotated.Store(true)
			case "unsubscribed":
				client.Unsubscribe()
			}
			if err := realtimeBroadcastDryCacheKey(app, key); err != nil {
				t.Fatal(err)
			}
			want := 0
			if kind == "active" {
				want = 1
			}
			if got := len(client.Channel()); got != want {
				t.Fatalf("expected %d queued messages after %s, got %d", want, kind, got)
			}
			if client.Get(key) != nil {
				t.Fatal("prepared delivery was not cleared")
			}
		})
	}
}

func TestRealtimeAuthorizationCombinedQuery(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()
	tenant, err := app.CreateTenant("Combined", "combined-query")
	if err != nil {
		t.Fatal(err)
	}
	user, err := app.FindAuthRecordByEmail("users", "test@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.AddTenantMember(tenant.Id, user.Id, core.RoleMember); err != nil {
		t.Fatal(err)
	}
	client := subscriptions.NewDefaultClient()
	client.Set(RealtimeClientAuthKey, user)
	client.Set(RealtimeClientTenantKey, tenant.Id)
	if _, ok := realtimeRefreshClientAuthForTenant(app, client, tenant.Id); !ok {
		t.Fatal("active member denied")
	}
	if err := app.RemoveTenantMember(tenant.Id, user.Id); err != nil {
		t.Fatal(err)
	}
	if _, ok := realtimeRefreshClientAuthForTenant(app, client, tenant.Id); ok {
		t.Fatal("removed membership accepted")
	}
	if _, err := app.AddTenantMember(tenant.Id, user.Id, core.RoleMember); err != nil {
		t.Fatal(err)
	}
	rotated, err := app.FindRecordById("users", user.Id)
	if err != nil {
		t.Fatal(err)
	}
	rotated.RefreshTokenKey()
	if err := app.Save(rotated); err != nil {
		t.Fatal(err)
	}
	if _, ok := realtimeRefreshClientAuthForTenant(app, client, tenant.Id); ok {
		t.Fatal("rotated token accepted")
	}
}
