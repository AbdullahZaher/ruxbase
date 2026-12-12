package apis_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/internal/syncjournal"
	"github.com/AbdullahZaher/ruxbase/tests"
)

func TestExperimentalSyncVisibilityV1(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	db := app.ConcurrentDB().(*dbx.DB)
	if err := db.TransactionalContext(ctx, nil, func(tx *dbx.Tx) error {
		return syncjournal.Provision(ctx, tx)
	}); err != nil {
		t.Fatal(err)
	}
	tenant, err := app.CreateTenant("Sync A", "sync-v1-a")
	if err != nil {
		t.Fatal(err)
	}
	other, err := app.CreateTenant("Sync B", "sync-v1-b")
	if err != nil {
		t.Fatal(err)
	}
	users, err := app.FindCollectionByNameOrId("users")
	if err != nil {
		t.Fatal(err)
	}
	user := core.NewRecord(users)
	user.SetEmail("sync-v1@example.test")
	user.SetPassword("SyncFixture!2026")
	user.SetVerified(true)
	if err := app.Save(user); err != nil {
		t.Fatal(err)
	}
	if _, err := app.AddTenantMember(tenant.Id, user.Id, core.RoleMember); err != nil {
		t.Fatal(err)
	}
	token, err := user.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}
	rule := ""
	col := core.NewBaseCollection("sync_v1_records")
	col.ListRule = &rule
	col.Fields.Add(&core.TextField{Name: core.TenantIdField})
	if err := app.Save(col); err != nil {
		t.Fatal(err)
	}
	if err := db.TransactionalContext(ctx, nil, func(tx *dbx.Tx) error {
		return syncjournal.AttachCapture(ctx, tx, col.Name, col.Id)
	}); err != nil {
		t.Fatal(err)
	}
	makeRecord := func(tenantID string) *core.Record {
		t.Helper()
		record := core.NewRecord(col)
		record.Set(core.TenantIdField, tenantID)
		if err := app.Save(record); err != nil {
			t.Fatal(err)
		}
		return record
	}
	own := makeRecord(tenant.Id)
	foreign := makeRecord(other.Id)
	r, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	call := func(mux http.Handler, action, auth, tenantID string, body any, want int) *httptest.ResponseRecorder {
		t.Helper()
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, "/api/realtime/sync/v1/visibility/"+action, bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", auth)
		req.Header.Set("X-Tenant-Id", tenantID)
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, req)
		if rr.Code != want {
			t.Fatalf("%s: expected %d got %d: %s", action, want, rr.Code, rr.Body.String())
		}
		return rr
	}
	disabled, err := r.BuildMux()
	if err != nil {
		t.Fatal(err)
	}
	empty := map[string]string{}
	call(disabled, "open", token, tenant.Id, empty, http.StatusNotFound)
	// Use a separate router: the normal server never registers the adapter.
	r, err = apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	if err := apis.BindExperimentalSyncVisibilityV1(r, apis.ExperimentalSyncVisibilityConfig{
		CollectionID: col.Id, DeploymentEpoch: "epoch-1", PolicyRevision: "policy-1",
	}); err != nil {
		t.Fatal(err)
	}
	mux, err := r.BuildMux()
	if err != nil {
		t.Fatal(err)
	}
	call(mux, "open", "", tenant.Id, empty, http.StatusUnauthorized)
	call(mux, "open", token, other.Id, empty, http.StatusForbidden)
	call(mux, "open", token, tenant.Id, map[string]string{"generation": "client"}, http.StatusBadRequest)
	rr := call(mux, "open", token, tenant.Id, empty, http.StatusOK)
	var opened struct {
		Stream string `json:"stream"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &opened); err != nil || len(opened.Stream) != 36 {
		t.Fatalf("invalid stream: %v", err)
	}
	pull := func(ack string) (string, []string, []string) {
		t.Helper()
		rr := call(mux, "pull", token, tenant.Id, map[string]string{"stream": opened.Stream, "ackId": ack}, http.StatusOK)
		var result struct {
			AckID   string   `json:"ackId"`
			Visible []string `json:"visible"`
			Removed []string `json:"removed"`
		}
		if err := json.Unmarshal(rr.Body.Bytes(), &result); err != nil || result.AckID == "" {
			t.Fatalf("invalid pull: %v", err)
		}
		return result.AckID, result.Visible, result.Removed
	}
	ack, ids, removed := pull("")
	if !slices.Equal(ids, []string{own.Id}) || slices.Contains(ids, foreign.Id) || len(removed) != 0 {
		t.Fatal("initial visibility leaked or omitted IDs")
	}
	retry, _, _ := pull("")
	if retry != ack {
		t.Fatal("pending retry changed the acknowledgment")
	}
	ackBody := map[string]string{"stream": opened.Stream, "ackId": ack}
	secondUser := core.NewRecord(users)
	secondUser.SetEmail("sync-v1-second@example.test")
	secondUser.SetPassword("SyncFixture!2026")
	secondUser.SetVerified(true)
	if err := app.Save(secondUser); err != nil {
		t.Fatal(err)
	}
	if _, err := app.AddTenantMember(tenant.Id, secondUser.Id, core.RoleMember); err != nil {
		t.Fatal(err)
	}
	secondToken, err := secondUser.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}
	call(mux, "pull", secondToken, tenant.Id, ackBody, http.StatusConflict)
	call(mux, "ack", secondToken, tenant.Id, ackBody, http.StatusConflict)
	call(mux, "ack", token, other.Id, ackBody, http.StatusForbidden)
	call(mux, "ack", token, tenant.Id, ackBody, http.StatusNoContent)
	call(mux, "ack", token, tenant.Id, ackBody, http.StatusNoContent)
	if err := app.Delete(own); err != nil {
		t.Fatal(err)
	}
	_, ids, removed = pull(ack)
	if len(ids) != 0 || !slices.Equal(removed, []string{own.Id}) {
		t.Fatal("unsafe removal response")
	}
	for i := 1; i < syncjournal.MaxPrincipalStreams; i++ {
		call(mux, "open", token, tenant.Id, empty, http.StatusOK)
	}
	call(mux, "open", token, tenant.Id, empty, http.StatusTooManyRequests)
	if err := app.RemoveTenantMember(tenant.Id, user.Id); err != nil {
		t.Fatal(err)
	}
	call(mux, "pull", token, tenant.Id, ackBody, http.StatusForbidden)
	call(mux, "ack", token, tenant.Id, ackBody, http.StatusForbidden)
}
