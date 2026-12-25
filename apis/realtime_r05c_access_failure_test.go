package apis

// R05-C (A11 finding B2): a live subscriber must never advance past an
// authorized journal row that it did not receive.
//
// Scenario S10 terminates every application database backend while the
// release loop fans rows out. Each subscriber's access rule is evaluated on a
// pooled connection; a terminated backend fails exactly one such query. Before
// the correction that failure was treated as a denial for that one subscriber:
// the row was withheld, the connection stayed open, and the next row moved the
// subscriber's cursor past it (one missing row, one connection, no resync).
//
// The fixture reproduces only that database failure; every other input is the
// real deliverer, the real access check and the real fan-out.

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tools/subscriptions"
	"github.com/AbdullahZaher/ruxbase/tools/types"
)

var errR05CBackendTerminated = errors.New("FATAL: terminating connection due to administrator command (SQLSTATE 57P01)")

const r05cTenant = "tenant_r05c0000"

// r05cApp fails the access-rule query of one subscriber exactly once.
type r05cApp struct {
	core.App
	users map[string]*core.Record

	mu       sync.Mutex
	failUser string
	failed   bool
}

func (a *r05cApp) FindRecordById(_ any, id string, _ ...func(*dbx.SelectQuery) error) (*core.Record, error) {
	if u := a.users[id]; u != nil {
		return u, nil
	}
	return nil, errors.New("sql: no rows in result set")
}

func (a *r05cApp) CanAccessRecord(_ *core.Record, info *core.RequestInfo, _ *string) (bool, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if info.Auth != nil && info.Auth.Id == a.failUser && !a.failed {
		a.failed = true
		return false, errR05CBackendTerminated
	}
	return true, nil
}

func (a *r05cApp) armFailure(userID string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.failUser, a.failed = userID, false
}

func newR05CFixture(t *testing.T) (*r05cApp, *core.Collection, []*subscriptions.DefaultClient) {
	t.Helper()
	users := core.NewAuthCollection("users")
	users.Id = "col_users_r05c0"
	items := core.NewBaseCollection("soak_items")
	items.Id = "col_items_r05c0"
	items.Fields.Add(&core.TextField{Name: core.TenantIdField})
	items.ListRule = types.Pointer("tenant_id = @request.auth.tenant_id")

	app := &r05cApp{App: core.NewBaseApp(core.BaseAppConfig{}), users: map[string]*core.Record{}}
	var clients []*subscriptions.DefaultClient
	for i := 2; i <= 3; i++ { // the two same-tenant subscribers of the historical report
		u := core.NewRecord(users)
		u.Id = fmt.Sprintf("usr_r05c%07d", i)
		u.SetTokenKey(fmt.Sprintf("tok_r05c_%d", i))
		app.users[u.Id] = u
		c := subscriptions.NewDefaultClient()
		c.Set(RealtimeClientAuthKey, u)
		c.Set(RealtimeClientTenantKey, r05cTenant)
		c.Subscribe(items.Name + "/*")
		app.SubscriptionsBroker().Register(c)
		clients = append(clients, c)
	}
	return app, items, clients
}

// releaseR05CRow fans one released journal row out exactly as the frontier
// does for a single-row batch.
func releaseR05CRow(t *testing.T, app *r05cApp, items *core.Collection, n int) {
	t.Helper()
	rec := core.NewRecord(items)
	rec.Id = fmt.Sprintf("rec_r05c%07d", n)
	rec.Set(core.TenantIdField, r05cTenant)
	cursor := fmt.Sprintf("%d_j.rt.r05crow%d", 1796741592300+n, n)
	order := realtimeJournalKey{Xid: uint64(1000 + n), Id: fmt.Sprint(n)}
	d, err := realtimeRecordDeliverer(app, "create", rec, false, func(r *core.Record, info *core.RequestInfo, rule *string) (bool, error) {
		return realtimeCheckRecordAccess(app, r, info, rule) // as the frontier release loop does
	}, cursor, &order, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := realtimeFanOut(app, []realtimeClientDelivery{d}, true); err != nil {
		t.Fatalf("fan-out: %v", err)
	}
}

func r05cReceived(c *subscriptions.DefaultClient) []string {
	var ids []string
	for {
		select {
		case m, open := <-c.Channel():
			if !open {
				return ids // a discarded client's channel is closed
			}
			ids = append(ids, m.Id)
		default:
			return ids
		}
	}
}

func TestRealtimeR05CAccessCheckDatabaseFailureStopsTheStream(t *testing.T) {
	app, items, clients := newR05CFixture(t)
	sub2, sub3 := clients[0], clients[1]

	releaseR05CRow(t, app, items, 1)
	app.armFailure("usr_r05c0000003") // backend terminated under subscriber 3's access query
	releaseR05CRow(t, app, items, 2)
	releaseR05CRow(t, app, items, 3)

	got2, got3 := r05cReceived(sub2), r05cReceived(sub3)
	if len(got2) != 3 || sub2.IsDiscarded() {
		t.Fatalf("unaffected subscriber must receive every row on its open stream: %v discarded=%v", got2, sub2.IsDiscarded())
	}
	// Either the affected stream received every row, or it was stopped before
	// any later row could carry its cursor past the withheld one.
	if len(got3) == 3 {
		return
	}
	if !sub3.IsDiscarded() {
		t.Fatalf("subscriber 3 skipped an authorized row on a live stream: received %v (of %v) and the stream stayed open", got3, got2)
	}
	if len(got3) != 1 || got3[0] != got2[0] {
		t.Fatalf("stopped stream must end at its last row before the failure, got %v", got3)
	}
}

// Negative control: a definite denial (no database error) is not a failure.
// The stream stays open and later authorized rows keep flowing.
func TestRealtimeR05CDefiniteDenialKeepsTheStream(t *testing.T) {
	app, items, clients := newR05CFixture(t)
	sub3 := clients[1]
	deny := &r05cDenyOnce{r05cApp: app, user: "usr_r05c0000003"}

	releaseR05CRow(t, app, items, 1)
	rec := core.NewRecord(items)
	rec.Id = "rec_r05c_denied"
	rec.Set(core.TenantIdField, r05cTenant)
	order := realtimeJournalKey{Xid: 1002, Id: "2"}
	d, err := realtimeRecordDeliverer(deny, "create", rec, false, func(r *core.Record, info *core.RequestInfo, rule *string) (bool, error) {
		return realtimeCheckRecordAccess(deny, r, info, rule)
	}, "1796741592302_j.rt.r05cdenied", &order, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := realtimeFanOut(deny, []realtimeClientDelivery{d}, true); err != nil {
		t.Fatal(err)
	}
	releaseR05CRow(t, app, items, 3)

	if got := r05cReceived(sub3); len(got) != 2 || sub3.IsDiscarded() {
		t.Fatalf("a definite denial must withhold only that row and keep the stream: %v discarded=%v", got, sub3.IsDiscarded())
	}
}

type r05cDenyOnce struct {
	*r05cApp
	user string
}

func (a *r05cDenyOnce) CanAccessRecord(_ *core.Record, info *core.RequestInfo, _ *string) (bool, error) {
	return info.Auth == nil || info.Auth.Id != a.user, nil
}
