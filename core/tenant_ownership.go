package core

import (
	"errors"
	"fmt"
	"strings"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/tools/security"
)

var (
	ErrCrossTenantRelationForbidden = errors.New("cross-tenant relational linking is forbidden")
	ErrTenantMismatch               = errors.New("record tenant does not match active principal tenant")
	ErrTenantFileAccessDenied       = errors.New("access to tenant file denied")
)

const (
	TenantIdField = "tenant_id"
)

const (
	tenantIsolationPolicy = "tenant_isolation_policy"
	tenantSessionPolicy   = "tenant_session_policy"
)

// EnableTenantRLS enables Row-Level Security on the specified table,
// installing the tenant policies for SQL-level tenant isolation.
func (app *BaseApp) EnableTenantRLS(tableName string) error {
	quotedTable := quoteRLSIdent(tableName)

	// ruxbase: remove old table-wide grants atomically, then restore only the
	// collection-derived column privileges. Unexposed native tables retain no
	// external privileges until their explicit collection exposure.
	return app.RunInTransaction(func(txApp App) error {
		query := fmt.Sprintf("REVOKE ALL ON TABLE %s FROM %s, %s, %s; ALTER TABLE %s ENABLE ROW LEVEL SECURITY;", quotedTable, RLSAnonRole, RLSAuthenticatedRole, RLSAPIRole, quotedTable)
		if _, err := txApp.DB().NewQuery(query + tenantPoliciesSQL(quotedTable)).Execute(); err != nil {
			return fmt.Errorf("failed to enable tenant RLS on table %s: %w", tableName, err)
		}
		return syncRLSPolicies(txApp, true)
	})
}

// tenantPoliciesSQL returns the definition of the tenant policies of a table.
//
// The restrictive policy requires a verified auth membership. Tokenless access
// is confined to a trusted database session owned by the table owner (the app's
// server-side scoped transactions), never a restricted external SQL login.
func tenantPoliciesSQL(quotedTable string) string {
	trusted := "current_user = " + quoteRLSLiteral(RLSAuthenticatedRole) + " AND session_user = pg_get_userbyid((SELECT relowner FROM pg_class WHERE oid = " + quoteRLSLiteral(quotedTable) + "::regclass))"
	session := "tenant_id = NULLIF(current_setting('" + RLSTenantSetting + "', true), '') AND COALESCE(current_setting('" + RLSTokenSetting + "', true), '') = '' AND " + trusted
	match := "(tenant_id = (SELECT " + RLSSchema + ".tenant()) OR (" + session + "))"

	return fmt.Sprintf(`
		DROP POLICY IF EXISTS %[1]s ON %[3]s;
		DROP POLICY IF EXISTS %[2]s ON %[3]s;
		CREATE POLICY %[1]s ON %[3]s AS RESTRICTIVE FOR ALL TO %[4]s, %[5]s, %[6]s
			USING (%[7]s) WITH CHECK (%[7]s);
		CREATE POLICY %[2]s ON %[3]s AS PERMISSIVE FOR ALL TO %[5]s
			USING (%[8]s) WITH CHECK (%[8]s);
	`, tenantIsolationPolicy, tenantSessionPolicy, quotedTable,
		RLSAnonRole, RLSAuthenticatedRole, RLSAPIRole,
		match, session)
}

// UpgradeTenantRLSPolicies replaces the permissive tenant_isolation_policy of
// the previous versions (it was OR-ed with the collection rules).
func UpgradeTenantRLSPolicies(app App) error {
	// Install verified tenant functions before replacing legacy policies.
	if err := InstallRLS(app); err != nil {
		return err
	}
	schema, err := currentSchema(app)
	if err != nil {
		return err
	}

	var tables []string
	err = app.DB().NewQuery(`
		SELECT tablename FROM pg_policies
		WHERE schemaname = {:schema} AND policyname = {:policy}
	`).Bind(dbx.Params{"schema": schema, "policy": tenantIsolationPolicy}).Column(&tables)
	if err != nil {
		return err
	}

	for _, table := range tables {
		if _, err := app.DB().NewQuery("REVOKE ALL ON TABLE " + quoteRLSIdent(table) + " FROM " + rlsRoles + ";" + tenantPoliciesSQL(quoteRLSIdent(table))).Execute(); err != nil {
			return fmt.Errorf("failed to upgrade the tenant policies of table %s: %w", table, err)
		}
	}

	return syncRLSPolicies(app, true)
}

// DisableTenantRLS drops the tenant policies and disables RLS on the table.
func (app *BaseApp) DisableTenantRLS(tableName string) error {
	quotedTable := quoteRLSIdent(tableName)

	query := fmt.Sprintf(`
		DROP POLICY IF EXISTS %s ON %s;
		DROP POLICY IF EXISTS %s ON %s;
		ALTER TABLE %s DISABLE ROW LEVEL SECURITY;
	`, tenantIsolationPolicy, quotedTable, tenantSessionPolicy, quotedTable, quotedTable)

	_, err := app.NonconcurrentDB().NewQuery(query).Execute()
	if err != nil {
		return fmt.Errorf("failed to disable tenant RLS on table %s: %w", tableName, err)
	}

	return nil
}

// EnsureTenantCollection ensures that a collection has a tenant_id field and index,
// and enforces tenant RLS on its underlying PostgreSQL table.
func (app *BaseApp) EnsureTenantCollection(collection *Collection) error {
	if collection == nil {
		return errors.New("collection cannot be nil")
	}

	// 1. Ensure tenant_id field is present in collection schema
	field := collection.Fields.GetByName(TenantIdField)
	if field == nil {
		collection.Fields.Add(&TextField{
			Name:     TenantIdField,
			Required: true,
			Max:      15,
		})
	}

	// 2. Ensure index on tenant_id exists
	idxName := fmt.Sprintf("idx_%s_tenant_id", collection.Name)
	hasIdx := false
	for _, idx := range collection.Indexes {
		if strings.Contains(idx, idxName) || strings.Contains(idx, TenantIdField) {
			hasIdx = true
			break
		}
	}
	if !hasIdx {
		collection.Indexes = append(collection.Indexes, fmt.Sprintf("CREATE INDEX %s ON %s (tenant_id)", idxName, collection.Name))
	}

	// 3. Save collection metadata
	if err := app.Save(collection); err != nil {
		return fmt.Errorf("failed to save tenant collection %s: %w", collection.Name, err)
	}

	// 4. Enable PostgreSQL RLS on the physical table
	if err := app.EnableTenantRLS(collection.Name); err != nil {
		return err
	}

	return nil
}

// ValidateTenantRelation verifies that two related records belong to the same tenant.
func (app *BaseApp) ValidateTenantRelation(sourceTenantId, targetTenantId string) error {
	if sourceTenantId == "" || targetTenantId == "" {
		return nil // Non-tenant entities or global entities are permitted
	}
	if sourceTenantId != targetTenantId {
		return ErrCrossTenantRelationForbidden
	}
	return nil
}

// ValidateRecordTenant ensures that a record being saved adheres to the authorized tenant context.
func (app *BaseApp) ValidateRecordTenant(record *Record, activeTenantId string) error {
	if record == nil {
		return errors.New("record cannot be nil")
	}

	// If collection doesn't have a tenant_id field, skip
	if record.Collection().Fields.GetByName(TenantIdField) == nil {
		return nil
	}

	recordTenant := record.GetString(TenantIdField)

	// If record doesn't have tenant set and active context exists, inherit active tenant
	if recordTenant == "" && activeTenantId != "" {
		record.Set(TenantIdField, activeTenantId)
		return nil
	}

	// If record has tenant set and active context exists, verify they match
	if recordTenant != "" && activeTenantId != "" && recordTenant != activeTenantId {
		return ErrTenantMismatch
	}

	// If both are empty, require tenant context
	if recordTenant == "" && activeTenantId == "" {
		return ErrTenantContextMissing
	}

	return nil
}

// BuildTenantStoragePath creates a deterministic, tenant-isolated storage path for files.
func BuildTenantStoragePath(tenantId, collectionId, recordId, filename string) string {
	tenantId = strings.TrimSpace(tenantId)
	if tenantId == "" {
		tenantId = "_global"
	}
	// Sanitize filename to avoid path traversal
	cleanFile := security.RandomString(10) + "_" + strings.ReplaceAll(filename, "/", "_")
	return fmt.Sprintf("tenants/%s/%s/%s/%s", tenantId, collectionId, recordId, cleanFile)
}

// ValidateTenantFileAccess verifies that a principal is authorized to access a tenant file path.
func (app *BaseApp) ValidateTenantFileAccess(principal Principal, storagePath string) error {
	if principal == nil {
		return ErrTenantFileAccessDenied
	}

	// Superuser bypass
	if principal.Type() == PrincipalTypeSuperuser {
		return nil
	}

	// Path expected format: tenants/<tenant_id>/...
	parts := strings.Split(strings.TrimPrefix(storagePath, "/"), "/")
	if len(parts) >= 2 && parts[0] == "tenants" {
		pathTenantId := parts[1]
		if pathTenantId == "_global" {
			return nil
		}
		if principal.TenantId() != pathTenantId {
			return ErrTenantFileAccessDenied
		}
		return app.ValidateTenantAccess(principal, pathTenantId)
	}

	return nil
}

// FilterTenantRealtimeEvent evaluates whether a realtime event should be dispatched to a principal.
func (app *BaseApp) FilterTenantRealtimeEvent(principal Principal, eventTenantId string) bool {
	if principal == nil {
		return false
	}

	// Superuser receives all events
	if principal.Type() == PrincipalTypeSuperuser {
		return true
	}

	// Global events dispatched to all authenticated callers
	if eventTenantId == "" || eventTenantId == "_global" {
		return true
	}

	// Tenant-specific event must match principal's tenant
	return principal.TenantId() != "" && principal.TenantId() == eventTenantId
}
