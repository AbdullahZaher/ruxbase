package core

import (
	"maps"
	"slices"
	"strings"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/tools/security"
)

// ruxbase: the isolation of the tenant scoped collections (Collection.TenantScoped).
//
// The non-superuser requests are limited to the tenant of their X-Tenant-Id
// header, verified against the memberships. It is enforced twice:
//
//  1. by the app: TenantRestriction is added to the record queries and to the
//     relation joins of the API;
//  2. by Postgres: the record reads run as RLSAPIRole (RunInTenantScope) and the
//     writes are checked by a trigger (RunWithTenantWriteGuard), so that
//     a query that misses the app condition doesn't leak other tenants.
//
// The Go and JS code of the app is trusted and is not restricted.

const (
	// RLSTenantScopeSetting enables the visibility of the not tenant scoped
	// tables for RLSAPIRole (their collection rules are enforced by the API).
	RLSTenantScopeSetting = "ruxbase.tenant_scope"

	// RLSTenantGuardSetting limits the writes of the tenant scoped tables to its tenant.
	RLSTenantGuardSetting = "ruxbase.tenant_guard"

	tenantHeaderKey = "x_tenant_id"

	// TenantWriteGuardDenyAll rejects scoped writes reached from an unscoped API delete.
	TenantWriteGuardDenyAll = ":deny-all:"
)

// WithRecordTenant returns the request info with the tenant header set to the
// tenant of a tenant scoped record (for the checks of the requests that don't
// have a tenant header, eg. the file urls and the realtime messages).
//
// The access still requires an active membership in that tenant.
func WithRecordTenant(info *RequestInfo, record *Record) *RequestInfo {
	if info == nil || record == nil || !record.Collection().IsTenantScoped() {
		return info
	}

	clone := *info
	clone.Headers = maps.Clone(info.Headers)
	if clone.Headers == nil {
		clone.Headers = map[string]string{}
	}
	clone.Headers[tenantHeaderKey] = record.GetString(TenantIdField)

	return &clone
}

// RequestTenantId returns the verified tenant of the request, or an empty
// string if the request doesn't have a tenant header or its auth record is not
// an active member of that active tenant.
//
// The result is cached in the RequestInfo.
func RequestTenantId(app App, info *RequestInfo) string {
	tenantId, _ := CheckRequestTenantId(app, info)
	return tenantId
}

// CheckRequestTenantId returns the same verified tenant as RequestTenantId,
// retaining database failures so delivery callers can distinguish uncertainty
// from a definite denial. Only completed decisions are cached in RequestInfo.
func CheckRequestTenantId(app App, info *RequestInfo) (string, error) {
	if info == nil || info.Auth == nil {
		return "", nil
	}

	requested := strings.TrimSpace(info.Headers[tenantHeaderKey])
	if requested == "" {
		return "", nil
	}

	key := info.Auth.Collection().Id + "|" + info.Auth.Id + "|" + requested
	if info.tenantKey == key {
		return info.tenantId, nil
	}

	info.tenantKey, info.tenantId = "", ""
	active, err := checkActiveTenantMember(app, requested, info.Auth.Id)
	if err != nil {
		return "", err
	}
	info.tenantKey = key
	if active {
		info.tenantId = requested
	}
	return info.tenantId, nil
}

func checkTenantTables(app App) (bool, error) {
	var exists bool
	err := app.DB().NewQuery("SELECT to_regclass('_tenant_memberships') IS NOT NULL").Row(&exists)
	return err == nil && exists, err
}

func isActiveTenantMember(app App, tenantId, userId string) bool {
	active, _ := checkActiveTenantMember(app, tenantId, userId)
	return active
}

func checkActiveTenantMember(app App, tenantId, userId string) (bool, error) {
	if exists, err := checkTenantTables(app); err != nil || !exists {
		return false, err
	}

	var total int
	err := app.DB().NewQuery(`
		SELECT count(*) FROM {{_tenant_memberships}} m
		JOIN {{_tenants}} t ON t.[[id]] = m.[[tenant_id]]
		WHERE m.[[tenant_id]] = {:tenant} AND m.[[user_id]] = {:user}
			AND m.[[status]] = {:membershipStatus} AND t.[[status]] = {:tenantStatus}
	`).Bind(dbx.Params{
		"tenant":           tenantId,
		"user":             userId,
		"membershipStatus": string(MembershipStatusActive),
		"tenantStatus":     string(TenantStatusActive),
	}).Row(&total)

	return err == nil && total > 0, err
}

// IsTenantMemberId reports whether the user id is reserved by tenant membership.
//
// The memberships are identified only by the record id and remain after the record
// is deleted, so the API doesn't allow choosing such id for a new auth record. It
// treats lookup errors as reserved; callers that need the original error can use
// CheckTenantMemberId.
func IsTenantMemberId(app App, userId string) bool {
	member, err := CheckTenantMemberId(app, userId)
	return err != nil || member
}

// CheckTenantMemberId reports whether the user id is present in the tenant
// membership registry, preserving database errors for callers that must stop
// rather than treat an uncertain identity as available.
func CheckTenantMemberId(app App, userId string) (bool, error) {
	if userId == "" {
		return false, nil
	}

	exists, err := checkTenantTables(app)
	if err != nil {
		return false, err
	}
	if !exists {
		return false, nil
	}

	var total int
	err = app.DB().NewQuery("SELECT count(*) FROM {{_tenant_memberships}} WHERE [[user_id]] = {:user}").
		Bind(dbx.Params{"user": userId}).
		Row(&total)
	if err != nil {
		return false, err
	}

	return total > 0, nil
}

// TenantRestriction returns the condition that limits the table (or alias) of
// the collection to the tenant of the request.
//
// It returns nil when no restriction applies (a not tenant scoped collection, a
// superuser or no request info) and a false condition without a verified tenant.
func TenantRestriction(app App, collection *Collection, info *RequestInfo, tableAlias string) dbx.Expression {
	restriction, _ := checkedTenantRestriction(app, collection, info, tableAlias)
	return restriction
}

// checkedTenantRestriction is the error-preserving form used by authorization
// checks. A false expression remains in the query as a defensive fallback, but
// callers can propagate an infrastructure failure instead of treating it as a
// completed denial.
func checkedTenantRestriction(app App, collection *Collection, info *RequestInfo, tableAlias string) (dbx.Expression, error) {
	if collection == nil || !collection.IsTenantScoped() || info == nil || info.HasSuperuserAuth() {
		return nil, nil
	}

	tenantId, err := CheckRequestTenantId(app, info)
	if err != nil {
		return dbx.NewExp("FALSE"), err
	}
	if tenantId == "" {
		return dbx.NewExp("FALSE"), nil
	}

	param := "__tenant" + security.PseudorandomString(8)

	return dbx.NewExp("[["+tableAlias+"."+TenantIdField+"]] = {:"+param+"}", dbx.Params{param: tenantId}), nil
}

// HasTenantScopedCollections reports whether the app has a tenant scoped collection.
func HasTenantScopedCollections(app App) bool {
	collections, ok := app.Store().Get(StoreKeyCachedCollections).([]*Collection)
	if !ok {
		var err error
		collections, err = app.FindAllCollections()
		if err != nil {
			return true // fail closed
		}
	}

	return slices.ContainsFunc(collections, (*Collection).IsTenantScoped)
}

// IsTenantDatabaseScoped reports whether the record reads of the request for the
// collection have to run with the database tenant restrictions.
func IsTenantDatabaseScoped(app App, info *RequestInfo, collection *Collection) bool {
	if info == nil || info.HasSuperuserAuth() || collection == nil {
		return false
	}

	// the system tables are not accessible by the RLS roles
	if collection.System || strings.HasPrefix(collection.Name, "_") {
		return false
	}

	return HasTenantScopedCollections(app)
}

// RunInTenantScope executes fn with the database limiting the tenant scoped
// tables to the tenant of the request (see IsTenantDatabaseScoped).
//
// Otherwise fn is executed with the provided app.
func RunInTenantScope(app App, info *RequestInfo, collection *Collection, fn func(txApp App) error) error {
	if !IsTenantDatabaseScoped(app, info, collection) {
		return fn(app)
	}

	return runAsRLSAPIRole(app, info.Auth, "", RequestTenantId(app, info), true, fn)
}

// RunWithTenantWriteGuard executes fn in a transaction in which the database
// rejects the writes of tenant scoped records of another tenant.
//
// With an empty tenantId fn is executed with the provided app.
func RunWithTenantWriteGuard(app App, tenantId string, fn func(txApp App) error) error {
	if tenantId == "" {
		return fn(app)
	}

	// Transaction-local settings of a nested (savepoint) call persist in the
	// outer transaction, so only those need to snapshot and restore the value.
	needsRestore := app.IsTransactional()

	return app.RunInTransaction(func(txApp App) error {
		var previous string
		if needsRestore {
			err := txApp.DB().NewQuery("SELECT COALESCE(current_setting({:setting}, true), '')").
				Bind(dbx.Params{"setting": RLSTenantGuardSetting}).
				Row(&previous)
			if err != nil {
				return err
			}
		}

		setGuard := func(value string) error {
			_, err := txApp.DB().NewQuery("SELECT set_config({:setting}, {:value}, true)").
				Bind(dbx.Params{"setting": RLSTenantGuardSetting, "value": value}).
				Execute()
			return err
		}

		if err := setGuard(tenantId); err != nil {
			return err
		}

		// on error the transaction (or its savepoint) is rolled back together with the setting
		if err := fn(txApp); err != nil {
			return err
		}

		if !needsRestore {
			return nil
		}

		return setGuard(previous)
	})
}
