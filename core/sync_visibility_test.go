package core_test

import (
	"errors"
	"slices"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/internal/syncjournal"
)

func TestPostgreSQL_SyncJournalTenantVisibility(t *testing.T) {
	for _, strict := range []string{"false", "true"} {
		t.Run("strict="+strict, func(t *testing.T) {
			t.Setenv("RUXBASE_RLS_STRICT", strict)
			app, db, ctx := newCaptureFixture(t)
			if app.IsRLSStrict() != (strict == "true") {
				t.Fatal("unexpected strict RLS configuration")
			}

			tenantA, err := app.CreateTenant("Visibility A", "visibility-a")
			if err != nil {
				t.Fatal(err)
			}
			tenantB, err := app.CreateTenant("Visibility B", "visibility-b")
			if err != nil {
				t.Fatal(err)
			}
			users, err := app.FindCollectionByNameOrId("users")
			if err != nil {
				t.Fatal(err)
			}
			newUser := func(email, tenant string) *core.Record {
				t.Helper()
				user := core.NewRecord(users)
				user.SetEmail(email)
				user.SetPassword("VisibilityTest!2026")
				user.SetVerified(true)
				if err := app.Save(user); err != nil {
					t.Fatal(err)
				}
				if _, err := app.AddTenantMember(tenant, user.Id, core.RoleMember); err != nil {
					t.Fatal(err)
				}
				return user
			}
			userA := newUser("visibility-a@example.test", tenantA.Id)
			userB := newUser("visibility-b@example.test", tenantB.Id)
			rule := ""
			col := core.NewBaseCollection("visibility_records")
			col.ListRule = &rule
			col.Fields.Add(&core.TextField{Name: core.TenantIdField}, &core.TextField{Name: "title"})
			if err := app.Save(col); err != nil {
				t.Fatal(err)
			}
			attachCaptureFixture(t, ctx, db, col.Name, col.Id)
			newRecord := func(tenant, title string) *core.Record {
				t.Helper()
				record := core.NewRecord(col)
				record.Set(core.TenantIdField, tenant)
				record.Set("title", title)
				if err := app.Save(record); err != nil {
					t.Fatal(err)
				}
				return record
			}
			deleted := newRecord(tenantA.Id, "delete")
			moved := newRecord(tenantA.Id, "move")
			kept := newRecord(tenantA.Id, "keep")
			foreign := newRecord(tenantB.Id, "foreign")
			read := func(user *core.Record, tenant, revision string) (syncjournal.Visibility, error) {
				return core.ReadExperimentalSyncVisibility(ctx, app, user, tenant, col.Id, "test-generation", revision)
			}
			mustRead := func(user *core.Record, tenant, revision string) syncjournal.Visibility {
				t.Helper()
				manifest, err := read(user, tenant, revision)
				if err != nil {
					t.Fatal(err)
				}
				return manifest
			}
			prior := mustRead(userA, tenantA.Id, "policy-1")
			other := mustRead(userB, tenantB.Id, "policy-1")
			if len(prior.IDs()) != 3 || slices.Contains(prior.IDs(), foreign.Id) ||
				!slices.Equal(other.IDs(), []string{foreign.Id}) {
				t.Fatal("initial tenant visibility was not isolated")
			}
			if got, err := read(userA, tenantB.Id, "policy-1"); err == nil || got.Snapshot() != "" {
				t.Fatal("nonmember obtained a baseline")
			}

			if err := app.Delete(deleted); err != nil {
				t.Fatal(err)
			}
			if err := app.Delete(foreign); err != nil {
				t.Fatal(err)
			}
			moved.Set(core.TenantIdField, tenantB.Id)
			if err := app.Save(moved); err != nil {
				t.Fatal(err)
			}
			added := newRecord(tenantA.Id, "new")
			// A record created and removed between reads was never delivered.
			unknown := newRecord(tenantA.Id, "never-visible-to-client")
			if err := app.Delete(unknown); err != nil {
				t.Fatal(err)
			}
			current := mustRead(userA, tenantA.Id, "policy-1")
			delta, err := syncjournal.ReconcileVisibility(prior, current)
			wantVisible := []string{kept.Id, added.Id}
			wantRemoved := []string{deleted.Id, moved.Id}
			slices.Sort(wantVisible)
			slices.Sort(wantRemoved)
			if err != nil || !slices.Equal(delta.Visible, wantVisible) || !slices.Equal(delta.Removed, wantRemoved) {
				t.Fatalf("incorrect tenant visibility delta: %+v %v", delta, err)
			}
			otherNow := mustRead(userB, tenantB.Id, "policy-1")
			otherDelta, err := syncjournal.ReconcileVisibility(other, otherNow)
			if err != nil || !slices.Equal(otherDelta.Visible, []string{moved.Id}) ||
				!slices.Equal(otherDelta.Removed, []string{foreign.Id}) {
				t.Fatalf("incorrect target tenant delta: %+v %v", otherDelta, err)
			}
			if _, err := syncjournal.ReconcileVisibility(prior, otherNow); !errors.Is(err, syncjournal.ErrVisibilityReset) {
				t.Fatal("cross-principal manifest reuse was accepted")
			}
			changedPolicy := mustRead(userA, tenantA.Id, "policy-2")
			if _, err := syncjournal.ReconcileVisibility(current, changedPolicy); !errors.Is(err, syncjournal.ErrVisibilityReset) {
				t.Fatal("changed policy did not invalidate prior scope")
			}
			if err := app.UpdateTenantMemberRole(tenantA.Id, userA.Id, core.RoleAdmin); err != nil {
				t.Fatal(err)
			}
			changedRole := mustRead(userA, tenantA.Id, "policy-1")
			if _, err := syncjournal.ReconcileVisibility(current, changedRole); !errors.Is(err, syncjournal.ErrVisibilityReset) {
				t.Fatal("changed membership role did not invalidate prior scope")
			}
			if err := app.UpdateTenantStatus(tenantA.Id, core.TenantStatusSuspended); err != nil {
				t.Fatal(err)
			}
			if got, err := read(userA, tenantA.Id, "policy-1"); err == nil || got.Snapshot() != "" {
				t.Fatal("suspended tenant obtained visibility")
			}
			if err := app.UpdateTenantStatus(tenantA.Id, core.TenantStatusActive); err != nil {
				t.Fatal(err)
			}
			if err := app.RemoveTenantMember(tenantA.Id, userA.Id); err != nil {
				t.Fatal(err)
			}
			if got, err := read(userA, tenantA.Id, "policy-1"); err == nil || got.Snapshot() != "" {
				t.Fatal("revoked membership obtained visibility")
			}
			// Unsupported policies must fail closed instead of returning
			// IDs under an approximation of the authorization rules.
			restricted := "title = 'allowed'"
			col.ListRule = &restricted
			if err := app.Save(col); !errors.Is(err, syncjournal.ErrCaptureAttached) {
				t.Fatalf("attached rule change should require detachment: %v", err)
			}
			if err := db.TransactionalContext(ctx, nil, func(tx *dbx.Tx) error {
				return syncjournal.DetachCapture(ctx, tx, col.Id)
			}); err != nil {
				t.Fatal(err)
			}
			col, err = app.FindCollectionByNameOrId(col.Id)
			if err != nil {
				t.Fatal(err)
			}
			col.ListRule = &restricted
			if err := app.Save(col); err != nil {
				t.Fatal(err)
			}
			attachCaptureFixture(t, ctx, db, col.Name, col.Id)
			if got, err := read(userB, tenantB.Id, "policy-1"); err == nil || got.Snapshot() != "" {
				t.Fatal("unsupported rule was accepted")
			}
		})
	}
}
