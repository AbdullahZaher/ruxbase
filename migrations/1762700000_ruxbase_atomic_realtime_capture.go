package migrations

import (
	"errors"

	"github.com/AbdullahZaher/ruxbase/core"
)

func init() {
	// No down migration: restoring post-commit capture reopens F01.
	core.SystemMigrations.Register(core.InstallRealtimeCapture, func(core.App) error {
		return errors.New("atomic realtime capture requires an explicit reviewed rollback")
	})
}
