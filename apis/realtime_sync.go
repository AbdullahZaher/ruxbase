package apis

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tools/inflector"
	"github.com/AbdullahZaher/ruxbase/tools/router"
	"github.com/AbdullahZaher/ruxbase/tools/search"
)

// bindRealtimeSync registers delta sync and batch sync endpoints on the API router group.
func bindRealtimeSync(app core.App, rg *router.RouterGroup[*core.RequestEvent]) {
	sub := rg.Group("/realtime")
	sub.GET("/sync", realtimeDeltaSync)
	sub.POST("/sync", realtimeBatchSync)
}

func realtimeDeltaSync(e *core.RequestEvent) error {
	ctx, cancel := context.WithTimeout(e.Request.Context(), 15*time.Second)
	defer cancel()
	e.Request = e.Request.WithContext(ctx)
	collectionName := strings.TrimSpace(e.Request.URL.Query().Get("collection"))
	if collectionName == "" {
		return e.BadRequestError("collection query parameter is required", nil)
	}

	col, err := e.App.FindCachedCollectionByNameOrId(collectionName)
	if err != nil || col == nil {
		return e.NotFoundError("Collection not found", err)
	}

	// Superusers bypass rules; non-superusers require non-nil ListRule
	if !e.HasSuperuserAuth() && col.ListRule == nil {
		return e.ForbiddenError("Only superusers can access this collection", nil)
	}

	sinceStr := strings.TrimSpace(e.Request.URL.Query().Get("since"))
	var sinceTime time.Time
	if sinceStr != "" {
		t, err := time.Parse(time.RFC3339Nano, sinceStr)
		if err != nil {
			t, err = time.Parse(time.RFC3339, sinceStr)
		}
		if err != nil {
			return e.BadRequestError("Invalid sync timestamp", nil)
		}
		sinceTime = t.UTC()
	}

	var syncTimestamp time.Time
	if err := e.App.ConcurrentDB().NewQuery("SELECT clock_timestamp()").WithContext(ctx).Row(&syncTimestamp); err != nil {
		return e.InternalServerError("Failed to establish sync timestamp", err)
	}

	if sinceTime.After(syncTimestamp) {
		return e.BadRequestError("Sync timestamp is in the future", nil)
	}

	reqInfo, err := e.RequestInfo()
	if err != nil {
		return firstApiError(err, e.BadRequestError("", err))
	}

	hasTenantField := col.Fields.GetByName(core.TenantIdField) != nil
	activeTenant, tenantAllowed := syncActiveTenant(e, col, reqInfo)
	if !tenantAllowed {
		return e.ForbiddenError("Tenant access denied", nil)
	}

	if !sinceTime.IsZero() {
		if syncTimestamp.Sub(sinceTime) > realtimeReplayRetention {
			return e.Error(http.StatusConflict, "Sync history expired; full resynchronization required.", nil)
		}
		ok, err := realtimeHistoryAvailable(e.App, sinceTime, []any{col.Id})
		if err != nil || !ok {
			return e.Error(http.StatusConflict, "Sync history unavailable; full resynchronization required.", nil)
		}
	}

	var capturedIDs []any
	if !sinceTime.IsZero() && col.Fields.GetByName("updated") != nil {
		err := e.App.ConcurrentDB().NewQuery(`SELECT DISTINCT record_id FROM public._realtime_events
		 WHERE collection_id={:c} AND op IN ('create','update','c','u')
		 AND ({:unscoped} OR snapshot->>'tenant_id'={:tenant})
		 AND (coalesce(capture_expires_at - interval '5 minutes',created)>={:since} OR (id LIKE 'rt.capture.%' AND capture_expires_at IS NULL))
		 ORDER BY record_id LIMIT 501`).Bind(dbx.Params{"c": col.Id, "since": sinceTime, "unscoped": reqInfo.HasSuperuserAuth() || !hasTenantField, "tenant": activeTenant}).WithContext(ctx).Column(&capturedIDs)
		if err != nil {
			return e.InternalServerError("Failed to inspect committed sync captures", err)
		}
		if len(capturedIDs) > 500 {
			return e.Error(http.StatusConflict, "Sync capture window exceeds the supported limit; full resynchronization required.", nil)
		}
	}
	// Push col.ListRule directly into the SQL WHERE clause (matching recordsList in record_crud.go)
	// instead of fetching 500 cross-tenant rows and running N+1 CanAccessRecord SQL queries per row.
	strict := isRLSStrictRequest(e, reqInfo, col, core.RLSRuleList)
	var rawRecords []*core.Record
	var ruleErr error
	execSyncQuery := func(app core.App) error {
		q := app.RecordQuery(col).Limit(501)
		if !reqInfo.HasSuperuserAuth() && col.ListRule != nil && *col.ListRule != "" {
			resolver := core.NewRecordFieldResolver(app, col, reqInfo, true)
			expr, err := search.FilterData(*col.ListRule).BuildExpr(resolver)
			if err != nil {
				ruleErr = err
				return err
			}
			// In strict RLS mode, PostgreSQL's SECURITY DEFINER policy function already enforces
			// relation-based ListRules as the table owner; pushing a JOIN-based ListRule into the
			// outer ruxbase_api query can fail-closed to 0 rows if a joined collection (e.g. users)
			// has ListRule == nil. Scalar ListRules (0 joins, e.g. tenant_id = @request.auth.tenant_id)
			// are still pushed for B-Tree index usage.
			if !strict || !resolver.HasJoins() {
				q.AndWhere(expr)
				if err := resolver.UpdateQuery(q); err != nil {
					ruleErr = err
					return err
				}
			}
		}
		tableName := inflector.Columnify(col.Name)
		if hasTenantField && !reqInfo.HasSuperuserAuth() {
			q.AndWhere(dbx.HashExp{tableName + "." + core.TenantIdField: activeTenant})
		}
		if col.Fields.GetByName("updated") != nil {
			q.OrderBy("[["+tableName+".updated]] ASC", "[["+tableName+".id]] ASC")
			if !sinceTime.IsZero() {
				q.AndWhere(dbx.Or(dbx.NewExp("[["+tableName+".updated]] >= {:since}", dbx.Params{"since": sinceTime.Format("2006-01-02 15:04:05.000Z07:00")}), dbx.In(tableName+".id", capturedIDs...)))
			}
		} else {
			q.OrderBy("[[" + tableName + ".id]] ASC")
		}
		return q.WithContext(ctx).All(&rawRecords)
	}
	if strict {
		err = core.RunAsRLSRequest(e.App, reqInfo, core.RLSRuleList, execSyncQuery)
	} else {
		err = core.RunInTenantScope(e.App, reqInfo, col, execSyncQuery)
	}
	if ruleErr != nil {
		return firstApiError(ruleErr, e.ForbiddenError("Failed to evaluate collection access rule.", ruleErr))
	}
	if err != nil {
		return e.InternalServerError("Failed to query records for sync", err)
	}

	// The legacy timestamp response cannot describe a partial page safely.
	// Reject overflow rather than advancing a cursor past undelivered records.
	if len(rawRecords) > 500 {
		return e.Error(http.StatusConflict, "Sync window exceeds the supported limit; full resynchronization required.", nil)
	}

	// Apply the regular record-enrichment contract before exporting fields.
	if err := EnrichRecords(e, rawRecords); err != nil {
		return e.InternalServerError("Failed to enrich sync records", err)
	}
	accessibleRecords := make([]map[string]any, 0, len(rawRecords))
	for _, rec := range rawRecords {
		accessibleRecords = append(accessibleRecords, rec.PublicExport())
	}

	// Query deleted record IDs from _realtime_events in a single O(1) SQL CTE query
	// with fail-closed snapshot, ListRule, and tenant-isolation authorization.
	deletedIds := make([]string, 0)
	if !sinceTime.IsZero() {
		tableName := inflector.Columnify(col.Name)
		publicUnscoped := col.ListRule != nil && *col.ListRule == "" && !hasTenantField

		if reqInfo.HasSuperuserAuth() || publicUnscoped {
			var rows []struct {
				RecordId string `db:"record_id"`
			}
			if err := e.App.ConcurrentDB().NewQuery(`
				SELECT DISTINCT [[record_id]]
				FROM {{_realtime_events}}
				WHERE [[collection_id]] = {:colId}
				  AND [[op]] IN ('delete', 'd')
				  AND (coalesce(capture_expires_at - interval '5 minutes', created) >= {:since} OR (id LIKE 'rt.capture.%' AND capture_expires_at IS NULL))
				ORDER BY [[record_id]] ASC
				LIMIT 501
			`).Bind(dbx.Params{
				"colId": col.Id,
				"since": sinceTime,
			}).WithContext(ctx).All(&rows); err != nil {
				return e.InternalServerError("Failed to query deleted records", err)
			}
			for _, row := range rows {
				deletedIds = append(deletedIds, row.RecordId)
			}
		} else {
			// Authorize snapshots before applying the result limit; otherwise unrelated
			// tenants can fill the window and hide authorized deletions.
			withFrom := fmt.Sprintf(
				`WITH {{%s}} AS (
					SELECT (jsonb_populate_record((SELECT [[__pb_rt_row]] FROM {{%s}} [[__pb_rt_row]] WHERE FALSE), [[__pb_del_ev.snapshot]])).*
					FROM (
						SELECT [[snapshot]]
						FROM {{_realtime_events}}
						WHERE [[collection_id]] = {:__syncDelColId}
						  AND [[op]] IN ('delete', 'd')
						  AND (coalesce(capture_expires_at - interval '5 minutes', created) >= {:__syncDelSince} OR (id LIKE 'rt.capture.%%' AND capture_expires_at IS NULL))
						  AND [[snapshot]] IS NOT NULL
					) [[__pb_del_ev]]
				)`,
				tableName,
				tableName,
			)
			delQ := e.App.ConcurrentDB().
				Select("[[" + tableName + ".id]]").
				Distinct(true).
				From(tableName).
				PreFragment(withFrom).
				OrderBy("[[" + tableName + ".id]] ASC").
				Limit(501).
				AndWhere(dbx.NewExp("[[" + tableName + ".id]] IS NOT NULL AND [[" + tableName + ".id]] != ''")).
				AndBind(dbx.Params{
					"__syncDelColId": col.Id,
					"__syncDelSince": sinceTime,
				})

			if hasTenantField {
				delQ.AndWhere(dbx.HashExp{tableName + "." + core.TenantIdField: activeTenant})
			}

			if col.ListRule != nil && *col.ListRule != "" {
				delResolver := core.NewRecordFieldResolver(e.App, col, reqInfo, true)
				expr, err := search.FilterData(*col.ListRule).BuildExpr(delResolver)
				if err != nil {
					return e.ForbiddenError("Failed to evaluate deletion access rule", err)
				}
				delQ.AndWhere(expr)
				if err := delResolver.UpdateQuery(delQ); err != nil {
					return e.ForbiddenError("Failed to evaluate deletion access rule", err)
				}
			}

			var rows []struct {
				Id string `db:"id"`
			}
			if err := delQ.WithContext(ctx).All(&rows); err != nil {
				return e.InternalServerError("Failed to query authorized deletions", err)
			}
			for _, row := range rows {
				if row.Id != "" {
					deletedIds = append(deletedIds, row.Id)
				}
			}
		}
	}

	if err := ctx.Err(); err != nil {
		return e.InternalServerError("Sync request deadline exceeded", err)
	}
	if !sinceTime.IsZero() {
		ok, err := realtimeHistoryAvailable(e.App, sinceTime, []any{col.Id})
		if err != nil || !ok {
			return e.Error(http.StatusConflict, "Sync history unavailable; full resynchronization required.", nil)
		}
	}
	if len(deletedIds) > 500 {
		return e.Error(http.StatusConflict, "Deletion window exceeds the supported limit; full resynchronization required.", nil)
	}
	return e.JSON(http.StatusOK, map[string]any{
		"collection": col.Name,
		"syncedAt":   syncTimestamp.UTC().Format(time.RFC3339Nano),
		"records":    accessibleRecords,
		"deleted":    deletedIds,
	})
}

type syncMutation struct {
	Action          string         `json:"action"` // "create", "update", "delete"
	Id              string         `json:"id"`
	Data            map[string]any `json:"data"`
	ClientUpdatedAt string         `json:"clientUpdatedAt"`
	MutationId      string         `json:"mutationId,omitempty"`
}

type batchSyncRequest struct {
	Collection string         `json:"collection"`
	Mutations  []syncMutation `json:"mutations"`
}

type mutationResult struct {
	Id      string         `json:"id"`
	Action  string         `json:"action"`
	Status  string         `json:"status"` // "applied", "conflict_server_won", "rejected"
	Current map[string]any `json:"current,omitempty"`
	Error   string         `json:"error,omitempty"`
}

// syncActiveTenant applies the same active-membership gate to live records,
// deleted snapshots and mutations. Superusers retain their normal bypass.
func syncActiveTenant(e *core.RequestEvent, col *core.Collection, info *core.RequestInfo) (string, bool) {
	if info.HasSuperuserAuth() || col.Fields.GetByName(core.TenantIdField) == nil {
		return "", true
	}
	// ruxbase: scoped collections share the canonical records API contract:
	// an explicit, verified tenant header is required (no auth-field fallback).
	if col.IsTenantScoped() {
		tenant, err := requireRequestTenant(e, info, col)
		return tenant, err == nil
	}
	if info.Auth == nil {
		return "", false
	}
	tenant := strings.TrimSpace(e.Request.Header.Get("X-Tenant-Id"))
	if tenant == "" {
		tenant = info.Auth.GetString(core.TenantIdField)
	}
	if tenant == "" {
		return "", false
	}
	principal := core.NewUserPrincipal(info.Auth.Id, info.Auth.Collection().Id, tenant, nil)
	return tenant, e.App.ValidateTenantAccess(principal, tenant) == nil
}

func realtimeBatchSync(e *core.RequestEvent) error {
	ctx, cancel := context.WithTimeout(e.Request.Context(), 15*time.Second)
	defer cancel()
	e.Request = e.Request.WithContext(ctx)
	form := new(batchSyncRequest)
	if err := e.BindBody(form); err != nil {
		return e.BadRequestError("Invalid batch sync payload", err)
	}
	col, err := e.App.FindCachedCollectionByNameOrId(strings.TrimSpace(form.Collection))
	if err != nil || col == nil {
		return e.NotFoundError("Collection not found", err)
	}
	if col.IsView() {
		return e.BadRequestError("Unsupported collection type", nil)
	}
	if len(form.Mutations) > 500 {
		return e.BadRequestError("Too many sync mutations", nil)
	}
	reqInfo, err := e.RequestInfo()
	if err != nil {
		return e.BadRequestError("Invalid request context", err)
	}
	activeTenant, allowed := syncActiveTenant(e, col, reqInfo)
	if !allowed {
		return e.ForbiddenError("Tenant access denied", nil)
	}
	tenantScoped := col.Fields.GetByName(core.TenantIdField) != nil && !reqInfo.HasSuperuserAuth()

	var syncTimestamp time.Time
	if err := e.App.DB().NewQuery("SELECT clock_timestamp()").WithContext(ctx).Row(&syncTimestamp); err != nil {
		return e.InternalServerError("Failed to establish sync timestamp", err)
	}
	applied := make([]mutationResult, 0)
	conflicts := make([]mutationResult, 0)
	err = e.App.RunInTransactionWithContext(ctx, func(txApp core.App) error {
		// Bound individual statements and lock acquisition for nested CRUD work.
		if _, err := txApp.DB().NewQuery("SELECT set_config('lock_timeout', '2s', true), set_config('statement_timeout', '5s', true)").WithContext(ctx).Execute(); err != nil {
			return err
		}
		for _, m := range form.Mutations {
			if err := ctx.Err(); err != nil {
				return err
			}
			action := strings.ToLower(strings.TrimSpace(m.Action))
			id := strings.TrimSpace(m.Id)
			result := mutationResult{Id: id, Action: action, Status: "rejected", Error: "Mutation rejected"}
			if strings.ContainsAny(id, "/?%#") || (action != "create" && action != "update" && action != "delete") || (m.MutationId != "" && action != "delete") {
				conflicts = append(conflicts, result)
				continue
			}
			var clientTime time.Time
			if m.ClientUpdatedAt != "" {
				clientTime, err = time.Parse(time.RFC3339Nano, m.ClientUpdatedAt)
				if err != nil {
					conflicts = append(conflicts, result)
					continue
				}
			}

			// Each mutation uses a savepoint, so an invalid mutation cannot poison
			// the remaining transaction or be reported as committed.
			mutationErr := txApp.RunInTransactionWithContext(ctx, func(mutationApp core.App) error {
				// ruxbase: do not reuse request-cached membership authority across
				// mutation or row-lock waits in an offline batch.
				recheckTenant := func() error {
					if !tenantScoped {
						return nil
					}
					principal := core.NewUserPrincipal(reqInfo.Auth.Id, reqInfo.Auth.Collection().Id, activeTenant, nil)
					return mutationApp.ValidateTenantAccess(principal, activeTenant)
				}
				if err := recheckTenant(); err != nil {
					return err
				}
				var receiptKey, receiptHash string
				if m.MutationId != "" {
					var receiptErr error
					receiptKey, receiptHash, receiptErr = syncDeleteReceiptIdentity(mutationApp, reqInfo.Auth, activeTenant, col, m, id)
					if receiptErr != nil {
						return receiptErr
					}
					found, receiptErr := syncFindDeleteReceipt(ctx, mutationApp, receiptKey, receiptHash)
					if receiptErr != nil {
						return receiptErr
					}
					// Recheck current membership/token after any lock wait.
					if _, _, receiptErr = syncDeleteReceiptIdentity(mutationApp, reqInfo.Auth, activeTenant, col, m, id); receiptErr != nil {
						return receiptErr
					}
					if found {
						result.Status, result.Error = "applied", ""
						return nil
					}
				}
				var existing *core.Record
				if id != "" {
					var findErr error
					existing, findErr = mutationApp.FindRecordById(col, id)
					if findErr != nil && !errors.Is(findErr, sql.ErrNoRows) {
						return findErr
					}
				}
				if existing != nil && tenantScoped && existing.GetString(core.TenantIdField) != activeTenant {
					return errors.New("tenant mismatch")
				}

				method := http.MethodPost
				path := "/api/collections/" + col.Id + "/records"
				var accessRule *string
				switch action {
				case "create":
					if !reqInfo.HasSuperuserAuth() && col.CreateRule == nil {
						return errors.New("create access denied")
					}
					if existing != nil {
						method, accessRule = http.MethodPatch, col.UpdateRule
					}
				case "update":
					if existing == nil {
						return errors.New("record unavailable")
					}
					method, accessRule = http.MethodPatch, col.UpdateRule
				case "delete":
					if !reqInfo.HasSuperuserAuth() && col.DeleteRule == nil {
						return errors.New("delete access denied")
					}
					if existing == nil {
						// Absence is sufficient only when every record in
						// this collection is deletable by this principal.
						// A scoped/rule-dependent retry requires durable
						// authorization evidence; do not create an oracle.
						if receiptKey == "" && id != "" && (reqInfo.HasSuperuserAuth() || (!tenantScoped && col.DeleteRule != nil && *col.DeleteRule == "")) {
							result.Status, result.Error = "applied", ""
							return nil
						}
						return errors.New("record unavailable")
					}
					method, accessRule = http.MethodDelete, col.DeleteRule
				}
				if method != http.MethodPost {
					path += "/" + id
				}

				if existing != nil {
					// Check access before locking, then recheck under the lock.
					info := reqInfo.Clone()
					info.Method, info.Context, info.Body = method, core.RequestInfoContextBatch, m.Data
					ok, accessErr := mutationApp.CanAccessRecord(existing, info, accessRule)
					if accessErr != nil || !ok {
						return errors.New("mutation access denied")
					}
					var lockedID string
					lockSQL := fmt.Sprintf("SELECT [[id]] FROM {{%s}} WHERE [[id]] = {:id} FOR UPDATE", inflector.Columnify(col.Name))
					if err := mutationApp.NonconcurrentDB().NewQuery(lockSQL).Bind(dbx.Params{"id": id}).WithContext(ctx).Row(&lockedID); err != nil {
						return err
					}
					existing, err = mutationApp.FindRecordById(col, id)
					if err != nil || (tenantScoped && existing.GetString(core.TenantIdField) != activeTenant) {
						return errors.New("record unavailable")
					}
					if err := recheckTenant(); err != nil {
						return err
					}
					ok, accessErr = mutationApp.CanAccessRecord(existing, info, accessRule)
					if accessErr != nil || !ok {
						return errors.New("mutation access denied")
					}
				}

				if existing != nil && !clientTime.IsZero() && clientTime.Before(existing.GetDateTime("updated").Time()) {
					result.Status, result.Error = "conflict_server_won", ""
					// The canonical view endpoint may additionally hide fields via
					// enrich hooks. Non-superusers must fetch Current through it.
					if reqInfo.HasSuperuserAuth() {
						result.Current = existing.PublicExport()
					}
					return nil
				}

				data := maps.Clone(m.Data)
				if data == nil {
					data = map[string]any{}
				}
				if method == http.MethodPost && id != "" {
					data["id"] = id
				}
				// Reuse the regular CRUD permission, validation, manage-rule and
				// request hook pipeline rather than directly loading/saving records.
				ir := &core.InternalRequest{Method: method, URL: path, Body: data}
				var savedID string
				response, err := processInternalRequest(mutationApp, e, ir, core.RequestInfoContextBatch, func(value any) error {
					rec, ok := value.(*core.Record)
					if !ok || rec == nil {
						return errors.New("missing mutation record")
					}
					if tenantScoped && rec.GetString(core.TenantIdField) != activeTenant {
						return errors.New("mutation would change tenant scope")
					}
					savedID = rec.Id
					return nil
				})
				if err != nil {
					return err
				}
				if response == nil || response.Status < 200 || response.Status >= 300 || savedID == "" {
					return errors.New("mutation did not complete")
				}
				if receiptKey != "" {
					if _, _, receiptErr := syncDeleteReceiptIdentity(mutationApp, reqInfo.Auth, activeTenant, col, m, id); receiptErr != nil {
						return receiptErr
					}
					if err := syncStoreDeleteReceipt(ctx, mutationApp, receiptKey, receiptHash); err != nil {
						return err
					}
				}
				result.Id, result.Status, result.Error = savedID, "applied", ""
				return nil
			})
			if mutationErr != nil {
				if errors.Is(mutationErr, core.ErrSavepointRecovery) || ctx.Err() != nil {
					return mutationErr
				}
				// Never expose database errors or inaccessible record data.
				result = mutationResult{Id: id, Action: action, Status: "rejected", Error: "Mutation rejected"}
			}
			if result.Status == "applied" {
				applied = append(applied, result)
			} else {
				conflicts = append(conflicts, result)
			}
		}
		return nil
	})
	if err != nil {
		return e.InternalServerError("Failed to execute sync batch", err)
	}
	return e.JSON(http.StatusOK, map[string]any{
		"collection": col.Name,
		"syncedAt":   syncTimestamp.UTC().Format(time.RFC3339Nano),
		"applied":    applied,
		"conflicts":  conflicts,
	})
}
