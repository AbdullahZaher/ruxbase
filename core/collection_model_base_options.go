package core

import validation "ganigeorgiev.com/pocketbase/ozzo-validation/v4"

var _ optionsValidator = (*collectionBaseOptions)(nil)

// collectionBaseOptions defines the options for the "base" type collection.
type collectionBaseOptions struct {
	// ruxbase: TenantScoped limits the records of the non-superuser requests
	// to the tenant of the request (see core/tenant_scope.go).
	//
	// The collection requires a "tenant_id" text field and protected file fields.
	TenantScoped bool `form:"tenantScoped" json:"tenantScoped,omitzero"`
}

func (o *collectionBaseOptions) validate(cv *collectionValidator) error {
	if !o.TenantScoped {
		return nil
	}

	// ruxbase: tenant scoped collections requirements
	fail := func(code, message string) error {
		return validation.Errors{"tenantScoped": validation.NewError(code, message)}
	}

	if cv.new.System {
		return fail("validation_tenant_scoped_system", "The system collections can't be tenant scoped.")
	}

	tenantField, ok := cv.new.Fields.GetByName(TenantIdField).(*TextField)
	if !ok {
		return fail("validation_tenant_scoped_field", `Requires a "tenant_id" text field.`)
	}

	// replacing the column would remove the tenant of the existing records
	if cv.original.IsTenantScoped() {
		old := cv.original.Fields.GetByName(TenantIdField)
		if old != nil && old.GetId() != tenantField.GetId() {
			return fail("validation_tenant_scoped_field_change", `The "tenant_id" field can't be replaced.`)
		}
	}

	for _, field := range cv.new.Fields {
		// the unprotected files can be downloaded by anyone with their url
		if file, ok := field.(*FileField); ok && !file.Protected {
			return fail("validation_tenant_scoped_file", "All file fields must be protected.")
		}
	}

	return nil
}
