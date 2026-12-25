package apis

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	validation "ganigeorgiev.com/pocketbase/ozzo-validation/v4"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/core/cluster"
	"github.com/AbdullahZaher/ruxbase/tools/hook"
	"github.com/AbdullahZaher/ruxbase/tools/picker"
	"github.com/AbdullahZaher/ruxbase/tools/router"
	"github.com/AbdullahZaher/ruxbase/tools/routine"
	"github.com/AbdullahZaher/ruxbase/tools/search"
	"github.com/AbdullahZaher/ruxbase/tools/subscriptions"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/spf13/cast"
	"golang.org/x/sync/errgroup"
)

// note: the chunk size is arbitrary chosen and may change in the future
const clientsChunkSize = 150

// RealtimeClientAuthKey is the name of the realtime client store key that holds its auth state.
const RealtimeClientAuthKey = "auth"

// RealtimeClientIPKey is the name of the realtime client store key
// that holds the IP of the client that initialized the realtime connection.
const RealtimeClientIPKey = "pbRealtimeClientIP"

// RealtimeClientTenantKey is the name of the realtime client store key that holds its active tenant ID.
const RealtimeClientTenantKey = "pbRealtimeClientTenant"

// RealtimeClientCursorKey is the name of the realtime client store key that holds a validated pending reconnect cursor.
const RealtimeClientCursorKey = "pbRealtimeClientCursor"

const (
	realtimeReplayRetention = 5 * time.Minute
	realtimeMaxReplayEvents = 100
	realtimeMaxCursorLen    = 128
	realtimeFutureSkewGrace = 5 * time.Second
)

var realtimeClientLocks sync.Map // clientId -> *sync.Mutex

func realtimeGetClientLock(clientId string) *sync.Mutex {
	v, ok := realtimeClientLocks.Load(clientId)
	if ok {
		return v.(*sync.Mutex)
	}
	mu := &sync.Mutex{}
	actual, _ := realtimeClientLocks.LoadOrStore(clientId, mu)
	return actual.(*sync.Mutex)
}

// bindRealtimeApi registers the realtime api endpoints.
func bindRealtimeApi(app core.App, rg *router.RouterGroup[*core.RequestEvent]) {
	sub := rg.Group("/realtime")
	sub.GET("", realtimeConnect).Bind(SkipSuccessActivityLog())
	sub.POST("", realtimeSetSubscriptions)

	bindRealtimeEvents(app)
	bindRealtimeClusterEvents(app)
}

func realtimeConnect(e *core.RequestEvent) error {
	// disable global write deadline for the SSE connection
	rc := http.NewResponseController(e.Response)
	writeDeadlineErr := rc.SetWriteDeadline(time.Time{})
	if writeDeadlineErr != nil {
		if !errors.Is(writeDeadlineErr, http.ErrNotSupported) {
			return e.InternalServerError("Failed to initialize SSE connection.", writeDeadlineErr)
		}

		// only log since there are valid cases where it may not be implement (e.g. httptest.ResponseRecorder)
		e.App.Logger().Warn("SetWriteDeadline is not supported, fallback to the default server WriteTimeout")
	}

	// create cancellable request
	cancelCtx, cancelRequest := context.WithCancel(e.Request.Context())
	defer cancelRequest()
	e.Request = e.Request.Clone(cancelCtx)

	e.Response.Header().Set("Content-Type", "text/event-stream")
	e.Response.Header().Set("Cache-Control", "no-store")
	// https://github.com/pocketbase/pocketbase/discussions/480#discussioncomment-3657640
	// https://nginx.org/en/docs/http/ngx_http_proxy_module.html#proxy_buffering
	e.Response.Header().Set("X-Accel-Buffering", "no")

	connectEvent := new(core.RealtimeConnectRequestEvent)
	connectEvent.RequestEvent = e
	connectEvent.IdleTimeout = 5 * time.Minute
	connectEvent.MaxTimeout = 30 * time.Minute
	if e.App.Cluster().Enabled() {
		// ruxbase: the client id starts with its node id so that the requests
		// received by the other nodes can be forwarded to it
		connectEvent.Client = subscriptions.NewDefaultClientWithIdPrefix(realtimeClientIdPrefix(e.App))
	} else {
		connectEvent.Client = subscriptions.NewDefaultClient()
	}

	// could be used as an optional cross-reference check in other API endpoints
	connectEvent.Client.Set(RealtimeClientIPKey, e.RealIP())

	return e.App.OnRealtimeConnectRequest().Trigger(connectEvent, func(ce *core.RealtimeConnectRequestEvent) error {
		// register new subscription client
		ce.App.SubscriptionsBroker().Register(ce.Client)
		defer func() {
			e.App.SubscriptionsBroker().Unregister(ce.Client.Id())
			realtimeCleanupClientPresence(e.App, ce.Client.Id())
			realtimeClientLocks.Delete(ce.Client.Id())
		}()

		// ruxbase: validate and store pending reconnect cursor BEFORE flushing PB_CONNECT
		// so a fast POST /api/realtime subscriber never races with cursor registration.
		lastEventId := ce.Request.Header.Get("Last-Event-ID")
		if lastEventId == "" {
			lastEventId = ce.Request.URL.Query().Get("lastEventId")
		}
		var pendingResyncMsg *subscriptions.Message
		if lastEventId != "" {
			pendingResyncMsg = realtimePrepareReconnectCursor(ce.Client, lastEventId)
		}

		ce.App.Logger().Debug("Realtime connection established", slog.String("clientId", ce.Client.Id()))

		// signalize established connection (aka. fire "connect" message)
		connectMsgEvent := new(core.RealtimeMessageEvent)
		connectMsgEvent.RequestEvent = ce.RequestEvent
		connectMsgEvent.Client = ce.Client
		connectMsgEvent.Message = &subscriptions.Message{
			Name: "PB_CONNECT",
			Data: []byte(`{"clientId":"` + ce.Client.Id() + `"}`),
		}
		connectMsgErr := ce.App.OnRealtimeMessageSend().Trigger(connectMsgEvent, func(me *core.RealtimeMessageEvent) error {
			err := me.Message.WriteSSE(me.Response, me.Client.Id())
			if err != nil {
				return err
			}
			return me.Flush()
		})
		if connectMsgErr != nil {
			ce.App.Logger().Debug(
				"Realtime connection closed (failed to deliver PB_CONNECT)",
				slog.String("clientId", ce.Client.Id()),
				slog.String("error", connectMsgErr.Error()),
			)
			return nil
		}

		if pendingResyncMsg != nil {
			err := pendingResyncMsg.WriteSSE(ce.Response, ce.Client.Id())
			if err == nil {
				err = ce.Flush()
			}
			// ruxbase: this pre-bind control bypasses the message hook to preserve its contract.
			if o := realtimeObserverFor(ce.App); o != nil {
				o.written(ce.Client.Id(), pendingResyncMsg, err)
			}
			if err != nil {
				return nil
			}
		}

		// start a max lifetime timer to prevent accumulating too much
		// connection resources and to allow the GC to run more regularly
		maxTimer := time.NewTimer(ce.MaxTimeout)
		defer maxTimer.Stop()

		// start an idle timer to keep track of inactive/forgotten connections
		idleTimer := time.NewTimer(ce.IdleTimeout)
		defer idleTimer.Stop()

		for {
			select {
			case <-maxTimer.C:
				cancelRequest()
			case <-idleTimer.C:
				cancelRequest()
			case msg, ok := <-ce.Client.Channel():
				if !ok {
					// channel is closed
					ce.App.Logger().Debug(
						"Realtime connection closed (closed channel)",
						slog.String("clientId", ce.Client.Id()),
					)
					return nil
				}

				msgEvent := new(core.RealtimeMessageEvent)
				msgEvent.RequestEvent = ce.RequestEvent
				msgEvent.Client = ce.Client
				msgEvent.Message = &msg
				msgErr := ce.App.OnRealtimeMessageSend().Trigger(msgEvent, func(me *core.RealtimeMessageEvent) error {
					err := me.Message.WriteSSE(me.Response, me.Client.Id())
					if err != nil {
						return err
					}
					return me.Flush()
				})
				if msgErr != nil {
					ce.App.Logger().Debug(
						"Realtime connection closed (failed to deliver message)",
						slog.String("clientId", ce.Client.Id()),
						slog.String("error", msgErr.Error()),
					)
					return nil
				}

				idleTimer.Stop()
				idleTimer.Reset(ce.IdleTimeout)
			case <-ce.Request.Context().Done():
				// connection is closed
				ce.App.Logger().Debug(
					"Realtime connection closed (cancelled request)",
					slog.String("clientId", ce.Client.Id()),
				)
				return nil
			}
		}
	})
}

type realtimeSubscribeForm struct {
	ClientId      string   `form:"clientId" json:"clientId"`
	Subscriptions []string `form:"subscriptions" json:"subscriptions"`
}

func (form *realtimeSubscribeForm) validate() error {
	return validation.ValidateStruct(form,
		validation.Field(&form.ClientId, validation.Required, validation.Length(1, 255)),
		validation.Field(&form.Subscriptions,
			validation.Length(0, 1000),
			validation.Each(validation.Length(0, 2500)),
		),
	)
}

// note: in case of reconnect, clients will have to resubmit all subscriptions again
func realtimeSetSubscriptions(e *core.RequestEvent) error {
	form := new(realtimeSubscribeForm)

	err := e.BindBody(form)
	if err != nil {
		return e.BadRequestError("", err)
	}

	err = form.validate()
	if err != nil {
		return e.BadRequestError("", err)
	}

	// find subscription client
	client, err := e.App.SubscriptionsBroker().ClientById(form.ClientId)
	if err != nil {
		// ruxbase: the client could be connected to another app instance (node)
		if nodeId, ok := shouldForwardToClientNode(e, form.ClientId); ok {
			body, marshalErr := json.Marshal(form)
			if marshalErr != nil {
				return e.InternalServerError("", marshalErr)
			}

			forwardErr := forwardRequestWithin(e, nodeId, body, "application/json", forwardSubscribeTimeout) // ruxbase
			if errors.Is(forwardErr, errForwardTimeout) {
				// ruxbase: the owning node is alive and may still be replaying; this is not an unknown client
				return e.Error(http.StatusServiceUnavailable, "The node holding this connection did not answer in time, reconnect and subscribe again.", forwardErr)
			}

			return forwardErr
		}

		return e.NotFoundError("Missing or invalid client id.", err)
	}

	// for now allow only guest->auth upgrades and any other auth change is forbidden
	clientAuth, _ := client.Get(RealtimeClientAuthKey).(*core.Record)
	if clientAuth != nil && !isSameAuth(clientAuth, e.Auth) {
		return e.ForbiddenError("The current and the previous request authorization don't match.", nil)
	}

	event := new(core.RealtimeSubscribeRequestEvent)
	event.RequestEvent = e
	event.Client = client
	event.Subscriptions = form.Subscriptions

	return e.App.OnRealtimeSubscribeRequest().Trigger(event, func(e *core.RealtimeSubscribeRequestEvent) error {
		mu := realtimeGetClientLock(e.Client.Id())
		mu.Lock()
		defer mu.Unlock()

		// ruxbase: re-verify guest->auth / same-auth invariant atomically under the per-client lock
		// to prevent TOCTOU races between concurrent POST /api/realtime requests.
		lockedAuth, _ := e.Client.Get(RealtimeClientAuthKey).(*core.Record)
		if lockedAuth != nil && !isSameAuth(lockedAuth, e.Auth) {
			return e.ForbiddenError("The current and the previous request authorization don't match.", nil)
		}

		// ruxbase: validate the current credential, membership and tenant
		// status with the same authoritative check used at delivery time.
		activeTenant := ephemeralTenant(e.RequestEvent)
		if activeTenant != "" && !ephemeralSenderAllowed(e.RequestEvent, activeTenant) {
			return e.ForbiddenError("Invalid or unauthorized tenant context.", nil)
		}

		// update auth state
		e.Client.Set(RealtimeClientAuthKey, e.Auth)
		e.Client.Set(RealtimeClientTenantKey, activeTenant)

		// unsubscribe from any previous existing subscriptions
		e.Client.Unsubscribe()

		// ruxbase: a reconnecting client holds back live frames until its replay is queued.
		pendingCursor, _ := e.Client.Get(RealtimeClientCursorKey).(string)
		e.Client.Unset(realtimeClientPruneBaselineKey)
		if pendingCursor == "" && !realtimeFromReplication(e.App) {
			baseline, err := realtimePruneBaseline(e.App, e.Subscriptions)
			if err != nil {
				e.Client.Discard()
				return e.InternalServerError("Unable to establish realtime recovery baseline.", err)
			}
			e.Client.Set(realtimeClientPruneBaselineKey, baseline)
		}
		var gate *realtimeGate
		if pendingCursor != "" && len(e.Subscriptions) > 0 && !realtimeFromReplication(e.App) {
			var gateErr error
			if gate, gateErr = realtimeBeginGate(e.App, e.Client); gateErr != nil {
				e.App.Logger().Warn("Realtime replay fence unavailable", slog.String("error", gateErr.Error()))
			}
		}

		// ruxbase: bound duplicate suppression is local to this subscription binding.
		e.Client.Set(realtimeClientRecentJournalKey, cluster.NewEventsDeduplicator(subscriptions.DefaultChannelBufferSize))
		e.Client.Subscribe(e.Subscriptions...)
		if gate != nil {
			if fenceErr := gate.setFence(); fenceErr != nil {
				e.App.Logger().Warn("Realtime replay fence unavailable", slog.String("error", fenceErr.Error()))
			}
		}

		e.App.Logger().Debug(
			"Realtime subscriptions updated",
			slog.String("clientId", e.Client.Id()),
			// ruxbase: subscription options can contain request header values.
			slog.Int("subscriptionCount", len(e.Subscriptions)),
		)

		// ruxbase: consume any pending reconnect cursor once auth, tenant, and subscriptions are bound
		if pendingCursor != "" {
			e.Client.Unset(RealtimeClientCursorKey)
		}

		err := execAfterSuccessTx(true, e.App, func() error {
			defer gate.release(e.App, e.Client)
			// ruxbase: qualification-only observation of the authenticated binding
			if o := realtimeObserverFor(e.App); o != nil {
				o.bound(e.Client, e.Auth, activeTenant, e.Subscriptions)
			}
			if pendingCursor != "" && len(e.Subscriptions) > 0 {
				realtimeReplayCursorForClient(e.App, e.Client, pendingCursor)
			}
			return e.NoContent(http.StatusNoContent)
		})
		if err != nil {
			gate.release(e.App, e.Client)
		}
		return err
	})
}

// realtimeUpdateClientsAuth updates the auth state of all clients related to the provided authRecord.
//
// Realtime connections has short lifetime by design, but to minimize abuse
// if the new record has a different tokenKey (e.g. in case of password reset)
// the auth state of the related realtime connections is also cleared
// (aka. they remain active but unauthenticated, allowing to reauthenicate with the next subscription).
func realtimeUpdateClientsAuth(app core.App, authRecord *core.Record) error {
	chunks := app.SubscriptionsBroker().ChunkedClients(clientsChunkSize)

	group := new(errgroup.Group)

	for _, chunk := range chunks {
		group.Go(routine.SafeWrap(func() error {
			for _, client := range chunk {
				clientAuth, _ := client.Get(RealtimeClientAuthKey).(*core.Record)
				if clientAuth != nil &&
					clientAuth.Id == authRecord.Id &&
					clientAuth.Collection().Name == authRecord.Collection().Name {
					if clientAuth.TokenKey() != authRecord.TokenKey() {
						client.Unset(RealtimeClientAuthKey)
					} else {
						client.Set(RealtimeClientAuthKey, authRecord)
					}
				}
			}

			return nil
		}))
	}

	return group.Wait()
}

// realtimeUnsetClientsAuthByRecordModelOrProxy unsets the auth state of all clients that have the provided auth model.
func realtimeUnsetClientsAuthByRecordModelOrProxy(app core.App, authModel core.Model) error {
	chunks := app.SubscriptionsBroker().ChunkedClients(clientsChunkSize)

	group := new(errgroup.Group)

	for _, chunk := range chunks {
		group.Go(routine.SafeWrap(func() error {
			for _, client := range chunk {
				clientAuth, _ := client.Get(RealtimeClientAuthKey).(*core.Record)
				if clientAuth != nil &&
					clientAuth.Id == authModel.PK() &&
					clientAuth.Collection().Name == authModel.TableName() {
					client.Unset(RealtimeClientAuthKey)
				}
			}

			return nil
		}))
	}

	return group.Wait()
}

// realtimeUnsetClientsAuthByCollection unsets the auth state of all authenticated clients related to the collection.
func realtimeUnsetClientsAuthByCollection(app core.App, collection *core.Collection) error {
	chunks := app.SubscriptionsBroker().ChunkedClients(clientsChunkSize)

	group := new(errgroup.Group)

	for _, chunk := range chunks {
		group.Go(routine.SafeWrap(func() error {
			for _, client := range chunk {
				clientAuth, _ := client.Get(RealtimeClientAuthKey).(*core.Record)
				if clientAuth != nil && clientAuth.Collection().Name == collection.Name {
					client.Unset(RealtimeClientAuthKey)
				}
			}

			return nil
		}))
	}

	return group.Wait()
}

// realtimeUnsetClientsAuthById unsets the auth state of all clients matching the given collection name and record ID.
func realtimeUnsetClientsAuthById(app core.App, collectionName string, recordId string) error {
	chunks := app.SubscriptionsBroker().ChunkedClients(clientsChunkSize)

	group := new(errgroup.Group)

	for _, chunk := range chunks {
		group.Go(routine.SafeWrap(func() error {
			for _, client := range chunk {
				clientAuth, _ := client.Get(RealtimeClientAuthKey).(*core.Record)
				if clientAuth != nil &&
					clientAuth.Id == recordId &&
					clientAuth.Collection().Name == collectionName {
					client.Unset(RealtimeClientAuthKey)
				}
			}

			return nil
		}))
	}

	return group.Wait()
}

func bindRealtimeEvents(app core.App) {
	// reset the clients auth on collection secret change
	// (@todo with the future tracking of old collections data consider replacing with *AfterUpdateSuccess to account for transaction rollback)
	app.OnCollectionUpdate().Bind(&hook.Handler[*core.CollectionEvent]{
		Func: func(e *core.CollectionEvent) error {
			if !e.Collection.IsAuth() {
				return e.Next()
			}

			cached, _ := e.App.FindCachedCollectionByNameOrId(e.Collection.Id)

			if err := e.Next(); err != nil {
				return err
			}

			if cached != nil && cached.AuthToken.Secret != e.Collection.AuthToken.Secret {
				// ruxbase: the clients of the other app instances (nodes) too
				realtimeNotifyAuthCollectionChange(e.App, e.Collection.Name)

				if err := realtimeUnsetClientsAuthByCollection(e.App, e.Collection); err != nil {
					app.Logger().Warn(
						"Failed to remove client(s) associated to the changed auth collection",
						slog.String("collectionName", e.Collection.Name),
						slog.String("error", err.Error()),
					)
				}
			}

			return nil
		},
		Priority: -99,
	})

	// unset the clients auth on auth collection delete
	app.OnCollectionAfterDeleteSuccess().Bind(&hook.Handler[*core.CollectionEvent]{
		Func: func(e *core.CollectionEvent) error {
			if e.Collection.IsAuth() {
				if err := realtimeUnsetClientsAuthByCollection(e.App, e.Collection); err != nil {
					app.Logger().Warn(
						"Failed to remove client(s) associated to the deleted auth collection",
						slog.String("collectionName", e.Collection.Name),
						slog.String("error", err.Error()),
					)
				}
			}

			return e.Next()
		},
		Priority: -99,
	})

	// update the clients that has auth record association
	app.OnModelAfterUpdateSuccess().Bind(&hook.Handler[*core.ModelEvent]{
		Func: func(e *core.ModelEvent) error {
			authRecord := realtimeResolveRecord(e.App, e.Model, core.CollectionTypeAuth)
			if authRecord != nil {
				if err := realtimeUpdateClientsAuth(e.App, authRecord); err != nil {
					app.Logger().Warn(
						"Failed to update client(s) associated to the updated auth record",
						slog.Any("id", authRecord.Id),
						slog.String("collectionName", authRecord.Collection().Name),
						slog.String("error", err.Error()),
					)
				}
				// ruxbase: notify cluster nodes of auth update / tokenKey rotation
				realtimeNotifyAuthRevoke(e.App, authRecord.Collection().Name, authRecord.Id)
			}

			return e.Next()
		},
		Priority: -99,
	})

	// remove the client(s) associated to the deleted auth model
	// (note: works also with custom model for backward compatibility)
	app.OnModelAfterDeleteSuccess().Bind(&hook.Handler[*core.ModelEvent]{
		Func: func(e *core.ModelEvent) error {
			collection := realtimeResolveRecordCollection(e.App, e.Model)
			if collection != nil && collection.IsAuth() {
				if err := realtimeUnsetClientsAuthByRecordModelOrProxy(e.App, e.Model); err != nil {
					app.Logger().Warn(
						"Failed to remove client(s) associated to the deleted auth model",
						slog.Any("id", e.Model.PK()),
						slog.String("collectionName", e.Model.TableName()),
						slog.String("error", err.Error()),
					)
				}
				// ruxbase: notify cluster nodes of auth model deletion
				realtimeNotifyAuthRevoke(e.App, collection.Name, fmt.Sprint(e.Model.PK()))
			}

			return e.Next()
		},
		Priority: -99,
	})

	// ruxbase: post-commit record fan-out is owned by bindRealtimeClusterEvents
	// so journaling and local/remote delivery cannot run in independent hooks.

	// ruxbase: name the pre-authorized delete messages after the deleting transaction (its xid is stored
	// with the journal row), so that a later delete of a recreated record id can neither join nor consume
	// an earlier one that the release loop has not delivered yet.
	// Bound on the model hook so that deletes through custom models are covered too.
	app.OnModelDeleteExecute().Bind(&hook.Handler[*core.ModelEvent]{
		Func: func(e *core.ModelEvent) error {
			if realtimeFromReplication(e.App) || e.App.SubscriptionsBroker().TotalClients() == 0 {
				return e.Next()
			}
			collection := realtimeResolveRecordCollection(e.App, e.Model)
			if collection == nil {
				return e.Next()
			}
			if e.App.TxInfo() != nil {
				return realtimeDeleteAndSeal(app, e, collection)
			}

			// A custom model delete has no transaction of its own: open one, so that the row
			// removal, its journal row and the sealed messages share one transaction id.
			original := e.App
			defer func() { e.App = original }()
			return original.RunInTransaction(func(tx core.App) error {
				e.App = tx
				return realtimeDeleteAndSeal(app, e, collection)
			})
		},
		Priority: 999, // inside the delete transaction, right around the row removal
	})

	// delete: dry cache
	app.OnModelDelete().Bind(&hook.Handler[*core.ModelEvent]{
		Func: func(e *core.ModelEvent) error {
			// ruxbase: broadcasted from the replication events
			if realtimeFromReplication(e.App) {
				return e.Next()
			}

			record := realtimeResolveRecord(e.App, e.Model, "")
			if record != nil {
				// note: use the outside scoped app instance for the access checks so that the API rules
				// are performed out of the delete transaction ensuring that they would still work even if
				// a cascade-deleted record's API rule relies on an already deleted parent record
				canAccess, stored, reads, done := realtimeDeleteAccessCheck(app, e.App, record)
				defer done()
				// ruxbase: without a verified stored row nothing is pre-authorized; the release
				// path evaluates the delete after the commit, as other instances do
				if stored == nil {
					return e.Next()
				}
				err := realtimeBroadcastRecordWithDecision(e.App, "delete", stored, true, canAccess, "", reads)
				if err != nil {
					app.Logger().Debug(
						"Failed to dry cache record delete",
						slog.String("id", record.Id),
						slog.String("collectionName", record.Collection().Name),
						slog.String("error", err.Error()),
					)
				}
			}

			return e.Next()
		},
		Priority: 99, // execute as later as possible
	})

	// delete: failure (ruxbase: success is handled after the journal attempt)
	app.OnModelAfterDeleteError().Bind(&hook.Handler[*core.ModelErrorEvent]{
		Func: func(e *core.ModelErrorEvent) error {
			record := realtimeResolveRecord(e.App, e.Model, "")
			if record != nil {
				err := realtimeUnsetDryCacheKey(e.App, getDryCacheKey("delete", record))
				if err != nil {
					app.Logger().Debug(
						"Failed to cleanup after broadcast record delete failure",
						slog.String("id", record.Id),
						slog.String("collectionName", record.Collection().Name),
						slog.String("error", err.Error()),
					)
				}
			}

			return e.Next()
		},
		Priority: -99,
	})
}

// realtimeDeleteCheckTimeout bounds each access check of a delete that runs in a transaction: it can
// queue behind a lock that waits for that same transaction, which the database cannot detect. After the
// first check that times out the remaining ones fail at once; their clients are disconnected and resume
// from their last event.
const realtimeDeleteCheckTimeout = 10 * time.Second

// ruxbase: realtimeDeleteAccessCheck returns the access check of a delete, the stored row to prepare
// its messages from (see realtimeStoredForDelete), the committed reads of its messages and the release
// function of the check.
// The check runs outside of the delete transaction and, when the delete already holds a connection, on
// the reserved pool. The transaction app is asked for it because the app the hooks were bound with can
// hide the method (ruxbase.PocketBase embeds only the core.App interface).
func realtimeDeleteAccessCheck(app, eventApp core.App, deleted *core.Record) (realtimeAccessCheck, *core.Record, realtimeReads, func()) {
	plain := func(record *core.Record, requestInfo *core.RequestInfo, rule *string) (bool, error) {
		return realtimeCheckRecordAccess(app, record, requestInfo, rule)
	}

	source, ok := eventApp.(interface{ ReservedReadApp() (core.App, error) })
	// the subscriber has to pass the rules for the stored row and for the content read from it
	prepare := func(readApp core.App, current realtimeAccessCheck) (realtimeAccessCheck, *core.Record) {
		stored, snapshot, changed := realtimeStoredForDelete(app, readApp, eventApp, deleted)
		if changed {
			return realtimeChangedDeleteAccessCheck(readApp, snapshot, current), stored
		}
		return realtimeContentAccessCheck(readApp, snapshot, current), stored
	}
	outer := func(read func(core.App)) { read(app) }
	if eventApp.TxInfo() == nil || !ok {
		check, stored := prepare(app, plain)
		return check, stored, outer, func() {}
	}
	reserved, err := source.ReservedReadApp()
	if err != nil {
		app.Logger().Warn("Failed to open the reserved connections", slog.String("error", err.Error()))
		check, stored := prepare(app, plain)
		return check, stored, outer, func() {}
	}

	ctx, cancel := context.WithCancel(reserved.Context())
	checkApp := reserved.WithContext(ctx)

	committed := func(record *core.Record, requestInfo *core.RequestInfo, rule *string) (bool, error) {
		return realtimeCheckRecordAccess(checkApp, record, requestInfo, rule)
	}

	timer := time.AfterFunc(realtimeDeleteCheckTimeout, cancel)
	defer timer.Stop()
	content, stored := prepare(checkApp, committed)

	check := func(record *core.Record, requestInfo *core.RequestInfo, rule *string) (bool, error) {
		timer := time.AfterFunc(realtimeDeleteCheckTimeout, cancel)
		defer timer.Stop()
		return content(record, requestInfo, rule)
	}

	reads := func(read func(core.App)) {
		timer := time.AfterFunc(realtimeDeleteCheckTimeout, cancel)
		defer timer.Stop()
		read(checkApp)
	}

	return check, stored, reads, cancel
}

// ruxbase: realtimeHasSubscribers reports whether any client is subscribed to the record.
func realtimeHasSubscribers(app, txApp core.App, record *core.Record) bool {
	collection := record.Collection()
	if current, _, err := realtimeCurrentCollection(txApp, collection); err == nil && current != nil {
		collection = current
	}
	prefixes := realtimeSubscriptionPrefixes(realtimeSubscriptionRuleMap(collection, record.Id))

	for _, client := range app.SubscriptionsBroker().Clients() {
		if realtimeClientHasPrefix(client, prefixes) {
			return true
		}
	}

	return false
}

// ruxbase: realtimeStoredForDelete returns the deleted row as it is stored, so that the prepared
// messages carry only what the access rules are checked against and never unsaved or stale values
// of the model, together with its snapshot. It returns nil when nothing can be prepared before the commit: no client is
// subscribed (a client that subscribes during the delete is served after it) or the row cannot
// be read. changed reports that the deleting transaction wrote the row before removing it.
func realtimeStoredForDelete(app, readApp, txApp core.App, deleted *core.Record) (stored *core.Record, snapshot string, changed bool) {
	if !realtimeHasSubscribers(app, txApp, deleted) {
		return nil, "", false
	}

	collection := deleted.Collection()
	pending, err := realtimeRecordSnapshot(txApp, collection, deleted.Id)
	if err != nil {
		return nil, "", false
	}
	if txApp.TxInfo() != nil {
		committed, err := realtimeRecordSnapshot(readApp, collection, deleted.Id)
		if err != nil {
			return nil, "", false
		}
		changed = committed != pending
		if changed && realtimeSnapshotTenant(committed) != realtimeSnapshotTenant(pending) {
			return nil, "", false
		}
	}

	if current, _, err := realtimeCurrentCollection(txApp, collection); err == nil && current != nil {
		collection = current
	}
	stored, err = realtimeCapturedRecord(collection, pending)
	if err != nil {
		return nil, "", false
	}
	// fields that the model never loaded stay omitted, as for the other events
	if unloaded := realtimeBindRecord(deleted, collection).GetRaw(realtimeUnloadedFieldsKey); unloaded != nil {
		stored.SetRaw(realtimeUnloadedFieldsKey, unloaded)
	}
	if changed {
		stored.SetRaw(realtimeChangedKey, true)
	}

	return stored, pending, changed
}

// resolveRecord converts *if possible* the provided model interface to a Record.
// This is usually helpful if the provided model is a custom Record model struct.
func realtimeResolveRecord(app core.App, model core.Model, optCollectionType string) *core.Record {
	var record *core.Record
	switch m := model.(type) {
	case *core.Record:
		record = m
	case core.RecordProxy:
		record = m.ProxyRecord()
	}

	if record != nil {
		if optCollectionType == "" || record.Collection().Type == optCollectionType {
			return record
		}
		return nil
	}

	tblName := model.TableName()

	// skip Log model checks
	if tblName == core.LogsTableName {
		return nil
	}

	// check if it is custom Record model struct
	collection, _ := app.FindCachedCollectionByNameOrId(tblName)
	if collection != nil && (optCollectionType == "" || collection.Type == optCollectionType) {
		if id, ok := model.PK().(string); ok {
			record, _ = app.FindRecordById(collection, id)
		}
	}

	return record
}

// realtimeResolveRecordCollection extracts *if possible* the Collection model from the provided model interface.
// This is usually helpful if the provided model is a custom Record model struct.
func realtimeResolveRecordCollection(app core.App, model core.Model) (collection *core.Collection) {
	switch m := model.(type) {
	case *core.Record:
		return m.Collection()
	case core.RecordProxy:
		return m.ProxyRecord().Collection()
	default:
		// check if it is custom Record model struct
		collection, err := app.FindCachedCollectionByNameOrId(model.TableName())
		if err == nil {
			return collection
		}
	}

	return nil
}

// recordData represents the broadcasted record subscrition message data.
type recordData struct {
	Record any    `json:"record"` /* map or core.Record */
	Action string `json:"action"`
}

// realtimeBroadcastStoredRecord broadcasts a create or update of a loaded row.
func realtimeBroadcastStoredRecord(app core.App, action string, stored realtimeStoredRecord, cursor string) error {
	canAccess := realtimeCommittedContentAccessCheck(app, stored.snapshot, func(record *core.Record, requestInfo *core.RequestInfo, rule *string) (bool, error) {
		return realtimeCheckRecordAccess(app, record, requestInfo, rule)
	})

	deliver, err := realtimeStoredRecordDeliverer(app, action, stored.record, false, canAccess, cursor, nil, nil, stored.snapshot)
	if err != nil || deliver.commit == nil {
		return err
	}
	return realtimeFanOut(app, []realtimeClientDelivery{deliver}, false)
}

// realtimeBroadcastRecordWithAccessCheck is similar to realtimeBroadcastRecord
// but with a custom record access check function
// (eg. for a deleted record snapshot received from another app instance).
//
// ruxbase: the client-independent preparation and the per-client delivery are
// separate (realtimeRecordDeliverer) so that the journal release loop can fan a
// batch of rows out with every client seeing them in journal order.
func realtimeBroadcastRecordWithAccessCheck(
	app core.App,
	action string,
	record *core.Record,
	dryCache bool,
	canAccess func(record *core.Record, requestInfo *core.RequestInfo, rule *string) bool,
	cursor string,
) error {
	return realtimeBroadcastRecordWithDecision(app, action, record, dryCache, realtimeAccessFromBool(canAccess), cursor, nil)
}

func realtimeBroadcastRecordWithDecision(
	app core.App,
	action string,
	record *core.Record,
	dryCache bool,
	canAccess realtimeAccessCheck,
	cursor string,
	reads realtimeReads,
) error {
	deliver, err := realtimeRecordDeliverer(app, action, record, dryCache, canAccess, cursor, nil, reads)
	if err != nil || deliver.commit == nil {
		return err
	}
	return realtimeFanOut(app, []realtimeClientDelivery{deliver}, false)
}

// realtimeClientDelivery performs one prepared broadcast for one client in two
// phases. prepare does the client-specific reads (authorization, rule checks,
// message building) and has no ordering requirement, so the rows of a batch are
// prepared concurrently; commit rechecks the delivery authorization immediately
// before queueing and runs strictly in journal order. prepare may be nil.
type realtimeClientDelivery struct {
	prepare func(client subscriptions.Client) []realtimeFrame
	commit  func(client subscriptions.Client, frames []realtimeFrame)
	// collectionID is the collection a failed delivery is recorded against.
	collectionID string
}

// realtimeFrame is a message prepared for one client and one subscription.
type realtimeFrame struct {
	resync string // ruxbase: see realtimePendingDelivery
	msg    subscriptions.Message
	auth   realtimeAuthStamp
	tenant string
	sub    string
}

// run performs both phases back to back for one client.
func (d realtimeClientDelivery) run(client subscriptions.Client) {
	var frames []realtimeFrame
	if d.prepare != nil {
		frames = d.prepare(client)
	}
	d.commit(client, frames)
}

// realtimePrepareBudget is half the database pool (at least 2).
func realtimePrepareBudget(app core.App) int {
	if db, ok := app.ConcurrentDB().(*dbx.DB); ok && db.DB() != nil {
		if n := db.DB().Stats().MaxOpenConnections; n > 0 {
			return max(n/2, 2)
		}
	}
	return 4
}

// realtimeFanOutPrepareConcurrency bounds the concurrent prepares of one client.
const realtimeFanOutPrepareConcurrency = 8

// realtimeFanOutSequential runs the deliveries one client after another.
func realtimeFanOutSequential(clients map[string]subscriptions.Client, deliveries []realtimeClientDelivery) error {
	var failed error
	for _, client := range clients {
		err := routine.SafeWrap(func() error {
			for _, delivery := range deliveries {
				delivery.run(client)
			}
			return nil
		})()
		if err != nil {
			// A failed delivery is not a denial: stop this stream.
			client.Discard()
			failed = err
		}
	}
	return failed
}

// realtimeFanOut runs the prepared deliveries for every connected client. The
// clients are processed in parallel; each client sees the commits in the given
// order, which is what keeps its stream in journal order.
//
// With fine set, the clients are spread over all CPUs instead of being grouped
// in chunks of clientsChunkSize, and the prepare phases of one client's rows run
// concurrently: the ordered release of the journal delivers one batch at a time,
// so this is where its throughput comes from. The commit phase (the final
// authorization recheck and the queueing) stays sequential and in order.
func realtimeFanOut(app core.App, deliveries []realtimeClientDelivery, fine bool) error {
	if len(deliveries) == 0 {
		return nil
	}
	broker := app.SubscriptionsBroker()
	total := broker.TotalClients()
	if total == 0 {
		return nil // no subscribers
	}
	if app.TxInfo() != nil {
		// ruxbase: a transaction has one connection, which cannot run the queries of several
		// clients at once
		return realtimeFanOutSequential(broker.Clients(), deliveries)
	}
	if fine && len(deliveries) == 1 {
		// Single-row release is typically dominated by per-client database reads,
		// not CPU work. CPU-sized chunks serialize independent subscriptions.
		// Bound full per-client prepare+commit work by the existing database
		// budget, and wait for every client before advancing the journal.
		// Never share authorization or prepared frames between clients.
		group := new(errgroup.Group)
		group.SetLimit(realtimePrepareBudget(app))
		for _, client := range broker.Clients() {
			group.Go(func() error {
				err := routine.SafeWrap(func() error {
					deliveries[0].run(client)
					return nil
				})()
				if err != nil {
					// A failed delivery is not a denial. Stop this stream
					// before a later cursor can hide the missing event.
					client.Discard()
				}
				return err
			})
		}
		return group.Wait()
	}
	size := clientsChunkSize
	if per := (total + runtime.GOMAXPROCS(0) - 1) / runtime.GOMAXPROCS(0); fine && per < size {
		size = max(per, 1)
	}
	// The prepare phases share a budget of half the database pool so that a
	// burst of concurrent prepares cannot starve the writers and the commits.
	budget := make(chan struct{}, realtimePrepareBudget(app))
	group := new(errgroup.Group)
	for _, chunk := range broker.ChunkedClients(size) {
		group.Go(routine.SafeWrap(func() error {
			var clientErrors error
			for _, client := range chunk {
				if !fine || len(deliveries) == 1 {
					for _, d := range deliveries {
						d.run(client)
					}
					continue
				}
				frames := make([][]realtimeFrame, len(deliveries))
				var wg sync.WaitGroup
				prepareErrors := make([]error, len(deliveries))
				sem := make(chan struct{}, realtimeFanOutPrepareConcurrency)
				for i, d := range deliveries {
					if d.prepare == nil {
						continue
					}
					wg.Add(1)
					sem <- struct{}{}
					go func() {
						defer wg.Done()
						defer func() { <-sem }()
						defer func() {
							if r := recover(); r != nil {
								// Publish the failure before invoking the existing gap recorder.
								// Each worker owns its index; the reader waits for all workers.
								prepareErrors[i] = fmt.Errorf("realtime batch preparation failed")
								app.Cluster().AddRealtimeFailure()
								if d.collectionID != "" {
									realtimeRecordReplayGap(app, d.collectionID)
								}
								app.Logger().Warn("Realtime delivery preparation failed", slog.Any("panic", r), slog.String("stack", string(debug.Stack())))
							}
						}()
						budget <- struct{}{}
						defer func() { <-budget }()
						frames[i] = d.prepare(client)
					}()
				}
				wg.Wait()
				if err := errors.Join(prepareErrors...); err != nil {
					// Do not queue any part of an incompletely prepared batch.
					// Later rows must not conceal a missing event behind a newer
					// cursor. Other clients in the chunk are independent.
					client.Discard()
					clientErrors = errors.Join(clientErrors, err)
					continue
				}
				err := routine.SafeWrap(func() error {
					for i, d := range deliveries {
						d.commit(client, frames[i])
					}
					return nil
				})()
				if err != nil {
					client.Discard()
					clientErrors = errors.Join(clientErrors, err)
				}
			}
			return clientErrors
		}))
	}
	return group.Wait()
}

// realtimeRecordDeliverer prepares the broadcast of one record with the current
// definition of its collection.
func realtimeRecordDeliverer(
	app core.App,
	action string,
	record *core.Record,
	dryCache bool,
	canAccess realtimeAccessCheck,
	cursor string,
	order *realtimeJournalKey,
	reads realtimeReads,
) (realtimeClientDelivery, error) {
	return realtimeStoredRecordDeliverer(app, action, record, dryCache, canAccess, cursor, order, reads, "")
}

// ruxbase: realtimeStoredRecordDeliverer is realtimeRecordDeliverer for a record
// built from the captured snapshot of its row ("" when unknown).
func realtimeStoredRecordDeliverer(
	app core.App,
	action string,
	record *core.Record,
	dryCache bool,
	canAccess realtimeAccessCheck,
	cursor string,
	order *realtimeJournalKey,
	reads realtimeReads,
	snapshot string,
) (realtimeClientDelivery, error) {
	collection := record.Collection()
	if collection == nil {
		return realtimeClientDelivery{}, errors.New("[broadcastRecord] Record collection not set")
	}

	// ruxbase: bind to the current collection definition
	current, exists, err := realtimeCurrentCollection(app, collection)
	if err != nil {
		return realtimeUndecidedDelivery(app, record, err), nil
	}

	return realtimeBoundRecordDeliverer(app, action, getDryCacheKey(action, record), realtimeBindRecord(record, current), exists, dryCache, canAccess, cursor, order, realtimeJournalTransaction(order), reads, snapshot)
}

// realtimeBoundRecordDeliverer prepares everything of the broadcast that does not
// depend on the client. The record must be bound to the current collection.
// A collection that doesn't exist anymore is delivered to superusers only.
func realtimeBoundRecordDeliverer(
	app core.App,
	action string,
	dryCacheKey string,
	record *core.Record,
	exists bool,
	dryCache bool,
	canAccess realtimeAccessCheck,
	cursor string,
	order *realtimeJournalKey,
	transaction string,
	reads realtimeReads,
	snapshot string,
) (realtimeClientDelivery, error) {
	collection := record.Collection()

	subscriptionRuleMap := realtimeSubscriptionRuleMap(collection, record.Id)
	if !exists {
		for prefix := range subscriptionRuleMap {
			subscriptionRuleMap[prefix] = nil
		}
	}

	// ruxbase: authorization must be fresh for each delivery, not shared
	// across connections or subscriptions in the same broadcast.
	recordTenant := record.GetString(core.TenantIdField)

	// ruxbase: the guests with the same subscription options share the access check
	canAccess = memoizeRealtimeGuestAccessCheck(canAccess)

	prefixes := realtimeSubscriptionPrefixes(subscriptionRuleMap)
	prepare := func(client subscriptions.Client) []realtimeFrame {
		// ruxbase: filter by in-memory subscriptions FIRST to avoid O(total_clients) DB queries.
		// One union lookup is empty exactly when every per-prefix lookup is, with one lock and one map.
		if !realtimeClientHasPrefix(client, prefixes) {
			return nil
		}
		if dryCache {
			// ruxbase: this client was eligible when the delete was authorized (nothing to release if it
			// was denied). A client that subscribes only later has no mark and is served from the snapshot.
			realtimeInitDryCache(client, dryCacheKey)
		}

		// ruxbase: for tenant-scoped records, reject unauthenticated guests and sessions
		// explicitly bound to a different tenant in memory BEFORE hitting the database.
		storedAuth, _ := client.Get(RealtimeClientAuthKey).(*core.Record)
		if record.Collection().IsTenantScoped() && recordTenant == "" && (storedAuth == nil || !storedAuth.IsSuperuser()) {
			return nil
		}
		if recordTenant != "" {
			if storedAuth == nil {
				return nil
			}
			if !storedAuth.IsSuperuser() {
				clientTenant, _ := client.Get(RealtimeClientTenantKey).(string)
				if clientTenant != "" && clientTenant != recordTenant {
					return nil
				}
			}
		}

		var frames []realtimeFrame
		for prefix, rule := range subscriptionRuleMap {
			subs := client.Subscriptions(prefix)
			if len(subs) == 0 {
				continue
			}

			for sub, options := range subs {
				// ruxbase: a delete reads the identity of before its transaction
				var clientAuth *core.Record
				var authorized bool
				reads.on(app, func(readApp core.App) {
					clientAuth, authorized = realtimeRefreshClientAuthForTenant(readApp, client, recordTenant)
				})
				if !authorized {
					continue
				}
				auth := realtimeSessionStamp(clientAuth)
				eventId := cursor
				if eventId == "" {
					eventId = realtimeUnbackedCursor()
				}
				msg, ok, accessErr := realtimeBuildRecordMessage(
					app,
					collection,
					record,
					clientAuth,
					sub,
					options,
					rule,
					action,
					eventId,
					canAccess,
					reads,
					snapshot,
				)
				// ruxbase: the access to a deleted record can't be established: tell the client
				// instead of delivering it or dropping it silently
				if action == "delete" && errors.Is(accessErr, errRealtimeSnapshotIncomplete) {
					frames = append(frames, realtimeFrame{msg: realtimeDeleteResync(collection, order), auth: auth, tenant: recordTenant, sub: sub, resync: collection.Id})
					continue
				}
				if accessErr != nil {
					// ruxbase: a database failure is not a denial. Withholding the event while the
					// stream stays open would let the next event carry this client's cursor past it.
					// Close the stream so the client resumes from its last parsed cursor (R05-C).
					realtimeAccessFailure(app, record, accessErr)
					client.Discard()
					return nil
				}
				if !ok {
					continue
				}

				// ruxbase: qualification-only provenance (no-op unless the observer is bound)
				realtimeTagLive(app, &msg, collection.Id, record.Id, action)
				if order != nil {
					msg.Order = order
				}
				frames = append(frames, realtimeFrame{msg: msg, auth: auth, tenant: recordTenant, sub: sub})
			}
		}
		return frames
	}
	commit := func(client subscriptions.Client, frames []realtimeFrame) {
		for i := range frames {
			fr := &frames[i]
			if dryCache {
				realtimeAppendDryCache(client, dryCacheKey, realtimePendingDelivery{message: fr.msg, auth: fr.auth, tenant: fr.tenant, sub: fr.sub, resync: fr.resync})
			} else if realtimeDeliveryAuthorized(app, client, fr.auth, fr.tenant, fr.sub) &&
				(fr.resync == "" || !realtimeResyncSent(client, fr.resync, fr.sub, transaction)) {
				realtimeQueueLive(app, client, &fr.msg, fr.auth, fr.tenant, fr.sub)
			}
		}
	}
	return realtimeClientDelivery{prepare: prepare, commit: commit, collectionID: collection.Id}, nil
}

// realtimeCurrentCollection returns the current definition of the collection.
//
// The second result is false if the collection doesn't exist anymore.
func realtimeCurrentCollection(app core.App, collection *core.Collection) (*core.Collection, bool, error) {
	if !app.IsBootstrapped() {
		return collection, true, nil
	}

	current, err := app.FindCachedCollectionByNameOrId(collection.Id)
	switch {
	case err == nil:
		return current, true, nil
	case errors.Is(err, sql.ErrNoRows):
		return collection, false, nil
	default:
		return nil, false, fmt.Errorf("failed to load the current collection rules: %w", err)
	}
}

// realtimeBindRecord returns the record bound to the current collection, so that
// rules, filters and visibility are evaluated with its definition. It keeps the
// loaded and the original values and marks the other fields as unloaded.
func realtimeBindRecord(record *core.Record, current *core.Collection) *core.Record {
	old := record.Collection()
	if old == current {
		return record
	}

	// the fields with a compatible value in the record, as current to record name
	loaded := map[string]string{}
	var unloaded []string
	for _, field := range current.Fields {
		previous := old.Fields.GetById(field.GetId()) // fields can be renamed
		if previous != nil && previous.Type() == field.Type() && realtimeIsMultiple(previous) == realtimeIsMultiple(field) {
			loaded[field.GetName()] = previous.GetName()
		} else {
			unloaded = append(unloaded, field.GetName())
		}
	}

	bound := core.NewRecord(current)
	setValues := func(source *core.Record) {
		for name, previousName := range loaded {
			bound.SetRaw(name, source.GetRaw(previousName))
		}
	}
	if original := record.Original(); original.Id != "" {
		setValues(original)
		_ = bound.PostScan() // fails only without an id
	}
	setValues(record)
	bound.MarkAsNotNew()
	if len(unloaded) > 0 {
		bound.SetRaw(realtimeUnloadedFieldsKey, unloaded)
	}
	if changed := record.GetRaw(realtimeChangedKey); changed != nil {
		bound.SetRaw(realtimeChangedKey, changed)
	}

	return bound
}

func realtimeIsMultiple(field core.Field) bool {
	multiple, ok := field.(interface{ IsMultiple() bool })
	return ok && multiple.IsMultiple()
}

// realtimeUnloadedFieldsKey is a custom record data key (not a valid field name)
// with the fields that have no loaded value and must not be exported.
const realtimeUnloadedFieldsKey = "@realtimeUnloadedFields"

// ruxbase: realtimeChangedKey is a custom record data key (not a valid field name)
// marking a deleted record that its deleting transaction changed first.
const realtimeChangedKey = "@realtimeChanged"

// ruxbase: realtimeMarkChanged marks the record of a changed captured row; an
// unreadable row counts as changed.
func realtimeMarkChanged(record *core.Record, snapshot string) {
	if changed, err := realtimeSnapshotModified(snapshot); changed || err != nil {
		record.SetRaw(realtimeChangedKey, true)
	}
}

// ruxbase: a delete sends identifiers only when its enrich hooks can't see the
// state before it, or when the values that it would show were never committed.
func realtimeDeleteIdentifiersOnly(app core.App, record *core.Record, reads realtimeReads) bool {
	changed, _ := record.GetRaw(realtimeChangedKey).(bool)
	if changed && record.Collection().IsAuth() {
		return true
	}
	return (changed || reads == nil) &&
		app.OnRecordEnrich().HasApplicableHandlersExcludingPtrs(record.HookTags())
}

// ruxbase: realtimeRecordIdentifiers is the reduced record of a delete event.
func realtimeRecordIdentifiers(record *core.Record) map[string]any {
	return map[string]any{
		core.FieldNameCollectionId:   record.Collection().Id,
		core.FieldNameCollectionName: record.Collection().Name,
		core.FieldNameId:             record.Id,
	}
}

// realtimeUndecidedDelivery closes the streams subscribed to a record whose
// delivery can't be decided, the same as a failed access check.
func realtimeUndecidedDelivery(app core.App, record *core.Record, cause error) realtimeClientDelivery {
	collection := record.Collection()
	prefixes := realtimeSubscriptionPrefixes(realtimeSubscriptionRuleMap(collection, record.Id))

	return realtimeClientDelivery{
		collectionID: collection.Id,
		commit: func(client subscriptions.Client, _ []realtimeFrame) {
			if realtimeClientHasPrefix(client, prefixes) {
				realtimeAccessFailure(app, record, cause)
				client.Discard()
			}
		},
	}
}

func realtimeSubscriptionRuleMap(collection *core.Collection, recordId string) map[string]*string {
	return map[string]*string{
		(collection.Name + "/" + recordId + "?"): collection.ViewRule,
		(collection.Id + "/" + recordId + "?"):   collection.ViewRule,
		(collection.Name + "/*?"):                collection.ListRule,
		(collection.Id + "/*?"):                  collection.ListRule,

		// @deprecated: the same as the wildcard topic but kept for backward compatibility
		(collection.Name + "?"): collection.ListRule,
		(collection.Id + "?"):   collection.ListRule,
	}
}

// realtimeSubscriptionPrefixes lists the topic prefixes of a record broadcast so that a client
// can be checked against all of them with a single subscription lookup.
// realtimeClientHasPrefix reports whether the client holds a subscription under any of the prefixes.
// An empty prefix list matches nothing: the union lookup would otherwise return every subscription.
func realtimeClientHasPrefix(client subscriptions.Client, prefixes []string) bool {
	return len(prefixes) > 0 && len(client.Subscriptions(prefixes...)) > 0
}

func realtimeSubscriptionPrefixes(ruleMap map[string]*string) []string {
	prefixes := make([]string, 0, len(ruleMap))
	for prefix := range ruleMap {
		prefixes = append(prefixes, prefix)
	}
	return prefixes
}

// realtimeAuthStamp binds prepared messages to the session that authorized them.
type realtimeAuthStamp struct {
	collection string
	id         string
	tokenKey   string
}

func realtimeSessionStamp(auth *core.Record) realtimeAuthStamp {
	if auth == nil {
		return realtimeAuthStamp{}
	}
	return realtimeAuthStamp{collection: auth.Collection().Id, id: auth.Id, tokenKey: auth.TokenKey()}
}

type realtimePendingDelivery struct {
	message subscriptions.Message
	auth    realtimeAuthStamp
	tenant  string
	// ruxbase: the subscription that authorized the message, its name differs for
	// a resynchronization request
	sub string
	// ruxbase: the collection id of a delete resynchronization request
	resync string
}

// Read the current identity for each delivery. Do not write a fetched record
// back into the client store: a concurrent revoke or rebind may have cleared it.
func realtimeRefreshClientAuthForTenant(app core.App, client subscriptions.Client, tenant string) (*core.Record, bool) {
	stored, _ := client.Get(RealtimeClientAuthKey).(*core.Record)
	if stored == nil {
		return nil, tenant == ""
	}
	expected := realtimeSessionStamp(stored)
	var filters []func(*dbx.SelectQuery) error
	if tenant != "" && !stored.IsSuperuser() {
		boundTenant, _ := client.Get(RealtimeClientTenantKey).(string)
		if boundTenant != "" && boundTenant != tenant {
			return nil, false
		}
		// An authoritative membership and tenant-status predicate in the
		// same statement as the auth row. Missing IAM tables deny access.
		filters = append(filters, func(q *dbx.SelectQuery) error {
			q.AndWhere(dbx.NewExp("EXISTS (SELECT 1 FROM public._tenant_memberships m JOIN public._tenants t ON t.id = m.tenant_id WHERE m.tenant_id = {:tenant} AND m.user_id = {:user} AND m.status = 'active' AND t.status = 'active')", dbx.Params{"tenant": tenant, "user": expected.id}))
			return nil
		})
	}
	current, err := app.FindRecordById(expected.collection, expected.id, filters...)
	// A transient database error (pool pressure, a dropped connection) is retried briefly before
	// the connection is closed, so a short blip does not turn into a reconnect storm.
	// ruxbase: a canceled check can't succeed, and its delete may still hold locks.
	for attempt := 1; attempt <= 3 && err != nil && app.Context().Err() == nil && !errors.Is(err, sql.ErrNoRows) && !realtimeMissingRelation(err); attempt++ {
		time.Sleep(time.Duration(attempt) * 25 * time.Millisecond)
		current, err = app.FindRecordById(expected.collection, expected.id, filters...)
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) && !realtimeMissingRelation(err) {
		// ruxbase: a database failure is not a denial. The delivery cannot be judged, and skipping it
		// silently would let the client's cursor advance past it; close the connection so the client
		// reconnects from its last parsed cursor and the event is replayed.
		client.Discard()
		return nil, false
	}
	if err != nil || current == nil || realtimeSessionStamp(current) != expected {
		return nil, false
	}
	bound, _ := client.Get(RealtimeClientAuthKey).(*core.Record)
	if realtimeSessionStamp(bound) != expected {
		return nil, false
	}
	if tenant != "" && !current.IsSuperuser() {
		boundTenant, _ := client.Get(RealtimeClientTenantKey).(string)
		if boundTenant != "" && boundTenant != tenant {
			return nil, false
		}
	}
	return current, true
}

// Recheck the session and membership immediately before queueing a prepared
// message (including post-commit delete messages). This is not an atomic
// database-revocation/SSE-write fence; already queued bytes cannot be recalled.
func realtimeDeliveryAuthorized(app core.App, client subscriptions.Client, expected realtimeAuthStamp, tenant, sub string) bool {
	if client.IsDiscarded() || !client.HasSubscription(sub) {
		return false
	}
	current, authorized := realtimeRefreshClientAuthForTenant(app, client, tenant)
	if !authorized || realtimeSessionStamp(current) != expected {
		return false
	}
	bound, _ := client.Get(RealtimeClientAuthKey).(*core.Record)
	return realtimeSessionStamp(bound) == expected && !client.IsDiscarded() && client.HasSubscription(sub)
}

func realtimeBuildRecordMessage(
	app core.App,
	collection *core.Collection,
	record *core.Record,
	clientAuth *core.Record,
	sub string,
	options subscriptions.SubscriptionOptions,
	rule *string,
	action string,
	eventId string,
	canAccess realtimeAccessCheck,
	reads realtimeReads,
	snapshot string,
) (subscriptions.Message, bool, error) {
	requestInfo := realtimeRequestInfo(record, clientAuth, options)
	if allowed, err := canAccess(record, requestInfo, rule); err != nil || !allowed {
		return subscriptions.Message{}, false, err
	}

	if action == "delete" && realtimeDeleteIdentifiersOnly(app, record, reads) {
		return realtimeEncodeMessage(app, record, realtimeRecordIdentifiers(record), action, sub, options, eventId)
	}

	var cleanRecord *core.Record
	var err error
	// ruxbase: the enrich hooks and the email check judge the current state, so
	// they must not be applied to a replaced or deleted version
	if action != "delete" && realtimeSendsCurrentContent(app, collection) {
		cleanRecord, err = realtimeCurrentContent(app, collection, record, snapshot, clientAuth, sub, options, rule, canAccess)
	} else {
		cleanRecord, err = realtimeRecordContent(app, collection, record, requestInfo, sub, options, canAccess, reads)
	}
	if err != nil || cleanRecord == nil {
		return subscriptions.Message{}, false, err
	}

	return realtimeEncodeMessage(app, cleanRecord, cleanRecord, action, sub, options, eventId)
}

// ruxbase: realtimeRequestInfo is the request of one subscription for the record.
// Scoped record authorization and relation expansion use the record tenant, which
// still requires an active verified membership.
func realtimeRequestInfo(record, clientAuth *core.Record, options subscriptions.SubscriptionOptions) *core.RequestInfo {
	return core.WithRecordTenant(&core.RequestInfo{
		Context: core.RequestInfoContextRealtime,
		Method:  "GET",
		Query:   options.Query,
		Headers: options.Headers,
		Auth:    clientAuth,
	}, record)
}

// ruxbase: realtimeSendsCurrentContent reports whether the create and update
// events of the collection carry only the stored version of a record.
func realtimeSendsCurrentContent(app core.App, collection *core.Collection) bool {
	return collection.IsAuth() ||
		app.OnRecordEnrich().HasApplicableHandlersExcludingPtrs([]string{collection.Name, collection.Id})
}

// realtimeCurrentAttempts bounds the rebuilds of a record that keeps changing.
const realtimeCurrentAttempts = 3

// ruxbase: realtimeCurrentContent returns the content of the record if it is still
// the stored version after its hooks ran, rebuilding it from the stored row
// otherwise. It returns nil when nothing must be sent: the row is gone or excluded,
// or keeps changing, and the event of that change follows.
func realtimeCurrentContent(
	app core.App,
	collection *core.Collection,
	record *core.Record,
	snapshot string,
	clientAuth *core.Record,
	sub string,
	options subscriptions.SubscriptionOptions,
	rule *string,
	canAccess realtimeAccessCheck,
) (*core.Record, error) {
	tenant := record.GetString(core.TenantIdField)
	for attempt := 1; ; attempt++ {
		requestInfo := realtimeRequestInfo(record, clientAuth, options)
		cleanRecord, err := realtimeRecordContent(app, collection, record, requestInfo, sub, options, canAccess, nil)
		if err != nil {
			return nil, err
		}

		current, exists, err := realtimeStoredSnapshot(app, collection, record.Id)
		if err == nil && !exists {
			return nil, nil
		}
		if err != nil || current == snapshot {
			return cleanRecord, err
		}
		if attempt == realtimeCurrentAttempts {
			return nil, nil
		}

		record, canAccess, err = realtimeStoredContent(app, collection, current)
		// the identity of the subscriber was resolved for the first tenant
		if err != nil || record.GetString(core.TenantIdField) != tenant {
			return nil, err
		}
		allowed, err := canAccess(record, realtimeRequestInfo(record, clientAuth, options), rule)
		if err != nil || !allowed {
			return nil, err
		}
		snapshot = current
	}
}

// ruxbase: realtimeStoredSnapshot returns the snapshot of the stored row. The second
// result is false if the row or its collection doesn't exist anymore.
func realtimeStoredSnapshot(app core.App, collection *core.Collection, id string) (string, bool, error) {
	snapshot, err := realtimeRecordSnapshot(app, collection, id)
	// a dropped connection is retried briefly, see realtimeRefreshClientAuthForTenant
	for attempt := 1; attempt <= 3 && err != nil && app.Context().Err() == nil && !errors.Is(err, sql.ErrNoRows) && !realtimeMissingRelation(err); attempt++ {
		time.Sleep(time.Duration(attempt) * 25 * time.Millisecond)
		snapshot, err = realtimeRecordSnapshot(app, collection, id)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if realtimeMissingRelation(err) {
		// a renamed collection still has the row, only a dropped one has not
		if _, exists, lookupErr := realtimeCurrentCollection(app, collection); lookupErr == nil && !exists {
			return "", false, nil
		}
	}
	return snapshot, err == nil, err
}

// ruxbase: realtimeStoredContent returns the record of the stored row and a new
// access check of exactly that content.
func realtimeStoredContent(app core.App, collection *core.Collection, snapshot string) (*core.Record, realtimeAccessCheck, error) {
	record, err := realtimeCapturedRecord(collection, snapshot)
	if err != nil {
		return nil, nil, err
	}
	check := realtimeCommittedContentAccessCheck(app, snapshot, func(r *core.Record, requestInfo *core.RequestInfo, rule *string) (bool, error) {
		return realtimeCheckRecordAccess(app, r, requestInfo, rule)
	})
	return record, check, nil
}

// ruxbase: realtimeRecordContent returns the record as the subscriber sees it.
func realtimeRecordContent(
	app core.App,
	collection *core.Collection,
	record *core.Record,
	requestInfo *core.RequestInfo,
	sub string,
	options subscriptions.SubscriptionOptions,
	canAccess realtimeAccessCheck,
	reads realtimeReads,
) (*core.Record, error) {
	// create a clean record copy without expand and unknown fields because we don't know yet
	// which exact fields the client subscription requested or has permissions to access
	cleanRecord := record.Fresh()

	// enable hidden fields for superuser subscribers
	if requestInfo.HasSuperuserAuth() {
		cleanRecord.Unhide(collection.Fields.FieldNames()...)
	}
	if unloaded, ok := record.GetRaw(realtimeUnloadedFieldsKey).([]string); ok {
		cleanRecord.Hide(unloaded...)
	}

	// ruxbase: the hooks and the expand of a delete read the state committed before
	// it, a half done cascade must not change what they show
	var enrichErr error
	reads.on(app, func(readApp core.App) {
		enrichErr = realtimeEnrichRecord(app, readApp, collection, cleanRecord, requestInfo, sub, options, canAccess)
		// a hook may have ignored a read that failed because the check timed out
		if enrichErr == nil && reads != nil {
			enrichErr = readApp.Context().Err()
		}
	})
	if enrichErr != nil {
		app.Logger().Debug(
			"[broadcastRecord] record enrich error",
			slog.String("id", cleanRecord.Id),
			slog.String("collectionName", cleanRecord.Collection().Name),
			slog.String("sub", sub),
			slog.Any("error", enrichErr),
		)
		// ruxbase: enrichment failure must stop delivery before a later cursor hides it.
		return nil, enrichErr
	}

	return cleanRecord, nil
}

// ruxbase: realtimeEnrichRecord runs the enrich hooks, the expand and the email
// visibility check of the record with readApp.
func realtimeEnrichRecord(
	app, readApp core.App,
	collection *core.Collection,
	cleanRecord *core.Record,
	requestInfo *core.RequestInfo,
	sub string,
	options subscriptions.SubscriptionOptions,
	canAccess realtimeAccessCheck,
) error {
	// trigger the enrich hooks
	return triggerRecordEnrichHooks(readApp, requestInfo, []*core.Record{cleanRecord}, func() error {
		// apply expand
		rawExpand := options.Query[expandQueryParam]
		if rawExpand != "" {
			// ruxbase: readApp is also the receiver, back relations query it
			expandErrs := readApp.ExpandRecord(cleanRecord, strings.Split(rawExpand, ","), expandFetch(readApp, requestInfo))
			if len(expandErrs) > 0 {
				app.Logger().Debug(
					"[broadcastRecord] expand errors",
					slog.String("id", cleanRecord.Id),
					slog.String("collectionName", cleanRecord.Collection().Name),
					slog.String("sub", sub),
					slog.String("expand", rawExpand),
					slog.Any("errors", expandErrs),
				)
			}
		}

		// ignore the auth record email visibility checks
		// for auth owner, superuser or manager
		// ruxbase: a failed manage-rule check must remain an undecided delivery.
		if collection.IsAuth() {
			manager := isSameAuth(requestInfo.Auth, cleanRecord)
			if !manager {
				var err error
				manager, err = canAccess(cleanRecord, requestInfo, collection.ManageRule)
				// ruxbase: it only decides the email visibility, an undecided
				// manage rule keeps the email hidden
				if errors.Is(err, errRealtimeSnapshotIncomplete) {
					manager, err = false, nil
				}
				if err != nil {
					return err
				}
			}
			if manager {
				cleanRecord.IgnoreEmailVisibility(true)
			}
		}

		return nil
	})
}

// ruxbase: realtimeEncodeMessage applies the fields option to the exported record
// and encodes the message of one subscription.
func realtimeEncodeMessage(
	app core.App,
	record *core.Record,
	exported any,
	action string,
	sub string,
	options subscriptions.SubscriptionOptions,
	eventId string,
) (subscriptions.Message, bool, error) {
	data := &recordData{
		Action: action,
		Record: exported,
	}

	// check fields
	rawFields := options.Query[fieldsQueryParam]
	if rawFields != "" {
		decoded, err := picker.Pick(exported, rawFields)
		if err == nil {
			data.Record = decoded
		} else {
			app.Logger().Debug(
				"[broadcastRecord] pick fields error",
				slog.String("id", record.Id),
				slog.String("collectionName", record.Collection().Name),
				slog.String("sub", sub),
				slog.String("fields", rawFields),
				slog.String("error", err.Error()),
			)
		}
	}

	dataBytes, err := json.Marshal(data)
	if err != nil {
		app.Logger().Debug(
			"[broadcastRecord] data marshal error",
			slog.String("id", record.Id),
			slog.String("collectionName", record.Collection().Name),
			slog.String("error", err.Error()),
		)
		return subscriptions.Message{}, false, nil
	}

	return subscriptions.Message{
		Id:   eventId,
		Name: sub,
		Data: dataBytes,
	}, true, nil
}

// realtimeBroadcastDryCacheKey broadcasts the dry cached key related messages.
// realtimeDeleteAndSeal removes the row (inside the caller's transaction) and moves the
// pre-authorized messages of the delete to that transaction.
func realtimeDeleteAndSeal(app core.App, e *core.ModelEvent, collection *core.Collection) error {
	if err := e.Next(); err != nil {
		return err
	}

	var xid string
	if err := e.App.NonconcurrentDB().NewQuery("SELECT pg_current_xact_id()::text").Row(&xid); err != nil {
		return err
	}
	key := "delete/" + collection.Name + "/" + fmt.Sprint(e.Model.PK())
	sealed := key + "/" + xid
	if !realtimeSealDryCacheKey(app, key, sealed) {
		return nil // no client holds pre-authorized messages
	}

	seals, loaded := realtimeSealsOfTx(xid)
	seals.add(collection.Id+"/"+fmt.Sprint(e.Model.PK()), sealed)
	if !loaded {
		e.App.TxInfo().OnComplete(func(txErr error) error {
			realtimeSealedByTx.Delete(xid)
			realtimeFinishSealedDeletes(app, seals.all(), xid, txErr)
			return nil
		})
	}

	return nil
}

// ruxbase: the per-client release is realtimeDryCacheDelivery, shared with the ordered release loop.
func realtimeBroadcastDryCacheKey(app core.App, key, cursor string) error {
	return realtimeFanOut(app, []realtimeClientDelivery{realtimeDryCacheDelivery(app, key, cursor, nil)}, false)
}

// realtimeDryCacheDelivery releases the pre-authorized messages of a delete.
func realtimeDryCacheDelivery(app core.App, key, cursor string, order *realtimeJournalKey) realtimeClientDelivery {
	return realtimeClientDelivery{commit: func(client subscriptions.Client, _ []realtimeFrame) {
		messages, ok := realtimeTakeDryCache(client, key)
		if !ok {
			return
		}

		for _, pending := range messages {
			if realtimeDeliveryAuthorized(app, client, pending.auth, pending.tenant, pending.sub) {
				if pending.resync != "" && realtimeResyncSent(client, pending.resync, pending.sub, realtimeJournalTransaction(order)) {
					continue
				}
				// ruxbase: the delete only gets a journal position after commit.
				if cursor != "" && pending.resync == "" {
					pending.message.Id = cursor
				}
				if order != nil {
					pending.message.Order = order
				}
				realtimeQueueLive(app, client, &pending.message, pending.auth, pending.tenant, pending.sub) // ruxbase: share the replay overlap fence
			}
		}
	}}
}

// ruxbase: realtimeSealDryCacheKey moves the pre-authorized messages of a delete to their transaction
// key. Two deletes of one id in the same transaction cannot be told apart, so both are then served from
// their journal snapshots.
func realtimeSealDryCacheKey(app core.App, key, sealed string) bool {
	touched := false
	for _, chunk := range app.SubscriptionsBroker().ChunkedClients(clientsChunkSize) {
		for _, client := range chunk {
			if realtimeMoveDryCache(client, key, sealed) {
				touched = true
			}
		}
	}
	return touched
}

// realtimeSealCollision marks a transaction that deleted one record id more than once. It is not a
// pending delivery, so the deletes of that transaction are served from their journal snapshots.
type realtimeSealCollision struct{}

// realtimeSealedByTx holds, per deleting transaction (by xid), the sealed keys it created, so that one
// query settles all deletes of a transaction (a cascade can delete thousands of records).
var realtimeSealedByTx sync.Map

type realtimeTxSeals struct {
	mu     sync.Mutex
	sealed map[string]string // collection id + "/" + record id -> sealed key
}

// realtimeSealsOfTx returns the seals of a transaction and whether they already existed.
func realtimeSealsOfTx(xid string) (*realtimeTxSeals, bool) {
	entry, loaded := realtimeSealedByTx.LoadOrStore(xid, &realtimeTxSeals{sealed: map[string]string{}})
	return entry.(*realtimeTxSeals), loaded
}

func (s *realtimeTxSeals) add(record, sealed string) {
	s.mu.Lock()
	s.sealed[record] = sealed
	s.mu.Unlock()
}

func (s *realtimeTxSeals) all() map[string]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return maps.Clone(s.sealed)
}

// realtimeFinishSealedDeletes settles the sealed messages of a finished transaction. After a rollback
// they are removed. After a commit, the ones whose delete wrote no journal row (it removed no row, so
// no release will consume them) are removed. A failed lookup keeps them: an unused entry is better
// than a lost delete.
func realtimeFinishSealedDeletes(app core.App, sealed map[string]string, xid string, txErr error) {
	if txErr == nil {
		ctx, cancel := context.WithTimeout(context.Background(), realtimeJournalInsertTimeout)
		defer cancel()
		var rows []struct {
			CollectionId string `db:"collection_id"`
			RecordId     string `db:"record_id"`
		}
		err := app.DB().NewQuery(`
			SELECT [[collection_id]], [[record_id]] FROM {{_realtime_events}}
			WHERE [[commit_xid]] = {:xid}::text::xid8 AND [[op]] = 'delete'
		`).Bind(dbx.Params{"xid": xid}).WithContext(ctx).All(&rows)
		if err != nil {
			return
		}
		for _, row := range rows {
			delete(sealed, row.CollectionId+"/"+row.RecordId)
		}
	}
	for _, key := range sealed {
		_ = realtimeUnsetDryCacheKey(app, key)
	}
}

// realtimeUnsetDryCacheKey removes the dry cached key related messages.
func realtimeUnsetDryCacheKey(app core.App, key string) error {
	chunks := app.SubscriptionsBroker().ChunkedClients(clientsChunkSize)
	if len(chunks) == 0 {
		return nil // no subscribers
	}

	group := new(errgroup.Group)

	for _, chunk := range chunks {
		group.Go(routine.SafeWrap(func() error {
			for _, client := range chunk {
				realtimeTakeDryCache(client, key)
			}

			return nil
		}))
	}

	return group.Wait()
}

func getDryCacheKey(action string, model core.Model) string {
	pkStr, ok := model.PK().(string)
	if !ok {
		pkStr = fmt.Sprintf("%v", model.PK())
	}

	return action + "/" + model.TableName() + "/" + pkStr
}

func isSameAuth(authA, authB *core.Record) bool {
	if authA == nil {
		return authB == nil
	}

	if authB == nil {
		return false
	}

	return authA.Id == authB.Id && authA.Collection().Id == authB.Collection().Id
}

// realtimeCheckRecordAccess checks whether the subscription client has access to
// the specified record model and returns database failures to the caller.
func realtimeCheckRecordAccess(
	app core.App,
	record *core.Record,
	requestInfo *core.RequestInfo,
	accessRule *string,
) (bool, error) {
	// check the access rule
	// ---
	ok, accessErr := app.CanAccessRecord(record, requestInfo, accessRule)
	if accessErr != nil && !errors.Is(accessErr, sql.ErrNoRows) {
		if realtimeClientValueRuleError(app, accessRule, accessErr) {
			return false, nil // ruxbase
		}
		return false, accessErr
	}
	if !ok {
		return false, nil
	}

	// check the subscription client-side filter (if any)
	// ---
	filter := requestInfo.Query[search.FilterQueryParam]
	if filter == "" {
		return true, nil // no further checks needed
	}

	err := checkForSuperuserOnlyRuleFields(requestInfo)
	if err != nil {
		return false, nil
	}

	var exists int

	q := app.ConcurrentDB().Select("(1)").
		From(record.Collection().Name).
		AndWhere(dbx.HashExp{record.Collection().Name + ".id": record.Id})

	// ruxbase: PocketBase v0.43.2, superuser filters may use hidden fields
	resolver := core.NewRecordFieldResolver(app, record.Collection(), requestInfo, requestInfo.HasSuperuserAuth())
	expr, err := search.FilterData(filter).BuildExpr(resolver)
	if err != nil {
		return false, nil
	}

	q.AndWhere(expr)

	err = resolver.UpdateQuery(q)
	if err != nil {
		return false, err
	}

	err = q.Limit(1).Row(&exists)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		if realtimeFilterEvaluationError(err) {
			realtimeFilterFailure(app, err) // ruxbase
			return false, nil
		}
		return false, err
	}

	return err == nil && exists > 0, nil
}

// ruxbase: realtimeFilterEvaluationError reports a value or type error raised by the subscriber's own
// filter. It is not a database failure, so it must not record a collection-wide replay gap that makes
// every other resuming client resynchronize.
func realtimeFilterEvaluationError(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && (strings.HasPrefix(pgErr.Code, "22") || pgErr.Code == "42883" || pgErr.Code == "42804")
}

// ruxbase: realtimeFilterFailure keeps a filter that cannot be evaluated visible without recording a gap.
func realtimeFilterFailure(app core.App, err error) {
	app.Cluster().WarnLimited(
		"realtimeFilterError",
		"A realtime subscription filter could not be evaluated, so the event does not match it",
		slog.String("error", err.Error()),
	)
}

// realtimeAccessFailure keeps a database failure during an access check from looking like a plain
// denial: the event is withheld (fail closed), but the failure is counted and a replay gap is
// recorded for the collection, so a client that later resumes from an older cursor is told to
// resynchronize instead of silently missing the event.
func realtimeAccessFailure(app core.App, record *core.Record, err error) {
	app.Cluster().AddRealtimeFailure()
	if col := record.Collection(); col != nil {
		realtimeRecordReplayGap(app, col.Id)
	}
	app.Logger().Warn("Realtime access check failed; the event was withheld", slog.String("error", err.Error()))
}

type parsedRealtimeCursor struct {
	raw        string
	cursorTime time.Time
	expired    bool
	valid      bool
}

func parseRealtimeCursor(lastEventId string) parsedRealtimeCursor {
	if lastEventId == "expired" || strings.HasPrefix(lastEventId, "expired_") {
		if len(lastEventId) > realtimeMaxCursorLen {
			return parsedRealtimeCursor{raw: lastEventId}
		}
		return parsedRealtimeCursor{raw: lastEventId, expired: true, valid: true}
	}

	if len(lastEventId) == 0 || len(lastEventId) > realtimeMaxCursorLen {
		return parsedRealtimeCursor{raw: lastEventId}
	}

	parts := strings.SplitN(lastEventId, "_", 3)
	if len(parts) < 2 || parts[0] == "" || parts[1] == "" {
		return parsedRealtimeCursor{raw: lastEventId}
	}
	for i := 0; i < len(parts[0]); i++ {
		if parts[0][i] < '0' || parts[0][i] > '9' {
			return parsedRealtimeCursor{raw: lastEventId}
		}
	}

	ts, err := cast.ToInt64E(parts[0])
	if err != nil || ts <= 0 {
		return parsedRealtimeCursor{raw: lastEventId}
	}

	cursorTime := time.UnixMilli(ts)
	if cursorTime.After(time.Now().Add(realtimeFutureSkewGrace)) {
		return parsedRealtimeCursor{raw: lastEventId}
	}

	return parsedRealtimeCursor{
		raw:        lastEventId,
		cursorTime: cursorTime,
		expired:    time.Since(cursorTime) > realtimeReplayRetention,
		valid:      true,
	}
}

func realtimeResyncRequiredMessage(code string, message string) subscriptions.Message {
	payload, _ := json.Marshal(map[string]string{
		"code":    code,
		"message": message,
	})
	return subscriptions.Message{
		Name: "PB_RESYNC_REQUIRED",
		Data: payload,
	}
}

// realtimePrepareReconnectCursor validates a reconnect cursor on SSE connect before PB_CONNECT.
// Expired or invalid cursors return a PB_RESYNC_REQUIRED message to emit after PB_CONNECT;
// valid cursors are stored on the client and replayed only after POST /api/realtime binds
// authentication, tenant context, and subscriptions.
func realtimePrepareReconnectCursor(client subscriptions.Client, lastEventId string) *subscriptions.Message {
	parsed := parseRealtimeCursor(lastEventId)
	if !parsed.valid {
		msg := realtimeResyncRequiredMessage(
			"invalid_cursor",
			"The event cursor is invalid; full collection resync required.",
		)
		return &msg
	}

	if parsed.expired {
		msg := realtimeResyncRequiredMessage(
			"cursor_expired",
			"The event cursor is older than the 5-minute replay retention window; full collection resync required.",
		)
		return &msg
	}

	client.Set(RealtimeClientCursorKey, lastEventId)
	return nil
}

type realtimeReplayStoredEvent struct {
	realtimeJournalAnchor

	Op           string `db:"op"`
	CollectionId string `db:"collection_id"`
	RecordId     string `db:"record_id"`
	Snapshot     string `db:"snapshot"`
}

func realtimeSubscribedCollections(app core.App, client subscriptions.Client) map[string]*core.Collection {
	cols := make(map[string]*core.Collection)
	for sub := range client.Subscriptions() {
		topic := sub
		if idx := strings.IndexByte(topic, '?'); idx >= 0 {
			topic = topic[:idx]
		}
		if idx := strings.IndexByte(topic, '/'); idx >= 0 {
			topic = topic[:idx]
		}
		if topic == "" {
			continue
		}
		col, err := app.FindCachedCollectionByNameOrId(topic)
		if err != nil || col == nil {
			continue
		}
		cols[col.Id] = col
	}
	return cols
}

func realtimeBatchLoadRecords(
	app core.App,
	cols map[string]*core.Collection,
	events []realtimeReplayStoredEvent,
) (map[string]map[string]realtimeStoredRecord, error) {
	idsByCol := make(map[string][]string)
	seenByCol := make(map[string]map[string]struct{})
	for _, ev := range events {
		if ev.Op == "delete" || ev.RecordId == "" {
			continue
		}
		if _, ok := cols[ev.CollectionId]; !ok {
			continue
		}
		if seenByCol[ev.CollectionId] == nil {
			seenByCol[ev.CollectionId] = make(map[string]struct{})
		}
		if _, dup := seenByCol[ev.CollectionId][ev.RecordId]; dup {
			continue
		}
		seenByCol[ev.CollectionId][ev.RecordId] = struct{}{}
		idsByCol[ev.CollectionId] = append(idsByCol[ev.CollectionId], ev.RecordId)
	}

	loaded := make(map[string]map[string]realtimeStoredRecord, len(idsByCol))
	var firstErr error
	for colId, ids := range idsByCol {
		col := cols[colId]
		if col == nil {
			continue
		}
		byId, err := realtimeStoredRecords(app, col, ids)
		if err != nil {
			app.Logger().Warn("Failed to batch load replay records", slog.String("collectionId", colId), slog.String("error", err.Error()))
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		loaded[colId] = byId
	}
	return loaded, firstErr
}

// realtimeReplayCursorForClient replays missed events for an authenticated and subscribed client.
func realtimeReplayCursorForClient(app core.App, client subscriptions.Client, lastEventId string) {
	// ruxbase: qualification-only replay window observation (nil unless the observer is bound)
	var win *replayWindowObserver
	if o := realtimeObserverFor(app); o != nil {
		win = o.replayStart(client.Id(), lastEventId)
		defer win.finish()
	}

	parsed := parseRealtimeCursor(lastEventId)
	if !parsed.valid {
		win.decide("resync:invalid_cursor")
		client.Send(realtimeResyncRequiredMessage(
			"invalid_cursor",
			"The event cursor is invalid; full collection resync required.",
		))
		return
	}
	if parsed.expired {
		win.decide("resync:cursor_expired")
		client.Send(realtimeResyncRequiredMessage(
			"cursor_expired",
			"The event cursor is older than the 5-minute replay retention window; full collection resync required.",
		))
		return
	}

	subscribedCols := realtimeSubscribedCollections(app, client)
	if len(subscribedCols) == 0 {
		win.decide("no_subscriptions")
		return
	}

	colIds := make([]any, 0, len(subscribedCols))
	for colId := range subscribedCols {
		colIds = append(colIds, colId)
	}

	// ruxbase: new live and replay cursors name a persisted row, not an application clock sample.
	unavailable := func() {
		win.decide("resync:replay_unavailable")
		client.Send(realtimeResyncRequiredMessage("replay_unavailable", "Unable to verify missed events; full collection resync required."))
	}
	replayLower := dbx.NewExp("("+realtimeObservedTimeSQL+" > {:cursorTime} OR (id LIKE 'rt.capture.%' AND capture_expires_at IS NULL))", dbx.Params{"cursorTime": parsed.cursorTime.UTC()})
	historySince := parsed.cursorTime
	var historyAfter []realtimeJournalKey
	id, exact := realtimeCursorJournalID(lastEventId)
	if exact {
		// Non-resumable capture-failure markers can never be accepted as
		// retained journal anchors, even if a conflicting row exists.
		if strings.HasPrefix(id, "missing.") {
			unavailable()
			return
		}
		var anchor realtimeJournalAnchor
		err := app.ConcurrentDB().Select(realtimeJournalColumns...).From(realtimeEventsTable).
			Where(dbx.And(dbx.HashExp{"id": id}, dbx.In("collection_id", colIds...))).One(&anchor)
		// ruxbase: an anchor written by another cluster (restored backup) cannot order against live rows.
		_, xmax, horizonErr := realtimeJournalHorizons(app.ConcurrentDB())
		if err != nil || horizonErr != nil || anchor.cursor() != lastEventId || time.Since(anchor.Created) > realtimeReplayRetention || anchor.key().Xid >= realtimeParseXid(xmax) {
			unavailable()
			return
		}
		historySince, replayLower = anchor.Created, anchor.after()
		historyAfter = []realtimeJournalKey{anchor.key()}
	}
	historyOK := func() bool {
		ok, err := realtimeHistoryAvailable(app, historySince, colIds, historyAfter...)
		if err != nil || !ok {
			unavailable()
			return false
		}
		return true
	}
	if !historyOK() {
		return
	}

	// ruxbase: hooks-source replay ends at the fence read when the live gate was
	// installed; every later row is held by the gate and delivered live, in order.
	upper := dbx.NewExp("TRUE")
	if !realtimeFromReplication(app) {
		gate, _ := client.Get(realtimeClientGateKey).(*realtimeGate)
		if gate == nil || !gate.fenceReady {
			unavailable()
			return
		}
		upper = gate.fence.lte()
	}

	// ruxbase: exact cursors sort the native xid8 column; legacy cursors retain (created, id) order.
	replayOrder := []string{"created ASC", "id ASC"}
	if exact {
		replayOrder = realtimeJournalOrder
	}

	// ruxbase: other tenants' rows must neither count against the window nor be checked
	tenantScope, err := realtimeReplayTenantScope(app, client)
	if err != nil {
		app.Logger().Warn("Failed to resolve the replay tenant scope", slog.String("error", err.Error()))
		unavailable()
		return
	}

	replayRows := func(scope dbx.Expression, limit int64) (rows []realtimeReplayStoredEvent, err error) {
		err = app.ConcurrentDB().
			Select("id", "created", "commit_xid::text AS [[xid_text]]", "op", "collection_id", "record_id", "coalesce([[snapshot]]::text, '') AS [[snapshot]]").
			From(realtimeEventsTable).
			Where(dbx.And(replayLower, upper, dbx.In("collection_id", colIds...), scope)).
			OrderBy(replayOrder...).
			Limit(limit).
			All(&rows)
		return rows, err
	}

	events, err := replayRows(tenantScope, realtimeMaxReplayEvents+1)
	if err != nil {
		app.Logger().Warn("Failed to query replay events", slog.String("error", err.Error()))
		unavailable()
		return
	}

	if !historyOK() {
		return
	}
	if len(events) > realtimeMaxReplayEvents {
		win.decide("resync:replay_window_exceeded")
		client.Send(realtimeResyncRequiredMessage(
			"replay_window_exceeded",
			"Missed events exceed the bounded replay window; full collection resync required.",
		))
		return
	}

	// ruxbase: the qualification evidence accounts for every journal row of the window, including
	// the out of scope ones (they stay unsent and finish as unauthorized)
	if win != nil {
		considered, err := replayRows(dbx.NewExp("TRUE"), -1)
		if err != nil {
			unavailable()
			return
		}
		win.candidates(considered)
	}

	if len(events) == 0 {
		return
	}

	loadedRecords, loadErr := realtimeBatchLoadRecords(app, subscribedCols, events)
	if loadErr != nil {
		// A transient read failure must not look like "record deleted".
		unavailable()
		return
	}

	// A missing current record cannot be replayed or authorized from a
	// create/update journal identifier alone. Do not advance a relevant
	// replay window past this uncertainty, even if a later delete exists.
	// Check the entire bounded window before emitting application frames.
	for _, ev := range events {
		if ev.Op == "delete" || loadedRecords[ev.CollectionId][ev.RecordId].record != nil {
			continue
		}
		col := subscribedCols[ev.CollectionId]
		if col == nil {
			continue
		}
		for prefix := range realtimeSubscriptionRuleMap(col, ev.RecordId) {
			if len(client.Subscriptions(prefix)) == 0 {
				continue
			}
			win.disposition(ev.Id, RealtimeDispositionSkippedRecord)
			unavailable()
			return
		}
	}

	for _, ev := range events {
		if client.IsDiscarded() {
			win.decide("aborted")
			return
		}
		if ev.Id == lastEventId {
			win.disposition(ev.Id, RealtimeDispositionSkippedSelf)
			continue
		}

		col, ok := subscribedCols[ev.CollectionId]
		if !ok || col == nil {
			win.disposition(ev.Id, RealtimeDispositionSkippedColl)
			continue
		}

		var rec *core.Record
		var canAccess realtimeAccessCheck
		var storedSnapshot string // ruxbase

		if ev.Op == "delete" {
			// Fail closed: never replay a delete event without a verifiable snapshot.
			if ev.Snapshot == "" {
				win.decide("resync:replay_unverifiable")
				client.Send(realtimeResyncRequiredMessage(
					"replay_unverifiable",
					"Unable to verify authorization for a deleted event; full collection resync required.",
				))
				return
			}
			withFrom, params := realtimeSnapshotCTE(col.Name, col.Name, ev.Snapshot)
			rec = core.NewRecord(col)
			if err := app.RecordQuery(col).PreFragment(withFrom).Bind(params).Limit(1).One(rec); err != nil {
				win.decide("resync:replay_unverifiable")
				client.Send(realtimeResyncRequiredMessage(
					"replay_unverifiable",
					"Unable to reconstruct deleted event for authorization; full collection resync required.",
				))
				return
			}
			if rec.Id == "" || rec.Id != ev.RecordId || (col.Fields.GetByName(core.TenantIdField) != nil && rec.GetString(core.TenantIdField) == "") {
				win.decide("resync:replay_unverifiable")
				client.Send(realtimeResyncRequiredMessage(
					"replay_unverifiable",
					"Deleted event snapshot is insufficient for authorization; full collection resync required.",
				))
				return
			}
			snapshot := ev.Snapshot
			realtimeMarkChanged(rec, snapshot) // ruxbase
			canAccess = func(r *core.Record, requestInfo *core.RequestInfo, rule *string) (bool, error) {
				return realtimeCheckDeletedAccess(app, r, snapshot, requestInfo, rule)
			}
		} else {
			stored := loadedRecords[ev.CollectionId][ev.RecordId]
			rec = stored.record
			if rec == nil {
				win.disposition(ev.Id, RealtimeDispositionSkippedRecord)
				continue
			}
			storedSnapshot = stored.snapshot
			canAccess = realtimeCommittedContentAccessCheck(app, stored.snapshot, func(r *core.Record, requestInfo *core.RequestInfo, rule *string) (bool, error) {
				return realtimeCheckRecordAccess(app, r, requestInfo, rule)
			})
		}

		recordTenant := rec.GetString(core.TenantIdField)
		subscriptionRuleMap := realtimeSubscriptionRuleMap(col, rec.Id)
		for prefix, rule := range subscriptionRuleMap {
			subs := client.Subscriptions(prefix)
			if len(subs) == 0 {
				continue
			}

			for sub, options := range subs {
				clientAuth, authorized := realtimeRefreshClientAuthForTenant(app, client, recordTenant)
				if !authorized {
					continue
				}
				auth := realtimeSessionStamp(clientAuth)
				msg, ok, accessErr := realtimeBuildRecordMessage(
					app,
					col,
					rec,
					clientAuth,
					sub,
					options,
					rule,
					ev.Op,
					ev.replayCursor(exact),
					canAccess,
					nil,
					storedSnapshot,
				)
				if errors.Is(accessErr, errRealtimeSnapshotIncomplete) {
					// ruxbase: retrying cannot help, the client has to resynchronize
					win.decide("resync:replay_unverifiable")
					client.Send(realtimeResyncRequiredMessage(
						"replay_unverifiable",
						"Unable to verify authorization for a missed event; full collection resync required.",
					))
					return
				}
				if accessErr != nil {
					// ruxbase: stop uncertain replay before any later event or gated live cursor.
					realtimeAccessFailure(app, rec, accessErr)
					client.Discard()
					win.decide("aborted")
					return
				}
				if !ok || !realtimeDeliveryAuthorized(app, client, auth, recordTenant, sub) {
					continue
				}
				realtimeTagReplay(win, &msg, ev)
				if realtimeQueueRecord(app, client, &msg) {
					win.sent(ev.Id)
				} else if client.IsDiscarded() {
					win.decide("aborted")
					return
				} else {
					win.disposition(ev.Id, RealtimeDispositionOverlap)
				}
			}
		}
	}
}

// realtimeMissingRelation reports PostgreSQL "undefined_table": the IAM tables are not
// provisioned, which denies access (the documented fail-closed behavior), not a transient failure.
func realtimeMissingRelation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "42P01"
}
