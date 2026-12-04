package apis

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/core/cluster"
	"github.com/AbdullahZaher/ruxbase/tools/router"
	"github.com/AbdullahZaher/ruxbase/tools/security"
	"github.com/AbdullahZaher/ruxbase/tools/subscriptions"
)

// A separate topic prevents older nodes from interpreting scoped messages
// as unscoped legacy events.
const clusterTopicRealtimeEphemeralV2 = "rt_ephemeral_v2"

func bindRealtimeBroadcastPresence(app core.App, rg *router.RouterGroup[*core.RequestEvent]) {
	sub := rg.Group("/realtime")
	sub.POST("/broadcast", realtimeBroadcast)
	sub.POST("/presence", realtimePresence)
}

type ephemeralEnvelope struct {
	Kind    string          `json:"kind"`
	Channel string          `json:"channel"`
	Tenant  string          `json:"tenant"`
	Data    json.RawMessage `json:"data"`
}

func validEphemeralName(s string) bool {
	return s != "" && len(s) <= 200 && !strings.ContainsAny(s, "\x00\r\n")
}

func ephemeralTenant(e *core.RequestEvent) string {
	tenant := strings.TrimSpace(e.Request.Header.Get("X-Tenant-Id"))
	if tenant == "" && e.Auth != nil {
		tenant = e.Auth.GetString(core.TenantIdField)
	}
	return tenant
}

func ephemeralSenderAllowed(e *core.RequestEvent, tenant string) bool {
	if tenant != "" && !validEphemeralName(tenant) {
		return false
	}
	if e.Auth == nil {
		return tenant == ""
	}
	client := subscriptions.NewDefaultClient()
	client.Set(RealtimeClientAuthKey, e.Auth)
	client.Set(RealtimeClientTenantKey, tenant)
	_, ok := realtimeRefreshClientAuthForTenant(e.App, client, tenant)
	return ok
}

func ephemeralSubscription(client subscriptions.Client, topic string) string {
	if client.HasSubscription(topic) {
		return topic
	}
	if client.HasSubscription(topic + "/*") {
		return topic + "/*"
	}
	return ""
}

func ephemeralClientAllowed(app core.App, client subscriptions.Client, tenant, topic string, requireAuth bool) bool {
	boundTenant, _ := client.Get(RealtimeClientTenantKey).(string)
	sub := ephemeralSubscription(client, topic)
	if boundTenant != tenant || sub == "" || client.IsDiscarded() {
		return false
	}
	auth, _ := client.Get(RealtimeClientAuthKey).(*core.Record)
	if requireAuth && auth == nil {
		return false
	}
	if !realtimeDeliveryAuthorized(app, client, realtimeSessionStamp(auth), tenant, sub) {
		return false
	}
	boundTenant, _ = client.Get(RealtimeClientTenantKey).(string)
	return boundTenant == tenant
}

func dispatchEphemeral(app core.App, event ephemeralEnvelope) {
	if !validEphemeralName(event.Channel) || (event.Tenant != "" && !validEphemeralName(event.Tenant)) || !json.Valid(event.Data) {
		return
	}
	if event.Kind != "broadcast" && event.Kind != "presence" {
		return
	}
	topic := event.Kind + ":" + event.Channel
	msg := subscriptions.Message{
		Id:   fmt.Sprintf("%d_%s", time.Now().UnixMilli(), security.RandomString(10)),
		Name: topic,
		Data: event.Data,
	}
	for _, client := range app.SubscriptionsBroker().Clients() {
		if ephemeralClientAllowed(app, client, event.Tenant, topic, event.Kind == "presence") {
			client.Send(msg)
		}
	}
}

func publishEphemeral(app core.App, event ephemeralEnvelope) error {
	data, err := json.Marshal(event)
	if err != nil {
		return err
	}
	if app.Cluster().Enabled() {
		if len(data) > 6000 {
			return fmt.Errorf("ephemeral cluster payload exceeds size limit")
		}
		if err := app.Cluster().Notify(clusterTopicRealtimeEphemeralV2, string(data)); err != nil {
			return err
		}
	}
	dispatchEphemeral(app, event)
	return nil
}

func bindRealtimeEphemeralCluster(app core.App) {
	app.Cluster().SubscribeData(clusterTopicRealtimeEphemeralV2, func(msg cluster.Message) {
		if msg.NodeId == app.Cluster().NodeId() {
			return
		}
		var event ephemeralEnvelope
		if err := json.Unmarshal([]byte(msg.Payload), &event); err != nil {
			return
		}
		dispatchEphemeral(app, event)
	})
}

type broadcastRequestForm struct {
	Channel string `json:"channel"`
	Event   string `json:"event"`
	Payload any    `json:"payload"`
}

func realtimeBroadcast(e *core.RequestEvent) error {
	form := new(broadcastRequestForm)
	if err := e.BindBody(form); err != nil {
		return e.BadRequestError("Invalid broadcast request payload", err)
	}
	form.Channel, form.Event = strings.TrimSpace(form.Channel), strings.TrimSpace(form.Event)
	if !validEphemeralName(form.Channel) || !validEphemeralName(form.Event) {
		return e.BadRequestError("Invalid channel or event", nil)
	}
	tenant := ephemeralTenant(e)
	if !ephemeralSenderAllowed(e, tenant) {
		return e.ForbiddenError("Invalid or unauthorized tenant context.", nil)
	}
	sender := ""
	if e.Auth != nil {
		sender = e.Auth.Id
	}
	data, err := json.Marshal(map[string]any{"event": form.Event, "channel": form.Channel, "payload": form.Payload, "sender": sender})
	if err != nil {
		return e.BadRequestError("Invalid broadcast payload", err)
	}
	if err := publishEphemeral(e.App, ephemeralEnvelope{Kind: "broadcast", Channel: form.Channel, Tenant: tenant, Data: data}); err != nil {
		return e.InternalServerError("Broadcast delivery failed", err)
	}
	return e.JSON(http.StatusOK, map[string]any{"sent": true, "channel": form.Channel})
}

type presenceRequestForm struct {
	Channel  string         `json:"channel"`
	ClientId string         `json:"clientId"`
	Action   string         `json:"action"`
	State    map[string]any `json:"state"`
}

func presenceScope(tenant, channel string) string {
	return tenant + "\x00" + channel
}

func scopedPresence(app core.App, tenant, channel string) []*core.PresenceSession {
	out := make([]*core.PresenceSession, 0)
	for _, session := range app.Presence().ListForTenant(presenceScope(tenant, channel), tenant) {
		client, err := app.SubscriptionsBroker().ClientById(session.SessionId)
		if err != nil || !ephemeralClientAllowed(app, client, tenant, "presence:"+channel, true) {
			continue
		}
		auth, _ := client.Get(RealtimeClientAuthKey).(*core.Record)
		if auth != nil && auth.Id == session.UserId {
			out = append(out, session)
		}
	}
	return out
}

func publishPresence(app core.App, tenant, channel string, sessions []*core.PresenceSession) error {
	data, err := json.Marshal(map[string]any{"event": "sync", "channel": channel, "presence": sessions})
	if err != nil {
		return err
	}
	return publishEphemeral(app, ephemeralEnvelope{Kind: "presence", Channel: channel, Tenant: tenant, Data: data})
}

func realtimePresence(e *core.RequestEvent) error {
	form := new(presenceRequestForm)
	if err := e.BindBody(form); err != nil {
		return e.BadRequestError("Invalid presence request payload", err)
	}
	form.Channel = strings.TrimSpace(form.Channel)
	form.ClientId = strings.TrimSpace(form.ClientId)
	form.Action = strings.ToLower(strings.TrimSpace(form.Action))
	if form.Action == "" {
		form.Action = "track"
	}
	if !validEphemeralName(form.Channel) || form.ClientId == "" || (form.Action != "track" && form.Action != "untrack") {
		return e.BadRequestError("Invalid presence channel, client or action", nil)
	}
	tenant := ephemeralTenant(e)
	// Disclosed session IDs are not authentication credentials.
	if e.Auth == nil || !ephemeralSenderAllowed(e, tenant) {
		return e.ForbiddenError("Authentication and an authorized tenant context are required for presence.", nil)
	}
	client, err := e.App.SubscriptionsBroker().ClientById(form.ClientId)
	if err != nil {
		return e.NotFoundError("Missing or invalid client id.", err)
	}
	mu := realtimeGetClientLock(client.Id())
	mu.Lock()
	defer mu.Unlock()
	bound, _ := client.Get(RealtimeClientAuthKey).(*core.Record)
	if realtimeSessionStamp(bound) != realtimeSessionStamp(e.Auth) || !ephemeralClientAllowed(e.App, client, tenant, "presence:"+form.Channel, true) {
		return e.ForbiddenError("The presence session is not owned by this authorization.", nil)
	}
	scope := presenceScope(tenant, form.Channel)
	if form.Action == "track" {
		e.App.Presence().Track(scope, form.ClientId, e.Auth.Id, tenant, form.State)
	} else {
		e.App.Presence().Untrack(scope, form.ClientId)
	}
	list := scopedPresence(e.App, tenant, form.Channel)
	if err := publishPresence(e.App, tenant, form.Channel, list); err != nil {
		return e.InternalServerError("Presence synchronization failed", err)
	}
	return e.JSON(http.StatusOK, map[string]any{"channel": form.Channel, "presence": list})
}

// Disconnect cleanup carries the exact scope; legacy unscoped storage keys
// are removed but never broadcast. Unregister before invoking this function.
func realtimeCleanupClientPresence(app core.App, clientId string) {
	if app.Presence() == nil {
		return
	}
	mu := realtimeGetClientLock(clientId)
	mu.Lock()
	defer mu.Unlock()
	for _, scope := range app.Presence().UntrackSession(clientId) {
		tenant, channel, ok := strings.Cut(scope, "\x00")
		if ok && validEphemeralName(channel) {
			_ = publishPresence(app, tenant, channel, scopedPresence(app, tenant, channel))
		}
	}
}
