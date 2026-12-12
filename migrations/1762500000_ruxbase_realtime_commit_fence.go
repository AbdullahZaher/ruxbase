package migrations

import (
	"github.com/AbdullahZaher/ruxbase/core"
)

// Journal rows get the transaction id of the inserting transaction so live
// delivery and replay can fence on PostgreSQL commit visibility instead of on
// insertion order. Rows written before this migration keep xid 0 and are ordered
// by (created, id) as before. The constant DEFAULT '0' makes the ADD COLUMN a
// catalog-only change (no rewrite); the index build briefly blocks journal
// writes, which is bounded by the five-minute journal retention.
//
// Rollback is reversible without losing journal rows: the column and its index
// only order ephemeral replay rows, and a client cursor that named one of them
// resolves to replay_unavailable (an explicit resync) afterwards. Older binaries
// ignore the column and insert with its default.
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
		_, err := txApp.DB().NewQuery(`
			DROP INDEX IF EXISTS {{idx__realtime_events_commit_order}};
			ALTER TABLE {{_realtime_events}} DROP COLUMN IF EXISTS [[commit_xid]];
		`).Execute()
		return err
	})
}
