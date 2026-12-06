package migrations

import (
	"errors"

	"github.com/AbdullahZaher/ruxbase/core"
)

// Journal rows get the transaction id of the inserting transaction so live
// delivery and replay can fence on PostgreSQL commit visibility
// (pg_snapshot_xmin) instead of on insertion order. Rows written before this
// migration keep xid 0 and are ordered by (created, id) as before. The constant
// DEFAULT '0' makes the ADD COLUMN a catalog-only change.
func init() {
	core.SystemMigrations.Register(func(txApp core.App) error {
		_, err := txApp.DB().NewQuery(`
			ALTER TABLE {{_realtime_events}} ADD COLUMN IF NOT EXISTS [[commit_xid]] XID8 NOT NULL DEFAULT '0'::xid8;
			ALTER TABLE {{_realtime_events}} ALTER COLUMN [[commit_xid]] SET DEFAULT pg_current_xact_id();
			CREATE INDEX IF NOT EXISTS {{idx__realtime_events_commit_order}}
				ON {{_realtime_events}} ([[commit_xid]], [[created]], ([[id]] COLLATE "C"));
		`).Execute()
		return err
	}, func(txApp core.App) error {
		// Cursors resolved against this column would become unverifiable.
		return errors.New("realtime commit fence migration requires an explicit reviewed rollback")
	})
}
