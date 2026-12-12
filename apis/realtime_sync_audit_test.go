package apis_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
)

func TestRealtimeSyncAuditAuthorization(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()

	createRule := "title = 'allowed'"
	col := core.NewBaseCollection("sync_audit_records")
	col.CreateRule = &createRule
	col.Fields.Add(&core.TextField{Name: "title"}, &core.AutodateField{Name: "updated", OnCreate: true, OnUpdate: true})
	if err := app.Save(col); err != nil {
		t.Fatal(err)
	}
	existing := core.NewRecord(col)
	existing.Set("title", "private")
	if err := app.Save(existing); err != nil {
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
	body, err := json.Marshal(map[string]any{
		"collection": col.Name,
		"mutations": []map[string]any{
			{"action": "create", "data": map[string]any{"title": "denied"}},
			{"action": "create", "id": existing.Id, "data": map[string]any{"title": "allowed"}},
			{"action": "create", "id": existing.Id, "data": map[string]any{"title": "allowed"}, "clientUpdatedAt": time.Now().Add(-time.Hour).UTC().Format(time.RFC3339Nano)},
			{"action": "create", "data": map[string]any{"title": "allowed"}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/realtime/sync", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("sync status=%d body=%s", rr.Code, rr.Body.String())
	}
	var result struct {
		Applied   []map[string]any
		Conflicts []map[string]any
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Applied) != 1 || len(result.Conflicts) != 3 {
		t.Fatalf("unexpected mutation results: %+v", result)
	}
	for _, conflict := range result.Conflicts {
		if conflict["status"] != "rejected" || conflict["current"] != nil {
			t.Fatalf("unauthorized mutation or conflict payload: %+v", conflict)
		}
	}
	record, err := app.FindRecordById(col, existing.Id)
	if err != nil || record.GetString("title") != "private" {
		t.Fatalf("unauthorized update changed original record: %v", err)
	}
	records, err := app.FindAllRecords(col)
	if err != nil || len(records) != 2 {
		t.Fatalf("expected exactly two records, got %d: %v", len(records), err)
	}
}

func TestRealtimeSyncAuditOverflowDoesNotAdvanceCursor(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()

	public := ""
	col := core.NewBaseCollection("sync_audit_overflow")
	col.ListRule = &public
	col.Fields.Add(&core.TextField{Name: "title"})
	if err := app.Save(col); err != nil {
		t.Fatal(err)
	}
	if _, err := app.NonconcurrentDB().NewQuery(`
		INSERT INTO {{sync_audit_overflow}} ([[id]], [[title]])
		SELECT lpad(i::text, 15, 'a'), 'fixture'
		FROM generate_series(1, 501) AS i
	`).Execute(); err != nil {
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
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/api/realtime/sync?collection=sync_audit_overflow", nil))
	if rr.Code != http.StatusConflict {
		t.Fatalf("expected explicit overflow rejection, got %d: %s", rr.Code, rr.Body.String())
	}
	var result map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if _, ok := result["syncedAt"]; ok {
		t.Fatal("partial sync must not advance the timestamp")
	}
}

func TestRealtimeSyncAuditEnrichment(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()
	public := ""
	col := core.NewBaseCollection("sync_audit_enrichment")
	col.ListRule = &public
	col.Fields.Add(&core.TextField{Name: "privateNote"})
	if err := app.Save(col); err != nil {
		t.Fatal(err)
	}
	rec := core.NewRecord(col)
	rec.Set("privateNote", "not-for-sync")
	if err := app.Save(rec); err != nil {
		t.Fatal(err)
	}
	app.OnRecordEnrich(col.Name).BindFunc(func(e *core.RecordEnrichEvent) error {
		e.Record.Hide("privateNote")
		return e.Next()
	})
	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/api/realtime/sync?collection=sync_audit_enrichment", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("sync status=%d: %s", rr.Code, rr.Body.String())
	}
	var result struct {
		Records []map[string]any
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Records) != 1 {
		t.Fatalf("expected one record, got %d", len(result.Records))
	}
	if _, exists := result.Records[0]["privateNote"]; exists {
		t.Fatal("sync bypassed dynamic field hiding")
	}
}

func TestRealtimeSyncAuditPublicDeleteRetry(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()
	open := ""
	col := core.NewBaseCollection("sync_retry_public")
	col.DeleteRule = &open
	col.Fields.Add(&core.TextField{Name: "title"})
	if err := app.Save(col); err != nil {
		t.Fatal(err)
	}
	rec := core.NewRecord(col)
	rec.Set("title", "retry")
	if err := app.Save(rec); err != nil {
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
	post := func(id string, wantApplied bool) {
		t.Helper()
		body, err := json.Marshal(map[string]any{"collection": col.Name, "mutations": []map[string]any{{"action": "delete", "id": id}}})
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, "/api/realtime/sync", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, req)
		var response struct {
			Applied   []map[string]any
			Conflicts []map[string]any
		}
		if rr.Code != http.StatusOK || json.Unmarshal(rr.Body.Bytes(), &response) != nil {
			t.Fatalf("invalid response: %d %s", rr.Code, rr.Body.String())
		}
		if wantApplied {
			if len(response.Applied) != 1 || len(response.Conflicts) != 0 || response.Applied[0]["id"] != id {
				t.Fatalf("expected idempotent success: %s", rr.Body.String())
			}
		} else if len(response.Applied) != 0 || len(response.Conflicts) != 1 {
			t.Fatalf("expected generic rejection: %s", rr.Body.String())
		}
	}
	post(rec.Id, true)
	post(rec.Id, true)
	post("", false)
	denied := "@request.auth.id != ''"
	col.DeleteRule = &denied
	if err := app.Save(col); err != nil {
		t.Fatal(err)
	}
	post(rec.Id, false)
}
