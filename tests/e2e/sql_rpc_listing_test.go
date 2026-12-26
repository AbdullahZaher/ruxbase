package e2e_test

import (
	"testing"

	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
)

func TestSQLRPC_ListingIsReadOnly(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatalf("Failed to initialize test app: %v", err)
	}
	defer app.Cleanup()

	for _, query := range []string{
		"DROP TABLE IF EXISTS " + core.DefaultRPCFunctionsTable,
		"CREATE FUNCTION listed_only(a integer) RETURNS integer LANGUAGE sql AS 'SELECT a'",
	} {
		if _, err := app.DB().NewQuery(query).Execute(); err != nil {
			t.Fatalf("%q: %v", query, err)
		}
	}

	functions, err := app.ListRPCFunctions("public")
	if err != nil {
		t.Fatalf("list: %v", err)
	}

	var found bool
	for _, fn := range functions {
		if fn.Name == "listed_only" {
			found = true
			if fn.IsExposed || fn.AccessRule != nil {
				t.Fatalf("unexpected exposure: %+v", fn)
			}
		}
	}
	if !found {
		t.Fatal("listed_only is missing")
	}
	if app.HasTable(core.DefaultRPCFunctionsTable) {
		t.Fatal("listing functions must not create the registry table")
	}

	// exposure still shows up after the registry exists
	if _, err := app.ExposeRPCFunction(core.ExposeFunctionOptions{FunctionName: "listed_only"}); err != nil {
		t.Fatalf("expose: %v", err)
	}
	functions, err = app.ListRPCFunctions("public")
	if err != nil {
		t.Fatalf("list after expose: %v", err)
	}
	for _, fn := range functions {
		if fn.Name == "listed_only" && !fn.IsExposed {
			t.Fatal("listed_only must be reported as exposed")
		}
	}
}
