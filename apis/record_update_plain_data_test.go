package apis_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/core"
)

// A plain update payload must resolve without a preliminary stored-record fetch,
// while modifiers still read the stored value.
func TestRecordUpdatePlainPayloadUsesSingleRecordFetch(t *testing.T) {
	app, col, _, _ := atomicRealtimeFixture(t)

	rule := `@request.body.label != "blocked"`
	col.UpdateRule = &rule
	if err := app.Save(col); err != nil {
		t.Fatal(err)
	}

	seed := core.NewRecord(col)
	seed.Set("label", "seed")
	if err := app.Save(seed); err != nil {
		t.Fatal(err)
	}

	modCol := core.NewBaseCollection("update_number_modifiers")
	modCol.Fields.Add(
		&core.NumberField{Name: "n"},
		&core.AutodateField{Name: "created", OnCreate: true},
	)
	emptyRule := ""
	modCol.UpdateRule = &emptyRule
	if err := app.Save(modCol); err != nil {
		t.Fatal(err)
	}
	modSeed := core.NewRecord(modCol)
	modSeed.Set("n", 10)
	if err := app.Save(modSeed); err != nil {
		t.Fatal(err)
	}
	seededMod, err := app.FindRecordById(modCol, modSeed.Id)
	if err != nil {
		t.Fatal(err)
	}
	seededCreated := seededMod.GetDateTime("created")

	db, ok := app.DB().(*dbx.DB)
	if !ok {
		t.Fatalf("unexpected db type %T", app.DB())
	}
	var mu sync.Mutex
	var selects []string
	db.QueryLogFunc = func(_ context.Context, _ time.Duration, sqlText string, _ *sql.Rows, _ error) {
		if strings.HasPrefix(sqlText, `SELECT "atomic_realtime_records".*`) ||
			strings.HasPrefix(sqlText, `SELECT "update_number_modifiers".*`) {
			mu.Lock()
			selects = append(selects, sqlText)
			mu.Unlock()
		}
	}
	defer func() { db.QueryLogFunc = nil }()
	countSelects := func(prefix string) int {
		mu.Lock()
		defer mu.Unlock()
		n := 0
		for _, s := range selects {
			if strings.HasPrefix(s, prefix) {
				n++
			}
		}
		return n
	}

	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}

	patch := func(collection, id, body string) *httptest.ResponseRecorder {
		mu.Lock()
		selects = nil
		mu.Unlock()

		req := httptest.NewRequest(http.MethodPatch, "/api/collections/"+collection+"/records/"+id, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		mux.ServeHTTP(response, req)
		return response
	}

	response := patch(col.Name, seed.Id, `{"label":"updated"}`)
	if response.Code != http.StatusOK {
		t.Fatalf("plain patch status %d: %s", response.Code, response.Body.String())
	}
	if countSelects(`SELECT "atomic_realtime_records".*`) != 1 {
		t.Fatalf("plain patch ran %d record SELECTs, want 1: %v", countSelects(`SELECT "atomic_realtime_records".*`), selects)
	}
	stored, err := app.FindRecordById(col, seed.Id)
	if err != nil {
		t.Fatal(err)
	}
	if stored.GetString("label") != "updated" {
		t.Fatalf("label = %q, want updated", stored.GetString("label"))
	}

	response = patch(col.Name, seed.Id, `{"label":"blocked"}`)
	if response.Code != http.StatusNotFound {
		t.Fatalf("rule-blocked patch status %d: %s", response.Code, response.Body.String())
	}
	stored, err = app.FindRecordById(col, seed.Id)
	if err != nil {
		t.Fatal(err)
	}
	if stored.GetString("label") != "updated" {
		t.Fatalf("rule-blocked patch changed label to %q", stored.GetString("label"))
	}

	response = patch(modCol.Name, modSeed.Id, `{"n+":5}`)
	if response.Code != http.StatusOK {
		t.Fatalf("modifier patch status %d: %s", response.Code, response.Body.String())
	}
	var data struct {
		N float64 `json:"n"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &data); err != nil {
		t.Fatal(err)
	}
	if data.N != 15 {
		t.Fatalf("n = %v, want 15", data.N)
	}
	if countSelects(`SELECT "update_number_modifiers".*`) != 2 {
		t.Fatalf("modifier patch ran %d record SELECTs, want 2: %v", countSelects(`SELECT "update_number_modifiers".*`), selects)
	}

	response = patch(modCol.Name, modSeed.Id, `{"created":"2000-01-01 00:00:00.000Z"}`)
	if response.Code != http.StatusOK {
		t.Fatalf("autodate patch status %d: %s", response.Code, response.Body.String())
	}
	if countSelects(`SELECT "update_number_modifiers".*`) != 2 {
		t.Fatalf("autodate patch ran %d record SELECTs, want 2: %v", countSelects(`SELECT "update_number_modifiers".*`), selects)
	}
	storedMod, err := app.FindRecordById(modCol, modSeed.Id)
	if err != nil {
		t.Fatal(err)
	}
	if !storedMod.GetDateTime("created").Equal(seededCreated) {
		t.Fatalf("autodate created = %v, want %v", storedMod.GetDateTime("created"), seededCreated)
	}
}
