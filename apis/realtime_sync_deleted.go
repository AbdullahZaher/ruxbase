package apis

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tools/inflector"
	"github.com/AbdullahZaher/ruxbase/tools/search"
)

var errSyncDeletedRule = errors.New("failed to evaluate the deletion access rule")

// syncDeletedEvents selects the delete events of the collection captured since
// the client cursor. It expects the {:__syncDelColId} and {:__syncDelSince} params.
const syncDeletedEvents = `{{_realtime_events}}
	WHERE [[collection_id]] = {:__syncDelColId}
	  AND [[op]] IN ('delete', 'd')
	  AND (coalesce(capture_expires_at - interval '5 minutes', created) >= {:__syncDelSince} OR (id LIKE 'rt.capture.%' AND capture_expires_at IS NULL))`

// syncDeletedIds returns up to 501 ids of the deleted records that the request
// is allowed to list. The snapshots are authorized before the limit is applied,
// otherwise unrelated records can fill the window and hide authorized deletions.
//
// errRealtimeSnapshotIncomplete is returned when a snapshot cannot be judged.
func syncDeletedIds(
	ctx context.Context,
	app core.App,
	collection *core.Collection,
	requestInfo *core.RequestInfo,
	tenant string,
	since time.Time,
) (ids []string, err error) {
	// the checks and the queries have to see the same data, otherwise a delete
	// committed in between would be judged by the query but not by the checks
	err = app.RunInTransactionWithContext(ctx, func(txApp core.App) error {
		if _, err := txApp.DB().NewQuery("SET TRANSACTION ISOLATION LEVEL REPEATABLE READ, READ ONLY").
			WithContext(ctx).Execute(); err != nil {
			return err
		}
		ids, err = syncReadDeletedIds(ctx, txApp, collection, requestInfo, tenant, since)
		return err
	})
	return ids, err
}

func syncReadDeletedIds(
	ctx context.Context,
	app core.App,
	collection *core.Collection,
	requestInfo *core.RequestInfo,
	tenant string,
	since time.Time,
) ([]string, error) {
	hasTenantField := collection.Fields.GetByName(core.TenantIdField) != nil
	params := dbx.Params{"__syncDelColId": collection.Id, "__syncDelSince": since}

	rule := ""
	if collection.ListRule != nil {
		rule = *collection.ListRule
	}

	if requestInfo.HasSuperuserAuth() || (collection.ListRule != nil && rule == "" && !hasTenantField) {
		ids := []string{}
		err := app.ConcurrentDB().
			NewQuery("SELECT DISTINCT [[record_id]] FROM " + syncDeletedEvents + " ORDER BY [[record_id]] ASC LIMIT 501").
			Bind(params).WithContext(ctx).Column(&ids)
		return ids, err
	}

	if err := syncCheckDeletedSnapshots(ctx, app, collection, rule, tenant, params); err != nil {
		return nil, err
	}

	lower, upper := realtimeDeletedRuleBounds(collection, requestInfo.Auth, rule)

	ids, err := syncQueryDeletedIds(ctx, app, collection, requestInfo, tenant, lower, params)
	if err != nil || upper == lower {
		return ids, err
	}

	// a record that only the upper bound allows is neither listed nor omitted
	possible, err := syncQueryDeletedIds(ctx, app, collection, requestInfo, tenant, upper, params)
	if err != nil {
		return nil, err
	}
	if !slices.Equal(ids, possible) {
		return nil, errRealtimeSnapshotIncomplete
	}

	return ids, nil
}

// syncQueryDeletedIds returns the ids of the snapshots that match the rule.
func syncQueryDeletedIds(
	ctx context.Context,
	app core.App,
	collection *core.Collection,
	requestInfo *core.RequestInfo,
	tenant string,
	rule string,
	params dbx.Params,
) ([]string, error) {
	// ruxbase: the snapshots have their own name, so that the rule keeps reading
	// the live table when it refers back to the collection (relations, @collection.*)
	dummy := *collection
	dummy.Id += realtimeSnapshotName
	dummy.Name = inflector.Columnify(realtimeSnapshotName)

	withFrom := fmt.Sprintf(
		`WITH {{%s}} AS (
			SELECT (jsonb_populate_record((SELECT [[__pb_rt_via_row]] FROM {{%s}} [[__pb_rt_via_row]] WHERE FALSE), [[__pb_del_ev.snapshot]])).*
			FROM (SELECT [[snapshot]] FROM %s AND [[snapshot]] IS NOT NULL) [[__pb_del_ev]]
		)`,
		dummy.Name,
		inflector.Columnify(collection.Name),
		syncDeletedEvents,
	)

	idColumn := "[[" + dummy.Name + ".id]]"
	query := app.ConcurrentDB().
		Select(idColumn).
		Distinct(true).
		From(dummy.Name).
		PreFragment(withFrom).
		OrderBy(idColumn + " ASC").
		Limit(501).
		AndWhere(dbx.NewExp(idColumn + " IS NOT NULL AND " + idColumn + " != ''")).
		AndBind(params)

	if collection.Fields.GetByName(core.TenantIdField) != nil {
		query.AndWhere(dbx.HashExp{dummy.Name + "." + core.TenantIdField: tenant})
	}

	if rule != "" {
		resolver := core.NewRecordFieldResolver(app, &dummy, requestInfo, true)
		expr, err := search.FilterData(rule).BuildExpr(resolver)
		if err != nil {
			return nil, errors.Join(errSyncDeletedRule, err)
		}
		query.AndWhere(expr)
		if err := resolver.UpdateQuery(query); err != nil {
			return nil, errors.Join(errSyncDeletedRule, err)
		}
	}

	ids := []string{}
	if err := query.WithContext(ctx).Column(&ids); err != nil {
		return nil, err
	}

	return ids, nil
}

// syncCheckDeletedSnapshots fails when a pending snapshot of the tenant can't
// be judged by the rule: it is missing, its row was changed by the deleting
// transaction or it misses a column named by the rule (which would otherwise be
// judged as null).
func syncCheckDeletedSnapshots(
	ctx context.Context,
	app core.App,
	collection *core.Collection,
	rule string,
	tenant string,
	params dbx.Params,
) error {
	hasTenantField := collection.Fields.GetByName(core.TenantIdField) != nil
	bound := dbx.Params{"__syncDelModified": core.RealtimeModifiedKey}
	for name, value := range params {
		bound[name] = value
	}

	conditions := []string{}
	if rule != "" || hasTenantField {
		conditions = append(conditions, "jsonb_exists([[snapshot]], {:__syncDelModified})")
	}

	unreadable, err := realtimeUnreadableColumns(app, collection)
	if err != nil {
		return err
	}

	for i, column := range realtimeExpressionColumns(collection, rule) {
		key := fmt.Sprintf("__syncDelColumn%d", i)
		bound[key] = column
		condition := "NOT jsonb_exists([[snapshot]], {:" + key + "})"
		if slices.Contains(unreadable, column) {
			// a virtual generated column is captured as null
			condition += " OR [[snapshot]] -> CAST({:" + key + "} AS text) = 'null'::jsonb"
		}
		conditions = append(conditions, condition)
	}

	if hasTenantField {
		bound["__syncDelTenant"] = tenant
		for i := range conditions {
			// an emptied tenant may have been the one of the request
			conditions[i] = "((" + conditions[i] + ") AND coalesce([[snapshot]] ->> 'tenant_id', '') IN ('', {:__syncDelTenant}))"
		}
		// a snapshot without the tenant column can't be attributed to any tenant
		conditions = append(conditions, "NOT jsonb_exists([[snapshot]], 'tenant_id')")
	}

	// an event without a captured row can't be judged at all
	conditions = append(conditions, "[[snapshot]] IS NULL")

	var incomplete bool
	err = app.ConcurrentDB().
		NewQuery("SELECT EXISTS(SELECT 1 FROM " + syncDeletedEvents + " AND (" + strings.Join(conditions, " OR ") + "))").
		Bind(bound).WithContext(ctx).Row(&incomplete)
	if err != nil {
		return err
	}
	if incomplete {
		return errRealtimeSnapshotIncomplete
	}

	return nil
}
