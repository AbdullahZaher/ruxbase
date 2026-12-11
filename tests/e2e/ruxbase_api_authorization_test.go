package e2e_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
	"github.com/AbdullahZaher/ruxbase/tools/subscriptions"
)

// Authorization regression tests of the offline sync, broadcast, presence and
// SQL RPC endpoints.

func newAuthzTestApp(t *testing.T) (*tests.TestApp, http.Handler) {
	t.Helper()

	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatalf("Failed to initialize test app: %v", err)
	}
	t.Cleanup(app.Cleanup)

	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatalf("Failed to create router: %v", err)
	}
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatalf("Failed to build mux: %v", err)
	}

	return app, mux
}

func newAuthzTestUser(t *testing.T, app core.App, email string) (*core.Record, string) {
	t.Helper()

	users, err := app.FindCollectionByNameOrId("users")
	if err != nil {
		t.Fatalf("Failed to find the users collection: %v", err)
	}

	user := core.NewRecord(users)
	user.Set("email", email)
	user.Set("password", "TestPassword123!")
	if err := app.Save(user); err != nil {
		t.Fatalf("Failed to create user %s: %v", email, err)
	}

	token, err := user.NewAuthToken()
	if err != nil {
		t.Fatalf("Failed to create auth token for %s: %v", email, err)
	}

	return user, token
}

func postAuthzJSON(mux http.Handler, url, token, tenantId string, body any) *httptest.ResponseRecorder {
	raw, _ := json.Marshal(body)

	req := httptest.NewRequest(http.MethodPost, url, strings.NewReader(string(raw)))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", token)
	}
	if tenantId != "" {
		req.Header.Set("X-Tenant-Id", tenantId)
	}

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	return rec
}

func newRealtimeTestClient(t *testing.T, app core.App, auth *core.Record, tenantId string, topics ...string) *subscriptions.DefaultClient {
	t.Helper()

	client := subscriptions.NewDefaultClient()
	if auth != nil {
		client.Set(apis.RealtimeClientAuthKey, auth)
	}
	client.Set(apis.RealtimeClientTenantKey, tenantId)
	client.Subscribe(topics...)

	app.SubscriptionsBroker().Register(client)
	t.Cleanup(func() { app.SubscriptionsBroker().Unregister(client.Id()) })

	return client
}

type authzSyncResponse struct {
	Applied   []map[string]any `json:"applied"`
	Conflicts []map[string]any `json:"conflicts"`
}

func postSync(t *testing.T, mux http.Handler, token, collection string, mutations ...map[string]any) authzSyncResponse {
	t.Helper()

	rec := postAuthzJSON(mux, "/api/realtime/sync", token, "", map[string]any{
		"collection": collection,
		"mutations":  mutations,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("Expected HTTP 200 from sync, got %d: %s", rec.Code, rec.Body.String())
	}

	result := authzSyncResponse{}
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatalf("Failed to decode sync response: %v", err)
	}

	return result
}

func TestRealtimeSync_EnforcesTheRecordAPIRules(t *testing.T) {
	app, mux := newAuthzTestApp(t)

	owner, ownerToken := newAuthzTestUser(t, app, "sync_owner@example.com")
	_, otherToken := newAuthzTestUser(t, app, "sync_other@example.com")

	rule := `@request.auth.id != "" && owner = @request.auth.id`
	col := core.NewBaseCollection("owned_notes")
	col.ListRule = &rule
	col.ViewRule = &rule
	col.CreateRule = &rule
	col.UpdateRule = &rule
	col.DeleteRule = &rule
	col.Fields.Add(&core.TextField{Name: "owner"})
	col.Fields.Add(&core.TextField{Name: "title"})
	col.Fields.Add(&core.AutodateField{Name: "updated", OnCreate: true, OnUpdate: true})
	if err := app.Save(col); err != nil {
		t.Fatalf("Failed to save collection: %v", err)
	}

	note := core.NewRecord(col)
	note.Set("id", "note00000000001")
	note.Set("owner", owner.Id)
	note.Set("title", "original")
	if err := app.Save(note); err != nil {
		t.Fatalf("Failed to save note: %v", err)
	}

	past := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)

	t.Run("another user can't change or read the record", func(t *testing.T) {
		result := postSync(t, mux, otherToken, "owned_notes",
			map[string]any{"action": "create", "id": note.Id, "data": map[string]any{"title": "changed"}},
			map[string]any{"action": "create", "data": map[string]any{"owner": owner.Id, "title": "forged"}},
			map[string]any{"action": "update", "id": note.Id, "data": map[string]any{"title": "changed"}, "clientUpdatedAt": past},
			map[string]any{"action": "update", "id": note.Id, "data": map[string]any{"title": "changed"}},
			map[string]any{"action": "delete", "id": note.Id},
		)

		if len(result.Applied) != 0 || len(result.Conflicts) != 5 {
			t.Fatalf("Expected 0 applied and 5 rejected mutations, got %+v", result)
		}
		for _, c := range result.Conflicts {
			if c["status"] != "rejected" || c["current"] != nil {
				t.Fatalf("Expected a rejection without the server record, got %+v", c)
			}
		}

		fresh, err := app.FindRecordById("owned_notes", note.Id)
		if err != nil || fresh.GetString("title") != "original" {
			t.Fatalf("Expected the record to remain unchanged (err: %v)", err)
		}
		total, err := app.CountRecords("owned_notes")
		if err != nil || total != 1 {
			t.Fatalf("Expected no new records, got %d (err: %v)", total, err)
		}
	})

	t.Run("the owner can still sync", func(t *testing.T) {
		result := postSync(t, mux, ownerToken, "owned_notes",
			map[string]any{"action": "update", "id": note.Id, "data": map[string]any{"title": "mine"}},
			map[string]any{"action": "create", "id": "note00000000002", "data": map[string]any{"owner": owner.Id, "title": "new"}},
			map[string]any{"action": "delete", "id": "note00000000002"},
		)

		if len(result.Applied) != 3 || len(result.Conflicts) != 0 {
			t.Fatalf("Expected 3 applied mutations, got %+v", result)
		}
	})
}

func TestRealtimeSync_KeepsTheAuthRecordProtections(t *testing.T) {
	app, mux := newAuthzTestApp(t)

	users, err := app.FindCollectionByNameOrId("users")
	if err != nil {
		t.Fatalf("Failed to find the users collection: %v", err)
	}
	selfRule := "id = @request.auth.id"
	users.ViewRule = &selfRule
	users.UpdateRule = &selfRule
	users.ManageRule = nil
	if err := app.Save(users); err != nil {
		t.Fatalf("Failed to save the users collection: %v", err)
	}

	user, token := newAuthzTestUser(t, app, "sync_self@example.com")

	result := postSync(t, mux, token, "users",
		map[string]any{"action": "update", "id": user.Id, "data": map[string]any{"verified": true}},
	)
	if len(result.Applied) != 0 {
		t.Fatalf("Expected the verified change to be rejected, got %+v", result)
	}

	fresh, err := app.FindRecordById("users", user.Id)
	if err != nil || fresh.Verified() {
		t.Fatalf("Expected the user to remain unverified (err: %v)", err)
	}
}

func TestRealtimeBroadcastPresence_RequireAuth(t *testing.T) {
	_, mux := newAuthzTestApp(t)

	rec := postAuthzJSON(mux, "/api/realtime/broadcast", "", "", map[string]any{"channel": "room", "event": "chat"})
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("Expected 401 for guest broadcast, got %d: %s", rec.Code, rec.Body.String())
	}

	rec = postAuthzJSON(mux, "/api/realtime/presence", "", "", map[string]any{"channel": "room", "clientId": "anything"})
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("Expected 401 for guest presence, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestRealtimeBroadcast_DeliversOnlyToAuthenticatedClientsOfTheSameTenant(t *testing.T) {
	app, mux := newAuthzTestApp(t)

	user, token := newAuthzTestUser(t, app, "broadcaster@example.com")

	tenant, err := app.CreateTenant("Gamma", "gamma")
	if err != nil {
		t.Fatalf("Failed to create tenant: %v", err)
	}

	guest := newRealtimeTestClient(t, app, nil, "", "broadcast:room")
	member := newRealtimeTestClient(t, app, user, "", "broadcast:room")
	tenantClient := newRealtimeTestClient(t, app, user, tenant.Id, "broadcast:room")

	rec := postAuthzJSON(mux, "/api/realtime/broadcast", token, "", map[string]any{"channel": "room", "event": "chat"})
	if rec.Code != http.StatusOK {
		t.Fatalf("Expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	if _, ok := receiveClientMsg(t, member, 2*time.Second); !ok {
		t.Fatal("Expected the authenticated client to receive the broadcast")
	}
	expectNoClientMessage(t, guest, 200*time.Millisecond)
	expectNoClientMessage(t, tenantClient, 200*time.Millisecond)

	// a user that isn't a member can't broadcast to the tenant
	rec = postAuthzJSON(mux, "/api/realtime/broadcast", token, tenant.Id, map[string]any{"channel": "room", "event": "chat"})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("Expected 403 for a foreign tenant, got %d: %s", rec.Code, rec.Body.String())
	}
	expectNoClientMessage(t, tenantClient, 200*time.Millisecond)
}

func TestRealtimePresence_RequiresTheOwnClient(t *testing.T) {
	app, mux := newAuthzTestApp(t)

	owner, ownerToken := newAuthzTestUser(t, app, "presence_owner@example.com")
	_, otherToken := newAuthzTestUser(t, app, "presence_other@example.com")

	client := newRealtimeTestClient(t, app, owner, "", "presence:lobby")
	track := map[string]any{"channel": "lobby", "clientId": client.Id(), "state": map[string]any{"x": 1}}

	rec := postAuthzJSON(mux, "/api/realtime/presence", otherToken, "", track)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("Expected 403 for the client of another user, got %d: %s", rec.Code, rec.Body.String())
	}

	rec = postAuthzJSON(mux, "/api/realtime/presence", ownerToken, "", map[string]any{"channel": "lobby", "clientId": "missing"})
	if rec.Code != http.StatusNotFound {
		t.Fatalf("Expected 404 for a missing client, got %d: %s", rec.Code, rec.Body.String())
	}

	rec = postAuthzJSON(mux, "/api/realtime/presence", ownerToken, "", map[string]any{
		"channel":  "lobby",
		"clientId": client.Id(),
		"state":    map[string]any{"big": strings.Repeat("a", 5000)},
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("Expected 400 for an oversized state, got %d: %s", rec.Code, rec.Body.String())
	}

	if total := len(app.Presence().List("lobby")); total != 0 {
		t.Fatalf("Expected no presence sessions, got %d", total)
	}

	rec = postAuthzJSON(mux, "/api/realtime/presence", ownerToken, "", track)
	if rec.Code != http.StatusOK {
		t.Fatalf("Expected 200 for the own client, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestSQLRPC_AccessRuleExpressionIsEnforced(t *testing.T) {
	app, mux := newAuthzTestApp(t)

	user, token := newAuthzTestUser(t, app, "rpc_rule@example.com")

	_, err := app.DB().NewQuery(`
		CREATE OR REPLACE FUNCTION rpc_rule_echo(owner text)
		RETURNS text LANGUAGE sql IMMUTABLE AS 'SELECT owner';
	`).Execute()
	if err != nil {
		t.Fatalf("Failed to create rpc_rule_echo: %v", err)
	}

	for _, invalid := range []string{"missing_field = 1", `@request.headers.x_key = "1"`, `@request.query.key = "1"`} {
		_, err = app.ExposeRPCFunction(core.ExposeFunctionOptions{FunctionName: "rpc_rule_echo", AccessRule: &invalid})
		if err == nil {
			t.Fatalf("Expected the access rule %q to be refused", invalid)
		}
	}

	rule := "@request.body.owner = @request.auth.id"
	_, err = app.ExposeRPCFunction(core.ExposeFunctionOptions{FunctionName: "rpc_rule_echo", AccessRule: &rule})
	if err != nil {
		t.Fatalf("ExposeRPCFunction failed: %v", err)
	}

	rec := postAuthzJSON(mux, "/api/ruxbase/rpc/rpc_rule_echo", token, "", map[string]any{"owner": "someone_else"})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("Expected 403 when the rule doesn't match, got %d: %s", rec.Code, rec.Body.String())
	}

	rec = postAuthzJSON(mux, "/api/ruxbase/rpc/rpc_rule_echo", token, "", map[string]any{"owner": user.Id})
	if rec.Code != http.StatusOK {
		t.Fatalf("Expected 200 when the rule matches, got %d: %s", rec.Code, rec.Body.String())
	}

	_, err = app.ExecuteRPC("rpc_rule_echo", map[string]any{"owner": "someone_else"}, user, false)
	if !errors.Is(err, core.ErrRPCAccessDenied) {
		t.Fatalf("Expected ErrRPCAccessDenied, got %v", err)
	}
}
