package migrations

import (
	"github.com/AbdullahZaher/ruxbase/core"
)

// ruxbase: installs the signed auth snapshot functions of the RLS policy
// functions on existing databases, where the earlier RLS migrations have already
// been applied, and regenerates the policies.
func init() {
	core.SystemMigrations.Register(func(txApp core.App) error {
		return core.InstallRLS(txApp)
	}, nil)
}
