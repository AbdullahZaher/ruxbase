package migrations

import (
	"github.com/AbdullahZaher/ruxbase/core"
)

// ruxbase composite index for collection-scoped realtime cursor replay queries.
func init() {
	core.SystemMigrations.Register(func(txApp core.App) error {
		_, err := txApp.DB().NewQuery(`
			CREATE INDEX IF NOT EXISTS {{idx__realtime_events_collection_created}}
			ON {{_realtime_events}} ([[collection_id]], [[created]], [[id]]);
		`).Execute()
		return err
	}, func(txApp core.App) error {
		_, err := txApp.DB().NewQuery(`
			DROP INDEX IF EXISTS {{idx__realtime_events_collection_created}};
		`).Execute()
		return err
	})
}
