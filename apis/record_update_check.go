package apis

// ruxbase: authorization of a record update whose written values or stored
// record changed after the request was checked

import (
	"maps"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tools/router"
	"github.com/AbdullahZaher/ruxbase/tools/search"
	"github.com/spf13/cast"
)

// updateRuleFunc limits a record query to the records that the request can update.
func updateRuleFunc(app core.App, requestInfo *core.RequestInfo, collection *core.Collection) func(q *dbx.SelectQuery) error {
	return func(q *dbx.SelectQuery) error {
		whereTenant(app, requestInfo, collection, q) // tenant isolation

		if requestInfo.HasSuperuserAuth() || collection.UpdateRule == nil || *collection.UpdateRule == "" {
			return nil
		}

		resolver := core.NewRecordFieldResolver(app, collection, requestInfo, true)

		expr, err := search.FilterData(*collection.UpdateRule).BuildExpr(resolver)
		if err != nil {
			return err
		}

		q.AndWhere(expr)

		return resolver.UpdateQuery(q)
	}
}

// recordUpdateWriteCheck repeats the update rule, manage rule and tenant
// relation checks of a non-superuser request against the locked record, with a
// request body that has the values to be written.
func recordUpdateWriteCheck(
	requestInfo *core.RequestInfo,
	data map[string]any,
	loaded *core.Record,
	hasManageAccess bool,
) core.RecordWriteCheck {
	body := maps.Clone(data)

	// the submitted changes that only the manage access allows
	reliesOnManageAccess := hasManageAccess && needsManageAccess(body, loaded)

	return func(txApp core.App, row *core.Record, record *core.Record, fields []string) error {
		collection := row.Collection()

		info := *requestInfo
		info.Body = maps.Clone(body)

		target := row.Clone()
		for _, name := range fields {
			value := record.GetRaw(name)
			target.SetRaw(name, value)
			if _, ok := info.Body[name]; ok {
				info.Body[name] = value
			}
		}

		_, err := txApp.FindRecordById(collection, row.Id, updateRuleFunc(txApp, &info, collection))
		if err != nil {
			return writeError(err, router.NewNotFoundError("", err))
		}

		if reliesOnManageAccess {
			query := txApp.ConcurrentDB().Select("(1)").From(collection.Name).AndWhere(dbx.HashExp{
				collection.Name + ".id": row.Id,
			})
			if !hasAuthManageAccess(txApp, &info, collection, query) {
				return router.NewNotFoundError("", nil)
			}
		}

		if err := checkTenantRelations(txApp, &info, target); err != nil {
			return writeError(err, router.NewBadRequestError("Failed to update record.", err))
		}

		return nil
	}
}

func needsManageAccess(data map[string]any, loaded *core.Record) bool {
	if !loaded.Collection().IsAuth() {
		return false
	}

	if _, ok := data[core.FieldNamePassword]; ok {
		return true
	}

	if v, ok := data[core.FieldNameEmail]; ok && cast.ToString(v) != loaded.Email() {
		return true
	}

	v, ok := data[core.FieldNameVerified]

	return ok && cast.ToBool(v) != loaded.Verified()
}
