package apis

import (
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
	if err := e.App.ConcurrentDB().NewQuery("SELECT clock_timestamp()").Row(&syncTimestamp); err != nil {
		return e.InternalServerError("Failed to establish sync timestamp", err)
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
				q.AndWhere(dbx.NewExp("[["+tableName+".updated]] >= {:since}", dbx.Params{"since": sinceTime.Format("2006-01-02 15:04:05.000Z07:00")}))
			}
		} else {
			q.OrderBy("[[" + tableName + ".id]] ASC")
		}
		return q.All(&rawRecords)
	}
	if strict {
		err = core.RunAsRLSRole(e.App, reqInfo.Auth, core.RLSRuleList, execSyncQuery)
	} else {
		err = execSyncQuery(e.App)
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
				  AND [[created]] >= {:since}
				ORDER BY [[record_id]] ASC
				LIMIT 501
			`).Bind(dbx.Params{
				"colId": col.Id,
				"since": sinceTime,
			}).All(&rows); err != nil {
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
						  AND [[created]] >= {:__syncDelSince}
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
			if err := delQ.All(&rows); err != nil {
				return e.InternalServerError("Failed to query authorized deletions", err)
			}
			for _, row := range rows {
				if row.Id != "" {
					deletedIds = append(deletedIds, row.Id)
				}
			}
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
	member, err := e.App.GetTenantMembership(tenant, info.Auth.Id)
	return tenant, err == nil && member != nil && member.Status == core.MembershipStatusActive
}

func realtimeBatchSync(e *core.RequestEvent) error {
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
	if err := e.App.DB().NewQuery("SELECT clock_timestamp()").Row(&syncTimestamp); err != nil {
		return e.InternalServerError("Failed to establish sync timestamp", err)
	}
	applied := make([]mutationResult, 0)
	conflicts := make([]mutationResult, 0)
	err = e.App.RunInTransaction(func(txApp core.App) error {
		for _, m := range form.Mutations {
			action := strings.ToLower(strings.TrimSpace(m.Action))
			id := strings.TrimSpace(m.Id)
			result := mutationResult{Id: id, Action: action, Status: "rejected", Error: "Mutation rejected"}
			if strings.ContainsAny(id, "/?%#") || (action != "create" && action != "update" && action != "delete") {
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
			mutationErr := txApp.RunInTransaction(func(mutationApp core.App) error {
				var existing *core.Record
				if id != "" {
					// Serialize existing-row authorization and LWW decisions with
					// concurrent mutations of the same record.
					var lockedID string
					lockErr := mutationApp.NonconcurrentDB().NewQuery(
						"SELECT [[id]] FROM {{"+inflector.Columnify(col.Name)+"}} WHERE [[id]] = {:id} FOR UPDATE",
					).Bind(dbx.Params{"id": id}).Row(&lockedID)
					if lockErr != nil && !errors.Is(lockErr, sql.ErrNoRows) {
						return lockErr
					}
					if lockErr == nil {
						var findErr error
						existing, findErr = mutationApp.FindRecordById(col, id)
						if findErr != nil {
							return findErr
						}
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
						result.Status, result.Error = "applied", ""
						return nil
					}
					method, accessRule = http.MethodDelete, col.DeleteRule
				}
				if method != http.MethodPost {
					path += "/" + id
				}

				if existing != nil && !clientTime.IsZero() && clientTime.Before(existing.GetDateTime("updated").Time()) {
					info := reqInfo.Clone()
					info.Method, info.Context, info.Body = method, core.RequestInfoContextBatch, m.Data
					ok, accessErr := mutationApp.CanAccessRecord(existing, info, accessRule)
					if accessErr != nil || !ok {
						return errors.New("mutation access denied")
					}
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
				result.Id, result.Status, result.Error = savedID, "applied", ""
				return nil
			})
			if mutationErr != nil {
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
