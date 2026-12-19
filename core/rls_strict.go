package core

import (
	"errors"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
)

// rlsStrictTokenDuration is the duration of the RLS tokens generated for the strict mode queries.
const rlsStrictTokenDuration = time.Minute

// IsRLSStrict reports whether the RLS strict mode is enabled
// (the API record queries of the non-superusers are executed as the RLS API role).
func (app *BaseApp) IsRLSStrict() bool {
	return app.config.RLSStrict
}

// RunAsRLSRole executes fn in a new transaction as the RLS API role
// (RLSAPIRole) with the provided auth record (nil for the guests), so that
// the RLS policies apply to the queries of the transaction app.
//
// The optional rule (RLSRuleList or RLSRuleView) restricts the SELECT policies
// to the policy of that collection rule.
func RunAsRLSRole(app App, auth *Record, rule string, fn func(txApp App) error) error {
	return runAsRLSAPIRole(app, auth, rule, "", false, fn)
}

// RunAsRLSRequest is like RunAsRLSRole but with the auth record and the
// verified tenant of the request (see RequestTenantId).
func RunAsRLSRequest(app App, info *RequestInfo, rule string, fn func(txApp App) error) error {
	return runAsRLSAPIRole(app, info.Auth, rule, RequestTenantId(app, info), false, fn)
}

// runAsRLSAPIRole switches the transaction to RLSAPIRole for the duration of fn.
//
// With tenantScope the role sees all rows of the not tenant scoped tables
// (see RunInTenantScope), otherwise only the rows allowed by the collection rules.
func runAsRLSAPIRole(app App, auth *Record, rule string, tenantId string, tenantScope bool, fn func(txApp App) error) error {
	var token string

	if auth != nil {
		if auth.IsSuperuser() {
			return errors.New("the superusers bypass the RLS policies")
		}

		var err error
		token, err = auth.NewRLSToken(rlsStrictTokenDuration)
		if err != nil {
			return err
		}
	}

	scope := ""
	if tenantScope {
		scope = "on"
	}

	// Nested calls run inside a savepoint of an outer transaction where the
	// transaction-local settings outlive the savepoint, so the previous values
	// must be restored explicitly. A top-level transaction reverts them itself.
	needsRestore := app.IsTransactional()

	return app.RunInTransaction(func(txApp App) error {
		previous := struct {
			Role   string `db:"role"`
			Token  string `db:"token"`
			Rule   string `db:"rule"`
			Tenant string `db:"tenant"`
			Scope  string `db:"scope"`
		}{}

		settings := func(values dbx.Params) dbx.Params {
			values["tokenSetting"] = RLSTokenSetting
			values["ruleSetting"] = RLSRuleSetting
			values["tenantSetting"] = RLSTenantSetting
			values["scopeSetting"] = RLSTenantScopeSetting
			return values
		}

		if needsRestore {
			err := txApp.DB().NewQuery(`
				SELECT current_setting('role') AS role,
					COALESCE(current_setting({:tokenSetting}, true), '') AS token,
					COALESCE(current_setting({:ruleSetting}, true), '') AS rule,
					COALESCE(current_setting({:tenantSetting}, true), '') AS tenant,
					COALESCE(current_setting({:scopeSetting}, true), '') AS scope
			`).Bind(settings(dbx.Params{})).One(&previous)
			if err != nil {
				return err
			}
		}

		set := func(role, token, rule, tenant, scope string) error {
			_, err := txApp.DB().NewQuery(`
				SELECT set_config('role', {:role}, true),
					set_config({:tokenSetting}, {:token}, true),
					set_config({:ruleSetting}, {:rule}, true),
					set_config({:tenantSetting}, {:tenant}, true),
					set_config({:scopeSetting}, {:scope}, true)
			`).Bind(settings(dbx.Params{
				"role":   role,
				"token":  token,
				"rule":   rule,
				"tenant": tenant,
				"scope":  scope,
			})).Execute()
			return err
		}

		if err := set(RLSAPIRole, token, rule, tenantId, scope); err != nil {
			return err
		}

		// on error the transaction (or its savepoint) is rolled back together with the settings
		if err := fn(txApp); err != nil {
			return err
		}

		if !needsRestore {
			return nil
		}

		return set(previous.Role, previous.Token, previous.Rule, previous.Tenant, previous.Scope)
	})
}
