package migrations

import (
	"github.com/AbdullahZaher/ruxbase/core"
)

// ruxbase: covers the synchronous post-commit wakeCaptured lookup on
// _realtime_events so mutations stay O(log N) within the retention window.
func init() {
	core.SystemMigrations.Register(func(txApp core.App) error {
		_, err := txApp.DB().NewQuery(`
			CREATE INDEX IF NOT EXISTS {{idx__realtime_events_hooks_lookup}}
				ON {{_realtime_events}} ([[collection_id]], [[record_id]], [[op]], [[commit_xid]] DESC, [[created]] DESC, ([[id]] COLLATE "C") DESC)
				WHERE [[source]] = 'hooks';
		`).Execute()
		return err
	}, func(txApp core.App) error {
		_, err := txApp.DB().NewQuery(`
			DROP INDEX IF EXISTS {{idx__realtime_events_hooks_lookup}};
		`).Execute()
		return err
	})
}
