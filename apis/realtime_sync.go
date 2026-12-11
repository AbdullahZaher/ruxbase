package apis

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tools/router"
	"github.com/AbdullahZaher/ruxbase/tools/types"
)

// maxSyncMutations is the max number of mutations of a single batch sync request.
const maxSyncMutations = 500

const (
	syncStatusApplied   = "applied"
	syncStatusServerWon = "conflict_server_won"
	syncStatusRejected  = "rejected"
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

	col, err := e.App.FindCollectionByNameOrId(collectionName)
	if err != nil {
		return e.NotFoundError("Collection not found", err)
	}

	// Superusers bypass rules; non-superusers require non-nil ListRule
	if !e.HasSuperuserAuth() && col.ListRule == nil {
		return e.ForbiddenError("Only superusers can access this collection", nil)
	}

	reqInfo, err := e.RequestInfo()
	if err != nil {
		return e.BadRequestError("", err)
	}

	// ruxbase: tenant isolation
	tenantId, err := requireRequestTenant(e, reqInfo, col)
	if err != nil {
		return err
	}

	sinceStr := strings.TrimSpace(e.Request.URL.Query().Get("since"))
	var sinceTime time.Time
	if sinceStr != "" {
		t, err := time.Parse(time.RFC3339Nano, sinceStr)
		if err != nil {
			t, err = time.Parse(time.RFC3339, sinceStr)
		}
		if err == nil {
			sinceTime = t.UTC()
		}
	}

	var syncTimestamp time.Time
	_ = e.App.DB().NewQuery("SELECT clock_timestamp()").Row(&syncTimestamp)
	if syncTimestamp.IsZero() {
		syncTimestamp = time.Now().UTC()
	}

	// Query updated records
	// (ruxbase: with the database tenant restrictions, see core.RunInTenantScope)
	var rawRecords []*core.Record
	err = core.RunInTenantScope(e.App, reqInfo, col, func(app core.App) error {
		q := app.RecordQuery(col).Limit(500)
		whereTenant(e.App, reqInfo, col, q) // ruxbase: tenant isolation
		if col.Fields.GetByName("updated") != nil {
			q.OrderBy("[[updated]] ASC")
			if !sinceTime.IsZero() {
				q.AndWhere(dbx.NewExp("[[updated]] >= {:since}", dbx.Params{"since": sinceTime.Format("2006-01-02 15:04:05.000Z07:00")}))
			}
		} else {
			q.OrderBy("[[id]] ASC")
		}

		return q.All(&rawRecords)
	})
	if err != nil {
		return e.InternalServerError("Failed to query records for sync", err)
	}

	// Filter accessible records
	accessibleRecords := make([]map[string]any, 0, len(rawRecords))
	for _, rec := range rawRecords {
		if e.HasSuperuserAuth() {
			accessibleRecords = append(accessibleRecords, rec.PublicExport())
			continue
		}
		if ok, _ := e.App.CanAccessRecord(rec, reqInfo, col.ListRule); ok {
			accessibleRecords = append(accessibleRecords, rec.PublicExport())
		}
	}

	// Query deleted record IDs from _realtime_events
	deletedIds := make([]string, 0)
	if !sinceTime.IsZero() {
		var rows []struct {
			RecordId string `db:"record_id"`
		}
		query := `
			SELECT DISTINCT [[record_id]]
			FROM {{_realtime_events}}
			WHERE [[collection_id]] = {:colId}
			  AND [[op]] IN ('delete', 'd')
			  AND [[created]] >= {:since}
		`
		params := dbx.Params{
			"colId": col.Id,
			"since": sinceTime,
		}
		// ruxbase: only the deleted records of the request tenant
		if tenantId != "" {
			query += " AND [[snapshot]]->>'tenant_id' = {:tenant}"
			params["tenant"] = tenantId
		}
		_ = e.App.DB().NewQuery(query).Bind(params).All(&rows)

		for _, row := range rows {
			deletedIds = append(deletedIds, row.RecordId)
		}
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

func realtimeBatchSync(e *core.RequestEvent) error {
	form := new(batchSyncRequest)
	if err := e.BindBody(form); err != nil {
		return e.BadRequestError("Invalid batch sync payload", err)
	}

	if len(form.Mutations) > maxSyncMutations {
		return e.BadRequestError(fmt.Sprintf("A sync batch can't have more than %d mutations", maxSyncMutations), nil)
	}

	col, err := e.App.FindCollectionByNameOrId(strings.TrimSpace(form.Collection))
	if err != nil {
		return e.NotFoundError("Collection not found", err)
	}

	// ruxbase: tenant isolation
	requestInfo, err := e.RequestInfo()
	if err != nil {
		return e.BadRequestError("", err)
	}
	if _, err := requireRequestTenant(e, requestInfo, col); err != nil {
		return err
	}

	var syncTimestamp time.Time
	_ = e.App.DB().NewQuery("SELECT clock_timestamp()").Row(&syncTimestamp)
	if syncTimestamp.IsZero() {
		syncTimestamp = time.Now().UTC()
	}

	applied := make([]mutationResult, 0, len(form.Mutations))
	conflicts := make([]mutationResult, 0, len(form.Mutations))

	// each mutation is applied on its own, so a rejected one doesn't affect the others
	for _, m := range form.Mutations {
		result := applySyncMutation(e, col, m)
		switch {
		case result == nil: // unknown action
		case result.Status == syncStatusApplied:
			applied = append(applied, *result)
		default:
			conflicts = append(conflicts, *result)
		}
	}

	return e.JSON(http.StatusOK, map[string]any{
		"collection": col.Name,
		"syncedAt":   syncTimestamp.UTC().Format(time.RFC3339Nano),
		"applied":    applied,
		"conflicts":  conflicts,
	})
}

// applySyncMutation applies a single offline mutation through the records API
// handlers, so that the collection API rules, the request hooks and the field
// protections are the same as for the regular record requests.
func applySyncMutation(e *core.RequestEvent, col *core.Collection, m syncMutation) *mutationResult {
	action := strings.ToLower(strings.TrimSpace(m.Action))
	recordId := strings.TrimSpace(m.Id)
	result := &mutationResult{Id: recordId, Action: action}

	reject := func(message string) *mutationResult {
		result.Status = syncStatusRejected
		result.Error = message
		return result
	}
	apply := func() *mutationResult {
		result.Status = syncStatusApplied
		return result
	}

	var rule *string
	switch action {
	case "create":
		rule = col.CreateRule
	case "update":
		rule = col.UpdateRule
	case "delete":
		rule = col.DeleteRule
	default:
		return nil
	}

	if rule == nil && !e.HasSuperuserAuth() {
		return reject("The collection rules don't allow to " + action + " records")
	}

	// the id is used as a path segment of the records API url
	if strings.ContainsAny(recordId, "/?#%") {
		return reject("Invalid record id")
	}

	var existing *core.Record
	if recordId != "" {
		// ruxbase: the records of other tenants don't exist for the request
		record, err := e.App.FindRecordById(col, recordId, func(q *dbx.SelectQuery) error {
			requestInfo, err := e.RequestInfo()
			if err != nil {
				return err
			}
			whereTenant(e.App, requestInfo, col, q)
			return nil
		})
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			e.App.Logger().Warn("Failed to load a sync record", "error", err)
			return reject("Failed to load the record")
		}
		if err == nil {
			existing = record
		}
	}

	recordsURL := "/api/collections/" + col.Name + "/records"

	if existing == nil {
		switch action {
		case "update":
			result.Status = syncStatusServerWon
			result.Error = "Record not found on server"
			return result
		case "delete":
			return apply() // already deleted
		}

		data := maps.Clone(m.Data)
		if data == nil {
			data = map[string]any{}
		}
		if recordId != "" {
			data["id"] = recordId
		}

		response, err := processInternalRequest(e.App, e, &core.InternalRequest{
			Method: http.MethodPost,
			URL:    recordsURL,
			Body:   data,
		}, core.RequestInfoContextDefault, nil)
		if err != nil {
			return reject(syncErrorMessage(err))
		}

		if raw, ok := response.Body.(types.JSONRaw); ok {
			created := struct {
				Id string `json:"id"`
			}{}
			if json.Unmarshal(raw, &created) == nil && created.Id != "" {
				result.Id = created.Id
			}
		}

		return apply()
	}

	// Last-Write-Wins
	if syncIsStale(existing, m.ClientUpdatedAt) {
		// the server record is returned only to the clients that can view it
		current := syncViewableRecord(e, existing)
		if current == nil {
			return reject("Insufficient permissions to access the record")
		}
		result.Status = syncStatusServerWon
		result.Current = current
		return result
	}

	request := &core.InternalRequest{
		Method: http.MethodDelete,
		URL:    recordsURL + "/" + existing.Id,
	}
	if action != "delete" {
		// a "create" of an existing record is an update (eg. a retried offline create)
		request.Method = http.MethodPatch
		request.Body = maps.Clone(m.Data)
		delete(request.Body, "id")
	}

	if _, err := processInternalRequest(e.App, e, request, core.RequestInfoContextDefault, nil); err != nil {
		return reject(syncErrorMessage(err))
	}

	return apply()
}

// syncIsStale reports whether the record was changed on the server after the client time.
func syncIsStale(record *core.Record, clientUpdatedAt string) bool {
	if clientUpdatedAt == "" {
		return false
	}

	clientTime, err := time.Parse(time.RFC3339Nano, clientUpdatedAt)
	if err != nil {
		return false
	}

	return clientTime.UTC().Before(record.GetDateTime("updated").Time().UTC())
}

// syncViewableRecord returns the export of the record if the request is allowed
// to view it, otherwise nil.
func syncViewableRecord(e *core.RequestEvent, record *core.Record) map[string]any {
	requestInfo, err := e.RequestInfo()
	if err != nil {
		return nil
	}

	viewInfo := *requestInfo
	viewInfo.Method = http.MethodGet
	viewInfo.Body = map[string]any{}

	ok, err := e.App.CanAccessRecord(record, &viewInfo, record.Collection().ViewRule)
	if err != nil || !ok {
		return nil
	}

	if err := EnrichRecord(e, record); err != nil {
		e.App.Logger().Warn("Failed to enrich a sync record", "error", err)
		return nil
	}

	return record.PublicExport()
}

// syncErrorMessage returns the client message of a failed records API call.
func syncErrorMessage(err error) string {
	apiErr := router.ToApiError(err)

	if apiErr.Status == http.StatusForbidden || apiErr.Status == http.StatusNotFound {
		return "Insufficient permissions to change the record"
	}

	if len(apiErr.Data) > 0 {
		if raw, marshalErr := json.Marshal(apiErr.Data); marshalErr == nil {
			return apiErr.Message + " " + string(raw)
		}
	}

	return apiErr.Message
}
