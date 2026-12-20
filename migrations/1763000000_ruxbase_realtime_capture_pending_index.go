package migrations

import (
	"github.com/AbdullahZaher/ruxbase/core"
)

// ruxbase: orders the pending capture rows of _realtime_events for the observation
// stamp in journal order, so each batch is read from the index with its limit
// instead of sorting every unstamped capture. The predicate matches the stamp query.
func init() {
	core.SystemMigrations.Register(func(txApp core.App) error {
		_, err := txApp.DB().NewQuery(`
			CREATE INDEX IF NOT EXISTS {{idx__realtime_events_capture_pending}}
				ON {{_realtime_events}} ([[commit_xid]], [[created]], ([[id]] COLLATE "C"))
				WHERE [[id]] LIKE 'rt.capture.%' AND [[capture_expires_at]] IS NULL;
		`).Execute()
		return err
	}, func(txApp core.App) error {
		_, err := txApp.DB().NewQuery(`
			DROP INDEX IF EXISTS {{idx__realtime_events_capture_pending}};
		`).Execute()
		return err
	})
}
