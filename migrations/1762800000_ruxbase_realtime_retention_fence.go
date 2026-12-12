package migrations

import (
	"errors"

	"github.com/AbdullahZaher/ruxbase/core"
)

func init() {
	core.SystemMigrations.Register(core.InstallRealtimeRetentionFence, func(core.App) error {
		return errors.New("realtime retention fencing requires an explicit reviewed recovery")
	})
}
