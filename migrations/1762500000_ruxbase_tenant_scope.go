package migrations

import (
	"github.com/AbdullahZaher/ruxbase/core"
)

func init() {
	// installs the tenant functions of the tenant scoped collections
	core.SystemMigrations.Register(func(txApp core.App) error {
		return core.InstallRLS(txApp)
	}, nil)
}
