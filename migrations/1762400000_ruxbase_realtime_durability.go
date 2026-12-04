package migrations

import (
	"errors"

	"github.com/AbdullahZaher/ruxbase/core"
)

// The legacy replay table is not a transactional capture journal. Preserve
// stored rows across PostgreSQL crashes and persist observed replay gaps and
// delete receipts. SET LOGGED requires an exclusive lock and a table rewrite.
func init() {
	core.SystemMigrations.Register(func(txApp core.App) error {
		_, err := txApp.DB().NewQuery(`
			ALTER TABLE public._realtime_events SET LOGGED;
			CREATE TABLE public._realtime_replay_gaps (
				collection_id text PRIMARY KEY,
				gap_at timestamptz NOT NULL
			);
			CREATE TABLE public._sync_delete_receipts (
				receipt_key text PRIMARY KEY CHECK (length(receipt_key) = 64),
				request_hash text NOT NULL CHECK (length(request_hash) = 64),
				created timestamptz NOT NULL DEFAULT clock_timestamp()
			);
		`).Execute()
		return err
	}, func(txApp core.App) error {
		// Do not silently discard committed receipts or downgrade durability.
		// A rollback requires a reviewed migration and data preservation plan.
		return errors.New("realtime durability migration requires an explicit reviewed rollback")
	})
}
