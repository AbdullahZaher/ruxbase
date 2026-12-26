package apis

import (
	"cmp"
	cryptoRand "crypto/rand"
	"errors"
	"fmt"
	"maps"
	"math/big"
	"net/http"
	"slices"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	validation "ganigeorgiev.com/pocketbase/ozzo-validation/v4"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/forms"
	"github.com/AbdullahZaher/ruxbase/tools/filesystem"
	"github.com/AbdullahZaher/ruxbase/tools/inflector"
	"github.com/AbdullahZaher/ruxbase/tools/list"
	"github.com/AbdullahZaher/ruxbase/tools/router"
	"github.com/AbdullahZaher/ruxbase/tools/search"
	"github.com/AbdullahZaher/ruxbase/tools/security"
)

// bindRecordCrudApi registers the record crud api endpoints and
// the corresponding handlers.
//
// note: the rate limiter is "inlined" because some of the crud actions are also used in the batch APIs
func bindRecordCrudApi(app core.App, rg *router.RouterGroup[*core.RequestEvent]) {
	subGroup := rg.Group("/collections/{collection}/records").Unbind(DefaultRateLimitMiddlewareId)
	subGroup.GET("", recordsList)
	subGroup.GET("/{id}", recordView)
	subGroup.POST("", recordCreate(true, nil)).Bind(dynamicCollectionBodyLimit(""))
	subGroup.PATCH("/{id}", recordUpdate(true, nil)).Bind(dynamicCollectionBodyLimit(""))
	subGroup.DELETE("/{id}", recordDelete(true, nil))
}

func recordsList(e *core.RequestEvent) error {
	collection, err := e.App.FindCachedCollectionByNameOrId(e.Request.PathValue("collection"))
	if err != nil || collection == nil {
		return e.NotFoundError("Missing collection context.", err)
	}

	err = checkCollectionRateLimit(e, collection, "list")
	if err != nil {
		return err
	}

	requestInfo, err := e.RequestInfo()
	if err != nil {
		return firstApiError(err, e.BadRequestError("", err))
	}

	if collection.ListRule == nil && !requestInfo.HasSuperuserAuth() {
		return e.ForbiddenError("Only superusers can perform this action.", nil)
	}

	// forbid users and guests to query special filter/sort fields
	err = checkForSuperuserOnlyRuleFields(requestInfo)
	if err != nil {
		return err
	}

	// ruxbase: tenant isolation
	if _, err := requireRequestTenant(e, requestInfo, collection); err != nil {
		return err
	}

	// ruxbase: in the RLS strict mode the list rule is enforced by the RLS
	// policies of the main query (executed as the RLS API role)
	strict := isRLSStrictRequest(e, requestInfo, collection, core.RLSRuleList)

	// ruxbase: whether the queries run with the database tenant restrictions
	tenantDB := core.IsTenantDatabaseScoped(e.App, requestInfo, collection)

	records := []*core.Record{}
	var result *search.Result
	var ruleErr error

	execList := func(app core.App) error {
		query := app.RecordQuery(collection)
		whereTenant(app, requestInfo, collection, query) // ruxbase: tenant isolation

		fieldsResolver := core.NewRecordFieldResolver(app, collection, requestInfo, true)

		if !requestInfo.HasSuperuserAuth() && collection.ListRule != nil && *collection.ListRule != "" {
			expr, err := search.FilterData(*collection.ListRule).BuildExpr(fieldsResolver)
			if err != nil {
				ruleErr = err
				return err
			}
			query.AndWhere(expr)
		}

		// hidden fields are searchable only by superusers
		fieldsResolver.SetAllowHiddenFields(requestInfo.HasSuperuserAuth())

		searchProvider := search.NewProvider(fieldsResolver).Query(query)

		// a transaction can't execute the count and the list queries concurrently
		searchProvider.Sequential(strict || tenantDB)

		if err := searchProvider.Parse(e.Request.URL.Query().Encode()); err != nil {
			return err
		}

		// count the distinct primary keys (there is no rowid in Postgres); a
		// join-free count is COUNT(*) only when the table's id is its primary
		// key (see search.Provider.CountUnique). The catalog lookup is
		// unnecessary when the parsed request skips the total count.
		if !collection.IsView() && !searchProvider.IsSkipTotal() {
			uniqueIDs, err := core.TableIdIsPrimaryKey(app, collection.Name)
			if err != nil {
				return e.InternalServerError("Failed to count the records.", err)
			}
			searchProvider.CountCol("id").CountUnique(uniqueIDs)
		}

		var err error
		result, err = searchProvider.Exec(&records)

		return err
	}

	if strict {
		err = core.RunAsRLSRequest(e.App, requestInfo, core.RLSRuleList, execList)
	} else {
		err = core.RunInTenantScope(e.App, requestInfo, collection, execList)
	}
	if ruleErr != nil {
		return ruleErr
	}
	if err != nil {
		return firstApiError(err, e.BadRequestError("", err))
	}

	event := new(core.RecordsListRequestEvent)
	event.RequestEvent = e
	event.Collection = collection
	event.Records = records
	event.Result = result

	return e.App.OnRecordsListRequest().Trigger(event, func(e *core.RecordsListRequestEvent) error {
		if err := EnrichRecords(e.RequestEvent, e.Records); err != nil {
			return firstApiError(err, e.InternalServerError("Failed to enrich records", err))
		}

		// Add a randomized throttle in case of too many empty search filter attempts.
		//
		// This is just for extra precaution since security researches raised concern regarding the possibility of eventual
		// timing attacks because the List API rule acts also as filter and executes in a single run with the client-side filters.
		// This is by design and it is an accepted trade off between performance, usability and correctness.
		//
		// While technically the below doesn't fully guarantee protection against filter timing attacks, in practice combined with the network latency it makes them even less feasible.
		// A properly configured rate limiter or individual fields Hidden checks are better suited if you are really concerned about eventual information disclosure by side-channel attacks.
		//
		// In all cases it doesn't really matter that much because it doesn't affect the builtin PocketBase security sensitive fields (e.g. password and tokenKey) since they
		// are not client-side filterable and in the few places where they need to be compared against an external value, a constant time check is used.
		if !e.HasSuperuserAuth() &&
			(collection.ListRule != nil && *collection.ListRule != "") &&
			(requestInfo.Query["filter"] != "") &&
			len(e.Records) == 0 &&
			checkRateLimit(e.RequestEvent, "@pb_list_timing_check_"+collection.Id, listTimingRateLimitRule) != nil {
			e.App.Logger().Debug("Randomized throttle because of too many failed searches", "collectionId", collection.Id)
			randomizedThrottle(500)
		}

		return execAfterSuccessTx(true, e.App, func() error {
			return e.JSON(http.StatusOK, e.Result)
		})
	})
}

var listTimingRateLimitRule = core.RateLimitRule{MaxRequests: 3, Duration: 3}

func randomizedThrottle(softMax int64) {
	var timeout int64
	randRange, err := cryptoRand.Int(cryptoRand.Reader, big.NewInt(softMax))
	if err == nil {
		timeout = randRange.Int64()
	} else {
		timeout = softMax
	}

	time.Sleep(time.Duration(timeout) * time.Millisecond)
}

func recordView(e *core.RequestEvent) error {
	collection, err := e.App.FindCachedCollectionByNameOrId(e.Request.PathValue("collection"))
	if err != nil || collection == nil {
		return e.NotFoundError("Missing collection context.", err)
	}

	err = checkCollectionRateLimit(e, collection, "view")
	if err != nil {
		return err
	}

	recordId := e.Request.PathValue("id")
	if recordId == "" {
		return e.NotFoundError("", nil)
	}

	requestInfo, err := e.RequestInfo()
	if err != nil {
		return firstApiError(err, e.BadRequestError("", err))
	}

	if collection.ViewRule == nil && !requestInfo.HasSuperuserAuth() {
		return e.ForbiddenError("Only superusers can perform this action.", nil)
	}

	// ruxbase: tenant isolation
	if _, err := requireRequestTenant(e, requestInfo, collection); err != nil {
		return err
	}

	ruleFunc := func(q *dbx.SelectQuery) error {
		whereTenant(e.App, requestInfo, collection, q) // ruxbase: tenant isolation

		if !requestInfo.HasSuperuserAuth() && collection.ViewRule != nil && *collection.ViewRule != "" {
			resolver := core.NewRecordFieldResolver(e.App, collection, requestInfo, true)

			expr, err := search.FilterData(*collection.ViewRule).BuildExpr(resolver)
			if err != nil {
				return err
			}

			q.AndWhere(expr)

			err = resolver.UpdateQuery(q)
			if err != nil {
				return err
			}
		}
		return nil
	}

	var record *core.Record
	var fetchErr error

	// ruxbase: in the RLS strict mode the view rule is enforced by the RLS
	// policies of the main query (executed as the RLS API role)
	if isRLSStrictRequest(e, requestInfo, collection, core.RLSRuleView) {
		fetchErr = core.RunAsRLSRequest(e.App, requestInfo, core.RLSRuleView, func(txApp core.App) error {
			var err error
			record, err = txApp.FindRecordById(collection, recordId, func(q *dbx.SelectQuery) error {
				whereTenant(e.App, requestInfo, collection, q)
				return nil
			})
			return err
		})
	} else {
		fetchErr = core.RunInTenantScope(e.App, requestInfo, collection, func(app core.App) error {
			var err error
			record, err = app.FindRecordById(collection, recordId, ruleFunc)
			return err
		})
	}
	if fetchErr != nil || record == nil {
		return firstApiError(err, e.NotFoundError("", fetchErr))
	}

	event := new(core.RecordRequestEvent)
	event.RequestEvent = e
	event.Collection = collection
	event.Record = record

	return e.App.OnRecordViewRequest().Trigger(event, func(e *core.RecordRequestEvent) error {
		if err := EnrichRecord(e.RequestEvent, e.Record); err != nil {
			return firstApiError(err, e.InternalServerError("Failed to enrich record", err))
		}

		return execAfterSuccessTx(true, e.App, func() error {
			return e.JSON(http.StatusOK, e.Record)
		})
	})
}

func recordCreate(responseWriteAfterTx bool, optFinalizer func(data any) error) func(e *core.RequestEvent) error {
	return func(e *core.RequestEvent) error {
		collection, err := e.App.FindCachedCollectionByNameOrId(e.Request.PathValue("collection"))
		if err != nil || collection == nil {
			return e.NotFoundError("Missing collection context.", err)
		}

		if collection.IsView() {
			return e.BadRequestError("Unsupported collection type.", nil)
		}

		err = checkCollectionRateLimit(e, collection, "create")
		if err != nil {
			return err
		}

		requestInfo, err := e.RequestInfo()
		if err != nil {
			return firstApiError(err, e.BadRequestError("", err))
		}

		hasSuperuserAuth := requestInfo.HasSuperuserAuth()
		if !hasSuperuserAuth && collection.CreateRule == nil {
			return e.ForbiddenError("Only superusers can perform this action.", nil)
		}

		// ruxbase: tenant isolation
		tenantId, err := requireRequestTenant(e, requestInfo, collection)
		if err != nil {
			return err
		}

		record := core.NewRecord(collection)

		data, _, err := recordDataFromRequest(e, record)
		if err != nil {
			return firstApiError(err, e.BadRequestError("Failed to read the submitted data.", err))
		}

		// set a random password for the OAuth2 ignoring its plain password validators
		var skipPlainPasswordRecordValidators bool
		if requestInfo.Context == core.RequestInfoContextOAuth2 {
			if _, ok := data[core.FieldNamePassword]; !ok {
				data[core.FieldNamePassword] = security.RandomString(30)
				data[core.FieldNamePassword+"Confirm"] = data[core.FieldNamePassword]
				skipPlainPasswordRecordValidators = true
			}
		}

		// ruxbase: the records of the tenant scoped collections belong to the request tenant
		if err := checkSubmittedTenant(data, tenantId); err != nil {
			return e.BadRequestError("Failed to create record", err)
		}
		if tenantId != "" {
			if data == nil {
				data = map[string]any{}
			}
			data[core.TenantIdField] = tenantId
		}

		// replace modifiers fields so that the resolved value is always
		// available when accessing requestInfo.Body
		requestInfo.Body = data

		form := forms.NewRecordUpsert(e.App, record)
		if hasSuperuserAuth {
			form.GrantSuperuserAccess()
		}
		form.Load(data)

		// ruxbase: set it also when the field is hidden
		if tenantId != "" {
			record.Set(core.TenantIdField, tenantId)
		}

		// ruxbase: the tenant memberships are identified only by the record id;
		// preserve registry failures instead of treating an uncertain id as free.
		if !hasSuperuserAuth && collection.IsAuth() {
			isTenantMember, memberErr := core.CheckTenantMemberId(e.App, record.Id)
			if memberErr != nil {
				return e.InternalServerError("Failed to verify tenant membership.", memberErr)
			}
			if isTenantMember {
				return e.BadRequestError("Failed to create record", validation.Errors{
					core.FieldNameId: validation.NewError("validation_not_unique", "Value must be unique"),
				})
			}
		}

		if skipPlainPasswordRecordValidators {
			// unset the plain value to skip the plain password field validators
			if raw, ok := record.GetRaw(core.FieldNamePassword).(*core.PasswordFieldValue); ok {
				raw.Plain = ""
			}
		}

		// check the request and record data against the create and manage rules
		// ruxbase: skip dummy record Clone/DBExport/CTE when CreateRule is empty and no ManageRule applies.
		needsCreateRule := collection.CreateRule != nil && *collection.CreateRule != ""
		needsManageCheck := !form.HasManageAccess() && canCheckAuthManageAccess(requestInfo, collection)
		if !hasSuperuserAuth && collection.CreateRule != nil && !needsCreateRule && !needsManageCheck {
			// ruxbase: the skipped rule check also rejected a record that cannot be
			// exported before the request hooks; keep that early error response.
			if _, err := record.DBExport(e.App); err != nil {
				return writeError(err, e.BadRequestError("Failed to create record", fmt.Errorf("dummy DBExport error: %w", err)))
			}
		} else if !hasSuperuserAuth && collection.CreateRule != nil {
			dummyRecord := record.Clone()

			dummyRandomPart := "__pb_create__" + security.PseudorandomString(6)

			// set an id if it doesn't have already
			// (the value doesn't matter; it is used only to minimize the breaking changes with earlier versions)
			if dummyRecord.Id == "" {
				dummyRecord.Id = "__temp_id__" + dummyRandomPart
			}

			// unset the verified field to prevent manage API rule misuse in case the rule relies on it
			dummyRecord.SetVerified(false)

			// export the dummy record data into db params
			dummyExport, err := dummyRecord.DBExport(e.App)
			if err != nil {
				return writeError(err, e.BadRequestError("Failed to create record", fmt.Errorf("dummy DBExport error: %w", err)))
			}

			dummyParams := make(dbx.Params, len(dummyExport))
			selects := make([]string, 0, len(dummyExport))
			var param string
			for k, v := range dummyExport {
				// note: the params are casted to the field column type because
				// Postgres treats the untyped params of a select list as text
				var cast string
				if f := collection.Fields.GetByName(k); f != nil {
					cast = "::" + core.ColumnBaseType(f.ColumnType(e.App))
				}

				k = inflector.Columnify(k) // columnify is just as extra measure in case of custom fields
				param = "__pb_create__" + k
				dummyParams[param] = v
				selects = append(selects, "{:"+param+"}"+cast+" AS [["+k+"]]")
			}

			// shallow clone the current collection
			dummyCollection := *collection
			dummyCollection.Id += dummyRandomPart
			dummyCollection.Name += inflector.Columnify(dummyRandomPart)

			withFrom := fmt.Sprintf("WITH {{%s}} as (SELECT %s)", dummyCollection.Name, strings.Join(selects, ","))

			// check non-empty create rule
			if needsCreateRule {
				ruleQuery := e.App.ConcurrentDB().Select("(1)").PreFragment(withFrom).From(dummyCollection.Name).AndBind(dummyParams)

				resolver := core.NewRecordFieldResolver(e.App, &dummyCollection, requestInfo, true)

				expr, err := search.FilterData(*dummyCollection.CreateRule).BuildExpr(resolver)
				if err != nil {
					return writeError(err, e.BadRequestError("Failed to create record", fmt.Errorf("create rule build expression failure: %w", err)))
				}
				ruleQuery.AndWhere(expr)

				err = resolver.UpdateQuery(ruleQuery)
				if err != nil {
					return writeError(err, e.BadRequestError("Failed to create record", fmt.Errorf("create rule update query failure: %w", err)))
				}

				var exists int
				err = ruleQuery.Limit(1).Row(&exists)
				if err != nil || exists == 0 {
					return writeError(err, e.BadRequestError("Failed to create record", fmt.Errorf("create rule failure: %w", err)))
				}
			}

			// check for manage rule access
			if needsManageCheck {
				manageRuleQuery := e.App.ConcurrentDB().Select("(1)").PreFragment(withFrom).From(dummyCollection.Name).AndBind(dummyParams)
				if hasAuthManageAccess(e.App, requestInfo, &dummyCollection, manageRuleQuery) {
					form.GrantManagerAccess()
				}
			}
		}

		// ruxbase: tenant isolation of the relations
		if err := checkTenantRelations(e.App, requestInfo, record); err != nil {
			return writeError(err, e.BadRequestError("Failed to create record", err))
		}

		var isOptFinalizerCalled bool

		event := new(core.RecordRequestEvent)
		event.RequestEvent = e
		event.Collection = collection
		event.Record = record

		hookErr := e.App.OnRecordCreateRequest().Trigger(event, func(e *core.RecordRequestEvent) error {
			// ruxbase: the database rejects the writes of another tenant
			err := core.RunWithTenantWriteGuard(e.App, tenantId, func(app core.App) error {
				form.SetApp(app)
				form.SetRecord(e.Record)
				return form.Submit()
			})
			if err != nil {
				return writeError(err, e.BadRequestError("Failed to create record", err))
			}

			err = EnrichRecord(e.RequestEvent, e.Record)
			if err != nil {
				return firstApiError(err, e.InternalServerError("Failed to enrich record", err))
			}

			err = execAfterSuccessTx(responseWriteAfterTx, e.App, func() error {
				return e.JSON(http.StatusOK, e.Record)
			})
			if err != nil {
				return err
			}

			if optFinalizer != nil {
				isOptFinalizerCalled = true
				err = optFinalizer(e.Record)
				if err != nil {
					return firstApiError(err, e.InternalServerError("", err))
				}
			}

			return nil
		})
		if hookErr != nil {
			return hookErr
		}

		// e.g. in case the regular hook chain was stopped and the finalizer cannot be executed as part of the last e.Next() task
		if !isOptFinalizerCalled && optFinalizer != nil {
			if err := optFinalizer(event.Record); err != nil {
				return firstApiError(err, e.InternalServerError("", err))
			}
		}

		return nil
	}
}

func recordUpdate(responseWriteAfterTx bool, optFinalizer func(data any) error) func(e *core.RequestEvent) error {
	return func(e *core.RequestEvent) error {
		collection, err := e.App.FindCachedCollectionByNameOrId(e.Request.PathValue("collection"))
		if err != nil || collection == nil {
			return e.NotFoundError("Missing collection context.", err)
		}

		if collection.IsView() {
			return e.BadRequestError("Unsupported collection type.", nil)
		}

		err = checkCollectionRateLimit(e, collection, "update")
		if err != nil {
			return err
		}

		recordId := e.Request.PathValue("id")
		if recordId == "" {
			return e.NotFoundError("", nil)
		}

		requestInfo, err := e.RequestInfo()
		if err != nil {
			return firstApiError(err, e.BadRequestError("", err))
		}

		hasSuperuserAuth := requestInfo.HasSuperuserAuth()

		if !hasSuperuserAuth && collection.UpdateRule == nil {
			return firstApiError(err, e.ForbiddenError("Only superusers can perform this action.", nil))
		}

		// ruxbase: tenant isolation
		tenantId, err := requireRequestTenant(e, requestInfo, collection)
		if err != nil {
			return err
		}

		// ruxbase: plain JSON updates can resolve their data without the stored
		// record; modifiers and autodate fields still need it.
		var record *core.Record
		var data map[string]any
		var patch []struct {
			Key   string
			Value any
		} // ruxbase
		needsStoredRecord := strings.HasPrefix(e.Request.Header.Get("content-type"), "multipart/form-data") ||
			updateDataNeedsStoredRecord(collection, requestInfo.Body)

		if !needsStoredRecord {
			data, patch, err = recordDataFromRequest(e, core.NewRecord(collection))
			if err != nil {
				return firstApiError(err, e.BadRequestError("Failed to read the submitted data.", err))
			}
			// preserve the original precedence: a missing or other-tenant record
			// is reported as 404 before body tenant validation errors.
			needsStoredRecord = checkSubmittedTenant(data, tenantId) != nil
		}

		if needsStoredRecord {
			// eager fetch the record so that the modifiers field values can be resolved
			record, err = e.App.FindRecordById(collection, recordId, func(q *dbx.SelectQuery) error {
				whereTenant(e.App, requestInfo, collection, q) // ruxbase: tenant isolation
				return nil
			})
			if err != nil {
				return writeError(err, e.NotFoundError("", err))
			}

			data, patch, err = recordDataFromRequest(e, record)
			if err != nil {
				return firstApiError(err, e.BadRequestError("Failed to read the submitted data.", err))
			}

			// ruxbase: the records can't be moved to another tenant
			if err := checkSubmittedTenant(data, tenantId); err != nil {
				return e.BadRequestError("Failed to update record.", err)
			}
		}

		// ruxbase: the records can't be moved to another tenant
		if err := checkSubmittedTenant(data, tenantId); err != nil {
			return e.BadRequestError("Failed to update record.", err)
		}
		if _, ok := data[core.TenantIdField]; ok && tenantId != "" {
			data[core.TenantIdField] = tenantId
		}

		// replace modifiers fields so that the resolved value is always
		// available when accessing requestInfo.Body
		requestInfo.Body = data

		ruleFunc := func(q *dbx.SelectQuery) error {
			whereTenant(e.App, requestInfo, collection, q) // ruxbase: tenant isolation

			if !hasSuperuserAuth && collection.UpdateRule != nil && *collection.UpdateRule != "" {
				resolver := core.NewRecordFieldResolver(e.App, collection, requestInfo, true)

				expr, err := search.FilterData(*collection.UpdateRule).BuildExpr(resolver)
				if err != nil {
					return err
				}

				q.AndWhere(expr)

				err = resolver.UpdateQuery(q)
				if err != nil {
					return err
				}
			}
			return nil
		}

		// refetch with access checks
		record, err = e.App.FindRecordById(collection, recordId, ruleFunc)
		if err != nil {
			return writeError(err, e.NotFoundError("", err))
		}

		form := forms.NewRecordUpsert(e.App, record)
		if hasSuperuserAuth {
			form.GrantSuperuserAccess()
		}
		form.Load(data)

		// ruxbase: write only the changed columns and apply the modifiers on
		// the stored values, so that concurrent updates are not lost
		record.IgnoreUnchangedFields(true)
		core.BindRecordPatch(record, patch)

		// ruxbase: build manageRuleQuery only for auth collections with an active ManageRule.
		if !form.HasManageAccess() && canCheckAuthManageAccess(requestInfo, collection) {
			manageRuleQuery := e.App.ConcurrentDB().Select("(1)").From(collection.Name).AndWhere(dbx.HashExp{
				collection.Name + ".id": record.Id,
			})
			if hasAuthManageAccess(e.App, requestInfo, collection, manageRuleQuery) {
				form.GrantManagerAccess()
			}
		}

		// ruxbase: tenant isolation of the relations
		if err := checkTenantRelations(e.App, requestInfo, record); err != nil {
			return writeError(err, e.BadRequestError("Failed to update record.", err))
		}

		var isOptFinalizerCalled bool

		event := new(core.RecordRequestEvent)
		event.RequestEvent = e
		event.Collection = collection
		event.Record = record

		hookErr := e.App.OnRecordUpdateRequest().Trigger(event, func(e *core.RecordRequestEvent) error {
			// ruxbase: the database rejects the writes of another tenant
			err := core.RunWithTenantWriteGuard(e.App, tenantId, func(app core.App) error {
				form.SetApp(app)
				form.SetRecord(e.Record)
				return form.Submit()
			})
			if errors.Is(err, core.ErrRecordGone) {
				return e.NotFoundError("", err) // ruxbase: deleted meanwhile
			}
			if err != nil {
				return writeError(err, e.BadRequestError("Failed to update record.", err))
			}

			err = EnrichRecord(e.RequestEvent, e.Record)
			if err != nil {
				return firstApiError(err, e.InternalServerError("Failed to enrich record", err))
			}

			err = execAfterSuccessTx(responseWriteAfterTx, e.App, func() error {
				return e.JSON(http.StatusOK, e.Record)
			})
			if err != nil {
				return err
			}

			if optFinalizer != nil {
				isOptFinalizerCalled = true
				err = optFinalizer(e.Record)
				if err != nil {
					return firstApiError(err, e.InternalServerError("", fmt.Errorf("update optFinalizer error: %w", err)))
				}
			}

			return nil
		})
		if hookErr != nil {
			return hookErr
		}

		// e.g. in case the regular hook chain was stopped and the finalizer cannot be executed as part of the last e.Next() task
		if !isOptFinalizerCalled && optFinalizer != nil {
			if err := optFinalizer(event.Record); err != nil {
				return firstApiError(err, e.InternalServerError("", fmt.Errorf("update optFinalizer error: %w", err)))
			}
		}

		return nil
	}
}

func recordDelete(responseWriteAfterTx bool, optFinalizer func(data any) error) func(e *core.RequestEvent) error {
	return func(e *core.RequestEvent) error {
		collection, err := e.App.FindCachedCollectionByNameOrId(e.Request.PathValue("collection"))
		if err != nil || collection == nil {
			return e.NotFoundError("Missing collection context.", err)
		}

		if collection.IsView() {
			return e.BadRequestError("Unsupported collection type.", nil)
		}

		err = checkCollectionRateLimit(e, collection, "delete")
		if err != nil {
			return err
		}

		recordId := e.Request.PathValue("id")
		if recordId == "" {
			return e.NotFoundError("", nil)
		}

		requestInfo, err := e.RequestInfo()
		if err != nil {
			return firstApiError(err, e.BadRequestError("", err))
		}

		if !requestInfo.HasSuperuserAuth() && collection.DeleteRule == nil {
			return e.ForbiddenError("Only superusers can perform this action.", nil)
		}

		// ruxbase: tenant isolation
		tenantId, err := requireRequestTenant(e, requestInfo, collection)
		if err != nil {
			return err
		}

		ruleFunc := func(q *dbx.SelectQuery) error {
			whereTenant(e.App, requestInfo, collection, q) // ruxbase: tenant isolation

			if !requestInfo.HasSuperuserAuth() && collection.DeleteRule != nil && *collection.DeleteRule != "" {
				resolver := core.NewRecordFieldResolver(e.App, collection, requestInfo, true)

				expr, err := search.FilterData(*collection.DeleteRule).BuildExpr(resolver)
				if err != nil {
					return err
				}

				q.AndWhere(expr)

				err = resolver.UpdateQuery(q)
				if err != nil {
					return err
				}
			}
			return nil
		}

		record, err := e.App.FindRecordById(collection, recordId, ruleFunc)
		if err != nil || record == nil {
			return writeError(err, e.NotFoundError("", err))
		}

		var isOptFinalizerCalled bool

		event := new(core.RecordRequestEvent)
		event.RequestEvent = e
		event.Collection = collection
		event.Record = record

		// ruxbase: an unscoped delete has no tenant authority, including indirect
		// cascades and relation cleanup. The trigger rejects any scoped write and
		// the enclosing deletion transaction rolls back all preceding work.
		if !requestInfo.HasSuperuserAuth() && tenantId == "" {
			tenantId = core.TenantWriteGuardDenyAll
		}

		hookErr := e.App.OnRecordDeleteRequest().Trigger(event, func(e *core.RecordRequestEvent) error {
			// ruxbase: the database rejects the writes of another tenant (eg. cascade deletes)
			err := core.RunWithTenantWriteGuard(e.App, tenantId, func(app core.App) error {
				return app.Delete(e.Record)
			})
			if err != nil {
				return writeError(err, e.BadRequestError("Failed to delete record. Make sure that the record is not part of a required relation reference.", err))
			}

			err = execAfterSuccessTx(responseWriteAfterTx, e.App, func() error {
				return e.NoContent(http.StatusNoContent)
			})
			if err != nil {
				return err
			}

			if optFinalizer != nil {
				isOptFinalizerCalled = true
				err = optFinalizer(e.Record)
				if err != nil {
					return firstApiError(err, e.InternalServerError("", fmt.Errorf("delete optFinalizer error: %w", err)))
				}
			}

			return nil
		})
		if hookErr != nil {
			return hookErr
		}

		// e.g. in case the regular hook chain was stopped and the finalizer cannot be executed as part of the last e.Next() task
		if !isOptFinalizerCalled && optFinalizer != nil {
			if err := optFinalizer(event.Record); err != nil {
				return firstApiError(err, e.InternalServerError("", fmt.Errorf("delete optFinalizer error: %w", err)))
			}
		}

		return nil
	}
}

// -------------------------------------------------------------------

// ruxbase: update payloads resolve without the stored record unless a field
// modifier, an autodate field or a custom field reads its previous value.
func updateDataNeedsStoredRecord(collection *core.Collection, body map[string]any) bool {
	for key := range body {
		for _, field := range collection.Fields {
			if sf, ok := field.(core.SetterFinder); ok && sf.FindSetter(key) != nil {
				if key != field.GetName() || !updateFieldSetIndependently(field) {
					return true
				}
				break
			}
			if key == field.GetName() {
				if !updateFieldSetIndependently(field) {
					return true
				}
				break
			}
		}
	}
	return false
}

func updateFieldSetIndependently(field core.Field) bool {
	switch field.(type) {
	case *core.BoolField, *core.DateField, *core.EditorField, *core.EmailField,
		*core.FileField, *core.GeoPointField, *core.JSONField, *core.NumberField,
		*core.PasswordField, *core.RelationField, *core.SearchField, *core.SelectField,
		*core.TextField, *core.URLField, *core.VectorField:
		return true
	default:
		// autodate fields keep the stored value; custom fields may also read it.
		return false
	}
}

// ruxbase: it also returns the submitted keys in the order in which their
// modifiers are applied (see core.BindRecordPatch).
func recordDataFromRequest(e *core.RequestEvent, record *core.Record) (map[string]any, []struct {
	Key   string
	Value any
}, error) {
	info, err := e.RequestInfo()
	if err != nil {
		return nil, nil, err
	}

	var patch []struct {
		Key   string
		Value any
	}
	for _, k := range modifierKeys(info.Body) {
		patch = append(patch, struct {
			Key   string
			Value any
		}{k, info.Body[k]})
	}

	// resolve regular fields
	result := record.ReplaceModifiers(info.Body)

	// resolve uploaded files
	uploadedFiles, err := extractUploadedFiles(e, record.Collection(), "")
	if err != nil {
		return nil, nil, err
	}
	if len(uploadedFiles) > 0 {
		for k, files := range uploadedFiles {
			uploaded := make([]any, 0, len(files))

			// if not remove/prepend/append -> merge with the submitted
			// info.Body values to prevent accidental old files deletion
			if info.Body[k] != nil &&
				!strings.HasPrefix(k, "+") &&
				!strings.HasSuffix(k, "+") &&
				!strings.HasSuffix(k, "-") {
				existing := list.ToUniqueStringSlice(info.Body[k])
				for _, name := range existing {
					uploaded = append(uploaded, name)
				}
			}

			for _, file := range files {
				uploaded = append(uploaded, file)
			}

			result[k] = uploaded
		}

		result = record.ReplaceModifiers(result)

		// ruxbase
		for _, k := range modifierKeys(uploadedFiles) {
			files := make([]any, len(uploadedFiles[k]))
			for i, file := range uploadedFiles[k] {
				files[i] = file
			}
			patch = append(patch, struct {
				Key   string
				Value any
			}{k, files})
		}
	}

	isAuth := record.Collection().IsAuth()

	// unset hidden fields for non-superusers
	if !info.HasSuperuserAuth() {
		for _, f := range record.Collection().Fields {
			if f.GetHidden() {
				// exception for the auth collection "password" field
				if isAuth && f.GetName() == core.FieldNamePassword {
					continue
				}

				delete(result, f.GetName())

				// ruxbase
				patch = slices.DeleteFunc(patch, func(p struct {
					Key   string
					Value any
				}) bool {
					return strings.Trim(p.Key, "+-") == f.GetName()
				})
			}
		}
	}

	return result, patch, nil
}

// ruxbase: modifierKeys sorts the keys as core.Record.ReplaceModifiers applies them.
func modifierKeys[T any](data map[string]T) []string {
	return slices.SortedFunc(maps.Keys(data), func(a, b string) int {
		return cmp.Or(cmp.Compare(len(a), len(b)), cmp.Compare(a, b))
	})
}

func extractUploadedFiles(re *core.RequestEvent, collection *core.Collection, prefix string) (map[string][]*filesystem.File, error) {
	contentType := re.Request.Header.Get("content-type")
	if !strings.HasPrefix(contentType, "multipart/form-data") {
		return nil, nil // not multipart/form-data request
	}

	result := map[string][]*filesystem.File{}

	for _, field := range collection.Fields {
		if field.Type() != core.FieldTypeFile {
			continue
		}

		baseKey := field.GetName()

		keys := []string{
			baseKey,
			// prepend and append modifiers
			"+" + baseKey,
			baseKey + "+",
		}

		for _, k := range keys {
			if prefix != "" {
				k = prefix + "." + k
			}
			files, err := re.FindUploadedFiles(k)
			if err != nil && !errors.Is(err, http.ErrMissingFile) {
				return nil, err
			}
			if len(files) > 0 {
				result[k] = files
			}
		}
	}

	return result, nil
}

// canCheckAuthManageAccess reports whether hasAuthManageAccess could succeed.
func canCheckAuthManageAccess(requestInfo *core.RequestInfo, collection *core.Collection) bool {
	return collection.IsAuth() &&
		collection.ManageRule != nil &&
		*collection.ManageRule != "" &&
		requestInfo != nil &&
		requestInfo.Auth != nil
}

// hasAuthManageAccess checks whether the client is allowed to have
// [forms.RecordUpsert] auth management permissions
// (e.g. allowing to change system auth fields without oldPassword).
func hasAuthManageAccess(app core.App, requestInfo *core.RequestInfo, collection *core.Collection, query *dbx.SelectQuery) bool {
	if !canCheckAuthManageAccess(requestInfo, collection) {
		return false
	}

	manageRule := collection.ManageRule

	resolver := core.NewRecordFieldResolver(app, collection, requestInfo, true)

	expr, err := search.FilterData(*manageRule).BuildExpr(resolver)
	if err != nil {
		app.Logger().Error("Manage rule build expression error", "error", err, "collectionId", collection.Id)
		return false
	}
	query.AndWhere(expr)

	err = resolver.UpdateQuery(query)
	if err != nil {
		return false
	}

	var exists int

	err = query.Limit(1).Row(&exists)

	return err == nil && exists > 0
}
