package e2e_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
)

// metadataBrowserApp returns an app and a getter of superuser metadata requests.
func metadataBrowserApp(t *testing.T) (*tests.TestApp, func(url string, target any)) {
	t.Helper()

	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatalf("Failed to initialize test app: %v", err)
	}
	t.Cleanup(app.Cleanup)

	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}

	superusers, err := app.FindCollectionByNameOrId(core.CollectionNameSuperusers)
	if err != nil {
		t.Fatal(err)
	}
	admin := core.NewRecord(superusers)
	admin.SetEmail("metadata_admin@example.com")
	admin.SetPassword("adminpassword123")
	if err := app.Save(admin); err != nil {
		t.Fatal(err)
	}
	token, err := admin.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}

	return app, func(url string, target any) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, url, nil)
		req.Header.Set("Authorization", token)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s: %d %s", url, rec.Code, rec.Body.String())
		}
		if err := json.Unmarshal(rec.Body.Bytes(), target); err != nil {
			t.Fatalf("GET %s: %v", url, err)
		}
	}
}

func execAll(t *testing.T, app core.App, statements ...string) {
	t.Helper()
	for _, statement := range statements {
		if _, err := app.DB().NewQuery(statement).Execute(); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
}

func catalogObjects(t *testing.T, app core.App) int {
	t.Helper()
	var count int
	err := app.DB().NewQuery(`
		SELECT (SELECT count(*) FROM pg_class) + (SELECT count(*) FROM pg_proc) + (SELECT count(*) FROM pg_type)
	`).Row(&count)
	if err != nil {
		t.Fatal(err)
	}
	return count
}

func TestMetadataBrowser_ForeignKeyTargetsAreSchemaQualified(t *testing.T) {
	app, get := metadataBrowserApp(t)
	execAll(t, app,
		"CREATE SCHEMA billing",
		"CREATE TABLE billing.accounts (id text PRIMARY KEY)",
		"CREATE TABLE meta_invoices (id text PRIMARY KEY, account text REFERENCES billing.accounts (id))",
	)

	var response struct {
		Table *core.NativeTable `json:"table"`
	}
	get("/api/ruxbase/tables/meta_invoices", &response)

	fks := response.Table.ForeignKeys()
	if len(fks) != 1 || fks[0].RefSchema != "billing" || fks[0].RefTable != "accounts" {
		t.Fatalf("unexpected foreign keys: %+v", fks)
	}
}

func TestMetadataBrowser_FunctionsAreIdentifiedAndReadOnly(t *testing.T) {
	app, get := metadataBrowserApp(t)
	execAll(t, app,
		"CREATE EXTENSION IF NOT EXISTS pg_trgm SCHEMA public",
		"CREATE FUNCTION public.meta_over(a text) RETURNS text LANGUAGE sql AS 'SELECT a'",
		"CREATE FUNCTION public.meta_over(a integer) RETURNS integer LANGUAGE sql AS 'SELECT a'",
	)
	before := catalogObjects(t, app)

	var functions []*core.RPCFunction
	get("/api/ruxbase/rpc/functions?schema=public", &functions)

	var overloads []string
	var extensionOwned int
	for _, fn := range functions {
		switch {
		case fn.Name == "meta_over":
			if fn.Extension != "" {
				t.Errorf("user function reported as owned by %q", fn.Extension)
			}
			overloads = append(overloads, fn.Parameters[0].DataType)
		case fn.Extension == "pg_trgm":
			extensionOwned++
		}
	}
	if len(overloads) != 2 || overloads[0] != "integer" || overloads[1] != "text" {
		t.Errorf("expected the overloads in a stable order, got %v", overloads)
	}
	if extensionOwned == 0 {
		t.Error("expected pg_trgm functions to be reported as extension owned")
	}

	var tables []*core.NativeTableSummary
	get("/api/ruxbase/tables?schema=public", &tables)

	if after := catalogObjects(t, app); after != before {
		t.Errorf("metadata inspection changed the catalog: %d -> %d", before, after)
	}
	if app.HasTable(core.DefaultRPCFunctionsTable) {
		t.Error("listing functions created the registry")
	}
}
