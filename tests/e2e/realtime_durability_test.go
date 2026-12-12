package e2e_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
)

func TestRealtime_DurableReplayGapAcrossNodes(t *testing.T) {
	nodes, muxes := ephemeralNodes(t)
	a, b := nodes[0], nodes[1]
	open := ""
	col := core.NewBaseCollection("audit10_replay_gap")
	col.ListRule, col.ViewRule = &open, &open
	col.Fields.Add(&core.TextField{Name: "title"})
	if err := a.Save(col); err != nil {
		t.Fatal(err)
	}
	var durable int
	if err := a.DB().NewQuery("SELECT count(*) FROM pg_class WHERE oid IN ('public._realtime_events'::regclass, 'public._realtime_replay_gaps'::regclass, 'public._sync_delete_receipts'::regclass) AND relpersistence = 'p'").Row(&durable); err != nil || durable != 3 {
		t.Fatalf("durability migration missing: tables=%d err=%v", durable, err)
	}
	var cursor time.Time
	if err := a.DB().NewQuery("SELECT clock_timestamp()").Row(&cursor); err != nil {
		t.Fatal(err)
	}
	if _, err := a.DB().NewQuery("ALTER TABLE public._realtime_events ADD CONSTRAINT audit10_reject_replay CHECK (op <> 'create') NOT VALID").Execute(); err != nil {
		t.Fatal(err)
	}
	rec := core.NewRecord(col)
	rec.Set("title", "atomic capture recovery")
	if err := a.Save(rec); err == nil {
		t.Fatal("source mutation committed despite rejected atomic capture")
	}
	if _, err := b.FindRecordById(col.Id, rec.Id); err == nil {
		t.Fatal("failed capture left a committed source record")
	}
	if _, err := a.DB().NewQuery("ALTER TABLE public._realtime_events DROP CONSTRAINT audit10_reject_replay").Execute(); err != nil {
		t.Fatal(err)
	}
	if err := a.Save(rec); err != nil {
		t.Fatal(err)
	}
	// Durable gaps remain part of recovery for delivery/read failures and
	// historical pre-capture events. Establish that state explicitly here;
	// atomic journal-write failures now roll the source mutation back.
	if _, err := a.DB().NewQuery("INSERT INTO _realtime_replay_gaps(collection_id,gap_at) VALUES ({:c},clock_timestamp())").Bind(map[string]any{"c": col.Id}).Execute(); err != nil {
		t.Fatal(err)
	}
	if _, err := b.FindRecordById(col.Id, rec.Id); err != nil {
		t.Fatal("source mutation must remain committed", err)
	}
	var gaps int
	if err := b.DB().NewQuery("SELECT count(*) FROM public._realtime_replay_gaps WHERE collection_id = {:id}").Bind(map[string]any{"id": col.Id}).Row(&gaps); err != nil || gaps != 1 {
		t.Fatalf("expected one persisted replay gap, got %d: %v", gaps, err)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/realtime/sync?collection="+col.Id+"&since="+url.QueryEscape(cursor.UTC().Format(time.RFC3339Nano)), nil)
	rr := httptest.NewRecorder()
	muxes[1].ServeHTTP(rr, req)
	if rr.Code != http.StatusConflict {
		t.Fatalf("delta crossed known gap: %d %s", rr.Code, rr.Body.String())
	}
	// Expired delta requests are rejected independently of a known gap.
	expired := cursor.Add(-6 * time.Minute).UTC().Format(time.RFC3339Nano)
	rr = httptest.NewRecorder()
	muxes[1].ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/api/realtime/sync?collection="+col.Id+"&since="+url.QueryEscape(expired), nil))
	if rr.Code != http.StatusConflict || !strings.Contains(rr.Body.String(), "expired") {
		t.Fatalf("expired history accepted: %d %s", rr.Code, rr.Body.String())
	}
	// The cluster notification is asynchronous and remains deliberately
	// independent of replay persistence. A delayed live notification on
	// node B can race this assertion. Probe the same durable replay state
	// from an isolated non-cluster reader so live fanout cannot masquerade
	// as replay. The cross-node delta and durable gap checks above remain.
	replayNode, err := tests.NewTestAppWithConfig(core.BaseAppConfig{
		DatabaseURL: a.DatabaseURL(), EncryptionEnv: "pb_test_env",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer replayNode.Cleanup()
	router, err := apis.NewRouter(replayNode)
	if err != nil {
		t.Fatal(err)
	}
	replayMux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(replayMux)
	defer server.Close()
	lines := readSSEReplayAfterSubscribe(t, server.URL, fmt.Sprintf("%d_gapcursor0", cursor.UnixMilli()), "", "", []string{col.Id + "/*"})
	joined := strings.Join(lines, "\n")
	if !strings.Contains(joined, "PB_RESYNC_REQUIRED") || !strings.Contains(joined, "replay_unavailable") || strings.Contains(joined, rec.Id) {
		t.Fatalf("replay crossed known gap: %s", joined)
	}
	rr = httptest.NewRecorder()
	muxes[1].ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/api/realtime/sync?collection="+col.Id, nil))
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), rec.Id) {
		t.Fatalf("full baseline did not recover committed row: %d %s", rr.Code, rr.Body.String())
	}
}

func TestRealtime_ExactCursorRecoveryAfterHTTPNodeInterruption(t *testing.T) {
	nodes, muxes := ephemeralNodes(t)
	a, b := nodes[0], nodes[1]
	alpha, err := a.CreateTenant("Recovery Alpha", "recovery-alpha")
	if err != nil {
		t.Fatal(err)
	}
	beta, err := a.CreateTenant("Recovery Beta", "recovery-beta")
	if err != nil {
		t.Fatal(err)
	}
	user := ephemeralUser(t, a, "recovery-alpha@example.test", alpha.Id)
	token, err := a.GenerateTenantAuthToken(user, alpha.Id, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	rule := "@request.auth.id != ''"
	col := core.NewBaseCollection("exact_recovery_items")
	col.ListRule, col.ViewRule = &rule, &rule
	col.Fields.Add(&core.TextField{Name: core.TenantIdField}, &core.TextField{Name: "title"})
	if err := a.Save(col); err != nil {
		t.Fatal(err)
	}
	before := time.Now().Add(-time.Second)
	seed := core.NewRecord(col)
	seed.Set(core.TenantIdField, alpha.Id)
	seed.Set("title", "before interruption")
	if err := a.Save(seed); err != nil {
		t.Fatal(err)
	}
	aHTTP := httptest.NewServer(muxes[0])
	t.Cleanup(aHTTP.Close)
	topics := []string{col.Id + "/*"}
	frames := readSSEReplayAfterSubscribe(t, aHTTP.URL, fmt.Sprintf("%d_legacyanchor", before.UnixMilli()), token, alpha.Id, topics)
	var cursor string
	for i, line := range frames {
		if strings.Contains(line, `"id":"`+seed.Id+`"`) && i >= 2 {
			cursor = strings.TrimPrefix(frames[i-2], "id:")
		}
	}
	if !strings.Contains(cursor, "_j.") {
		t.Fatalf("the first node did not deliver an exact journal cursor: %v", frames)
	}
	aHTTP.Close()

	bCol, err := b.FindCollectionByNameOrId(col.Id)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.ReloadCachedCollections(); err != nil {
		t.Fatal(err)
	}
	newItem := func(tenant, title string) *core.Record {
		t.Helper()
		rec := core.NewRecord(bCol)
		rec.Set(core.TenantIdField, tenant)
		rec.Set("title", title)
		if err := b.Save(rec); err != nil {
			t.Fatal(err)
		}
		return rec
	}
	visible := newItem(alpha.Id, "during interruption")
	foreign := newItem(beta.Id, "not visible to alpha")
	bHTTP := httptest.NewServer(muxes[1])
	t.Cleanup(bHTTP.Close)
	frames = readSSEReplayAfterSubscribe(t, bHTTP.URL, cursor, token, alpha.Id, topics)
	stream := strings.Join(frames, "\n")
	if strings.Count(stream, `"id":"`+visible.Id+`"`) != 1 || !strings.Contains(stream, `"title":"during interruption"`) ||
		strings.Contains(stream, seed.Id) || strings.Contains(stream, foreign.Id) || strings.Contains(stream, "PB_RESYNC_REQUIRED") {
		t.Fatalf("cross-node replay must return the authorized offline record exactly once: %s", stream)
	}
}

func TestRealtime_ScopedDeleteReceiptAcrossNodes(t *testing.T) {
	nodes, muxes := ephemeralNodes(t)
	a, b := nodes[0], nodes[1]
	alpha, err := a.CreateTenant("Receipt Alpha", "receipt-alpha")
	if err != nil {
		t.Fatal(err)
	}
	beta, err := a.CreateTenant("Receipt Beta", "receipt-beta")
	if err != nil {
		t.Fatal(err)
	}
	u := ephemeralUser(t, a, "receipt-alpha@example.test", alpha.Id)
	v := ephemeralUser(t, a, "receipt-beta@example.test", beta.Id)
	rule := "@request.auth.id != ''"
	col := core.NewBaseCollection("audit10_delete_receipt")
	col.DeleteRule = &rule
	col.Fields.Add(&core.TextField{Name: core.TenantIdField}, &core.TextField{Name: "title"})
	if err := a.Save(col); err != nil {
		t.Fatal(err)
	}
	rec := core.NewRecord(col)
	rec.Set(core.TenantIdField, alpha.Id)
	rec.Set("title", "original")
	if err := a.Save(rec); err != nil {
		t.Fatal(err)
	}
	id := rec.Id
	post := func(mux http.Handler, tenant string, user *core.Record, id, key string, applied bool) {
		t.Helper()
		res := ephemeralPost(t, mux, "/api/realtime/sync", tenant, user, map[string]any{
			"collection": col.Id,
			"mutations":  []map[string]any{{"action": "delete", "id": id, "mutationId": key}},
		}, http.StatusOK)
		var payload struct {
			Applied   []map[string]any
			Conflicts []map[string]any
		}
		if err := json.Unmarshal(res.Body.Bytes(), &payload); err != nil {
			t.Fatal(err)
		}
		if applied {
			if len(payload.Applied) != 1 || len(payload.Conflicts) != 0 || payload.Applied[0]["id"] != id {
				t.Fatalf("expected applied: %s", res.Body.String())
			}
		} else if len(payload.Applied) != 0 || len(payload.Conflicts) != 1 {
			t.Fatalf("expected generic conflict: %s", res.Body.String())
		}
	}
	const key = "receipt-original-001"
	post(muxes[0], alpha.Id, u, id, key, true)
	post(muxes[1], alpha.Id, u, id, key, true)
	post(muxes[1], beta.Id, v, id, key, false)
	post(muxes[1], alpha.Id, u, id, "receipt-unknown-001", false)
	recreated := core.NewRecord(col)
	recreated.Set("id", id)
	recreated.Set(core.TenantIdField, alpha.Id)
	recreated.Set("title", "new incarnation")
	if err := a.Save(recreated); err != nil {
		t.Fatal(err)
	}
	post(muxes[1], alpha.Id, u, id, key, true)
	if _, err := b.FindRecordById(col.Id, id); err != nil {
		t.Fatal("receipt retry deleted a recreated record", err)
	}
	post(muxes[1], alpha.Id, u, "unknown00000001", key, false)
	if err := a.RemoveTenantMember(alpha.Id, u.Id); err != nil {
		t.Fatal(err)
	}
	ephemeralPost(t, muxes[1], "/api/realtime/sync", alpha.Id, u, map[string]any{
		"collection": col.Id,
		"mutations":  []map[string]any{{"action": "delete", "id": id, "mutationId": key}},
	}, http.StatusForbidden)
	if _, err := a.AddTenantMember(alpha.Id, u.Id, core.RoleMember); err != nil {
		t.Fatal(err)
	}
	rotated, err := a.FindRecordById("users", u.Id)
	if err != nil {
		t.Fatal(err)
	}
	rotated.RefreshTokenKey()
	if err := a.Save(rotated); err != nil {
		t.Fatal(err)
	}
	post(muxes[1], alpha.Id, rotated, id, key, false)

	// A failed receipt INSERT must roll back the corresponding delete.
	if _, err := a.DB().NewQuery("ALTER TABLE public._sync_delete_receipts ADD CONSTRAINT audit10_reject_receipt CHECK (false) NOT VALID").Execute(); err != nil {
		t.Fatal(err)
	}
	post(muxes[0], alpha.Id, rotated, id, "receipt-rollback-001", false)
	if _, err := b.FindRecordById(col.Id, id); err != nil {
		t.Fatal("receipt failure did not roll back deletion", err)
	}
}

func TestRealtime_ConcurrentDeleteReceiptAcrossNodes(t *testing.T) {
	nodes, muxes := ephemeralNodes(t)
	a, b := nodes[0], nodes[1]
	tenant, err := a.CreateTenant("Concurrent Receipt", "concurrent-receipt")
	if err != nil {
		t.Fatal(err)
	}
	user := ephemeralUser(t, a, "concurrent-receipt@example.test", tenant.Id)
	rule := "@request.auth.id != ''"
	col := core.NewBaseCollection("audit10_concurrent_receipt")
	col.DeleteRule = &rule
	col.Fields.Add(&core.TextField{Name: core.TenantIdField}, &core.TextField{Name: "title"})
	if err := a.Save(col); err != nil {
		t.Fatal(err)
	}
	record := core.NewRecord(col)
	record.Set(core.TenantIdField, tenant.Id)
	record.Set("title", "concurrent delete")
	if err := a.Save(record); err != nil {
		t.Fatal(err)
	}
	id := record.Id
	token, err := user.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(map[string]any{
		"collection": col.Id,
		"mutations":  []map[string]any{{"action": "delete", "id": id, "mutationId": "receipt-concurrent-001"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	results := make(chan *httptest.ResponseRecorder, 2)
	// Each node has an independent HTTP router and DB pool.
	for _, mux := range muxes {
		go func(mux http.Handler) {
			req := httptest.NewRequest(http.MethodPost, "/api/realtime/sync", bytes.NewReader(raw))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", token)
			req.Header.Set("X-Tenant-Id", tenant.Id)
			rr := httptest.NewRecorder()
			<-start
			mux.ServeHTTP(rr, req)
			results <- rr
		}(mux)
	}
	close(start)
	for range 2 {
		select {
		case rr := <-results:
			var response struct {
				Applied   []map[string]any
				Conflicts []map[string]any
			}
			if rr.Code != http.StatusOK || json.Unmarshal(rr.Body.Bytes(), &response) != nil ||
				len(response.Applied) != 1 || len(response.Conflicts) != 0 || response.Applied[0]["id"] != id {
				t.Errorf("concurrent receipt retry did not acknowledge original operation: %d %s", rr.Code, rr.Body.String())
			}
		case <-time.After(20 * time.Second):
			t.Fatal("concurrent delete receipt request timed out")
		}
	}
	var receipts int
	if err := b.DB().NewQuery("SELECT count(*) FROM public._sync_delete_receipts").Row(&receipts); err != nil || receipts != 1 {
		t.Fatalf("expected exactly one committed receipt, got %d: %v", receipts, err)
	}
	var remaining int
	if err := b.DB().NewQuery("SELECT count(*) FROM public.audit10_concurrent_receipt WHERE id = {:id}").Bind(map[string]any{"id": id}).Row(&remaining); err != nil || remaining != 0 {
		t.Fatalf("expected exactly one source deletion, remaining=%d: %v", remaining, err)
	}
}
