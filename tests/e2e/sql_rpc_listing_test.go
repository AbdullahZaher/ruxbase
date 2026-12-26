package e2e_test

import (
	"errors"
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

func TestSQLRPC_DetailAndCallsAreReadOnlyOnTheRegistry(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatalf("Failed to initialize test app: %v", err)
	}
	defer app.Cleanup()
	mustExec(t, app,
		"DROP TABLE IF EXISTS "+core.DefaultRPCFunctionsTable,
		"CREATE FUNCTION read_only_probe(a integer) RETURNS integer LANGUAGE sql AS 'SELECT a'",
	)

	fn, err := app.IntrospectRPCFunction("read_only_probe")
	if err != nil {
		t.Fatalf("introspect: %v", err)
	}
	if fn.IsExposed {
		t.Fatal("nothing is exposed yet")
	}
	if _, err := app.ExecuteRPC("read_only_probe", map[string]any{"a": 1}, nil, true); err == nil {
		t.Fatal("an unexposed function must not run")
	}
	if app.HasTable(core.DefaultRPCFunctionsTable) {
		t.Fatal("reading a function must not create the registry table")
	}
}

func TestSQLRPC_FunctionsAreIdentifiedBySchema(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatalf("Failed to initialize test app: %v", err)
	}
	defer app.Cleanup()
	mustExec(t, app,
		"CREATE SCHEMA other",
		"CREATE FUNCTION public.twin() RETURNS text LANGUAGE sql AS $$SELECT 'public'$$",
		"CREATE FUNCTION other.twin() RETURNS text LANGUAGE sql AS $$SELECT 'other'$$",
		"CREATE FUNCTION public.overloaded(a integer) RETURNS integer LANGUAGE sql AS 'SELECT a'",
		"CREATE FUNCTION public.overloaded(a text) RETURNS text LANGUAGE sql AS 'SELECT a'",
	)

	for _, name := range []string{"twin", "overloaded"} {
		if _, err := app.IntrospectRPCFunction(name); !errors.Is(err, core.ErrRPCAmbiguous) {
			t.Fatalf("%s: expected an ambiguity error, got %v", name, err)
		}
	}
	if _, err := app.ExposeRPCFunction(core.ExposeFunctionOptions{FunctionName: "twin", Schema: "missing"}); err == nil {
		t.Fatal("exposing a function in a schema that does not have it must fail")
	}

	if _, err := app.ExposeRPCFunction(core.ExposeFunctionOptions{FunctionName: "twin", Schema: "other"}); err != nil {
		t.Fatalf("expose: %v", err)
	}
	result, err := app.ExecuteRPC("twin", map[string]any{}, nil, true)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if result != "other" {
		t.Fatalf("expected the exposed schema's function, got %v", result)
	}

	public, err := app.ListRPCFunctions("public")
	if err != nil {
		t.Fatal(err)
	}
	for _, fn := range public {
		if fn.Name == "twin" && fn.IsExposed {
			t.Fatal("public.twin was not exposed")
		}
	}

	// an overload added after the exposure stops the calls
	mustExec(t, app, "CREATE FUNCTION other.twin(a integer) RETURNS text LANGUAGE sql AS $$SELECT 'overload'$$")
	if _, err := app.ExecuteRPC("twin", map[string]any{}, nil, true); !errors.Is(err, core.ErrRPCAmbiguous) {
		t.Fatalf("expected an ambiguity error, got %v", err)
	}
}

func TestSQLRPC_SchemaNamesThatCannotBeQuotedAreRejected(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatalf("Failed to initialize test app: %v", err)
	}
	defer app.Cleanup()
	mustExec(t, app,
		`CREATE SCHEMA "od""d"`,
		`CREATE FUNCTION "od""d".quoted() RETURNS integer LANGUAGE sql AS 'SELECT 1'`,
	)

	if _, err := app.ExposeRPCFunction(core.ExposeFunctionOptions{FunctionName: "quoted"}); err == nil {
		t.Fatal("a schema name that cannot be quoted safely must be rejected")
	}
}

func mustExec(t *testing.T, app core.App, queries ...string) {
	t.Helper()
	for _, query := range queries {
		if _, err := app.DB().NewQuery(query).Execute(); err != nil {
			t.Fatalf("%q: %v", query, err)
		}
	}
}

// A failed registry read must be an error, never "not exposed".
func TestSQLRPC_ListingDoesNotHideRegistryReadFailures(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatalf("Failed to initialize test app: %v", err)
	}
	defer app.Cleanup()
	// a registry that can be read only once, so a second read per function fails
	mustExec(t, app,
		`CREATE FUNCTION public.listed() RETURNS int LANGUAGE sql AS 'SELECT 1'`,
		`CREATE SEQUENCE registry_reads`,
		`CREATE FUNCTION public._registry() RETURNS TABLE(name text, schema text, access_rule text)
		LANGUAGE plpgsql AS $$
		BEGIN
			IF nextval('registry_reads') > 1 THEN RAISE EXCEPTION 'registry unavailable'; END IF;
			RETURN QUERY SELECT 'listed'::text, 'public'::text, NULL::text;
		END $$`,
		`CREATE VIEW _rpc_functions AS SELECT * FROM public._registry()`,
	)

	functions, err := app.ListRPCFunctions("public")
	if err != nil {
		t.Fatal(err)
	}
	for _, fn := range functions {
		if fn.Name == "listed" && !fn.IsExposed {
			t.Fatal("an exposed function was listed as not exposed")
		}
	}

	if _, err := app.ListRPCFunctions("public"); err == nil {
		t.Fatal("expected the registry read failure to be returned")
	}
}
