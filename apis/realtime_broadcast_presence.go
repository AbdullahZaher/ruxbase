package apis

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/core/cluster"
	"github.com/AbdullahZaher/ruxbase/tools/router"
	"github.com/AbdullahZaher/ruxbase/tools/routine"
	"github.com/AbdullahZaher/ruxbase/tools/security"
	"github.com/AbdullahZaher/ruxbase/tools/subscriptions"
	"golang.org/x/sync/errgroup"
)

const (
	clusterTopicRealtimeBroadcast = "rt_broadcast"
	clusterTopicRealtimePresence  = "rt_presence"

	realtimeBroadcastTopicPrefix = "broadcast:"
	realtimePresenceTopicPrefix  = "presence:"

	// limits of the client submitted values
	maxRealtimeNameLength        = 128
	maxPresenceStateBytes        = 4 << 10
	maxPresenceChannelsPerClient = 100
)

// realtimeClusterMessage is the message of a broadcast or presence event
// sent to the other app instances (nodes).
type realtimeClusterMessage struct {
	Channel string          `json:"channel"`
	Tenant  string          `json:"tenant,omitempty"`
	Data    json.RawMessage `json:"data"`
}

// bindRealtimeBroadcastPresence registers broadcast and presence endpoints on the API router group.
func bindRealtimeBroadcastPresence(app core.App, rg *router.RouterGroup[*core.RequestEvent]) {
	sub := rg.Group("/realtime")
	sub.POST("/broadcast", realtimeBroadcast).Bind(RequireAuth())
	sub.POST("/presence", realtimePresence).Bind(RequireAuth())
}

// realtimeActiveTenant returns the tenant selected by the request (the
// X-Tenant-Id header or the one of the auth record) after verifying that the
// auth record has access to it.
func realtimeActiveTenant(e *core.RequestEvent) (string, error) {
	tenantId := strings.TrimSpace(e.Request.Header.Get("X-Tenant-Id"))
	if tenantId == "" && e.Auth != nil {
		tenantId = e.Auth.GetString(core.TenantIdField)
	}

	if tenantId == "" {
		return "", nil
	}

	if err := realtimeCheckTenantAccess(e, tenantId); err != nil {
		return "", err
	}

	return tenantId, nil
}

// realtimeCheckTenantAccess checks that the request auth record is a superuser
// or an active member of the tenant.
func realtimeCheckTenantAccess(e *core.RequestEvent, tenantId string) error {
	if e.Auth == nil {
		return e.ForbiddenError("Authentication required for tenant-scoped realtime subscriptions.", nil)
	}

	if e.Auth.IsSuperuser() {
		return nil
	}

	membership, err := e.App.GetTenantMembership(tenantId, e.Auth.Id)
	if err != nil || membership == nil || membership.Status != core.MembershipStatusActive {
		return e.ForbiddenError("Invalid or unauthorized tenant context.", err)
	}

	return nil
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

	form.Channel = strings.TrimSpace(form.Channel)
	form.Event = strings.TrimSpace(form.Event)
	if form.Channel == "" || form.Event == "" {
		return e.BadRequestError("channel and event are required fields", nil)
	}
	if len(form.Channel) > maxRealtimeNameLength || len(form.Event) > maxRealtimeNameLength {
		return e.BadRequestError(fmt.Sprintf("channel and event can't be longer than %d characters", maxRealtimeNameLength), nil)
	}

	tenantId, err := realtimeActiveTenant(e)
	if err != nil {
		return err
	}

	dataBytes, err := json.Marshal(map[string]any{
		"event":   form.Event,
		"channel": form.Channel,
		"payload": form.Payload,
		"sender":  e.Auth.Id,
	})
	if err != nil {
		return e.InternalServerError("Failed to encode broadcast data", err)
	}

	var clusterPayload []byte
	if e.App.Cluster().Enabled() {
		clusterPayload, err = json.Marshal(realtimeClusterMessage{Channel: form.Channel, Tenant: tenantId, Data: dataBytes})
		if err != nil {
			return e.InternalServerError("Failed to encode broadcast data", err)
		}

		// the message would not reach the clients of the other nodes
		if len(clusterPayload) > cluster.MaxPayloadSize {
			return e.BadRequestError("The broadcast payload is too large", nil)
		}
	}

	// Dispatch locally to subscribers of this broadcast topic
	topic := realtimeBroadcastTopicPrefix + form.Channel
	_ = realtimeDispatchToTopic(e.App, topic, tenantId, realtimeTopicMessage(topic, dataBytes))

	// Propagate across cluster nodes
	if clusterPayload != nil {
		realtimeNotifyCluster(e.App, clusterTopicRealtimeBroadcast, clusterPayload)
	}

	return e.JSON(http.StatusOK, map[string]any{"sent": true, "channel": form.Channel})
}

type presenceRequestForm struct {
	Channel  string         `json:"channel"`
	ClientId string         `json:"clientId"`
	Action   string         `json:"action"` // "track" or "untrack"
	State    map[string]any `json:"state"`
}

func realtimePresence(e *core.RequestEvent) error {
	form := new(presenceRequestForm)
	if err := e.BindBody(form); err != nil {
		return e.BadRequestError("Invalid presence request payload", err)
	}

	form.Channel = strings.TrimSpace(form.Channel)
	form.ClientId = strings.TrimSpace(form.ClientId)
	form.Action = strings.ToLower(strings.TrimSpace(form.Action))

	if form.Channel == "" || form.ClientId == "" {
		return e.BadRequestError("channel and clientId are required fields", nil)
	}
	if len(form.Channel) > maxRealtimeNameLength {
		return e.BadRequestError(fmt.Sprintf("channel can't be longer than %d characters", maxRealtimeNameLength), nil)
	}
	if form.Action == "" {
		form.Action = "track"
	}

	client, err := e.App.SubscriptionsBroker().ClientById(form.ClientId)
	if err != nil {
		// the client could be connected to another app instance (node)
		if nodeId, ok := shouldForwardToClientNode(e, form.ClientId); ok {
			body, marshalErr := json.Marshal(form)
			if marshalErr != nil {
				return e.InternalServerError("", marshalErr)
			}

			forwardErr := forwardRequest(e, nodeId, body, "application/json")
			if errors.Is(forwardErr, errForwardTimeout) {
				return e.NotFoundError("Missing or invalid client id.", forwardErr)
			}

			return forwardErr
		}

		return e.NotFoundError("Missing or invalid client id.", err)
	}

	// only the owner of the realtime connection can manage its presence
	clientAuth, _ := client.Get(RealtimeClientAuthKey).(*core.Record)
	if clientAuth == nil || !isSameAuth(clientAuth, e.Auth) {
		return e.ForbiddenError("The realtime client authorization doesn't match with the request one.", nil)
	}

	// the presence is scoped to the tenant of the realtime connection
	tenantId, _ := client.Get(RealtimeClientTenantKey).(string)
	if header := strings.TrimSpace(e.Request.Header.Get("X-Tenant-Id")); header != "" && header != tenantId {
		return e.ForbiddenError("Invalid or unauthorized tenant context.", nil)
	}
	if tenantId != "" {
		if err := realtimeCheckTenantAccess(e, tenantId); err != nil {
			return err
		}
	}

	switch form.Action {
	case "track":
		rawState, err := json.Marshal(form.State)
		if err != nil {
			return e.BadRequestError("Invalid presence state", err)
		}
		if len(rawState) > maxPresenceStateBytes {
			return e.BadRequestError(fmt.Sprintf("The presence state can't be larger than %d bytes", maxPresenceStateBytes), nil)
		}

		tracked := e.App.Presence().SessionChannels(client.Id())
		if _, ok := tracked[form.Channel]; !ok && len(tracked) >= maxPresenceChannelsPerClient {
			return e.BadRequestError("Too many presence channels for this client", nil)
		}

		e.App.Presence().Track(form.Channel, client.Id(), e.Auth.Id, tenantId, form.State)

		// the client could have disconnected in the meantime, after its presence cleanup
		if _, err := e.App.SubscriptionsBroker().ClientById(client.Id()); err != nil {
			e.App.Presence().Untrack(form.Channel, client.Id())
		}
	case "untrack":
		e.App.Presence().Untrack(form.Channel, client.Id())
	}

	return e.JSON(http.StatusOK, map[string]any{
		"channel":  form.Channel,
		"presence": realtimeSyncPresence(e.App, form.Channel, tenantId),
	})
}

// realtimeSyncPresence sends the current presence list of the channel to its
// subscribers of the tenant and returns it.
func realtimeSyncPresence(app core.App, channel string, tenantId string) []*core.PresenceSession {
	sessions := app.Presence().List(channel)

	presenceList := make([]*core.PresenceSession, 0, len(sessions))
	for _, session := range sessions {
		if session.TenantId == tenantId {
			presenceList = append(presenceList, session)
		}
	}

	dataBytes, err := json.Marshal(map[string]any{
		"event":    "sync",
		"channel":  channel,
		"presence": presenceList,
	})
	if err != nil {
		app.Logger().Warn("Failed to encode the presence list", slog.String("error", err.Error()))
		return presenceList
	}

	topic := realtimePresenceTopicPrefix + channel
	_ = realtimeDispatchToTopic(app, topic, tenantId, realtimeTopicMessage(topic, dataBytes))

	if app.Cluster().Enabled() {
		clusterPayload, err := json.Marshal(realtimeClusterMessage{Channel: channel, Tenant: tenantId, Data: dataBytes})
		if err != nil {
			app.Logger().Warn("Failed to encode the presence list", slog.String("error", err.Error()))
		} else {
			realtimeNotifyCluster(app, clusterTopicRealtimePresence, clusterPayload)
		}
	}

	return presenceList
}

// realtimeCleanupClientPresence cleans up presence for a disconnected client and emits sync events
func realtimeCleanupClientPresence(app core.App, clientId string) {
	if app.Presence() == nil {
		return
	}

	tracked := app.Presence().SessionChannels(clientId)
	app.Presence().UntrackSession(clientId)

	for channel, tenantId := range tracked {
		realtimeSyncPresence(app, channel, tenantId)
	}
}

func realtimeTopicMessage(topic string, data []byte) subscriptions.Message {
	return subscriptions.Message{
		Id:   fmt.Sprintf("%d_%s", time.Now().UnixMilli(), security.RandomString(10)),
		Name: topic,
		Data: data,
	}
}

func realtimeNotifyCluster(app core.App, clusterTopic string, payload []byte) {
	if err := app.Cluster().Notify(clusterTopic, string(payload)); err != nil {
		app.Logger().Warn(
			"Failed to send a realtime message to the other nodes",
			slog.String("topic", clusterTopic),
			slog.String("error", err.Error()),
		)
	}
}

// realtimeReceiveClusterMessage dispatches a broadcast or presence message of
// another node to the local subscribers.
func realtimeReceiveClusterMessage(app core.App, topicPrefix string, msg cluster.Message) {
	if msg.NodeId == app.Cluster().NodeId() {
		return // already handled locally
	}

	message := realtimeClusterMessage{}
	if err := json.Unmarshal([]byte(msg.Payload), &message); err != nil {
		app.Logger().Warn("Invalid realtime cluster message", slog.String("error", err.Error()))
		return
	}

	topic := topicPrefix + message.Channel
	_ = realtimeDispatchToTopic(app, topic, message.Tenant, realtimeTopicMessage(topic, message.Data))
}

// realtimeDispatchToTopic delivers a message to the authenticated clients of
// the tenant that are subscribed to the topic.
func realtimeDispatchToTopic(app core.App, topic string, tenantId string, msg subscriptions.Message) error {
	chunks := app.SubscriptionsBroker().ChunkedClients(clientsChunkSize)
	if len(chunks) == 0 {
		return nil
	}

	group := new(errgroup.Group)

	for _, chunk := range chunks {
		group.Go(routine.SafeWrap(func() error {
			for _, client := range chunk {
				if client.HasSubscription(topic) || client.HasSubscription(topic+"/*") {
					clientAuth, _ := client.Get(RealtimeClientAuthKey).(*core.Record)
					clientTenant, _ := client.Get(RealtimeClientTenantKey).(string)
					if clientAuth == nil || clientTenant != tenantId {
						continue
					}

					c := client
					routine.FireAndForget(func() {
						c.Send(msg)
					})
				}
			}
			return nil
		}))
	}

	return group.Wait()
}
