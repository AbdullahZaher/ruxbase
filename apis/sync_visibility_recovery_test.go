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

func TestExperimentalSyncVisibilityV1NodeRecovery(t *testing.T) {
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
	// Nodes use independent application instances and connection pools.
	// The fixture owner retains the database until all nodes are closed.
	nodeA, err := tests.NewTestAppWithConfig(core.BaseAppConfig{DatabaseURL: app.DatabaseURL(), EncryptionEnv: "pb_test_env"})
	if err != nil {
		t.Fatal(err)
	}
	aClosed := false
	defer func() {
		if !aClosed {
			nodeA.Cleanup()
		}
	}()
	nodeB, err := tests.NewTestAppWithConfig(core.BaseAppConfig{DatabaseURL: app.DatabaseURL(), EncryptionEnv: "pb_test_env"})
	if err != nil {
		t.Fatal(err)
	}
	defer nodeB.Cleanup()

	bind := func(node *tests.TestApp, epoch string) http.Handler {
		t.Helper()
		r, err := apis.NewRouter(node)
		if err != nil {
			t.Fatal(err)
		}
		if err := apis.BindExperimentalSyncVisibilityV1(r, apis.ExperimentalSyncVisibilityConfig{
			CollectionID: col.Id, DeploymentEpoch: epoch, PolicyRevision: "policy-1",
		}); err != nil {
			t.Fatal(err)
		}
		mux, err := r.BuildMux()
		if err != nil {
			t.Fatal(err)
		}
		return mux
	}
	muxA, muxB := bind(nodeA, "epoch-1"), bind(nodeB, "epoch-1")
	open := func(mux http.Handler) string {
		t.Helper()
		var result struct {
			Stream string `json:"stream"`
		}
		rr := call(mux, "open", token, tenant.Id, map[string]string{}, http.StatusOK)
		if err := json.Unmarshal(rr.Body.Bytes(), &result); err != nil || len(result.Stream) != 36 {
			t.Fatalf("invalid stream: %v", err)
		}
		return result.Stream
	}
	type delivery struct {
		AckID   string   `json:"ackId"`
		Visible []string `json:"visible"`
		Removed []string `json:"removed"`
	}
	pull := func(mux http.Handler, stream, ack string) delivery {
		t.Helper()
		rr := call(mux, "pull", token, tenant.Id, map[string]string{"stream": stream, "ackId": ack}, http.StatusOK)
		var d delivery
		if err := json.Unmarshal(rr.Body.Bytes(), &d); err != nil || d.AckID == "" {
			t.Fatalf("invalid delivery: %v", err)
		}
		if slices.Contains(d.Visible, foreign.Id) || slices.Contains(d.Removed, foreign.Id) {
			t.Fatal("foreign identifier exposed during node handoff")
		}
		return d
	}
	// Neither peer may initialize IAM through a write inside a read-only
	// visibility snapshot. A cold node still denies foreign membership.
	call(muxA, "open", token, other.Id, map[string]string{}, http.StatusForbidden)
	stream := open(muxA)
	first := pull(muxA, stream, "")
	if !slices.Equal(first.Visible, []string{own.Id}) || len(first.Removed) != 0 {
		t.Fatalf("initial visibility: %+v", first)
	}

	// Close the first app and its pool after committing the pending delivery.
	// The second node must recover the same pending ID without process memory.
	nodeA.Cleanup()
	aClosed = true
	retry := pull(muxB, stream, "")
	if retry.AckID != first.AckID || !slices.Equal(retry.Visible, first.Visible) {
		t.Fatalf("pending delivery lost on handoff: %+v", retry)
	}
	ack := map[string]string{"stream": stream, "ackId": first.AckID}
	call(muxB, "ack", token, tenant.Id, ack, http.StatusNoContent)
	call(muxB, "ack", token, tenant.Id, ack, http.StatusNoContent)
	if err := app.Delete(own); err != nil {
		t.Fatal(err)
	}
	next := pull(muxB, stream, first.AckID)
	if len(next.Visible) != 0 || !slices.Equal(next.Removed, []string{own.Id}) {
		t.Fatalf("incorrect recovered removal: %+v", next)
	}

	// Model the mandatory external epoch rotation after an uncertain restore.
	// Old nodes must be fenced first; no requests use muxB after this point.
	rotated := bind(nodeB, "epoch-2")
	call(rotated, "pull", token, tenant.Id, ack, http.StatusConflict)
	call(rotated, "ack", token, tenant.Id, map[string]string{"stream": stream, "ackId": next.AckID}, http.StatusConflict)
	fresh := pull(rotated, open(rotated), "")
	if len(fresh.Visible) != 0 || len(fresh.Removed) != 0 {
		t.Fatalf("new epoch leaked old state: %+v", fresh)
	}
	if err := app.RemoveTenantMember(tenant.Id, user.Id); err != nil {
		t.Fatal(err)
	}
	call(rotated, "open", token, tenant.Id, map[string]string{}, http.StatusForbidden)
	call(rotated, "pull", token, tenant.Id, ack, http.StatusForbidden)
}
