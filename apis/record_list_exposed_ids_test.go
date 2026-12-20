package apis_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
)

// countSQLOfList returns the total count statement that a GET list request runs.
func countSQLOfList(t *testing.T, app core.App, collectionName string, query ...url.Values) string {
	t.Helper()
	db, ok := app.DB().(*dbx.DB)
	if !ok {
		t.Fatalf("unexpected db type %T", app.DB())
	}
	var counts []string
	db.QueryLogFunc = func(_ context.Context, _ time.Duration, sqlText string, _ *sql.Rows, _ error) {
		if strings.HasPrefix(sqlText, "SELECT COUNT(") {
			counts = append(counts, sqlText)
		}
	}
	defer func() { db.QueryLogFunc = nil }()

	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}
	response := httptest.NewRecorder()
	target := "/api/collections/" + collectionName + "/records"
	if len(query) > 0 {
		target += "?" + query[0].Encode()
	}
	mux.ServeHTTP(response, httptest.NewRequest(http.MethodGet, target, nil))
	if response.Code != http.StatusOK {
		t.Fatalf("list status %d: %s", response.Code, response.Body.String())
	}
	if len(counts) != 1 {
		t.Fatalf("expected one count statement, got %v", counts)
	}
	return counts[0]
}

// A skipTotal list must not probe the primary key catalog or run a count.
func TestRecordsListSkipTotalSkipsCountAndPrimaryKeyLookup(t *testing.T) {
	app, col, _, _ := atomicRealtimeFixture(t)
	rule := ""
	col.ListRule = &rule
	if err := app.Save(col); err != nil {
		t.Fatal(err)
	}

	db, ok := app.DB().(*dbx.DB)
	if !ok {
		t.Fatalf("unexpected db type %T", app.DB())
	}
	var statements []string
	db.QueryLogFunc = func(_ context.Context, _ time.Duration, sqlText string, _ *sql.Rows, _ error) {
		statements = append(statements, sqlText)
	}
	defer func() { db.QueryLogFunc = nil }()

	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/collections/"+col.Name+"/records?skipTotal=true&perPage=1", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("list status %d: %s", response.Code, response.Body.String())
	}
	for _, sqlText := range statements {
		if strings.HasPrefix(sqlText, "SELECT COUNT(") {
			t.Fatalf("skipTotal list ran a count statement: %s", sqlText)
		}
		if strings.Contains(sqlText, "pg_catalog.pg_index") {
			t.Fatalf("skipTotal list probed the primary key catalog: %s", sqlText)
		}
	}
}

// The count is COUNT(*) only when the id column is the table's primary key;
// otherwise it keeps counting distinct ids.
func TestRecordsListCountExpressionFollowsPrimaryKey(t *testing.T) {
	app, col, _, _ := atomicRealtimeFixture(t)
	rule := ""
	col.ListRule = &rule
	if err := app.Save(col); err != nil {
		t.Fatal(err)
	}
	if _, err := app.DB().NewQuery(`CREATE TABLE public.exposed_keyed (id TEXT PRIMARY KEY, label TEXT)`).Execute(); err != nil {
		t.Fatal(err)
	}
	if _, err := app.DB().NewQuery(`CREATE TABLE public.exposed_unkeyed (id TEXT NOT NULL, label TEXT)`).Execute(); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"exposed_keyed", "exposed_unkeyed"} {
		if _, err := app.ExposeNativeTable(core.ExposeTableOptions{TableName: name, ListRule: &rule}); err != nil {
			t.Fatal(err)
		}
	}

	if got := countSQLOfList(t, app, col.Name); !strings.HasPrefix(got, "SELECT COUNT(*)") {
		t.Fatalf("base collection with primary key: want COUNT(*), got %q", got)
	}
	if got := countSQLOfList(t, app, "exposed_keyed"); !strings.HasPrefix(got, "SELECT COUNT(*)") {
		t.Fatalf("exposed table with primary key on id: want COUNT(*), got %q", got)
	}
	if got := countSQLOfList(t, app, "exposed_unkeyed"); !strings.HasPrefix(got, "SELECT COUNT(DISTINCT") {
		t.Fatalf("exposed table without primary key: want COUNT(DISTINCT ...), got %q", got)
	}
}

// listTotalItems returns the totalItems of a GET list request.
func listTotalItems(t *testing.T, app core.App, collectionName string) int {
	t.Helper()
	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/collections/"+collectionName+"/records", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("list status %d: %s", response.Code, response.Body.String())
	}
	var page struct {
		TotalItems int `json:"totalItems"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	return page.TotalItems
}

// Primary keys are not inherited, so a parent table with child tables can hold
// a repeated id across the family. The parent's total must count distinct ids.
func TestRecordsListTotalCountsDistinctIdsAcrossInheritedChildren(t *testing.T) {
	app, _, _, _ := atomicRealtimeFixture(t)

	statements := []string{
		`CREATE TABLE public.ids_family (id TEXT PRIMARY KEY, label TEXT)`,
		`CREATE TABLE public.ids_family_child (id TEXT, label TEXT) INHERITS (public.ids_family)`,
		`INSERT INTO public.ids_family (id, label) VALUES ('a','p'), ('b','q')`,
		`INSERT INTO public.ids_family_child (id, label) VALUES ('a','c')`,
	}
	for _, statement := range statements {
		if _, err := app.DB().NewQuery(statement).Execute(); err != nil {
			t.Fatal(err)
		}
	}

	rule := ""
	collection, err := app.ExposeNativeTable(core.ExposeTableOptions{TableName: "ids_family", ListRule: &rule})
	if err != nil {
		t.Fatal(err)
	}

	if got := listTotalItems(t, app, collection.Name); got != 2 {
		t.Fatalf("totalItems = %d, want 2 distinct ids (the child repeats id 'a')", got)
	}
}

// An exposed native table is not guaranteed to have a primary key, so its id
// column can repeat. The total must keep counting distinct ids, not rows.
func TestRecordsListTotalCountsDistinctIdsOfExposedTableWithoutPrimaryKey(t *testing.T) {
	app, _, _, ctx := atomicRealtimeFixture(t)
	_ = ctx

	const tableName = "dup_ids_exposed"
	if _, err := app.DB().NewQuery(`CREATE TABLE public.dup_ids_exposed (id TEXT NOT NULL, label TEXT)`).Execute(); err != nil {
		t.Fatal(err)
	}
	if _, err := app.DB().NewQuery(`INSERT INTO public.dup_ids_exposed (id, label) VALUES ('a','x'), ('a','y'), ('b','z')`).Execute(); err != nil {
		t.Fatal(err)
	}

	empty := ""
	collection, err := app.ExposeNativeTable(core.ExposeTableOptions{TableName: tableName, ListRule: &empty})
	if err != nil {
		t.Fatal(err)
	}

	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/collections/"+collection.Name+"/records", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("list status %d: %s", response.Code, response.Body.String())
	}

	var page struct {
		TotalItems int `json:"totalItems"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if page.TotalItems != 2 {
		t.Fatalf("totalItems = %d, want 2 distinct ids (3 rows share 2 ids)", page.TotalItems)
	}
}

// A relation filter adds a join, so the count must stay distinct even though
// the id is a primary key (aka. CountUnique(true)).
func TestRecordsListRelationFilterKeepsDistinctCount(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()

	col, err := app.FindCollectionByNameOrId("demo4")
	if err != nil {
		t.Fatal(err)
	}
	rule := ""
	col.ListRule = &rule
	if err := app.Save(col); err != nil {
		t.Fatal(err)
	}

	if got := countSQLOfList(t, app, col.Name); !strings.HasPrefix(got, "SELECT COUNT(*)") {
		t.Fatalf("unfiltered list: want COUNT(*), got %q", got)
	}

	filter := url.Values{"filter": {`self_rel_many.title != ""`}}
	got := countSQLOfList(t, app, col.Name, filter)
	if !strings.HasPrefix(got, "SELECT COUNT(DISTINCT") || !strings.Contains(got, "JOIN") {
		t.Fatalf("relation filter: want COUNT(DISTINCT ...) over a join, got %q", got)
	}
}
