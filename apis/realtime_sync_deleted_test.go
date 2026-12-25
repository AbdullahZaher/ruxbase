package apis_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
)

type syncDeletedFixture struct {
	t     *testing.T
	app   *tests.TestApp
	mux   http.Handler
	col   *core.Collection
	users []*core.Record
}

// newSyncDeletedFixture creates a "sync_docs" collection with the fields
// owner, editor, parent (self relation), locked and two synthetic users.
func newSyncDeletedFixture(t *testing.T) *syncDeletedFixture {
	t.Helper()
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Cleanup)

	users, err := app.FindCollectionByNameOrId("users")
	if err != nil {
		t.Fatal(err)
	}

	col := core.NewBaseCollection("sync_docs")
	col.Fields.Add(
		&core.TextField{Name: "owner"},
		&core.TextField{Name: "editor"},
		&core.BoolField{Name: "locked"},
		&core.AutodateField{Name: "updated", OnCreate: true, OnUpdate: true},
	)
	if err := app.Save(col); err != nil {
		t.Fatal(err)
	}
	col.Fields.Add(&core.RelationField{Name: "parent", CollectionId: col.Id, MaxSelect: 1})
	if err := app.Save(col); err != nil {
		t.Fatal(err)
	}

	f := &syncDeletedFixture{t: t, app: app, col: col}
	for _, email := range []string{"sync-a@example.com", "sync-b@example.com"} {
		user := core.NewRecord(users)
		user.SetEmail(email)
		user.SetPassword("synthetic-password-123")
		if err := app.Save(user); err != nil {
			t.Fatal(err)
		}
		f.users = append(f.users, user)
	}

	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	if f.mux, err = router.BuildMux(); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *syncDeletedFixture) setListRule(rule string) {
	f.t.Helper()
	f.col.ListRule = &rule
	if err := f.app.Save(f.col); err != nil {
		f.t.Fatal(err)
	}
}

func (f *syncDeletedFixture) create(data map[string]any) *core.Record {
	f.t.Helper()
	record := core.NewRecord(f.col)
	record.Load(data)
	if err := f.app.Save(record); err != nil {
		f.t.Fatal(err)
	}
	return record
}

func (f *syncDeletedFixture) delete(record *core.Record) {
	f.t.Helper()
	if err := f.app.Delete(record); err != nil {
		f.t.Fatal(err)
	}
}

// now returns the database time (the container clock may differ from the host one).
func (f *syncDeletedFixture) now() time.Time {
	f.t.Helper()
	var now time.Time
	if err := f.app.DB().NewQuery("SELECT clock_timestamp()").Row(&now); err != nil {
		f.t.Fatal(err)
	}
	return now
}

// sync returns the status and the sorted deleted ids reported to the user.
func (f *syncDeletedFixture) sync(user int, since time.Time) (int, []string) {
	f.t.Helper()
	token, err := f.users[user].NewAuthToken()
	if err != nil {
		f.t.Fatal(err)
	}
	query := url.Values{"collection": {f.col.Name}, "since": {since.UTC().Format(time.RFC3339Nano)}}
	req := httptest.NewRequest(http.MethodGet, "/api/realtime/sync?"+query.Encode(), nil)
	req.Header.Set("Authorization", token)
	rr := httptest.NewRecorder()
	f.mux.ServeHTTP(rr, req)
	var result struct{ Deleted []string }
	if err := json.Unmarshal(rr.Body.Bytes(), &result); err != nil {
		f.t.Fatal(err)
	}
	slices.Sort(result.Deleted)
	return rr.Code, result.Deleted
}

func (f *syncDeletedFixture) assertDeleted(user int, since time.Time, expected ...*core.Record) {
	f.t.Helper()
	ids := make([]string, 0, len(expected))
	for _, record := range expected {
		ids = append(ids, record.Id)
	}
	slices.Sort(ids)
	status, deleted := f.sync(user, since)
	if status != http.StatusOK || !slices.Equal(deleted, ids) {
		f.t.Fatalf("user %d: status=%d deleted=%v, expected %v", user, status, deleted, ids)
	}
}

func TestRealtimeSyncDeletedOwnerRuleIsolatesUsers(t *testing.T) {
	f := newSyncDeletedFixture(t)
	f.setListRule("owner = @request.auth.id")
	mine := f.create(map[string]any{"owner": f.users[0].Id})
	theirs := f.create(map[string]any{"owner": f.users[1].Id})
	since := f.now()
	f.delete(mine)
	f.delete(theirs)

	f.assertDeleted(0, since, mine)
	f.assertDeleted(1, since, theirs)
}

// assertResync expects that the deleted ids can't be verified for the user.
func (f *syncDeletedFixture) assertResync(user int, since time.Time) {
	f.t.Helper()
	if status, deleted := f.sync(user, since); status != http.StatusConflict || len(deleted) != 0 {
		f.t.Fatalf("user %d: expected a full resync request, got status=%d deleted=%v", user, status, deleted)
	}
}

// A rule over related records can't be decided for deleted records.
func TestRealtimeSyncDeletedSelfRelationRule(t *testing.T) {
	f := newSyncDeletedFixture(t)
	f.setListRule("parent.owner = @request.auth.id")
	parent := f.create(map[string]any{"owner": f.users[0].Id})
	child := f.create(map[string]any{"owner": f.users[1].Id, "parent": parent.Id})
	since := f.now()
	f.assertDeleted(0, since)
	f.delete(child)

	f.assertResync(0, since)
	f.assertResync(1, since)
}

// The same for @collection references to the own collection.
func TestRealtimeSyncDeletedSelfCollectionRule(t *testing.T) {
	f := newSyncDeletedFixture(t)
	f.setListRule("@collection.sync_docs.editor ?= @request.auth.id")
	membership := f.create(map[string]any{"editor": f.users[0].Id})
	other := f.create(map[string]any{"editor": f.users[1].Id})
	since := f.now()
	f.delete(membership) // user 0 is not an editor of anything anymore
	f.delete(other)
	f.create(map[string]any{"editor": f.users[1].Id})

	f.assertResync(0, since)
	f.assertResync(1, since)
}

// A branch over the record and the request decides alone, whatever the related
// data was; and a failed condition of the record excludes it.
func TestRealtimeSyncDeletedDecidableRelatedRule(t *testing.T) {
	f := newSyncDeletedFixture(t)
	f.setListRule("owner = @request.auth.id || parent.owner = @request.auth.id")
	mine := f.create(map[string]any{"owner": f.users[0].Id})
	since := f.now()
	f.delete(mine)
	f.assertDeleted(0, since, mine)
	f.assertResync(1, since)

	f.setListRule("owner = @request.auth.id && parent.owner = ''")
	f.assertDeleted(1, since)
}

// A column that the deleted snapshot doesn't carry must not be judged as null.
func TestRealtimeSyncDeletedRenamedRuleColumn(t *testing.T) {
	f := newSyncDeletedFixture(t)
	f.setListRule("owner != ''")
	locked := f.create(map[string]any{"owner": f.users[0].Id, "locked": true})
	since := f.now()
	f.delete(locked)

	f.col.Fields.GetByName("locked").SetName("restricted")
	f.setListRule("restricted != true")

	status, deleted := f.sync(0, since)
	if status != http.StatusConflict || len(deleted) != 0 {
		t.Fatalf("expected a full resync request, got status=%d deleted=%v", status, deleted)
	}
}

// What referenced a deleted record can't be known anymore, so the ids of a rule
// with back relations can't be verified.
func TestRealtimeSyncDeletedBackRelationRule(t *testing.T) {
	f := newSyncDeletedFixture(t)
	f.setListRule("sync_docs_via_parent.owner ?!= @request.auth.id")
	parent := f.create(map[string]any{"owner": f.users[0].Id})
	f.create(map[string]any{"owner": f.users[1].Id, "parent": parent.Id})
	since := f.now()
	f.assertDeleted(0, since)

	f.delete(parent)
	if status, deleted := f.sync(0, since); status != http.StatusConflict || len(deleted) != 0 {
		t.Fatalf("expected a full resync request, got status=%d deleted=%v", status, deleted)
	}
}

// A relation to a row removed by the same delete must not be judged as empty.
func TestRealtimeSyncDeletedCascadedRelationRule(t *testing.T) {
	f := newSyncDeletedFixture(t)
	f.col.Fields.GetByName("parent").(*core.RelationField).CascadeDelete = true
	f.setListRule("parent = '' || parent.locked != true")
	parent := f.create(map[string]any{"locked": true})
	f.create(map[string]any{"parent": parent.Id})
	since := f.now()
	f.delete(parent)

	if status, deleted := f.sync(0, since); status != http.StatusConflict || len(deleted) != 0 {
		t.Fatalf("expected a full resync request, got status=%d deleted=%v", status, deleted)
	}
}

// A snapshot without the tenant column can't be attributed to a tenant.
func TestRealtimeSyncDeletedWithoutTenantColumn(t *testing.T) {
	f := newSyncDeletedFixture(t)
	f.col.Fields.Add(&core.TextField{Name: core.TenantIdField})
	f.setListRule("owner = @request.auth.id")

	users, err := f.app.FindCollectionByNameOrId("users")
	if err != nil {
		t.Fatal(err)
	}
	users.Fields.Add(&core.TextField{Name: core.TenantIdField})
	if err := f.app.Save(users); err != nil {
		t.Fatal(err)
	}
	tenant, err := f.app.CreateTenant("sync-key", "sync-key")
	if err != nil {
		t.Fatal(err)
	}
	user, err := f.app.FindRecordById(users, f.users[0].Id)
	if err != nil {
		t.Fatal(err)
	}
	user.Set(core.TenantIdField, tenant.Id)
	if err := f.app.Save(user); err != nil {
		t.Fatal(err)
	}
	if _, err := f.app.AddTenantMember(tenant.Id, user.Id, core.RoleMember); err != nil {
		t.Fatal(err)
	}
	f.users[0] = user

	record := f.create(map[string]any{core.TenantIdField: tenant.Id, "owner": user.Id})
	since := f.now()
	f.delete(record)
	if _, err := f.app.DB().NewQuery("UPDATE _realtime_events SET snapshot = snapshot - 'tenant_id' WHERE op='delete'").Execute(); err != nil {
		t.Fatal(err)
	}
	if status, deleted := f.sync(0, since); status != http.StatusConflict || len(deleted) != 0 {
		t.Fatalf("expected a full resync request, got status=%d deleted=%v", status, deleted)
	}
}

func TestRealtimeSyncDeletedTenantIsolation(t *testing.T) {
	f := newSyncDeletedFixture(t)
	f.col.Fields.Add(&core.TextField{Name: core.TenantIdField}, &core.BoolField{Name: "private"})
	if err := f.app.Save(f.col); err != nil {
		t.Fatal(err)
	}
	f.setListRule("private != true")

	users, err := f.app.FindCollectionByNameOrId("users")
	if err != nil {
		t.Fatal(err)
	}
	users.Fields.Add(&core.TextField{Name: core.TenantIdField})
	if err := f.app.Save(users); err != nil {
		t.Fatal(err)
	}

	var tenants []string
	for i, slug := range []string{"sync-one", "sync-two"} {
		tenant, err := f.app.CreateTenant(slug, slug)
		if err != nil {
			t.Fatal(err)
		}
		user, err := f.app.FindRecordById(users, f.users[i].Id)
		if err != nil {
			t.Fatal(err)
		}
		user.Set(core.TenantIdField, tenant.Id)
		if err := f.app.Save(user); err != nil {
			t.Fatal(err)
		}
		if _, err := f.app.AddTenantMember(tenant.Id, user.Id, core.RoleMember); err != nil {
			t.Fatal(err)
		}
		f.users[i] = user
		tenants = append(tenants, tenant.Id)
	}

	one := f.create(map[string]any{core.TenantIdField: tenants[0]})
	two := f.create(map[string]any{core.TenantIdField: tenants[1]})
	since := f.now()
	f.delete(one)
	f.delete(two)

	f.assertDeleted(0, since, one)
	f.assertDeleted(1, since, two)

	// a forged tenant header must not reveal the other tenant's ids
	token, err := f.users[0].NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}
	query := url.Values{"collection": {f.col.Name}, "since": {since.UTC().Format(time.RFC3339Nano)}}
	req := httptest.NewRequest(http.MethodGet, "/api/realtime/sync?"+query.Encode(), nil)
	req.Header.Set("Authorization", token)
	req.Header.Set("X-Tenant-Id", tenants[1])
	rr := httptest.NewRecorder()
	f.mux.ServeHTTP(rr, req)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for a foreign tenant, got %d: %s", rr.Code, rr.Body.String())
	}

	// an unverifiable snapshot of one tenant doesn't affect the other
	if _, err := f.app.DB().NewQuery("UPDATE _realtime_events SET snapshot = snapshot - 'private' WHERE op='delete' AND record_id='" + two.Id + "'").Execute(); err != nil {
		t.Fatal(err)
	}
	f.assertDeleted(0, since, one)
	if status, deleted := f.sync(1, since); status != http.StatusConflict || len(deleted) != 0 {
		t.Fatalf("expected a full resync request, got status=%d deleted=%v", status, deleted)
	}
}

// A delete that commits after the sync timestamp was taken is listed by the
// next delta sync.
func TestRealtimeSyncDeletedCommitAfterCursor(t *testing.T) {
	f := newSyncDeletedFixture(t)
	f.setListRule("")
	record := f.create(nil)

	deleted, commit := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- f.app.RunInTransaction(func(tx core.App) error {
			r, err := tx.FindRecordById(record.Collection(), record.Id)
			if err == nil {
				err = tx.Delete(r)
			}
			close(deleted)
			<-commit
			return err
		})
	}()
	<-deleted
	time.Sleep(100 * time.Millisecond)
	cursor := f.now()
	f.assertDeleted(0, cursor.Add(-time.Minute)) // still uncommitted
	close(commit)
	if err := <-done; err != nil {
		t.Fatal(err)
	}

	f.assertDeleted(0, cursor, record)
	f.assertDeleted(0, cursor, record) // again, once observed or not
}
