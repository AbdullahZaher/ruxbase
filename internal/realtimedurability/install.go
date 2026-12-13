package realtimedurability

import (
	"context"
	"errors"

	"ganigeorgiev.com/pocketbase/dbx"
)

// Install executes the production migration DDL in a caller-owned physical
// transaction. SET LOGGED rewrites the legacy table under an exclusive lock.
func Install(ctx context.Context, db dbx.Builder) error {
	tx, ok := db.Unwrap().(*dbx.Tx)
	if !ok || tx == nil {
		return errors.New("realtime durability migration requires a transaction")
	}
	_, err := tx.NewQuery(`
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
		
			REVOKE ALL ON public._realtime_replay_gaps, public._sync_delete_receipts
				FROM PUBLIC, ruxbase_anon, ruxbase_authenticated, ruxbase_api;
	`).WithContext(ctx).Execute()
	return err
}
