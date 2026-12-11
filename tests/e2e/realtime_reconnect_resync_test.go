package e2e_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
	"github.com/AbdullahZaher/ruxbase/tools/subscriptions"
)

func TestRealtime_ReconnectWithValidCursorReplaysEvents(t *testing.T) {
	testDB, err := tests.NewFixturesTestDatabase()
	if err != nil {
		t.Fatal(err)
	}
	defer tests.DropTestDatabase(testDB.Name)

	app, err := tests.NewTestAppWithConfig(core.BaseAppConfig{
		DatabaseURL: testDB.URL,
		ClusterMode: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()

	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}

	<-app.Cluster().Ready()

	// 1. Create a public collection
	rule := ""
	col := core.NewBaseCollection("reconnect_posts")
	col.ListRule = &rule
	col.ViewRule = &rule
	col.Fields.Add(&core.TextField{Name: "title"})
	if err := app.Save(col); err != nil {
		t.Fatal(err)
	}

	// 2. Insert baseline event and capture its timestamp cursor
	cursorTime := time.Now().Add(-5 * time.Second)
	cursorId := fmt.Sprintf("%d_baseline000", cursorTime.UnixMilli())

	// 3. Create 2 records while client is offline
	rec1 := core.NewRecord(col)
	rec1.Set("title", "Post Replay 1")
	if err := app.Save(rec1); err != nil {
		t.Fatal(err)
	}

	rec2 := core.NewRecord(col)
	rec2.Set("title", "Post Replay 2")
	if err := app.Save(rec2); err != nil {
		t.Fatal(err)
	}

	// 4. Reconnect with Last-Event-ID cursor via live SSE + POST /api/realtime subscribe
	srv := httptest.NewServer(mux)
	defer srv.Close()

	events := readSSEReplayAfterSubscribe(t, srv.URL, cursorId, "", "", []string{col.Name + "/*"})

	// 5. Verify PB_CONNECT and replayed events
	joined := strings.Join(events, "\n")
	if !strings.Contains(joined, "event:PB_CONNECT") {
		t.Fatalf("Expected PB_CONNECT in response, got: %s", joined)
	}
	if !strings.Contains(joined, rec1.Id) {
		t.Fatalf("Expected replayed rec1 %s in response, got: %s", rec1.Id, joined)
	}
	if !strings.Contains(joined, rec2.Id) {
		t.Fatalf("Expected replayed rec2 %s in response, got: %s", rec2.Id, joined)
	}
}

func readSSEReplayAfterSubscribe(
	t *testing.T,
	baseURL string,
	lastEventID string,
	authToken string,
	tenantID string,
	subs []string,
) []string {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/api/realtime", nil)
	if err != nil {
		t.Fatal(err)
	}
	if lastEventID != "" {
		req.Header.Set("Last-Event-ID", lastEventID)
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	var lines []string
	scanner := bufio.NewScanner(resp.Body)
	subscribed := false
	var curEvent string

	for scanner.Scan() {
		line := scanner.Text()
		lines = append(lines, line)
		if strings.HasPrefix(line, "event:") {
			curEvent = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
			continue
		}
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if curEvent == "PB_CONNECT" && !subscribed {
			var d struct {
				ClientId string `json:"clientId"`
			}
			if err := json.Unmarshal([]byte(payload), &d); err != nil || d.ClientId == "" {
				t.Fatalf("invalid PB_CONNECT payload: %s", payload)
			}
			if len(subs) > 0 {
				body, _ := json.Marshal(map[string]any{
					"clientId":      d.ClientId,
					"subscriptions": subs,
				})
				subReq, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/api/realtime", bytes.NewReader(body))
				if err != nil {
					t.Fatal(err)
				}
				subReq.Header.Set("Content-Type", "application/json")
				if authToken != "" {
					subReq.Header.Set("Authorization", authToken)
				}
				if tenantID != "" {
					subReq.Header.Set("X-Tenant-Id", tenantID)
				}
				subResp, err := http.DefaultClient.Do(subReq)
				if err != nil {
					t.Fatal(err)
				}
				_ = subResp.Body.Close()
				if subResp.StatusCode != http.StatusNoContent {
					t.Fatalf("POST /api/realtime status=%d", subResp.StatusCode)
				}
			}
			subscribed = true
			// Give the SSE stream a short window to flush replayed events, then close.
			go func() {
				time.Sleep(250 * time.Millisecond)
				cancel()
			}()
		}
	}

	return lines
}

func TestRealtime_ReconnectDoesNotReplayBeforeSubscribeOrWithoutAuth(t *testing.T) {
	testDB, err := tests.NewFixturesTestDatabase()
	if err != nil {
		t.Fatal(err)
	}
	defer tests.DropTestDatabase(testDB.Name)

	app, err := tests.NewTestAppWithConfig(core.BaseAppConfig{
		DatabaseURL: testDB.URL,
		ClusterMode: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()

	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}
	<-app.Cluster().Ready()

	authRule := "@request.auth.id != ''"
	col := core.NewBaseCollection("private_notes")
	col.ListRule = &authRule
	col.ViewRule = &authRule
	col.Fields.Add(&core.TextField{Name: "secret"})
	if err := app.Save(col); err != nil {
		t.Fatal(err)
	}

	cursorId := fmt.Sprintf("%d_baseline000", time.Now().Add(-5*time.Second).UnixMilli())

	rec := core.NewRecord(col)
	rec.Set("secret", "TOP_SECRET_VALUE")
	if err := app.Save(rec); err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(mux)
	defer srv.Close()

	// 1. Connecting with Last-Event-ID WITHOUT subscribing must NEVER leak private records.
	preSubLines := readSSEReplayAfterSubscribe(t, srv.URL, cursorId, "", "", nil)
	if strings.Contains(strings.Join(preSubLines, "\n"), "TOP_SECRET_VALUE") || strings.Contains(strings.Join(preSubLines, "\n"), rec.Id) {
		t.Fatalf("SECURITY LEAK: unsubscribed SSE client received private record on connect: %v", preSubLines)
	}

	// 2. Subscribing as guest (no auth token) must NEVER receive private records.
	guestSubLines := readSSEReplayAfterSubscribe(t, srv.URL, cursorId, "", "", []string{"private_notes/*"})
	if strings.Contains(strings.Join(guestSubLines, "\n"), "TOP_SECRET_VALUE") || strings.Contains(strings.Join(guestSubLines, "\n"), rec.Id) {
		t.Fatalf("SECURITY LEAK: unauthenticated SSE subscriber received private record: %v", guestSubLines)
	}
}

func TestRealtime_ReconnectTenantIsolationAndSubscriptionScope(t *testing.T) {
	testDB, err := tests.NewFixturesTestDatabase()
	if err != nil {
		t.Fatal(err)
	}
	defer tests.DropTestDatabase(testDB.Name)

	app, err := tests.NewTestAppWithConfig(core.BaseAppConfig{
		DatabaseURL: testDB.URL,
		ClusterMode: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()

	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}
	<-app.Cluster().Ready()

	usersCol, err := app.FindCollectionByNameOrId("users")
	if err != nil {
		t.Fatal(err)
	}
	userA := core.NewRecord(usersCol)
	userA.SetEmail("rt-a@example.com")
	userA.SetPassword("Password123!")
	if err := app.Save(userA); err != nil {
		t.Fatal(err)
	}
	tokenA, err := userA.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}

	userB := core.NewRecord(usersCol)
	userB.SetEmail("rt-b@example.com")
	userB.SetPassword("Password123!")
	if err := app.Save(userB); err != nil {
		t.Fatal(err)
	}

	tenantARec, err := app.CreateTenant("Realtime Tenant A", "rt-tenant-a")
	if err != nil {
		t.Fatal(err)
	}
	tenantBRec, err := app.CreateTenant("Realtime Tenant B", "rt-tenant-b")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.AddTenantMember(tenantARec.Id, userA.Id, core.RoleMember); err != nil {
		t.Fatal(err)
	}
	if _, err := app.AddTenantMember(tenantBRec.Id, userB.Id, core.RoleMember); err != nil {
		t.Fatal(err)
	}
	tenantA := tenantARec.Id
	tenantB := tenantBRec.Id

	authRule := "@request.auth.id != ''"
	itemsCol := core.NewBaseCollection("tenant_items")
	itemsCol.ListRule = &authRule
	itemsCol.ViewRule = &authRule
	itemsCol.Fields.Add(
		&core.TextField{Name: core.TenantIdField},
		&core.TextField{Name: "label"},
	)
	if err := app.Save(itemsCol); err != nil {
		t.Fatal(err)
	}

	otherCol := core.NewBaseCollection("unsubscribed_items")
	otherCol.ListRule = &authRule
	otherCol.ViewRule = &authRule
	otherCol.Fields.Add(&core.TextField{Name: "label"})
	if err := app.Save(otherCol); err != nil {
		t.Fatal(err)
	}

	cursorId := fmt.Sprintf("%d_baseline000", time.Now().Add(-5*time.Second).UnixMilli())

	recA := core.NewRecord(itemsCol)
	recA.Set(core.TenantIdField, tenantA)
	recA.Set("label", "ALLOWED_TENANT_A")
	if err := app.Save(recA); err != nil {
		t.Fatal(err)
	}

	recB := core.NewRecord(itemsCol)
	recB.Set(core.TenantIdField, tenantB)
	recB.Set("label", "FORBIDDEN_TENANT_B")
	if err := app.Save(recB); err != nil {
		t.Fatal(err)
	}

	recOther := core.NewRecord(otherCol)
	recOther.Set("label", "UNSUBSCRIBED_COLLECTION_ITEM")
	if err := app.Save(recOther); err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(mux)
	defer srv.Close()

	lines := readSSEReplayAfterSubscribe(t, srv.URL, cursorId, tokenA, tenantA, []string{"tenant_items/*"})
	joined := strings.Join(lines, "\n")

	if !strings.Contains(joined, "ALLOWED_TENANT_A") {
		t.Fatalf("Expected tenantA record in replay, got: %s", joined)
	}
	if strings.Contains(joined, "FORBIDDEN_TENANT_B") || strings.Contains(joined, recB.Id) {
		t.Fatalf("SECURITY LEAK: tenantA received tenantB record during replay: %s", joined)
	}
	if strings.Contains(joined, "UNSUBSCRIBED_COLLECTION_ITEM") || strings.Contains(joined, recOther.Id) {
		t.Fatalf("SECURITY LEAK: client received unsubscribed collection event during replay: %s", joined)
	}
}

func TestRealtime_ReconnectDeleteWithoutSnapshotEmitsResyncRequired(t *testing.T) {
	testDB, err := tests.NewFixturesTestDatabase()
	if err != nil {
		t.Fatal(err)
	}
	defer tests.DropTestDatabase(testDB.Name)

	app, err := tests.NewTestAppWithConfig(core.BaseAppConfig{
		DatabaseURL: testDB.URL,
		ClusterMode: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()

	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}
	<-app.Cluster().Ready()

	rule := ""
	col := core.NewBaseCollection("delete_replay_items")
	col.ListRule = &rule
	col.ViewRule = &rule
	col.Fields.Add(&core.TextField{Name: "title"})
	if err := app.Save(col); err != nil {
		t.Fatal(err)
	}

	cursorId := fmt.Sprintf("%d_baseline000", time.Now().Add(-5*time.Second).UnixMilli())

	_, err = app.DB().NewQuery(`
		INSERT INTO {{_realtime_events}} ([[id]], [[source]], [[op]], [[collection_id]], [[record_id]], [[snapshot]])
		VALUES ('del_no_snap_1', 'hooks', 'delete', {:colId}, 'missing_rec_1', NULL)
	`).Bind(map[string]any{"colId": col.Id}).Execute()
	if err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(mux)
	defer srv.Close()

	lines := readSSEReplayAfterSubscribe(t, srv.URL, cursorId, "", "", []string{col.Name + "/*"})
	joined := strings.Join(lines, "\n")

	if !strings.Contains(joined, "event:PB_RESYNC_REQUIRED") || !strings.Contains(joined, "replay_unverifiable") {
		t.Fatalf("Expected PB_RESYNC_REQUIRED (replay_unverifiable) when delete snapshot is missing, got: %s", joined)
	}
	if strings.Contains(joined, "missing_rec_1") {
		t.Fatalf("Expected no deleted record payload when snapshot is missing, got: %s", joined)
	}
}

func TestRealtime_ReconnectSpoofedTenantHeaderRejectedAndFutureCursorResyncs(t *testing.T) {
	testDB, err := tests.NewFixturesTestDatabase()
	if err != nil {
		t.Fatal(err)
	}
	defer tests.DropTestDatabase(testDB.Name)

	app, err := tests.NewTestAppWithConfig(core.BaseAppConfig{
		DatabaseURL: testDB.URL,
		ClusterMode: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()

	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}
	<-app.Cluster().Ready()

	usersCol, err := app.FindCollectionByNameOrId("users")
	if err != nil {
		t.Fatal(err)
	}
	userA := core.NewRecord(usersCol)
	userA.SetEmail("spoof-a@example.com")
	userA.SetPassword("Password123!")
	if err := app.Save(userA); err != nil {
		t.Fatal(err)
	}
	tokenA, err := userA.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}

	authRule := "@request.auth.id != ''"
	itemsCol := core.NewBaseCollection("spoof_tenant_items")
	itemsCol.ListRule = &authRule
	itemsCol.ViewRule = &authRule
	itemsCol.Fields.Add(
		&core.TextField{Name: core.TenantIdField},
		&core.TextField{Name: "label"},
	)
	if err := app.Save(itemsCol); err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(mux)
	defer srv.Close()

	// 1. Spoofing X-Tenant-Id: tenant_b as userA must fail with 403 Forbidden.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/api/realtime", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	scanner := bufio.NewScanner(resp.Body)
	var curEvent string
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "event:") {
			curEvent = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
			continue
		}
		if strings.HasPrefix(line, "data:") && curEvent == "PB_CONNECT" {
			var d struct {
				ClientId string `json:"clientId"`
			}
			_ = json.Unmarshal([]byte(strings.TrimSpace(strings.TrimPrefix(line, "data:"))), &d)
			body, _ := json.Marshal(map[string]any{
				"clientId":      d.ClientId,
				"subscriptions": []string{"spoof_tenant_items/*"},
			})
			subReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/api/realtime", bytes.NewReader(body))
			subReq.Header.Set("Content-Type", "application/json")
			subReq.Header.Set("Authorization", tokenA)
			subReq.Header.Set("X-Tenant-Id", "tenant_b")
			subResp, err := http.DefaultClient.Do(subReq)
			if err != nil {
				t.Fatal(err)
			}
			_ = subResp.Body.Close()
			if subResp.StatusCode != http.StatusForbidden {
				t.Fatalf("Expected 403 Forbidden for spoofed X-Tenant-Id, got %d", subResp.StatusCode)
			}
			cancel()
			break
		}
	}

	// 2. Future cursor must emit PB_RESYNC_REQUIRED (invalid_cursor).
	futureCursor := fmt.Sprintf("%d_future000", time.Now().Add(10*time.Minute).UnixMilli())
	futureLines := readSSEReplayAfterSubscribe(t, srv.URL, futureCursor, "", "", nil)
	joined := strings.Join(futureLines, "\n")
	if !strings.Contains(joined, "event:PB_RESYNC_REQUIRED") || !strings.Contains(joined, "invalid_cursor") {
		t.Fatalf("Expected PB_RESYNC_REQUIRED (invalid_cursor) for future cursor, got: %s", joined)
	}
}

func TestRealtime_ReconnectWithExpiredCursorEmitsResyncRequired(t *testing.T) {
	testDB, err := tests.NewFixturesTestDatabase()
	if err != nil {
		t.Fatal(err)
	}
	defer tests.DropTestDatabase(testDB.Name)

	app, err := tests.NewTestAppWithConfig(core.BaseAppConfig{
		DatabaseURL: testDB.URL,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()

	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}

	// Cursor older than 5 minutes (e.g. 10 minutes ago)
	expiredTime := time.Now().Add(-10 * time.Minute)
	expiredCursor := fmt.Sprintf("%d_oldcursor000", expiredTime.UnixMilli())

	req := httptest.NewRequest(http.MethodGet, "/api/realtime?lastEventId="+expiredCursor, nil)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req = req.WithContext(ctx)

	rec := httptest.NewRecorder()

	done := make(chan struct{})
	go func() {
		defer close(done)
		mux.ServeHTTP(rec, req)
	}()

	time.Sleep(200 * time.Millisecond)
	cancel()
	<-done

	body := rec.Body.String()

	if !strings.Contains(body, "event:PB_CONNECT") {
		t.Fatalf("Expected PB_CONNECT in response, got: %s", body)
	}
	if !strings.Contains(body, "event:PB_RESYNC_REQUIRED") {
		t.Fatalf("Expected PB_RESYNC_REQUIRED in response for expired cursor, got: %s", body)
	}
	if !strings.Contains(body, "cursor_expired") {
		t.Fatalf("Expected cursor_expired in data payload, got: %s", body)
	}
}

func TestRealtime_BackpressureDisconnectsSlowConsumer(t *testing.T) {
	t.Parallel()

	// 1. Create a client with bounded buffer (256 messages)
	client := subscriptions.NewDefaultClient()

	if client.IsDiscarded() {
		t.Fatal("Newly created client should not be discarded")
	}

	// 2. Fill the buffer to capacity (256 messages) without reading
	for i := 0; i < subscriptions.DefaultChannelBufferSize; i++ {
		client.Send(subscriptions.Message{
			Name: "test/fill",
			Data: []byte(`{"i":` + fmt.Sprint(i) + `}`),
		})
	}

	if client.IsDiscarded() {
		t.Fatal("Client should not be discarded while filling up to capacity")
	}

	// 3. Send one more message exceeding the capacity (backpressure threshold)
	client.Send(subscriptions.Message{
		Name: "test/overflow",
		Data: []byte(`{"overflow":true}`),
	})

	// 4. Verify client was discarded by backpressure protection
	if !client.IsDiscarded() {
		t.Fatal("Expected slow client to be discarded when message channel overflows buffer capacity")
	}

	// Further sends to discarded client must be safe no-ops
	client.Send(subscriptions.Message{Name: "test/after_discard"})
}

func TestRealtime_MonotonicEventIdAssigned(t *testing.T) {
	testDB, err := tests.NewFixturesTestDatabase()
	if err != nil {
		t.Fatal(err)
	}
	defer tests.DropTestDatabase(testDB.Name)

	app, err := tests.NewTestAppWithConfig(core.BaseAppConfig{
		DatabaseURL: testDB.URL,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()

	if _, err := apis.NewRouter(app); err != nil {
		t.Fatal(err)
	}

	// Create test collection
	rule := ""
	col := core.NewBaseCollection("monotonic_posts")
	col.ListRule = &rule
	col.ViewRule = &rule
	col.Fields.Add(&core.TextField{Name: "name"})
	if err := app.Save(col); err != nil {
		t.Fatal(err)
	}

	// Subscribe client
	client := subscriptions.NewDefaultClient()
	client.Subscribe("monotonic_posts/*")
	app.SubscriptionsBroker().Register(client)

	rec := core.NewRecord(col)
	rec.Set("name", "Test Item")
	if err := app.Save(rec); err != nil {
		t.Fatal(err)
	}

	select {
	case msg := <-client.Channel():
		if msg.Id == "" {
			t.Fatal("Expected non-empty Id on real-time event Message")
		}
		parts := strings.Split(msg.Id, "_")
		if len(parts) < 2 {
			t.Fatalf("Expected timestamp_entropy format for event Id, got: %s", msg.Id)
		}

		// Verify WriteSSE formats the id line correctly
		var buf strings.Builder
		if err := msg.WriteSSE(&buf, client.Id()); err != nil {
			t.Fatal(err)
		}
		out := buf.String()
		scanner := bufio.NewScanner(strings.NewReader(out))
		var idLine string
		for scanner.Scan() {
			if strings.HasPrefix(scanner.Text(), "id:") {
				idLine = scanner.Text()
				break
			}
		}
		if idLine != "id:"+msg.Id {
			t.Fatalf("Expected WriteSSE to output id:%s, got: %s", msg.Id, idLine)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Timeout waiting for message on client channel")
	}
}

func TestRealtime_ReconnectDeleteWithSnapshotAuthorization(t *testing.T) {
	testDB, err := tests.NewFixturesTestDatabase()
	if err != nil {
		t.Fatal(err)
	}
	defer tests.DropTestDatabase(testDB.Name)

	app, err := tests.NewTestAppWithConfig(core.BaseAppConfig{
		DatabaseURL: testDB.URL,
		ClusterMode: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()

	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}
	<-app.Cluster().Ready()

	usersCol, err := app.FindCollectionByNameOrId("users")
	if err != nil {
		t.Fatal(err)
	}
	userA := core.NewRecord(usersCol)
	userA.SetEmail("del-a@example.com")
	userA.SetPassword("Password123!")
	if err := app.Save(userA); err != nil {
		t.Fatal(err)
	}
	tokenA, err := userA.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}
	tenantA, err := app.CreateTenant("Del Tenant A", "del-tenant-a")
	if err != nil {
		t.Fatal(err)
	}
	tenantB, err := app.CreateTenant("Del Tenant B", "del-tenant-b")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.AddTenantMember(tenantA.Id, userA.Id, core.RoleMember); err != nil {
		t.Fatal(err)
	}

	authRule := "@request.auth.id != ''"
	col := core.NewBaseCollection("del_snap_items")
	col.ListRule = &authRule
	col.ViewRule = &authRule
	col.Fields.Add(
		&core.TextField{Name: core.TenantIdField},
		&core.TextField{Name: "label"},
	)
	if err := app.Save(col); err != nil {
		t.Fatal(err)
	}

	recA := core.NewRecord(col)
	recA.Set(core.TenantIdField, tenantA.Id)
	recA.Set("label", "DEL_ALLOWED_A")
	if err := app.Save(recA); err != nil {
		t.Fatal(err)
	}
	recB := core.NewRecord(col)
	recB.Set(core.TenantIdField, tenantB.Id)
	recB.Set("label", "DEL_FORBIDDEN_B")
	if err := app.Save(recB); err != nil {
		t.Fatal(err)
	}

	// Isolate deletion authorization from the missing-create recovery path.
	// The cursor names a real authorized anchor created after both records,
	// so their historical creates are outside the replay window.
	anchor := core.NewRecord(col)
	anchor.Set(core.TenantIdField, tenantA.Id)
	anchor.Set("label", "DELETE_REPLAY_ANCHOR")
	if err := app.Save(anchor); err != nil {
		t.Fatal(err)
	}
	var journalID string
	var created time.Time
	if err := app.DB().NewQuery(`
		SELECT id, created FROM public._realtime_events
		WHERE collection_id = {:collection} AND record_id = {:record}
		  AND op = 'create' AND source = 'hooks'
	`).Bind(map[string]any{"collection": col.Id, "record": anchor.Id}).Row(&journalID, &created); err != nil {
		t.Fatal(err)
	}
	cursorId := fmt.Sprintf("%d_j.%s", created.UnixMilli(), journalID)

	if err := app.Delete(recA); err != nil {
		t.Fatal(err)
	}
	if err := app.Delete(recB); err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(mux)
	defer srv.Close()

	lines := readSSEReplayAfterSubscribe(t, srv.URL, cursorId, tokenA, tenantA.Id, []string{col.Name + "/*"})
	joined := strings.Join(lines, "\n")

	if !strings.Contains(joined, `"action":"delete"`) || !strings.Contains(joined, recA.Id) {
		t.Fatalf("Expected authorized delete replay for recA %s, got: %s", recA.Id, joined)
	}
	if strings.Contains(joined, recB.Id) || strings.Contains(joined, "DEL_FORBIDDEN_B") {
		t.Fatalf("SECURITY LEAK: tenantA received tenantB deleted snapshot: %s", joined)
	}
}

func TestRealtime_ReconnectReplayWindowBoundaries(t *testing.T) {
	testDB, err := tests.NewFixturesTestDatabase()
	if err != nil {
		t.Fatal(err)
	}
	defer tests.DropTestDatabase(testDB.Name)

	app, err := tests.NewTestAppWithConfig(core.BaseAppConfig{
		DatabaseURL: testDB.URL,
		ClusterMode: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()

	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}
	<-app.Cluster().Ready()

	rule := ""
	col := core.NewBaseCollection("boundary_items")
	col.ListRule = &rule
	col.ViewRule = &rule
	col.Fields.Add(&core.TextField{Name: "seq"})
	if err := app.Save(col); err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(mux)
	defer srv.Close()

	for _, count := range []int{99, 100, 101} {
		if _, err := app.DB().NewQuery("DELETE FROM {{_realtime_events}}").Execute(); err != nil {
			t.Fatal(err)
		}
		cursorId := fmt.Sprintf("%d_bnd%d", time.Now().Add(-5*time.Second).UnixMilli(), count)
		for i := range count {
			rec := core.NewRecord(col)
			rec.Set("seq", fmt.Sprintf("item_%03d", i))
			if err := app.Save(rec); err != nil {
				t.Fatal(err)
			}
		}

		lines := readSSEReplayAfterSubscribe(t, srv.URL, cursorId, "", "", []string{col.Name + "/*"})
		joined := strings.Join(lines, "\n")

		if count <= 100 {
			if strings.Contains(joined, "PB_RESYNC_REQUIRED") {
				t.Fatalf("count=%d: unexpected PB_RESYNC_REQUIRED: %s", count, joined)
			}
			gotEvents := strings.Count(joined, "event:"+col.Name+"/*")
			if gotEvents != count {
				t.Fatalf("count=%d: expected %d replayed events, got %d", count, count, gotEvents)
			}
		} else {
			if !strings.Contains(joined, "event:PB_RESYNC_REQUIRED") || !strings.Contains(joined, "replay_window_exceeded") {
				t.Fatalf("count=%d: expected PB_RESYNC_REQUIRED (replay_window_exceeded), got: %s", count, joined)
			}
			if strings.Contains(joined, "event:"+col.Name+"/*") {
				t.Fatalf("count=%d: expected no partial record replay when window exceeded", count)
			}
		}
	}
}

func TestRealtime_ReconnectEqualTimestampOrdering(t *testing.T) {
	testDB, err := tests.NewFixturesTestDatabase()
	if err != nil {
		t.Fatal(err)
	}
	defer tests.DropTestDatabase(testDB.Name)

	app, err := tests.NewTestAppWithConfig(core.BaseAppConfig{
		DatabaseURL: testDB.URL,
		ClusterMode: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()

	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}
	<-app.Cluster().Ready()

	rule := ""
	col := core.NewBaseCollection("eq_ts_items")
	col.ListRule = &rule
	col.ViewRule = &rule
	col.Fields.Add(&core.TextField{Name: "label"})
	if err := app.Save(col); err != nil {
		t.Fatal(err)
	}

	var recs []*core.Record
	for _, lbl := range []string{"FIRST", "SECOND", "THIRD"} {
		r := core.NewRecord(col)
		r.Set("label", lbl)
		if err := app.Save(r); err != nil {
			t.Fatal(err)
		}
		recs = append(recs, r)
	}

	if _, err := app.DB().NewQuery("DELETE FROM {{_realtime_events}}").Execute(); err != nil {
		t.Fatal(err)
	}

	cursorId := fmt.Sprintf("%d_eqcursor", time.Now().Add(-10*time.Second).UnixMilli())
	sharedTS := time.Now().UTC().Add(-2 * time.Second).Format("2006-01-02 15:04:05.000000Z07:00")
	// Insert out of alphabetical ID order (c, a, b) with identical timestamp.
	inserts := []struct {
		id  string
		rec *core.Record
	}{
		{"eq_c", recs[2]},
		{"eq_a", recs[0]},
		{"eq_b", recs[1]},
	}
	for _, ins := range inserts {
		if _, err := app.DB().NewQuery(`
			INSERT INTO {{_realtime_events}} ([[id]], [[source]], [[op]], [[collection_id]], [[record_id]], [[created]])
			VALUES ({:id}, 'hooks', 'create', {:colId}, {:recId}, {:ts})
		`).Bind(map[string]any{
			"id":    ins.id,
			"colId": col.Id,
			"recId": ins.rec.Id,
			"ts":    sharedTS,
		}).Execute(); err != nil {
			t.Fatal(err)
		}
	}

	srv := httptest.NewServer(mux)
	defer srv.Close()

	lines := readSSEReplayAfterSubscribe(t, srv.URL, cursorId, "", "", []string{col.Name + "/*"})
	joined := strings.Join(lines, "\n")

	posA := strings.Index(joined, "id:eq_a")
	posB := strings.Index(joined, "id:eq_b")
	posC := strings.Index(joined, "id:eq_c")
	if posA < 0 || posB < 0 || posC < 0 || posA >= posB || posB >= posC {
		t.Fatalf("Expected deterministic id ASC order (eq_a < eq_b < eq_c) for equal timestamps, got: %s", joined)
	}
}

func TestRealtime_ReconnectConcurrentSubscribeAndSlowConsumer(t *testing.T) {
	testDB, err := tests.NewFixturesTestDatabase()
	if err != nil {
		t.Fatal(err)
	}
	defer tests.DropTestDatabase(testDB.Name)

	app, err := tests.NewTestAppWithConfig(core.BaseAppConfig{
		DatabaseURL: testDB.URL,
		ClusterMode: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()

	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}
	<-app.Cluster().Ready()

	rule := ""
	col := core.NewBaseCollection("conc_items")
	col.ListRule = &rule
	col.ViewRule = &rule
	col.Fields.Add(&core.TextField{Name: "name"})
	if err := app.Save(col); err != nil {
		t.Fatal(err)
	}

	cursorId := fmt.Sprintf("%d_conc0", time.Now().Add(-5*time.Second).UnixMilli())
	rec := core.NewRecord(col)
	rec.Set("name", "CONCURRENT_ONCE")
	if err := app.Save(rec); err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(mux)
	defer srv.Close()

	// 1. Open SSE connection, get clientId, then fire 5 concurrent POST /api/realtime calls.
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/api/realtime", nil)
	req.Header.Set("Last-Event-ID", cursorId)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	scanner := bufio.NewScanner(resp.Body)
	var curEvent, clientID string
	var lines []string
	fired := false
	for scanner.Scan() {
		line := scanner.Text()
		lines = append(lines, line)
		if strings.HasPrefix(line, "event:") {
			curEvent = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
			continue
		}
		if strings.HasPrefix(line, "data:") && curEvent == "PB_CONNECT" && !fired {
			var d struct {
				ClientId string `json:"clientId"`
			}
			_ = json.Unmarshal([]byte(strings.TrimSpace(strings.TrimPrefix(line, "data:"))), &d)
			clientID = d.ClientId
			fired = true

			var wg sync.WaitGroup
			for range 5 {
				wg.Add(1)
				go func() {
					defer wg.Done()
					body, _ := json.Marshal(map[string]any{
						"clientId":      clientID,
						"subscriptions": []string{col.Name + "/*"},
					})
					subReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/api/realtime", bytes.NewReader(body))
					subReq.Header.Set("Content-Type", "application/json")
					subResp, sErr := http.DefaultClient.Do(subReq)
					if sErr == nil {
						_ = subResp.Body.Close()
					}
				}()
			}
			wg.Wait()
			go func() {
				time.Sleep(200 * time.Millisecond)
				cancel()
			}()
		}
	}

	joined := strings.Join(lines, "\n")
	if got := strings.Count(joined, "CONCURRENT_ONCE"); got != 1 {
		t.Fatalf("Expected cursor replay exactly once under concurrent POST /api/realtime, got %d in: %s", got, joined)
	}

	// 2. Slow-consumer unregistration via broker when channel overflows.
	slowClient := subscriptions.NewDefaultClient()
	slowClient.Subscribe(col.Name + "/*")
	app.SubscriptionsBroker().Register(slowClient)
	for i := range subscriptions.DefaultChannelBufferSize + 10 {
		slowClient.Send(subscriptions.Message{Name: col.Name + "/*", Data: []byte(fmt.Sprintf(`{"i":%d}`, i))})
	}
	if !slowClient.IsDiscarded() {
		t.Fatal("Expected slow client to be discarded after overflowing channel buffer")
	}
	app.SubscriptionsBroker().Unregister(slowClient.Id())
	if _, err := app.SubscriptionsBroker().ClientById(slowClient.Id()); err == nil {
		t.Fatal("Expected unregistered slow client to be removed from broker")
	}
}
