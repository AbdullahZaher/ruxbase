package e2e_test

import (
	"os"
	"regexp"
	"testing"

	"github.com/AbdullahZaher/ruxbase/tests"
)

// The upgrade guide promises a query that finds the exposures affected by the
// schema-qualified resolution, so run the documented text against real functions.
func TestSQLRPC_DocumentedUpgradeDiagnostic(t *testing.T) {
	guide, err := os.ReadFile("../../docs/OPERATIONS.md")
	if err != nil {
		t.Fatal(err)
	}
	block := regexp.MustCompile("(?s)<!-- rpc-upgrade-diagnostic -->\\s*```sql\\n(.*?)```").FindSubmatch(guide)
	if block == nil {
		t.Fatal("docs/OPERATIONS.md has no rpc-upgrade-diagnostic query")
	}

	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatalf("Failed to initialize test app: %v", err)
	}
	defer app.Cleanup()
	mustExec(t, app,
		`CREATE SCHEMA other`,
		`CREATE SCHEMA "od""d"`,
		`CREATE FUNCTION public.fine() RETURNS int LANGUAGE sql AS 'SELECT 1'`,
		`CREATE FUNCTION public.twice(a int) RETURNS int LANGUAGE sql AS 'SELECT a'`,
		`CREATE FUNCTION public.twice(a text) RETURNS text LANGUAGE sql AS 'SELECT a'`,
		`CREATE FUNCTION public.shared() RETURNS int LANGUAGE sql AS 'SELECT 1'`,
		`CREATE FUNCTION other.shared() RETURNS int LANGUAGE sql AS 'SELECT 2'`,
		`CREATE FUNCTION other.moved() RETURNS int LANGUAGE sql AS 'SELECT 1'`,
		`CREATE FUNCTION "od""d".quoted() RETURNS int LANGUAGE sql AS 'SELECT 1'`,
		`CREATE PROCEDURE public.proc() LANGUAGE sql AS 'SELECT 1'`,
		`CREATE AGGREGATE public.total(int) (SFUNC = int4pl, STYPE = int)`,
		`CREATE TABLE _rpc_functions (name text PRIMARY KEY, schema text NOT NULL,
			access_rule text, created bigint NOT NULL, updated bigint NOT NULL)`,
		`INSERT INTO _rpc_functions (name, schema, created, updated)
			SELECT v.name, v.schema, 0, 0 FROM (VALUES ('fine', 'public'), ('twice', 'public'),
				('shared', 'public'), ('moved', 'public'), ('gone', 'public'),
				('quoted', 'od"d'), ('proc', 'public'), ('total', 'public')) AS v(name, schema)`,
	)

	var rows []struct {
		Name   string `db:"name"`
		Status string `db:"status"`
	}
	if err := app.DB().NewQuery(string(block[1])).All(&rows); err != nil {
		t.Fatal(err)
	}
	expected := map[string]string{
		"fine": "ok", "twice": "overloaded", "shared": "check: same name in another schema",
		"moved": "wrong schema", "gone": "missing", "quoted": "unsupported schema name",
		"proc": "procedure or window function", "total": "ok",
	}
	if len(rows) != len(expected) {
		t.Fatalf("expected %d rows, got %+v", len(expected), rows)
	}
	for _, row := range rows {
		if expected[row.Name] != row.Status {
			t.Errorf("%s: expected %q, got %q", row.Name, expected[row.Name], row.Status)
		}
		// the statuses that block a call must agree with the server
		fn, err := app.IntrospectRPCFunction(row.Name)
		callable := err == nil && fn.IsExposed
		blocked := row.Status != "ok" && row.Status != "check: same name in another schema" &&
			row.Status != "procedure or window function"
		if callable == blocked {
			t.Errorf("%s: status %q but callable=%v (%v)", row.Name, row.Status, callable, err)
		}
	}
}
