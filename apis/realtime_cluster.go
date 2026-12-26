package apis

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/core/cluster"
	"github.com/AbdullahZaher/ruxbase/tools/hook"
	"github.com/AbdullahZaher/ruxbase/tools/inflector"
	"github.com/AbdullahZaher/ruxbase/tools/search"
	"github.com/AbdullahZaher/ruxbase/tools/security"
)

// Realtime events between the app instances (nodes) that share the same database
// (the "hooks" realtime source).
//
// Collection row triggers capture the journal atomically with mutations.
// After commit a node wakes ordered release,
// before broadcasting to its own clients or notifying the other nodes:
//   - create/update snapshots preserve the mutation payload; subscription
//     authorization is evaluated against current state;
//   - for a deleted record the node stores a snapshot of the deleted row in the
//     _realtime_events table (taken inside the delete transaction) and the message
//     has only the event id. The other nodes load the record from the snapshot and
//     check the API rules against it (with a CTE that replaces the collection table).
//
// Limitation: the access check of a deleted record that relies on a parent record
// deleted in the same transaction (eg. a cascade delete) fails on the other nodes.

const (
	clusterTopicRealtimeRecord         = "rt_record"
	clusterTopicRealtimeAuthCollection = "rt_auth_collection"
	clusterTopicRealtimeAuthRevoke     = "rt_auth_revoke"

	realtimeEventsTable = "_realtime_events"
	realtimeSourceHooks = "hooks"
)

// bindRealtimeClusterEvents registers the cluster realtime event hooks and handlers.
func bindRealtimeClusterEvents(app core.App) {
	// ruxbase: ordered, commit-fenced release of the hooks journal (see realtime_frontier.go)
	frontier := bindRealtimeFrontier(app)

	// receive
	// ---------------------------------------------------------------

	app.Cluster().SubscribeData(clusterTopicRealtimeRecord, func(msg cluster.Message) {
		if msg.NodeId == app.Cluster().NodeId() {
			return // already broadcasted locally
		}

		// the changes of the hooks node come also from the replication
		if realtimeFromReplication(app) {
			warnMixedRealtimeSources(app)
			return
		}

		if err := realtimeHandleClusterRecordMessage(app, msg.Payload); err != nil {
			app.Logger().Debug(
				"Failed to broadcast the realtime record event of another node",
				slog.String("payload", msg.Payload),
				slog.String("error", err.Error()),
			)
		}
	})

	app.Cluster().Subscribe(clusterTopicRealtimeAuthCollection, func(msg cluster.Message) {
		if msg.NodeId == app.Cluster().NodeId() {
			return // already handled locally
		}

		// payload: collectionName
		err := realtimeUnsetClientsAuthByCollection(app, core.NewAuthCollection(msg.Payload))
		if err != nil {
			app.Logger().Warn(
				"Failed to remove client(s) associated to the changed auth collection of another node",
				slog.String("collectionName", msg.Payload),
				slog.String("error", err.Error()),
			)
		}
	})

	app.Cluster().Subscribe(clusterTopicRealtimeAuthRevoke, func(msg cluster.Message) {
		if msg.NodeId == app.Cluster().NodeId() {
			return // already handled locally
		}

		parts := strings.Split(msg.Payload, "|")
		if len(parts) == 2 {
			if err := realtimeUnsetClientsAuthById(app, parts[0], parts[1]); err != nil {
				app.Logger().Warn(
					"Failed to unset clients auth on cluster revocation",
					slog.String("collection", parts[0]),
					slog.String("id", parts[1]),
					slog.String("error", err.Error()),
				)
			}
		}
	})

	bindRealtimeEphemeralCluster(app)

	// ruxbase: the replication events reach a node only through notifications (the
	// hooks source reads them back from the journal), so the ones published while
	// the LISTEN connection was down are lost for the connected clients.
	app.Cluster().OnReconnect(func() {
		if realtimeFromReplication(app) {
			realtimeDiscardClients(app)
		}
	})

	// the replication events (published by the replication leader, eg. the current node)
	dedup := cluster.NewEventsDeduplicator(10000)
	app.Cluster().SubscribeData(cluster.TopicRealtimeEvents, func(msg cluster.Message) {
		if !realtimeFromReplication(app) {
			// note: a node with the replication source publishes the events also when
			// it is not in cluster mode, but then the hooks nodes don't publish theirs
			if app.Cluster().Enabled() {
				warnMixedRealtimeSources(app)
			}
			return
		}

		ids := dedup.Filter(strings.Split(msg.Payload, ","))
		if len(ids) == 0 {
			return
		}

		// the failed events are retried a few times (eg. a temporary database error)
		var err error
		for attempt := 0; len(ids) > 0; attempt++ {
			ids, err = realtimeBroadcastReplicationEvents(app, ids)
			if len(ids) == 0 || attempt >= len(realtimeReplicationRetries) {
				break
			}
			time.Sleep(realtimeReplicationRetries[attempt])
		}

		if len(ids) > 0 {
			// allow a later publish of the same events (eg. by a new leader) to deliver them
			dedup.Forget(ids)

			for range ids {
				app.Cluster().AddRealtimeFailure()
			}
			realtimeDiscardClients(app) // ruxbase: never continue a stream past a lost event

			app.Logger().Warn(
				"Failed to broadcast the realtime replication events",
				slog.Any("ids", ids),
				slog.Any("error", err),
			)
		}
	})

	// publish
	// ---------------------------------------------------------------

	notify := func(topic string, payload string) {
		if err := app.Cluster().Notify(topic, payload); err != nil {
			app.Logger().Warn(
				"Failed to publish the realtime cluster event",
				slog.String("topic", topic),
				slog.String("error", err.Error()),
			)
		}
	}

	// the auth state of the clients of all nodes is reset on auth collection delete
	// (always published since it is rare and security related; for the secret
	// change see realtimeNotifyAuthCollectionChange)
	app.OnCollectionAfterDeleteSuccess().Bind(&hook.Handler[*core.CollectionEvent]{
		Func: func(e *core.CollectionEvent) error {
			if e.Collection.IsAuth() {
				notify(clusterTopicRealtimeAuthCollection, e.Collection.Name)
			}
			return e.Next()
		},
		Priority: -99,
	})

	// Journal capture is now synchronous with the source SQL statement. Hooks
	// only wake discovery and wait for the already committed row; losing this
	// process or its acknowledgement cannot lose the durable event.
	wakeCaptured := func(op string) *hook.Handler[*core.ModelEvent] {
		return &hook.Handler[*core.ModelEvent]{Priority: -99, Func: func(e *core.ModelEvent) error {
			collection := realtimeResolveRecordCollection(e.App, e.Model)
			if collection == nil || realtimeFromReplication(app) {
				return e.Next()
			}
			var stored realtimeReplayStoredEvent
			ctx, cancel := context.WithTimeout(context.Background(), realtimeJournalInsertTimeout)
			defer cancel()
			err := app.ConcurrentDB().NewQuery(`
			 UPDATE public._realtime_events AS event
			 SET capture_expires_at = CASE WHEN event.id LIKE 'rt.capture.%'
			  THEN coalesce(event.capture_expires_at, clock_timestamp() + interval '5 minutes') ELSE event.capture_expires_at END
			 WHERE event.id = (SELECT id FROM public._realtime_events
			  WHERE source = 'hooks' AND op = {:op} AND collection_id = {:c} AND record_id = {:r}
			  ORDER BY commit_xid DESC, created DESC, id COLLATE "C" DESC LIMIT 1)
			 RETURNING event.id, event.created, event.commit_xid::text AS xid_text, coalesce(event.snapshot::text,'') AS snapshot
			`).Bind(dbx.Params{"op": op, "c": collection.Id, "r": fmt.Sprint(e.Model.PK())}).WithContext(ctx).One(&stored)
			anchor := stored.realtimeJournalAnchor
			if err == nil {
				// Reuse the bounded local fast path, but bind it to the
				// committed row's own snapshot rather than a later model state.
				if op != "delete" && stored.Snapshot != "" && anchor.key().after(frontier.position()) && app.SubscriptionsBroker().TotalClients() > 0 {
					if record, err := realtimeCapturedRecord(collection, stored.Snapshot); err == nil {
						frontier.registerLocal(anchor.Id, record, "")
					}
				}
				if op == "delete" && !anchor.key().after(frontier.position()) {
					// A fast release may have used the durable snapshot already.
					_ = realtimeUnsetDryCacheKey(app, getDryCacheKey("delete", e.Model)+"/"+anchor.Xid) // ruxbase
				}
				if app.Cluster().Enabled() {
					notify(clusterTopicRealtimeRecord, "journal|"+anchor.Id)
				}
				frontier.publish(anchor)
				if !anchor.key().after(frontier.position()) {
					frontier.takeLocal(anchor.Id)
					if op == "delete" {
						_ = realtimeUnsetDryCacheKey(app, getDryCacheKey("delete", e.Model)+"/"+anchor.Xid) // ruxbase
					}
				}
			} else {
				// The committed trigger row remains recoverable on any node.
				app.Cluster().AddRealtimeFailure()
				app.Logger().Warn("Failed to discover committed realtime capture", slog.String("error", err.Error()))
				frontier.wake()
			}
			return e.Next()
		}}
	}
	app.OnModelAfterCreateSuccess().Bind(wakeCaptured("create"))
	app.OnModelAfterUpdateSuccess().Bind(wakeCaptured("update"))
	app.OnModelAfterDeleteSuccess().Bind(wakeCaptured("delete"))
}

// realtimeDiscardClients disconnects the clients of this node because they may
// have missed events. They reconnect and reload (see docs/REALTIME.md).
func realtimeDiscardClients(app core.App) {
	for _, client := range app.SubscriptionsBroker().Clients() {
		client.Discard()
	}
}

// realtimeNotifyAuthCollectionChange notifies the other nodes (after the
// transaction commit, if any) to reset the auth state of their clients
// related to the auth collection (eg. on token secret change).
func realtimeNotifyAuthCollectionChange(app core.App, collectionName string) {
	execAfterSuccessTx(true, app, func() error {
		if err := app.Cluster().Notify(clusterTopicRealtimeAuthCollection, collectionName); err != nil {
			app.Logger().Warn(
				"Failed to publish the realtime auth collection change",
				slog.String("collectionName", collectionName),
				slog.String("error", err.Error()),
			)
		}
		return nil
	})
}

// realtimeNotifyAuthRevoke notifies the other nodes (after the
// transaction commit, if any) to reset the auth state of their clients
// related to the revoked auth record (eg. on tokenKey change or user deletion).
func realtimeNotifyAuthRevoke(app core.App, collectionName string, recordId string) {
	if !app.Cluster().Enabled() {
		return
	}
	execAfterSuccessTx(true, app, func() error {
		if err := app.Cluster().Notify(clusterTopicRealtimeAuthRevoke, collectionName+"|"+recordId); err != nil {
			app.Logger().Warn(
				"Failed to publish the realtime auth revoke cluster event",
				slog.String("collectionName", collectionName),
				slog.String("recordId", recordId),
				slog.String("error", err.Error()),
			)
		}
		return nil
	})
}

// realtimeFindClusterCollection finds the collection of a cluster record event.
//
// The collection is searched also by name because the node that published the
// event could have used a stale cached collection (eg. a collection that was
// just deleted and created again with the same name by another node).
func realtimeFindClusterCollection(app core.App, collectionId string, collectionName string) (*core.Collection, error) {
	collection, err := app.FindCachedCollectionByNameOrId(collectionId)
	if err == nil {
		return collection, nil
	}

	return app.FindCachedCollectionByNameOrId(collectionName)
}

// realtimeRecordSnapshot returns the json representation of the stored record row.
func realtimeRecordSnapshot(app core.App, collection *core.Collection, pk any) (string, error) {
	db := app.DB()
	if db == nil {
		return "", errors.New("app database is closed")
	}

	var snapshot string

	err := db.NewQuery(fmt.Sprintf(
		"SELECT to_jsonb([[t]].*)::text FROM {{%s}} [[t]] WHERE [[t.id]] = {:id}",
		inflector.Columnify(collection.Name),
	)).Bind(dbx.Params{"id": fmt.Sprint(pk)}).Row(&snapshot)

	return snapshot, err
}

// realtimeStoreHookEvent records an event in _realtime_events for cursor-based replay.
func realtimeStoreHookEvent(app core.App, op, collectionId, recordId string) (realtimeJournalAnchor, error) {
	return realtimeInsertHookEvent(app.DB(), op, collectionId, recordId, nil)
}

// realtimeStoreDeleteEvent must use the main app, not the completed delete transaction.
func realtimeStoreDeleteEvent(app core.App, collectionId string, pk any, snapshot string, journalID ...string) (realtimeJournalAnchor, error) {
	id := newRealtimeHookJournalID()
	if len(journalID) > 0 {
		id = journalID[0]
	}
	return realtimeInsertHookEventWithID(app.NonconcurrentDB(), id, "delete", collectionId, fmt.Sprint(pk), snapshot)
}

func newRealtimeHookJournalID() string {
	return realtimeHookJournalIDPrefix + security.RandomStringWithAlphabet(24, "abcdefghijklmnopqrstuvwxyz0123456789")
}

func realtimeInsertHookEvent(db dbx.Builder, op, collectionId, recordId string, snapshot any) (realtimeJournalAnchor, error) {
	return realtimeInsertHookEventWithID(db, newRealtimeHookJournalID(), op, collectionId, recordId, snapshot)
}

func realtimeInsertHookEventWithID(db dbx.Builder, id, op, collectionId, recordId string, snapshot any) (realtimeJournalAnchor, error) {
	if db == nil {
		return realtimeJournalAnchor{}, errors.New("app database is closed")
	}
	var anchor realtimeJournalAnchor
	// A journal insert that cannot finish holds the release of every later row, so
	// its duration is bounded: on timeout it aborts and the caller records a gap.
	ctx, cancel := context.WithTimeout(context.Background(), realtimeJournalInsertTimeout)
	defer cancel()
	err := db.NewQuery(`
		INSERT INTO {{_realtime_events}} ([[id]], [[source]], [[op]], [[collection_id]], [[record_id]], [[snapshot]])
		VALUES ({:id}, {:source}, {:op}, {:collectionId}, {:recordId}, {:snapshot}::jsonb)
		RETURNING [[id]], [[created]], [[commit_xid]]::text AS [[xid_text]]
	`).Bind(dbx.Params{
		"id":           id,
		"source":       realtimeSourceHooks,
		"op":           op,
		"collectionId": collectionId,
		"recordId":     recordId,
		"snapshot":     snapshot,
	}).WithContext(ctx).One(&anchor)
	if err != nil {
		return realtimeJournalAnchor{}, err
	}
	return anchor, nil
}

// realtimeHandleClusterRecordMessage broadcasts a record event of another node to the local clients.
func realtimeHandleClusterRecordMessage(app core.App, payload string) error {
	// note: the record id is the last part because a custom id could contain "|"
	parts := strings.SplitN(payload, "|", 4)

	switch {
	case len(parts) == 2 && parts[0] == "journal":
		return realtimeWakeFrontier(app)
	case len(parts) == 4 && (parts[0] == "create" || parts[0] == "update"):
		action, collectionId, collectionName, recordId := parts[0], parts[1], parts[2], parts[3]

		collection, err := realtimeFindClusterCollection(app, collectionId, collectionName)
		if err != nil {
			return err
		}

		rows, err := realtimeStoredRecords(app, collection, []string{recordId})
		if err != nil {
			return err
		}
		stored, ok := rows[recordId]
		if !ok {
			return nil // already deleted
		}
		record := stored.record

		if action == "update" && collection.IsAuth() {
			if err := realtimeUpdateClientsAuth(app, record); err != nil {
				return err
			}
		}

		return realtimeBroadcastStoredRecord(app, action, stored, realtimeUnbackedCursor())
	case len(parts) == 3 && parts[0] == "delete":
		// delete|eventId|collectionName
		return realtimeWakeFrontier(app)
	default:
		return errors.New("invalid realtime record message")
	}
}

// realtimeBroadcastDeletedSnapshot broadcasts the delete event of a record
// loaded from its snapshot (the API rules are checked against the snapshot).
func realtimeBroadcastDeletedSnapshot(app core.App, collection *core.Collection, snapshot, cursor, transaction string) error {
	deliver, err := realtimeDeletedSnapshotDelivery(app, collection, snapshot, cursor, nil, transaction)
	if err != nil {
		return err
	}
	return realtimeFanOut(app, []realtimeClientDelivery{deliver}, false)
}

// realtimeDeletedSnapshotDelivery prepares the delete event of a record loaded from its snapshot.
func realtimeDeletedSnapshotDelivery(app core.App, collection *core.Collection, snapshot, cursor string, order *realtimeJournalKey, transaction string) (realtimeClientDelivery, error) {
	withFrom, params := realtimeSnapshotCTE(collection.Name, collection.Name, snapshot)

	record := core.NewRecord(collection)
	err := app.RecordQuery(collection).PreFragment(withFrom).Bind(params).Limit(1).One(record)
	if err != nil {
		return realtimeClientDelivery{}, err
	}
	realtimeMarkChanged(record, snapshot) // ruxbase

	if collection.IsAuth() {
		if err := realtimeUnsetClientsAuthByRecordModelOrProxy(app, record); err != nil {
			return realtimeClientDelivery{}, err
		}
	}

	canAccess := func(record *core.Record, requestInfo *core.RequestInfo, rule *string) (bool, error) {
		return realtimeCheckDeletedAccess(app, record, snapshot, requestInfo, rule)
	}

	// the record is built from the collection loaded by the caller
	return realtimeBoundRecordDeliverer(app, "delete", getDryCacheKey("delete", record), record, true, false, canAccess, cursor, order, transaction, nil, "")
}

// errRealtimeSnapshotIncomplete reports a captured row that cannot be judged: a
// column added or renamed after the capture would otherwise read as null.
var errRealtimeSnapshotIncomplete = errors.New("the captured record does not carry every column used by the collection")

// realtimeDanglingRelation reports whether the expression reads through a
// relation of the snapshot whose target row doesn't exist anymore (eg. removed
// by the same cascading delete), which would be judged as null.
func realtimeDanglingRelation(app core.App, collection *core.Collection, snapshot, expression string) (bool, error) {
	expression = strings.ToLower(expression)
	var columns map[string]any
	for _, field := range collection.Fields {
		relation, ok := field.(*core.RelationField)
		if !ok || !strings.Contains(expression, strings.ToLower(relation.Name)+".") {
			continue
		}
		if columns == nil {
			if err := json.Unmarshal([]byte(snapshot), &columns); err != nil {
				return false, err
			}
		}
		ids := []any{}
		switch value := columns[realtimeColumnName(relation.Name)].(type) {
		case string:
			if value != "" {
				ids = append(ids, value)
			}
		case []any:
			ids = value
		}
		if len(ids) == 0 {
			continue
		}
		target, err := app.FindCachedCollectionByNameOrId(relation.CollectionId)
		if err != nil {
			return false, err
		}
		var found int
		err = app.ConcurrentDB().Select("count(*)").From(target.Name).Where(dbx.In("id", ids...)).Row(&found)
		if err != nil {
			return false, err
		}
		if found < len(ids) {
			return true, nil
		}
	}
	return false, nil
}

// realtimeSnapshotHasColumns reports whether the snapshot carries the value of
// every column that the rule or filter expression may name.
func realtimeSnapshotHasColumns(app core.App, collection *core.Collection, snapshot, expression string) (bool, error) {
	if expression == "" {
		return true, nil
	}
	var columns map[string]json.RawMessage
	if err := json.Unmarshal([]byte(snapshot), &columns); err != nil {
		return false, nil
	}
	nulls := []string{}
	for _, column := range realtimeExpressionColumns(collection, expression) {
		raw, ok := columns[column]
		if !ok {
			return false, nil
		}
		if string(raw) == "null" {
			nulls = append(nulls, column)
		}
	}
	if len(nulls) == 0 {
		return true, nil
	}

	// some captured nulls don't tell the value of the column
	unreadable, err := realtimeUnreadableColumns(app, collection)
	if err != nil {
		return false, fmt.Errorf("failed to check the captured generated columns: %w", err)
	}
	for _, column := range nulls {
		if slices.Contains(unreadable, column) {
			return false, nil
		}
	}
	return true, nil
}

// realtimeUnreadableColumns returns the columns whose captured null can't be
// trusted: the virtual generated columns (captured as null whatever their value)
// and the fields marked as generated without a stored generated column. The
// catalog is asked because the columns can be created outside the app.
func realtimeUnreadableColumns(app core.App, collection *core.Collection) ([]string, error) {
	var rows []struct {
		Name      string `db:"name"`
		Generated string `db:"generated"`
	}
	err := app.ConcurrentDB().NewQuery(`SELECT attname AS name, attgenerated::text AS generated
		FROM pg_catalog.pg_attribute
		WHERE attrelid = to_regclass({:table}) AND attnum > 0 AND NOT attisdropped`).
		Bind(dbx.Params{"table": app.ConcurrentDB().QuoteSimpleTableName(collection.Name)}).
		All(&rows)
	if err != nil {
		return nil, err
	}

	marked := []string{}
	for _, field := range collection.Fields {
		if g, ok := field.(interface{ IsGenerated() bool }); ok && g.IsGenerated() {
			marked = append(marked, realtimeColumnName(field.GetName()))
		}
	}

	result := []string{}
	for _, row := range rows {
		if row.Generated == "v" || (row.Generated != "s" && slices.Contains(marked, row.Name)) {
			result = append(result, row.Name)
		}
	}
	return result, nil
}

// realtimeExpressionColumns returns the columns that the expression may name.
func realtimeExpressionColumns(collection *core.Collection, expression string) []string {
	expression = strings.ToLower(expression)
	result := []string{}
	for _, field := range collection.Fields {
		if strings.Contains(expression, strings.ToLower(field.GetName())) {
			result = append(result, realtimeColumnName(field.GetName()))
		}
	}
	return result
}

// realtimeColumnName returns the column name of a field as the database stores it.
func realtimeColumnName(field string) string {
	const maxIdentifierBytes = 63
	if len(field) > maxIdentifierBytes {
		return field[:maxIdentifierBytes]
	}
	return field
}

// ruxbase: the name of the row in the snapshot check is chosen once, so that the
// statement text is stable and the prepared statements are reused.
var realtimeSnapshotName = "__pb_rt__" + security.PseudorandomString(6)

// realtimeSnapshotCTE returns a "WITH" fragment that defines cteName
// as a single row of the collection table loaded from the json snapshot.
func realtimeSnapshotCTE(cteName string, collectionName string, snapshot string) (string, dbx.Params) {
	param := "__pb_rt_snapshot"

	// note: the NULL row of the table type is selected from the table itself instead of
	// casting to the type name (eg. NULL::posts) so that the cached prepared statement
	// depends on the table and it is invalidated if the collection table is recreated
	// (otherwise it fails with "cache lookup failed for type")
	withFrom := fmt.Sprintf(
		"WITH {{%s}} AS (SELECT (jsonb_populate_record((SELECT [[__pb_rt_via_row]] FROM {{%s}} [[__pb_rt_via_row]] WHERE FALSE), {:%s}::jsonb)).*)",
		inflector.Columnify(cteName),
		inflector.Columnify(collectionName),
		param,
	)

	return withFrom, dbx.Params{param: snapshot}
}

// realtimeCheckRecordSnapshotAccess is similar to realtimeCheckRecordAccess but the
// API rule and the client filter are checked against the record snapshot
// (eg. for an already deleted record).
func realtimeCheckRecordSnapshotAccess(
	app core.App,
	record *core.Record,
	snapshot string,
	requestInfo *core.RequestInfo,
	accessRule *string,
) (bool, error) {
	if requestInfo.HasSuperuserAuth() {
		return realtimeSnapshotMatchesFilter(app, record, snapshot, requestInfo)
	}

	// ruxbase: snapshot authorization has the same tenant boundary as live reads.
	if record.Collection().IsTenantScoped() {
		tenant, err := core.CheckRequestTenantId(app, requestInfo)
		if err != nil {
			return false, err
		}
		if tenant == "" || record.GetString(core.TenantIdField) != tenant {
			return false, nil
		}
	}

	if accessRule == nil {
		return false, nil
	}

	// ruxbase: a column missing from the snapshot would be judged as null
	if ok, err := realtimeSnapshotHasColumns(app, record.Collection(), snapshot, *accessRule); err != nil || !ok {
		return false, errors.Join(errRealtimeSnapshotIncomplete, err)
	}
	// the client's own filter affects only this client
	if ok, err := realtimeSnapshotHasColumns(app, record.Collection(), snapshot, requestInfo.Query[search.FilterQueryParam]); err != nil || !ok {
		return false, err
	}

	if *accessRule != "" {
		if allowed, err := realtimeSnapshotMatches(app, record, snapshot, requestInfo, *accessRule, true); err != nil || !allowed {
			if realtimeClientValueRuleError(app, accessRule, err) {
				return false, nil // ruxbase
			}
			return false, err
		}
	}

	return realtimeSnapshotMatchesFilter(app, record, snapshot, requestInfo)
}

// realtimeSnapshotMatchesFilter checks the subscription client-side filter (if any).
func realtimeSnapshotMatchesFilter(app core.App, record *core.Record, snapshot string, requestInfo *core.RequestInfo) (bool, error) {
	filter := requestInfo.Query[search.FilterQueryParam]
	if filter == "" {
		return true, nil
	}

	if err := checkForSuperuserOnlyRuleFields(requestInfo); err != nil {
		return false, nil
	}

	ok, err := realtimeSnapshotMatches(app, record, snapshot, requestInfo, filter, requestInfo.HasSuperuserAuth())
	if err != nil && realtimeFilterEvaluationError(err) {
		realtimeFilterFailure(app, err) // ruxbase
		return false, nil
	}

	return ok, err
}

func realtimeSnapshotMatches(
	app core.App,
	record *core.Record,
	snapshot string,
	requestInfo *core.RequestInfo,
	filter string,
	allowHiddenFields bool,
) (bool, error) {
	collection := record.Collection()

	// a different name so that the collection table can be still
	// referenced by the rule (eg. with @collection.*)
	dummyRandomPart := realtimeSnapshotName
	dummyCollection := *collection
	dummyCollection.Id += dummyRandomPart
	dummyCollection.Name = inflector.Columnify(dummyRandomPart) // ruxbase: short, derived aliases must fit the identifier limit

	withFrom, params := realtimeSnapshotCTE(dummyCollection.Name, collection.Name, snapshot)

	query := app.ConcurrentDB().Select("(1)").PreFragment(withFrom).From(dummyCollection.Name).AndBind(params)

	resolver := core.NewRecordFieldResolver(app, &dummyCollection, requestInfo, allowHiddenFields)

	expr, err := search.FilterData(filter).BuildExpr(resolver)
	if err != nil {
		return false, nil
	}
	query.AndWhere(expr)

	if err := resolver.UpdateQuery(query); err != nil {
		return false, err
	}

	var exists int
	err = query.Limit(1).Row(&exists)

	// An absent row is a definite denial; a failed query leaves access undecided.
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	return err == nil && exists > 0, nil
}

// warnMixedRealtimeSources warns that the nodes use different realtime sources:
// the clients of the hooks nodes don't receive the changes made through the
// replication nodes (and the changes made outside of the app).
func warnMixedRealtimeSources(app core.App) {
	app.Cluster().WarnLimited(
		"mixedRealtimeSources",
		"The nodes use different realtime sources (RUXBASE_REALTIME_SOURCE), some realtime events are not delivered",
		slog.String("source", app.Cluster().RealtimeSource()),
	)
}

// realtimeFromReplication reports whether the realtime record events of the
// app instance come from the Postgres logical replication.
func realtimeFromReplication(app core.App) bool {
	return app.Cluster().RealtimeSource() == cluster.RealtimeSourceReplication
}

// realtimeReplicationRetries are the delays of the realtime replication events broadcast retries.
var realtimeReplicationRetries = []time.Duration{100 * time.Millisecond, 500 * time.Millisecond, 2 * time.Second}

// realtimeBroadcastReplicationEvents broadcasts the stored replication events to
// the local clients and returns the ids of the events that failed (or were not found).
func realtimeBroadcastReplicationEvents(app core.App, ids []string) ([]string, error) {
	// nothing to broadcast (and to load) without connected clients
	if app.SubscriptionsBroker().TotalClients() == 0 {
		return nil, nil
	}

	events, err := app.Cluster().FindRealtimeEvents(ids)
	if err != nil {
		return ids, err
	}

	found := make(map[string]struct{}, len(events))

	var failed []string
	var errs []error

	// load the records of the create and update events with a single query per collection
	records, loadErr := realtimeReplicationEventsRecords(app, events)

	for _, event := range events {
		found[event.Id] = struct{}{}

		if loadErr != nil && event.Op != "delete" {
			failed = append(failed, event.Id)
			errs = append(errs, fmt.Errorf("event %s: %w", event.Id, loadErr))
			continue
		}

		if err := realtimeBroadcastReplicationEvent(app, event, records); err != nil {
			failed = append(failed, event.Id)
			errs = append(errs, fmt.Errorf("event %s: %w", event.Id, err))
		}
	}

	for _, id := range ids {
		if _, ok := found[id]; !ok {
			failed = append(failed, id)
			errs = append(errs, fmt.Errorf("event %s: not found", id))
		}
	}

	return failed, errors.Join(errs...)
}

// realtimeReplicationEventsRecords loads the current records of the create
// and update events (keyed by "<collectionId>/<recordId>").
func realtimeReplicationEventsRecords(app core.App, events []*cluster.RealtimeEvent) (map[string]realtimeStoredRecord, error) {
	byCollection := map[string][]string{}
	for _, event := range events {
		if event.Op != "delete" {
			byCollection[event.CollectionId] = append(byCollection[event.CollectionId], event.RecordId)
		}
	}

	result := make(map[string]realtimeStoredRecord, len(events))

	for collectionId, ids := range byCollection {
		// note: the collection id could be the table name if it was not resolved by the leader
		collection, err := realtimeFindClusterCollection(app, collectionId, collectionId)
		if err != nil {
			return nil, err
		}

		records, err := realtimeStoredRecords(app, collection, ids)
		if err != nil {
			return nil, err
		}

		for id, stored := range records {
			result[collectionId+"/"+id] = stored
		}
	}

	return result, nil
}

func realtimeBroadcastReplicationEvent(app core.App, event *cluster.RealtimeEvent, records map[string]realtimeStoredRecord) error {
	// note: the collection id could be the table name if it was not resolved by the leader
	collection, err := realtimeFindClusterCollection(app, event.CollectionId, event.CollectionId)
	if err != nil {
		return err
	}

	cursor := (realtimeJournalAnchor{Id: event.Id, Created: event.Created}).cursor()
	if event.Op == "delete" {
		return realtimeBroadcastDeletedSnapshot(app, collection, event.Snapshot, cursor, realtimeReplicationTransaction(event.Id))
	}

	stored, ok := records[event.CollectionId+"/"+event.RecordId]
	record := stored.record
	if !ok {
		return nil // already deleted
	}

	if event.Op == "update" && collection.IsAuth() {
		if err := realtimeUpdateClientsAuth(app, record); err != nil {
			return err
		}
	}

	return realtimeBroadcastStoredRecord(app, event.Op, stored, cursor)
}
