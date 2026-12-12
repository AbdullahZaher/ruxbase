package core

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/tools/security"
)

const (
	MaxBulkOperationsLimit = 500
	DefaultPageSize        = 30
	MaxPageSize            = 500
)

var (
	ErrTableNotExposed      = errors.New("table is not exposed via API")
	ErrBulkLimitExceeded    = errors.New("bulk operation exceeds maximum limit of 500 items")
	ErrTableAccessForbidden = errors.New("caller is not authorized to query this table")

	ErrTableFilterUnsupported = errors.New("filtering is not supported by the table gateway, use the records API")
)

// publicTableColumns returns the columns that the non-superusers can access
// (the same as the column privileges of the RLS roles).
func publicTableColumns(collection *Collection) []string {
	columns := make([]string, 0, len(collection.Fields))
	for _, f := range collection.Fields {
		if f.GetHidden() || (collection.IsAuth() && f.GetName() == FieldNameEmail) {
			continue
		}
		columns = append(columns, f.GetName())
	}
	return columns
}

// tableOrderBy builds the ORDER BY clause of the sort expression.
// A non-nil allowed list limits the columns that can be sorted.
func tableOrderBy(expr string, allowed []string) (string, error) {
	parts := strings.Split(expr, ",")
	clauses := make([]string, 0, len(parts))

	for _, part := range parts {
		column := strings.TrimSpace(part)
		if column == "" {
			continue
		}

		dir := "ASC"
		if strings.HasPrefix(column, "-") {
			dir = "DESC"
			column = column[1:]
		} else {
			column = strings.TrimPrefix(column, "+")
		}

		if allowed != nil && !slices.Contains(allowed, column) {
			return "", fmt.Errorf("unknown sort column %q", column)
		}

		clauses = append(clauses, quoteRLSIdent(column)+" "+dir)
	}

	if len(clauses) == 0 {
		return "", nil
	}

	return " ORDER BY " + strings.Join(clauses, ", "), nil
}

// TableQueryParams defines parameters for filtering, sorting, and paginating exposed table queries.
type TableQueryParams struct {
	Page    int
	PerPage int
	Sort    string
	Filter  string
	Params  map[string]any
}

// TablePaginatedResult defines the standard envelope for paginated table rows.
type TablePaginatedResult struct {
	Page       int              `json:"page"`
	PerPage    int              `json:"perPage"`
	TotalItems int              `json:"totalItems"`
	TotalPages int              `json:"totalPages"`
	Items      []map[string]any `json:"items"`
}

// BulkResult defines the summary result of a bounded bulk mutation.
type BulkResult struct {
	Affected int      `json:"affected"`
	Ids      []string `json:"ids"`
}

// gatewayTenant returns the verified tenant of the principal for a tenant scoped
// collection, or an empty id when no tenant restriction applies.
//
// It returns ErrTableAccessForbidden if the principal can't access the collection.
func (app *BaseApp) gatewayTenant(principal Principal, tableName string) (string, error) {
	if principal.Type() == PrincipalTypeSuperuser {
		return "", nil
	}

	collection, err := app.FindCollectionByNameOrId(tableName)
	if err != nil {
		return "", ErrTableNotExposed
	}

	if !collection.IsTenantScoped() {
		return "", nil
	}

	tenantId := principal.TenantId()
	if principal.Type() != PrincipalTypeUser || tenantId == "" || !isActiveTenantMember(app, tenantId, principal.Id()) {
		return "", ErrTableAccessForbidden
	}

	return tenantId, nil
}

// gatewayServiceAccess rechecks the persisted authority of a service principal.
// Conditional collection rules need a user identity and cannot be interpreted as
// service authorization. Tokenless service transactions use only public rules.
func (app *BaseApp) gatewayServiceAccess(principal Principal, rule *string, permission string) error {
	if principal.Type() != PrincipalTypeService {
		return nil
	}
	if rule == nil || *rule != "" || !principal.HasPermission(permission) {
		return ErrTableAccessForbidden
	}
	account, err := app.GetServiceAccount(principal.Id())
	if err != nil || account.Status != ServiceAccountActive || !slices.Contains([]string(account.Scopes), permission) {
		return ErrTableAccessForbidden
	}
	if account.ExpiresAt != nil && !account.ExpiresAt.IsZero() && !time.Now().Before(account.ExpiresAt.Time()) {
		return ErrTableAccessForbidden
	}
	tenant := principal.TenantId()
	if account.TenantId != "" && account.TenantId != tenant {
		return ErrTableAccessForbidden
	}
	if len(account.AllowedTenants) > 0 && !slices.Contains([]string(account.AllowedTenants), "*") && !slices.Contains([]string(account.AllowedTenants), tenant) {
		return ErrTableAccessForbidden
	}
	if tenant != "" {
		active, err := app.GetTenant(tenant)
		if err != nil || active.Status != TenantStatusActive {
			return ErrTableAccessForbidden
		}
	}
	return nil
}

// QueryExposedTable performs a safe, paginated, RLS-governed query against an exposed native table.
func (app *BaseApp) QueryExposedTable(principal Principal, tableName string, queryParams TableQueryParams) (*TablePaginatedResult, error) {
	if principal == nil {
		principal = &AnonymousPrincipal{}
	}

	// 1. Verify table is explicitly exposed
	exp, err := app.GetTableExposure(tableName)
	if err != nil || !exp.IsExposed {
		return nil, ErrTableNotExposed
	}
	if err := app.gatewayServiceAccess(principal, exp.AccessRule, "records:read"); err != nil {
		return nil, err
	}

	// 2. Validate authorization rule if not superuser
	if principal.Type() != PrincipalTypeSuperuser {
		if exp.AccessRule == nil {
			return nil, ErrTableAccessForbidden
		}
		// If empty string rule: public access
		if *exp.AccessRule != "" {
			// Require at least authenticated principal
			if principal.Type() == PrincipalTypeAnonymous {
				return nil, ErrTableAccessForbidden
			}
		}
	}

	// 3. Normalize pagination parameters
	page := queryParams.Page
	if page < 1 {
		page = 1
	}
	perPage := queryParams.PerPage
	if perPage < 1 {
		perPage = DefaultPageSize
	} else if perPage > MaxPageSize {
		perPage = MaxPageSize
	}

	offset := (page - 1) * perPage

	quotedTable := quoteRLSIdent(tableName)

	// a silently ignored filter would return rows that the caller didn't ask for
	if strings.TrimSpace(queryParams.Filter) != "" {
		return nil, ErrTableFilterUnsupported
	}

	// the non-superusers can read and sort only the public columns
	selectColumns := "*"
	var allowedColumns []string
	if principal.Type() != PrincipalTypeSuperuser {
		collection, err := app.FindCollectionByNameOrId(tableName)
		if err != nil {
			return nil, ErrTableNotExposed
		}

		allowedColumns = publicTableColumns(collection)
		if len(allowedColumns) == 0 {
			return nil, ErrTableAccessForbidden
		}

		quoted := make([]string, len(allowedColumns))
		for i, column := range allowedColumns {
			quoted[i] = quoteRLSIdent(column)
		}
		selectColumns = strings.Join(quoted, ", ")
	}

	orderBy, err := tableOrderBy(queryParams.Sort, allowedColumns)
	if err != nil {
		return nil, err
	}

	// the rows of the tenant scoped collections are also limited by their tenant policy
	// (a hidden column can't be referenced by the query of the RLS roles)
	tenantId, err := app.gatewayTenant(principal, tableName)
	if err != nil {
		return nil, err
	}
	where := ""
	whereParams := dbx.Params{}
	if tenantId != "" && slices.Contains(allowedColumns, TenantIdField) {
		where = " WHERE " + quoteRLSIdent(TenantIdField) + " = {:tenant}"
		whereParams["tenant"] = tenantId
	}

	result := &TablePaginatedResult{
		Page:    page,
		PerPage: perPage,
		Items:   make([]map[string]any, 0),
	}

	// 4. Execute query inside scoped transaction with principal
	var runInTx func(func(txApp App) error) error
	if principal.Type() == PrincipalTypeSuperuser {
		runInTx = app.RunInTransaction
	} else {
		var userRecord *Record
		if principal.Type() == PrincipalTypeUser && principal.AuthCollection() != "" {
			var authErr error
			userRecord, authErr = app.FindRecordById(principal.AuthCollection(), principal.Id())
			if authErr != nil || userRecord == nil {
				return nil, ErrTableAccessForbidden
			}
		}
		role := RLSAuthenticatedRole
		if principal.Type() == PrincipalTypeAnonymous {
			role = RLSAnonRole
		}
		scope := TransactionScope{
			Principal: userRecord,
			Role:      role,
			Rule:      RLSRuleList,
			TenantID:  principal.TenantId(),
			ReadOnly:  true,
		}
		runInTx = func(fn func(txApp App) error) error {
			return app.RunInScopedTransaction(scope, fn)
		}
	}

	err = runInTx(func(txApp App) error {
		// Count total items
		countQuery := fmt.Sprintf("SELECT COUNT(*) FROM %s%s", quotedTable, where)
		var total int
		if err := txApp.DB().NewQuery(countQuery).Bind(whereParams).Row(&total); err != nil {
			return fmt.Errorf("failed to count rows: %w", err)
		}

		result.TotalItems = total
		result.TotalPages = int(math.Ceil(float64(total) / float64(perPage)))

		if total == 0 {
			return nil
		}

		// Build SELECT query
		sb := strings.Builder{}
		fmt.Fprintf(&sb, "SELECT %s FROM %s%s%s", selectColumns, quotedTable, where, orderBy)
		fmt.Fprintf(&sb, " LIMIT %d OFFSET %d", perPage, offset)

		rows, err := txApp.DB().NewQuery(sb.String()).Bind(whereParams).Rows()
		if err != nil {
			return fmt.Errorf("failed to execute table query: %w", err)
		}
		defer rows.Close()

		cols, err := rows.Columns()
		if err != nil {
			return err
		}

		for rows.Next() {
			rowValues := make([]any, len(cols))
			rowPointers := make([]any, len(cols))
			for i := range rowValues {
				rowPointers[i] = &rowValues[i]
			}

			if err := rows.Scan(rowPointers...); err != nil {
				return err
			}

			rowMap := make(map[string]any, len(cols))
			for i, col := range cols {
				val := rowValues[i]
				if b, ok := val.([]byte); ok {
					rowMap[col] = string(b)
				} else {
					rowMap[col] = val
				}
			}
			result.Items = append(result.Items, rowMap)
		}

		return rows.Err()
	})

	if err != nil {
		return nil, err
	}

	return result, nil
}

// BulkInsertExposedTable performs a bounded, atomic multi-row insert into an exposed native table.
func (app *BaseApp) BulkInsertExposedTable(principal Principal, tableName string, rows []map[string]any) (*BulkResult, error) {
	if principal == nil {
		return nil, ErrTableAccessForbidden
	}

	if len(rows) == 0 {
		return &BulkResult{Affected: 0, Ids: nil}, nil
	}

	if len(rows) > MaxBulkOperationsLimit {
		return nil, ErrBulkLimitExceeded
	}

	// Verify table is exposed
	exp, err := app.GetTableExposure(tableName)
	if err != nil || !exp.IsExposed {
		return nil, ErrTableNotExposed
	}
	if err := app.gatewayServiceAccess(principal, exp.CreateRule, "records:write"); err != nil {
		return nil, err
	}

	// Verify authorization: the bulk mutations require authentication,
	// the matching collection rule and only public columns of a base collection
	if principal.Type() != PrincipalTypeSuperuser {
		if principal.Type() == PrincipalTypeAnonymous || exp.CreateRule == nil {
			return nil, ErrTableAccessForbidden
		}

		collection, err := app.FindCollectionByNameOrId(tableName)
		if err != nil || !collection.IsBase() {
			return nil, ErrTableAccessForbidden
		}

		writable := publicTableColumns(collection)
		for _, row := range rows {
			for column := range row {
				// the tenant of the row is enforced by the tenant policy
				if column != FieldNameId && column != TenantIdField && !slices.Contains(writable, column) {
					return nil, fmt.Errorf("unknown or read-only column %q", column)
				}
			}
		}
	}

	tenantId, err := app.gatewayTenant(principal, tableName)
	if err != nil {
		return nil, err
	}
	if tenantId != "" {
		for _, row := range rows {
			if row == nil {
				return nil, errors.New("invalid bulk row")
			}
			if value, ok := row[TenantIdField]; ok && value != "" && value != tenantId {
				return nil, ErrTableAccessForbidden
			}
			row[TenantIdField] = tenantId
		}
	}

	result := &BulkResult{
		Ids: make([]string, 0, len(rows)),
	}

	var runInTx func(func(txApp App) error) error
	if principal.Type() == PrincipalTypeSuperuser {
		runInTx = app.RunInTransaction
	} else {
		var userRecord *Record
		if principal.Type() == PrincipalTypeUser && principal.AuthCollection() != "" {
			var authErr error
			userRecord, authErr = app.FindRecordById(principal.AuthCollection(), principal.Id())
			if authErr != nil || userRecord == nil {
				return nil, ErrTableAccessForbidden
			}
		}
		scope := TransactionScope{
			Principal: userRecord,
			Role:      RLSAuthenticatedRole,
			Rule:      RLSRuleCreate,
			TenantID:  principal.TenantId(),
		}
		runInTx = func(fn func(txApp App) error) error {
			return app.RunInScopedTransaction(scope, fn)
		}
	}

	err = runInTx(func(txApp App) error {
		// Set transaction timeout limits
		if _, err := txApp.DB().NewQuery("SET LOCAL statement_timeout = '15s'; SET LOCAL lock_timeout = '3s';").Execute(); err != nil {
			return err
		}

		quotedTable := quoteRLSIdent(tableName)

		for _, row := range rows {
			// If id not specified, autogenerate
			idVal, ok := row["id"].(string)
			if !ok || idVal == "" {
				idVal = security.RandomString(15)
				row["id"] = idVal
			}

			// If tenant_id not specified and principal belongs to a tenant, set it
			if principal.TenantId() != "" {
				if tVal, hasT := row["tenant_id"].(string); !hasT || tVal == "" {
					row["tenant_id"] = principal.TenantId()
				}
			}

			cols := make([]string, 0, len(row))
			paramNames := make([]string, 0, len(row))
			params := dbx.Params{}

			i := 0
			for col, val := range row {
				cols = append(cols, quoteRLSIdent(col))
				pName := fmt.Sprintf("p_%d", i)
				paramNames = append(paramNames, "{:"+pName+"}")
				params[pName] = val
				i++
			}

			insertSQL := fmt.Sprintf("INSERT INTO %s (%s) VALUES (%s)",
				quotedTable,
				strings.Join(cols, ", "),
				strings.Join(paramNames, ", "),
			)

			_, err := txApp.DB().NewQuery(insertSQL).Bind(params).Execute()
			if err != nil {
				return err
			}

			result.Affected++
			result.Ids = append(result.Ids, idVal)
		}

		return nil
	})

	if err != nil {
		return nil, err
	}

	return result, nil
}

// BulkDeleteExposedTable performs a bounded, atomic multi-row deletion on an exposed native table.
func (app *BaseApp) BulkDeleteExposedTable(principal Principal, tableName string, ids []string) (*BulkResult, error) {
	if principal == nil {
		return nil, ErrTableAccessForbidden
	}

	if len(ids) == 0 {
		return &BulkResult{Affected: 0, Ids: nil}, nil
	}

	if len(ids) > MaxBulkOperationsLimit {
		return nil, ErrBulkLimitExceeded
	}

	exp, err := app.GetTableExposure(tableName)
	if err != nil || !exp.IsExposed {
		return nil, ErrTableNotExposed
	}
	if err := app.gatewayServiceAccess(principal, exp.DeleteRule, "records:write"); err != nil {
		return nil, err
	}

	if principal.Type() != PrincipalTypeSuperuser {
		if principal.Type() == PrincipalTypeAnonymous || exp.DeleteRule == nil {
			return nil, ErrTableAccessForbidden
		}

		collection, err := app.FindCollectionByNameOrId(tableName)
		if err != nil || !collection.IsBase() {
			return nil, ErrTableAccessForbidden
		}
	}

	// the rows of the other tenants are not deletable because of the tenant policy
	if _, err := app.gatewayTenant(principal, tableName); err != nil {
		return nil, err
	}

	result := &BulkResult{
		Ids: ids,
	}

	var runInTx func(func(txApp App) error) error
	if principal.Type() == PrincipalTypeSuperuser {
		runInTx = app.RunInTransaction
	} else {
		var userRecord *Record
		if principal.Type() == PrincipalTypeUser && principal.AuthCollection() != "" {
			var authErr error
			userRecord, authErr = app.FindRecordById(principal.AuthCollection(), principal.Id())
			if authErr != nil || userRecord == nil {
				return nil, ErrTableAccessForbidden
			}
		}
		scope := TransactionScope{
			Principal: userRecord,
			Role:      RLSAuthenticatedRole,
			Rule:      RLSRuleDelete,
			TenantID:  principal.TenantId(),
		}
		runInTx = func(fn func(txApp App) error) error {
			return app.RunInScopedTransaction(scope, fn)
		}
	}

	err = runInTx(func(txApp App) error {
		if _, err := txApp.DB().NewQuery("SET LOCAL statement_timeout = '15s'; SET LOCAL lock_timeout = '3s';").Execute(); err != nil {
			return err
		}

		quotedTable := quoteRLSIdent(tableName)

		idParams := make([]string, len(ids))
		params := dbx.Params{}
		for i, id := range ids {
			pName := fmt.Sprintf("id_%d", i)
			idParams[i] = "{:" + pName + "}"
			params[pName] = id
		}

		delSQL := fmt.Sprintf("DELETE FROM %s WHERE id IN (%s)", quotedTable, strings.Join(idParams, ", "))

		res, err := txApp.DB().NewQuery(delSQL).Bind(params).Execute()
		if err != nil {
			return err
		}

		ra, _ := res.RowsAffected()
		result.Affected = int(ra)
		return nil
	})

	if err != nil {
		return nil, err
	}

	return result, nil
}
