package syncjournal

import (
	"context"
	"database/sql"
	"errors"

	"ganigeorgiev.com/pocketbase/dbx"
)

const MaxHistoryResetRows = 10000

var ErrGenerationReset = errors.New("sync capture generation changed; new baseline required")

// ResetCaptureHistory is explicit trusted-owner maintenance. It invalidates
// old checkpoints and deletes at most maxDelete historical rows atomically.
// Zero rotates only the generation. Use a fresh READ COMMITTED transaction
// and roll back on any error. DELETE preserves older MVCC reader snapshots.
func ResetCaptureHistory(ctx context.Context, tx *dbx.Tx, collectionID string, maxDelete int) (string, int64, error) {
	if tx == nil || collectionID == "" || len(collectionID) > 128 || maxDelete < 0 || maxDelete > MaxHistoryResetRows {
		return "", 0, errors.New("invalid sync history reset")
	}
	var isolation string
	if err := tx.NewQuery("SHOW transaction_isolation").WithContext(ctx).Row(&isolation); err != nil {
		return "", 0, err
	}
	if isolation != "read committed" {
		return "", 0, errors.New("sync history reset requires read committed")
	}
	if err := lockRegistry(ctx, tx); err != nil {
		return "", 0, err
	}
	if _, err := tx.NewQuery("LOCK TABLE public._sync_journal IN SHARE ROW EXCLUSIVE MODE").
		WithContext(ctx).Execute(); err != nil {
		return "", 0, err
	}
	var generation string
	err := tx.NewQuery(`
		UPDATE public._sync_capture_registry
		SET generation = pg_catalog.gen_random_uuid()
		WHERE collection_id = {:collection}
		RETURNING generation::text
	`).Bind(dbx.Params{"collection": collectionID}).WithContext(ctx).Row(&generation)
	if errors.Is(err, sql.ErrNoRows) {
		return "", 0, ErrGenerationReset
	}
	if err != nil {
		return "", 0, err
	}
	result, err := tx.NewQuery(`
		DELETE FROM public._sync_journal
		WHERE [[sequence]] IN (
			SELECT [[sequence]] FROM public._sync_journal
			WHERE collection_id = {:collection}
			ORDER BY [[sequence]]
			LIMIT {:limit}
		)
	`).Bind(dbx.Params{"collection": collectionID, "limit": maxDelete}).WithContext(ctx).Execute()
	if err != nil {
		return "", 0, err
	}
	deleted, err := result.RowsAffected()
	if err != nil {
		return "", 0, err
	}
	return generation, deleted, nil
}

// ReadGenerationPage checks the attachment generation and reads a fixed
// journal window in one MVCC transaction. Generation and state must come
// from a trusted baseline and authenticated cursor, never raw client claims.
// This is an unauthorized internal primitive. Bind a non-restored deployment
// epoch into the cursor scope for recovery or uncertain failover.
func ReadGenerationPage(ctx context.Context, db *dbx.DB, collectionID, generation string, state CursorState, limit int) (Page, error) {
	if collectionID == "" || len(collectionID) > 128 || generation == "" || len(generation) > 128 || state.Upper == "" {
		return Page{}, ErrInvalidCursor
	}
	if err := state.validateWindow(); err != nil {
		return Page{}, err
	}
	var page Page
	_, err := WithBaselineSnapshot(ctx, db, func(tx *dbx.Tx, _ string) error {
		var current string
		err := tx.NewQuery("SELECT generation::text FROM public._sync_capture_registry WHERE collection_id = {:collection}").
			Bind(dbx.Params{"collection": collectionID}).WithContext(ctx).Row(&current)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrGenerationReset
		}
		if err != nil {
			return err
		}
		if current != generation {
			return ErrGenerationReset
		}
		page, err = ReadPage(ctx, tx, collectionID, state.Lower, state.Upper, state.After, limit)
		return err
	})
	if err != nil {
		return Page{}, err
	}
	return page, nil
}
