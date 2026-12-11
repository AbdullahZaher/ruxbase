package e2e_test

import (
	"bytes"
	"encoding/json"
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

func TestRealtime_BroadcastEphemeralCrossNodes(t *testing.T) {
	nodes, muxes := ephemeralNodes(t)
	nodeB := nodes[1]
	muxA := muxes[0]

	// Register subscriber client on Node B
	clientB := subscriptions.NewDefaultClient()
	nodeB.SubscriptionsBroker().Register(clientB)
	defer nodeB.SubscriptionsBroker().Unregister(clientB.Id())

	clientB.Subscribe("broadcast:room1")

	// Post broadcast to Node A
	broadcastBody := `{"channel": "room1", "event": "chat", "payload": {"text": "hello from node A"}}`
	req := httptest.NewRequest(http.MethodPost, "/api/realtime/broadcast", bytes.NewBufferString(broadcastBody))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	muxA.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("Expected HTTP 200 from broadcast, got %d: %s", rec.Code, rec.Body.String())
	}

	// Verify Node B receives broadcast event across cluster without any DB table writes
	select {
	case msg := <-clientB.Channel():
		if msg.Name != "broadcast:room1" {
			t.Fatalf("Expected topic broadcast:room1, got %s", msg.Name)
		}
		var parsed struct {
			Event   string         `json:"event"`
			Channel string         `json:"channel"`
			Payload map[string]any `json:"payload"`
		}
		if err := json.Unmarshal(msg.Data, &parsed); err != nil {
			t.Fatalf("Failed to decode broadcast msg: %v", err)
		}
		if parsed.Event != "chat" || parsed.Payload["text"] != "hello from node A" {
			t.Fatalf("Unexpected broadcast payload content: %+v", parsed)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Timeout waiting for broadcast message across cluster nodes")
	}
}

// Real authenticated fixture principals and tenant memberships, not forged
// client tenant strings. The same database is shared by both cluster nodes.
func ephemeralUser(t *testing.T, app core.App, email, tenant string) *core.Record {
	t.Helper()
	col, err := app.FindCollectionByNameOrId("users")
	if err != nil {
		t.Fatal(err)
	}
	user := core.NewRecord(col)
	user.SetEmail(email)
	user.SetPassword("EphemeralFixture!2026")
	user.SetVerified(true)
	if err := app.Save(user); err != nil {
		t.Fatal(err)
	}
	if _, err := app.AddTenantMember(tenant, user.Id, core.RoleMember); err != nil {
		t.Fatal(err)
	}
	return user
}

func ephemeralClient(t *testing.T, app core.App, user *core.Record, tenant, topic string) *subscriptions.DefaultClient {
	t.Helper()
	client := subscriptions.NewDefaultClient()
	if user != nil {
		client.Set(apis.RealtimeClientAuthKey, user)
	}
	client.Set(apis.RealtimeClientTenantKey, tenant)
	client.Subscribe(topic)
	app.SubscriptionsBroker().Register(client)
	t.Cleanup(func() { app.SubscriptionsBroker().Unregister(client.Id()) })
	return client
}

func ephemeralPost(t *testing.T, mux http.Handler, endpoint, tenant string, user *core.Record, body any, status int) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, endpoint, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	if tenant != "" {
		req.Header.Set("X-Tenant-Id", tenant)
	}
	if user != nil {
		token, err := user.NewAuthToken()
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", token)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != status {
		t.Fatalf("%s: expected %d, got %d: %s", endpoint, status, rec.Code, rec.Body.String())
	}
	return rec
}

// Each node binds exactly one router and one cluster handler set.
func ephemeralNodes(t *testing.T) ([2]*tests.TestApp, [2]http.Handler) {
	t.Helper()
	var nodes [2]*tests.TestApp
	var muxes [2]http.Handler
	db, err := tests.NewFixturesTestDatabase()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tests.DropTestDatabase(db.Name) })
	for i := range nodes {
		app, err := tests.NewTestAppWithConfig(core.BaseAppConfig{
			DatabaseURL: db.URL,
			ClusterMode: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(app.Cleanup)
		router, err := apis.NewRouter(app)
		if err != nil {
			t.Fatal(err)
		}
		mux, err := router.BuildMux()
		if err != nil {
			t.Fatal(err)
		}
		select {
		case <-app.Cluster().Ready():
		case <-time.After(5 * time.Second):
			t.Fatal("cluster not ready")
		}
		nodes[i], muxes[i] = app, mux
	}
	return nodes, muxes
}

func ephemeralPresenceIDs(t *testing.T, raw []byte, tenant string, ids ...string) {
	t.Helper()
	var response struct {
		Presence []core.PresenceSession `json:"presence"`
	}
	if err := json.Unmarshal(raw, &response); err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{}
	for _, id := range ids {
		want[id] = true
	}
	if len(response.Presence) != len(want) {
		t.Fatalf("unexpected presence cardinality: %s", raw)
	}
	for _, session := range response.Presence {
		if session.TenantId != tenant || !want[session.SessionId] {
			t.Fatalf("foreign or duplicate presence: %s", raw)
		}
		delete(want, session.SessionId)
	}
}

func ephemeralReceive(t *testing.T, client subscriptions.Client, topic string) subscriptions.Message {
	t.Helper()
	select {
	case msg := <-client.Channel():
		if msg.Name != topic {
			t.Fatalf("unexpected topic %s", msg.Name)
		}
		return msg
	case <-time.After(5 * time.Second):
		t.Fatalf("missing %s", topic)
		return subscriptions.Message{}
	}
}

func TestRealtime_PresenceTrackingAndSync(t *testing.T) {
	nodes, muxes := ephemeralNodes(t)
	a, b := nodes[0], nodes[1]
	ma, mb := muxes[0], muxes[1]
	alpha, err := a.CreateTenant("Presence Alpha", "presence-alpha")
	if err != nil {
		t.Fatal(err)
	}
	beta, err := a.CreateTenant("Presence Beta", "presence-beta")
	if err != nil {
		t.Fatal(err)
	}
	u := ephemeralUser(t, a, "presence-alpha@example.test", alpha.Id)
	v := ephemeralUser(t, a, "presence-second@example.test", alpha.Id)
	w := ephemeralUser(t, a, "presence-beta@example.test", beta.Id)
	const topic = "presence:lobby"
	c1 := ephemeralClient(t, a, u, alpha.Id, topic)
	c2 := ephemeralClient(t, a, v, alpha.Id, topic)
	remote := ephemeralClient(t, b, u, alpha.Id, topic)
	foreign := ephemeralClient(t, b, w, beta.Id, topic)
	guest := ephemeralClient(t, a, nil, "", topic)
	track := func(id, action string) map[string]any {
		return map[string]any{"channel": "lobby", "clientId": id, "action": action, "state": map[string]any{"cursor": 1}}
	}
	post := func(mux http.Handler, tenant string, user *core.Record, client *subscriptions.DefaultClient, action string, status int) *httptest.ResponseRecorder {
		return ephemeralPost(t, mux, "/api/realtime/presence", tenant, user, track(client.Id(), action), status)
	}
	post(ma, alpha.Id, nil, c1, "track", http.StatusForbidden)
	post(ma, alpha.Id, v, c1, "track", http.StatusForbidden)
	post(ma, alpha.Id, w, c1, "track", http.StatusForbidden)
	rec := post(ma, alpha.Id, u, c1, "track", http.StatusOK)
	ephemeralPresenceIDs(t, rec.Body.Bytes(), alpha.Id, c1.Id())
	for _, c := range []*subscriptions.DefaultClient{c1, c2, remote} {
		ephemeralPresenceIDs(t, ephemeralReceive(t, c, topic).Data, alpha.Id, c1.Id())
	}
	expectNoClientMessage(t, foreign, 200*time.Millisecond)
	expectNoClientMessage(t, guest, 200*time.Millisecond)

	rec = post(mb, beta.Id, w, foreign, "track", http.StatusOK)
	ephemeralPresenceIDs(t, rec.Body.Bytes(), beta.Id, foreign.Id())
	ephemeralPresenceIDs(t, ephemeralReceive(t, foreign, topic).Data, beta.Id, foreign.Id())
	expectNoClientMessage(t, remote, 200*time.Millisecond)
	expectNoClientMessage(t, c1, 200*time.Millisecond)

	rec = post(ma, alpha.Id, v, c2, "track", http.StatusOK)
	ephemeralPresenceIDs(t, rec.Body.Bytes(), alpha.Id, c1.Id(), c2.Id())
	for _, c := range []*subscriptions.DefaultClient{c1, c2, remote} {
		ephemeralPresenceIDs(t, ephemeralReceive(t, c, topic).Data, alpha.Id, c1.Id(), c2.Id())
	}
	post(ma, alpha.Id, u, c2, "untrack", http.StatusForbidden)
	rec = post(ma, alpha.Id, v, c2, "untrack", http.StatusOK)
	ephemeralPresenceIDs(t, rec.Body.Bytes(), alpha.Id, c1.Id())
	for _, c := range []*subscriptions.DefaultClient{c1, c2, remote} {
		ephemeralPresenceIDs(t, ephemeralReceive(t, c, topic).Data, alpha.Id, c1.Id())
	}
	expectNoClientMessage(t, foreign, 200*time.Millisecond)

	// Reject an oversized replacement before mutating the existing roster.
	oversized := track(c1.Id(), "track")
	oversized["state"] = map[string]any{"oversized": strings.Repeat("x", 7000)}
	ephemeralPost(t, ma, "/api/realtime/presence", alpha.Id, u, oversized, http.StatusBadRequest)
	expectNoClientMessage(t, c1, 200*time.Millisecond)
	expectNoClientMessage(t, remote, 200*time.Millisecond)
	stored := a.Presence().ListForTenant(alpha.Id+"\x00lobby", alpha.Id)
	if len(stored) != 1 || stored[0].SessionId != c1.Id() || stored[0].State["oversized"] != nil || stored[0].OwnerBinding == "" {
		t.Fatal("rejected oversized request changed the roster")
	}
	encoded, err := json.Marshal(stored)
	if err != nil || bytes.Contains(encoded, []byte(stored[0].OwnerBinding)) {
		t.Fatal("private owner binding was serialized")
	}

	// A rotated auth generation must not resurrect the prior presence
	// state after a valid subscription reauthentication.
	rotated, err := a.FindRecordById("users", u.Id)
	if err != nil {
		t.Fatal(err)
	}
	rotated.RefreshTokenKey()
	if err := a.Save(rotated); err != nil {
		t.Fatal(err)
	}
	ephemeralPost(t, ma, "/api/realtime", alpha.Id, rotated, map[string]any{
		"clientId": c1.Id(), "subscriptions": []string{topic},
	}, http.StatusNoContent)
	rec = post(ma, alpha.Id, v, c2, "track", http.StatusOK)
	ephemeralPresenceIDs(t, rec.Body.Bytes(), alpha.Id, c2.Id())
	for _, c := range []*subscriptions.DefaultClient{c1, c2} {
		ephemeralPresenceIDs(t, ephemeralReceive(t, c, topic).Data, alpha.Id, c2.Id())
	}
	// The reauthenticated client can explicitly track a new state.
	rec = post(ma, alpha.Id, rotated, c1, "track", http.StatusOK)
	ephemeralPresenceIDs(t, rec.Body.Bytes(), alpha.Id, c1.Id(), c2.Id())
}

func TestRealtime_BroadcastTenantIsolation(t *testing.T) {
	nodes, muxes := ephemeralNodes(t)
	a, b := nodes[0], nodes[1]
	mux := muxes[0]
	alpha, err := a.CreateTenant("Broadcast Alpha", "broadcast-alpha")
	if err != nil {
		t.Fatal(err)
	}
	beta, err := a.CreateTenant("Broadcast Beta", "broadcast-beta")
	if err != nil {
		t.Fatal(err)
	}
	sender := ephemeralUser(t, a, "broadcast-sender@example.test", alpha.Id)
	receiver := ephemeralUser(t, a, "broadcast-receiver@example.test", alpha.Id)
	other := ephemeralUser(t, a, "broadcast-other@example.test", beta.Id)
	const topic = "broadcast:alerts"
	own := ephemeralClient(t, b, receiver, alpha.Id, topic)
	foreign := ephemeralClient(t, b, other, beta.Id, topic)
	guest := ephemeralClient(t, b, nil, "", topic)
	unbound := ephemeralClient(t, b, receiver, "", topic)
	body := map[string]any{"channel": "alerts", "event": "warning", "payload": map[string]any{"msg": "alpha only"}}
	post := func(tenant string, user *core.Record, status int) {
		ephemeralPost(t, mux, "/api/realtime/broadcast", tenant, user, body, status)
	}
	post(alpha.Id, nil, http.StatusForbidden)
	post(alpha.Id, other, http.StatusForbidden)
	post(alpha.Id, sender, http.StatusOK)
	ephemeralReceive(t, own, topic)
	for _, c := range []*subscriptions.DefaultClient{foreign, guest, unbound} {
		expectNoClientMessage(t, c, 200*time.Millisecond)
	}
	if err := a.RemoveTenantMember(alpha.Id, receiver.Id); err != nil {
		t.Fatal(err)
	}
	post(alpha.Id, sender, http.StatusOK)
	expectNoClientMessage(t, own, 300*time.Millisecond)
	// Re-grant membership then rotate the token before the next remote delivery.
	if _, err := a.AddTenantMember(alpha.Id, receiver.Id, core.RoleMember); err != nil {
		t.Fatal(err)
	}
	rotated, err := a.FindRecordById("users", receiver.Id)
	if err != nil {
		t.Fatal(err)
	}
	rotated.RefreshTokenKey()
	if err := a.Save(rotated); err != nil {
		t.Fatal(err)
	}
	post(alpha.Id, sender, http.StatusOK)
	expectNoClientMessage(t, own, 300*time.Millisecond)
}
