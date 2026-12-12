package apis_test

import (
	"testing"

	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
	"github.com/AbdullahZaher/ruxbase/tools/subscriptions"
)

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
	client.Set(apis.RealtimeClientAuthKey, user)
	client.Set(apis.RealtimeClientTenantKey, tenant.Id)
	if _, ok := apis.RealtimeRefreshClientAuthForTenantForTest(app, client, tenant.Id); !ok {
		t.Fatal("active member denied")
	}
	if err := app.RemoveTenantMember(tenant.Id, user.Id); err != nil {
		t.Fatal(err)
	}
	if _, ok := apis.RealtimeRefreshClientAuthForTenantForTest(app, client, tenant.Id); ok {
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
	if _, ok := apis.RealtimeRefreshClientAuthForTenantForTest(app, client, tenant.Id); ok {
		t.Fatal("rotated token accepted")
	}
}
