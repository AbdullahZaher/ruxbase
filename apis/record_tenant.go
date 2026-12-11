package apis

import (
	"ganigeorgiev.com/pocketbase/dbx"
	validation "ganigeorgiev.com/pocketbase/ozzo-validation/v4"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tools/list"
	"github.com/spf13/cast"
)

// ruxbase: the tenant isolation of the record APIs (see core/tenant_scope.go).

// requireRequestTenant returns the verified tenant id of the request for a
// tenant scoped collection and a 403 error if there is none.
//
// It returns an empty id for the superusers and the not tenant scoped collections.
func requireRequestTenant(e *core.RequestEvent, requestInfo *core.RequestInfo, collection *core.Collection) (string, error) {
	if !collection.IsTenantScoped() || requestInfo.HasSuperuserAuth() {
		return "", nil
	}

	tenantId := core.RequestTenantId(e.App, requestInfo)
	if tenantId == "" {
		return "", e.ForbiddenError("A X-Tenant-Id header of a tenant that you are an active member of is required.", nil)
	}

	return tenantId, nil
}

// whereTenant limits the query of the collection records to the request tenant.
func whereTenant(app core.App, requestInfo *core.RequestInfo, collection *core.Collection, q *dbx.SelectQuery) {
	if restriction := core.TenantRestriction(app, collection, requestInfo, collection.Name); restriction != nil {
		q.AndWhere(restriction)
	}
}

// checkSubmittedTenant returns an error if the submitted data has a tenant id
// that is different from the request one.
func checkSubmittedTenant(data map[string]any, tenantId string) error {
	if tenantId == "" {
		return nil
	}

	value, ok := data[core.TenantIdField]
	if !ok {
		return nil
	}

	if v := cast.ToString(value); v != "" && v != tenantId {
		return validation.Errors{
			core.TenantIdField: validation.NewError("validation_tenant_mismatch", "The value must be the id of the request tenant"),
		}
	}

	return nil
}

// checkTenantRelations ensures that the new relation values of the record
// that point to tenant scoped collections are records of the request tenant.
//
// The error is the same as for the missing relation records.
func checkTenantRelations(app core.App, requestInfo *core.RequestInfo, record *core.Record) error {
	if requestInfo.HasSuperuserAuth() {
		return nil
	}

	errs := validation.Errors{}

	for _, field := range record.Collection().Fields {
		relField, ok := field.(*core.RelationField)
		if !ok {
			continue
		}

		ids := list.SubtractSlice(
			list.ToUniqueStringSlice(record.GetRaw(relField.Name)),
			list.ToUniqueStringSlice(record.Original().GetRaw(relField.Name)),
		)
		if len(ids) == 0 {
			continue
		}

		relCollection, err := app.FindCachedCollectionByNameOrId(relField.CollectionId)
		if err != nil || !relCollection.IsTenantScoped() {
			continue // the missing collections are reported by the field validator
		}

		var total int
		if tenantId := core.RequestTenantId(app, requestInfo); tenantId != "" {
			err := app.ConcurrentDB().
				Select("count(*)").
				From(relCollection.Name).
				AndWhere(dbx.In("id", list.ToInterfaceSlice(ids)...)).
				AndWhere(dbx.HashExp{core.TenantIdField: tenantId}).
				Row(&total)
			if err != nil {
				return err
			}
		}

		if total != len(ids) {
			errs[relField.Name] = validation.NewError("validation_missing_rel_records", "Failed to find all relation records with the provided ids")
		}
	}

	if len(errs) > 0 {
		return errs
	}

	return nil
}
