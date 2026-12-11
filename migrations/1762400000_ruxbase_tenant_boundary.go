package migrations

import (
	"github.com/AbdullahZaher/ruxbase/core"
)

// ruxbase: the tenant_isolation_policy of the previous versions was permissive
// (OR-ed with the collection rules), so it is replaced with a restrictive one.
//
// There is no down migration because it would restore the permissive policy.
func init() {
	core.SystemMigrations.Register(func(txApp core.App) error {
		return core.UpgradeTenantRLSPolicies(txApp)
	}, nil)
}
