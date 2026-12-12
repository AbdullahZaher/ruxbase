package migrations

import "github.com/AbdullahZaher/ruxbase/core"

func init() {
	// ruxbase: replaces both generations of legacy tenant policies and removes
	// table-wide grants through collection-derived RLS synchronization. No down
	// migration may restore caller-controlled tokenless tenant authority.
	core.SystemMigrations.Register(func(app core.App) error {
		return core.UpgradeTenantRLSPolicies(app)
	}, nil)
}
