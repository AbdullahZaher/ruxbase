package apis_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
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

func TestExperimentalSyncVisibilityV1TransactionalCohort(t *testing.T) {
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
	late := makeRecord(other.Id)
	fast := makeRecord(other.Id)
	rolledBack := makeRecord(other.Id)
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
	call(mux, "ack", token, tenant.Id, ackBody, http.StatusNoContent)
	lower, err := syncjournal.Snapshot(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	transfer := func(tx *dbx.Tx, id string) error {
		result, err := tx.NewQuery("UPDATE public.sync_v1_records SET tenant_id = {:tenant} WHERE id = {:id}").
			Bind(dbx.Params{"tenant": tenant.Id, "id": id}).WithContext(ctx).Execute()
		if err != nil {
			return err
		}
		if n, err := result.RowsAffected(); err != nil || n != 1 {
			return errors.New("fixture transfer did not update one row")
		}
		return nil
	}
	ready, release := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- db.TransactionalContext(ctx, nil, func(tx *dbx.Tx) error {
			if err := transfer(tx, late.Id); err != nil {
				return err
			}
			close(ready)
			select {
			case <-release:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})
	}()
	joined := false
	defer func() {
		cancel()
		if !joined {
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Error("late transaction did not finish")
			}
		}
	}()
	select {
	case <-ready:
	case err := <-done:
		joined = true
		t.Fatalf("late writer failed before barrier: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := db.TransactionalContext(ctx, nil, func(tx *dbx.Tx) error {
		return transfer(tx, fast.Id)
	}); err != nil {
		t.Fatal(err)
	}
	upper, err := syncjournal.Snapshot(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	first, err := syncjournal.ReadPage(ctx, db, col.Id, lower, upper, syncjournal.Position{}, 10)
	if err != nil || first.More || len(first.Changes) != 1 || first.Changes[0].RecordID != fast.Id || first.Changes[0].Operation != "update" {
		t.Fatalf("first capture window: %+v %v", first, err)
	}
	ack2, ids, removed := pull(ack)
	want := []string{own.Id, fast.Id}
	slices.Sort(want)
	if !slices.Equal(ids, want) || len(removed) != 0 {
		t.Fatalf("uncommitted or foreign row exposed: %v %v", ids, removed)
	}
	call(mux, "ack", token, tenant.Id, map[string]string{"stream": opened.Stream, "ackId": ack2}, http.StatusNoContent)
	close(release)
	select {
	case err := <-done:
		joined = true
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	rollback := errors.New("intentional cohort rollback")
	if err := db.TransactionalContext(ctx, nil, func(tx *dbx.Tx) error {
		if err := transfer(tx, rolledBack.Id); err != nil {
			return err
		}
		return rollback
	}); !errors.Is(err, rollback) {
		t.Fatalf("rollback not demonstrated: %v", err)
	}
	nextUpper, err := syncjournal.Snapshot(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	second, err := syncjournal.ReadPage(ctx, db, col.Id, upper, nextUpper, syncjournal.Position{}, 10)
	if err != nil || second.More || len(second.Changes) != 1 || second.Changes[0].RecordID != late.Id || second.Changes[0].Operation != "update" || second.Changes[0].Sequence >= first.Changes[0].Sequence {
		t.Fatalf("late commit omitted, or rollback captured: %+v %v", second, err)
	}
	ack3, ids, removed := pull(ack2)
	want = append(want, late.Id)
	slices.Sort(want)
	if !slices.Equal(ids, want) || len(removed) != 0 {
		t.Fatalf("late commit or rollback visibility mismatch: %v %v", ids, removed)
	}
	call(mux, "ack", token, tenant.Id, map[string]string{"stream": opened.Stream, "ackId": ack3}, http.StatusNoContent)

	// Explicit maintenance reattachment changes the capture generation.
	if err := db.TransactionalContext(ctx, nil, func(tx *dbx.Tx) error {
		if err := syncjournal.DetachCapture(ctx, tx, col.Id); err != nil {
			return err
		}
		return syncjournal.AttachCapture(ctx, tx, col.Name, col.Id)
	}); err != nil {
		t.Fatal(err)
	}
	call(mux, "pull", token, tenant.Id, map[string]string{"stream": opened.Stream, "ackId": ack3}, http.StatusConflict)
	call(mux, "ack", token, tenant.Id, map[string]string{"stream": opened.Stream, "ackId": ack3}, http.StatusConflict)
}
