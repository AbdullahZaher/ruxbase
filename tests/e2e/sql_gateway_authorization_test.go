package e2e_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
)

const gatewaySignedInRule = "@request.auth.id != ''"

func newGatewayTestApp(t *testing.T) (*tests.TestApp, http.Handler) {
	t.Helper()

	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatalf("Failed to initialize test app: %v", err)
	}
	t.Cleanup(app.Cleanup)

	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatalf("Failed to create router: %v", err)
	}
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatalf("Failed to build mux: %v", err)
	}

	return app, mux
}

func newGatewayUser(t *testing.T, app core.App, email string) (*core.Record, string) {
	t.Helper()

	users, err := app.FindCollectionByNameOrId("users")
	if err != nil {
		t.Fatalf("Failed to find users collection: %v", err)
	}
	user := core.NewRecord(users)
	user.SetEmail(email)
	user.SetPassword("validpassword123")
	user.SetVerified(true)
	if err := app.Save(user); err != nil {
		t.Fatalf("Failed to create user: %v", err)
	}
	token, err := user.NewAuthToken()
	if err != nil {
		t.Fatalf("Failed to create auth token: %v", err)
	}

	return user, token
}

func gatewayRequest(mux http.Handler, method, url, token, tenantId string, body any) *httptest.ResponseRecorder {
	var payload bytes.Buffer
	if body != nil {
		_ = json.NewEncoder(&payload).Encode(body)
	}

	req := httptest.NewRequest(method, url, &payload)
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", token)
	}
	if tenantId != "" {
		req.Header.Set("X-Tenant-Id", tenantId)
	}

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	return rec
}

func gatewayExec(t *testing.T, app core.App, query string, params map[string]any) {
	t.Helper()

	if _, err := app.DB().NewQuery(query).Bind(params).Execute(); err != nil {
		t.Fatalf("Failed to execute %q: %v", query, err)
	}
}

func gatewayCount(t *testing.T, app core.App, query string) int {
	t.Helper()

	var total int
	if err := app.DB().NewQuery(query).Row(&total); err != nil {
		t.Fatalf("Failed to count with %q: %v", query, err)
	}

	return total
}

func gatewayIds(t *testing.T, rec *httptest.ResponseRecorder) []string {
	t.Helper()

	var res core.TablePaginatedResult
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatalf("Failed to parse response %q: %v", rec.Body.String(), err)
	}

	ids := make([]string, 0, len(res.Items))
	for _, item := range res.Items {
		id, _ := item["id"].(string)
		ids = append(ids, id)
	}
	slices.Sort(ids)

	return ids
}

// newGatewayTenants creates two tenants and a user that is a member only of the first one.
func newGatewayTenants(t *testing.T, app *tests.TestApp) (tenantA string, tenantB string, token string) {
	t.Helper()

	if err := app.EnsureIAMSystemTables(); err != nil {
		t.Fatalf("Failed to initialize IAM: %v", err)
	}
	a, err := app.CreateTenant("Gateway Alpha", "gateway-alpha")
	if err != nil {
		t.Fatalf("Failed to create tenant A: %v", err)
	}
	b, err := app.CreateTenant("Gateway Beta", "gateway-beta")
	if err != nil {
		t.Fatalf("Failed to create tenant B: %v", err)
	}
	user, token := newGatewayUser(t, app, "gateway_member@example.com")
	if _, err := app.AddTenantMember(a.Id, user.Id, core.RoleMember); err != nil {
		t.Fatalf("Failed to add tenant member: %v", err)
	}

	return a.Id, b.Id, token
}

func TestSQLGateway_SignedInUserIsLimitedToOwnTenant(t *testing.T) {
	app, mux := newGatewayTestApp(t)
	tenantA, tenantB, token := newGatewayTenants(t, app)

	gatewayExec(t, app, "CREATE TABLE gw_notes (id text PRIMARY KEY, title text NOT NULL, tenant_id text NOT NULL)", nil)
	if err := app.EnableTenantRLS("gw_notes"); err != nil {
		t.Fatalf("Failed to enable tenant RLS: %v", err)
	}
	rule := gatewaySignedInRule
	if _, err := app.ExposeNativeTable(core.ExposeTableOptions{
		TableName:  "gw_notes",
		ListRule:   &rule,
		CreateRule: &rule,
		DeleteRule: &rule,
	}); err != nil {
		t.Fatalf("Failed to expose table: %v", err)
	}
	gatewayExec(t, app,
		"INSERT INTO gw_notes (id, title, tenant_id) VALUES ('note_a', 'A', {:a}), ('note_b', 'B', {:b})",
		map[string]any{"a": tenantA, "b": tenantB},
	)

	url := "/api/ruxbase/sql/tables/gw_notes"

	own := gatewayRequest(mux, http.MethodGet, url, token, tenantA, nil)
	if own.Code != http.StatusOK {
		t.Fatalf("Expected 200 for the own tenant, got %d: %s", own.Code, own.Body.String())
	}
	if ids := gatewayIds(t, own); !slices.Equal(ids, []string{"note_a"}) {
		t.Errorf("Expected only the own tenant rows, got %v", ids)
	}

	foreign := gatewayRequest(mux, http.MethodGet, url, token, tenantB, nil)
	if foreign.Code != http.StatusForbidden {
		t.Errorf("Expected 403 for a tenant without membership, got %d: %s", foreign.Code, foreign.Body.String())
	}

	unscoped := gatewayRequest(mux, http.MethodGet, url, token, "", nil)
	if unscoped.Code != http.StatusOK {
		t.Fatalf("Expected 200 without a tenant, got %d: %s", unscoped.Code, unscoped.Body.String())
	}
	if ids := gatewayIds(t, unscoped); len(ids) != 0 {
		t.Errorf("Expected no tenant rows without a tenant, got %v", ids)
	}

	insert := gatewayRequest(mux, http.MethodPost, url+"/bulk", token, tenantA, []map[string]any{
		{"id": "note_x", "title": "X", "tenant_id": tenantB},
	})
	if insert.Code == http.StatusOK {
		t.Errorf("Expected the insert into another tenant to fail, got %s", insert.Body.String())
	}
	if total := gatewayCount(t, app, "SELECT count(*) FROM gw_notes WHERE id = 'note_x'"); total != 0 {
		t.Errorf("Expected no row inserted into another tenant, got %d", total)
	}

	gatewayRequest(mux, http.MethodDelete, url+"/bulk", token, tenantA, map[string]any{"ids": []string{"note_b"}})
	if total := gatewayCount(t, app, "SELECT count(*) FROM gw_notes WHERE id = 'note_b'"); total != 1 {
		t.Errorf("Expected the other tenant row to survive the delete, got %d", total)
	}
}

func TestSQLGateway_UpgradeReplacesThePermissiveTenantPolicy(t *testing.T) {
	app, _ := newGatewayTestApp(t)

	gatewayExec(t, app, "CREATE TABLE gw_legacy (id text PRIMARY KEY, tenant_id text NOT NULL)", nil)

	// the policy created by the previous versions
	gatewayExec(t, app, "ALTER TABLE gw_legacy ENABLE ROW LEVEL SECURITY", nil)
	gatewayExec(t, app, `
		CREATE POLICY tenant_isolation_policy ON gw_legacy FOR ALL
		TO ruxbase_anon, ruxbase_authenticated, ruxbase_api
		USING (tenant_id = NULLIF(current_setting('ruxbase.tenant_id', true), ''))
		WITH CHECK (tenant_id = NULLIF(current_setting('ruxbase.tenant_id', true), ''))
	`, nil)
	gatewayExec(t, app, "DELETE FROM _migrations WHERE file = '1762400000_ruxbase_tenant_boundary.go'", nil)

	if err := app.RunSystemMigrations(); err != nil {
		t.Fatalf("Failed to run the system migrations: %v", err)
	}

	restrictive := gatewayCount(t, app, `
		SELECT count(*) FROM pg_policies
		WHERE tablename = 'gw_legacy' AND policyname = 'tenant_isolation_policy' AND permissive = 'RESTRICTIVE'
	`)
	if restrictive != 1 {
		t.Errorf("Expected a restrictive tenant_isolation_policy after the upgrade, got %d", restrictive)
	}

	session := gatewayCount(t, app, `
		SELECT count(*) FROM pg_policies WHERE tablename = 'gw_legacy' AND policyname = 'tenant_session_policy'
	`)
	if session != 1 {
		t.Errorf("Expected a tenant_session_policy after the upgrade, got %d", session)
	}
}

func TestSQLGateway_BulkMutationsFollowTheirOwnRules(t *testing.T) {
	app, mux := newGatewayTestApp(t)
	_, token := newGatewayUser(t, app, "gateway_rules@example.com")

	rule := gatewaySignedInRule
	public := ""
	listRule := "title != ''"

	expose := func(name string, list, create *string) {
		gatewayExec(t, app, "CREATE TABLE "+name+" (id text PRIMARY KEY, title text NOT NULL)", nil)
		if _, err := app.ExposeNativeTable(core.ExposeTableOptions{
			TableName:  name,
			ListRule:   list,
			CreateRule: create,
		}); err != nil {
			t.Fatalf("Failed to expose %s: %v", name, err)
		}
	}
	expose("gw_read_only", &rule, nil)
	expose("gw_create_only", nil, &rule)
	expose("gw_public_create", &listRule, &public)

	row := []map[string]any{{"id": "row_1", "title": "one"}}

	readOnly := gatewayRequest(mux, http.MethodPost, "/api/ruxbase/sql/tables/gw_read_only/bulk", token, "", row)
	if readOnly.Code != http.StatusForbidden {
		t.Errorf("Expected 403 without a create rule, got %d: %s", readOnly.Code, readOnly.Body.String())
	}

	createOnly := gatewayRequest(mux, http.MethodPost, "/api/ruxbase/sql/tables/gw_create_only/bulk", token, "", row)
	if createOnly.Code != http.StatusOK {
		t.Errorf("Expected 200 with a create rule, got %d: %s", createOnly.Code, createOnly.Body.String())
	}

	guest := gatewayRequest(mux, http.MethodPost, "/api/ruxbase/sql/tables/gw_public_create/bulk", "", "", row)
	if guest.Code != http.StatusUnauthorized {
		t.Errorf("Expected 401 for a guest bulk insert, got %d: %s", guest.Code, guest.Body.String())
	}
}

func TestSQLGateway_ExposesOnlyThePublicColumns(t *testing.T) {
	app, mux := newGatewayTestApp(t)
	tenantA, _, token := newGatewayTenants(t, app)

	gatewayExec(t, app, "CREATE TABLE gw_secrets (id text PRIMARY KEY, title text NOT NULL, secret text, tenant_id text NOT NULL)", nil)
	rule := gatewaySignedInRule
	if _, err := app.ExposeNativeTable(core.ExposeTableOptions{
		TableName:       "gw_secrets",
		ListRule:        &rule,
		CreateRule:      &rule,
		ExcludedColumns: []string{"secret"},
	}); err != nil {
		t.Fatalf("Failed to expose table: %v", err)
	}
	// grants table wide privileges on top of the collection column privileges
	if err := app.EnableTenantRLS("gw_secrets"); err != nil {
		t.Fatalf("Failed to enable tenant RLS: %v", err)
	}
	gatewayExec(t, app,
		"INSERT INTO gw_secrets (id, title, secret, tenant_id) VALUES ('s1', 'one', 'top-secret', {:a})",
		map[string]any{"a": tenantA},
	)

	url := "/api/ruxbase/sql/tables/gw_secrets"

	list := gatewayRequest(mux, http.MethodGet, url, token, tenantA, nil)
	if list.Code != http.StatusOK {
		t.Fatalf("Expected 200, got %d: %s", list.Code, list.Body.String())
	}
	if strings.Contains(list.Body.String(), "top-secret") {
		t.Errorf("Expected the excluded column to be hidden, got %s", list.Body.String())
	}

	sorted := gatewayRequest(mux, http.MethodGet, url+"?sort=secret", token, tenantA, nil)
	if sorted.Code != http.StatusBadRequest {
		t.Errorf("Expected 400 when sorting by a hidden column, got %d: %s", sorted.Code, sorted.Body.String())
	}

	filtered := gatewayRequest(mux, http.MethodGet, url+"?filter=title%3D%27none%27", token, tenantA, nil)
	if filtered.Code != http.StatusBadRequest {
		t.Errorf("Expected 400 for the unsupported filter, got %d: %s", filtered.Code, filtered.Body.String())
	}

	insert := gatewayRequest(mux, http.MethodPost, url+"/bulk", token, tenantA, []map[string]any{
		{"id": "s2", "title": "two", "secret": "injected"},
	})
	if insert.Code == http.StatusOK {
		t.Errorf("Expected writing a hidden column to fail, got %s", insert.Body.String())
	}
}
