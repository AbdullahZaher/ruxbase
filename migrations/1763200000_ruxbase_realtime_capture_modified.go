package migrations

import "github.com/AbdullahZaher/ruxbase/core"

// ruxbase: the capture of a row that the deleting transaction changed before
// removing it is marked, because it doesn't hold the committed state of the row.
func init() {
	core.SystemMigrations.Register(func(app core.App) error {
		return core.MarkModifiedRealtimeCaptures(app)
	}, nil)
}
