package syncjournal

import (
	"context"
	"errors"

	"ganigeorgiev.com/pocketbase/dbx"
)

const MaxBaselineIDs = 5000

var ErrBaselineLimit = errors.New("sync baseline exceeds supported bounds")

// WithBaselineSnapshot obtains a snapshot and runs a trusted read callback in
// the SAME read-only REPEATABLE READ transaction. Return the snapshot only
// after successful transaction completion. The callback must use this tx for
// every baseline read and must not publish intermediate results.
func WithBaselineSnapshot(ctx context.Context, db *dbx.DB, read func(*dbx.Tx, string) error) (string, error) {
	if db == nil || read == nil {
		return "", errors.New("sync baseline requires a database and reader")
	}
	var snapshot string
	err := db.TransactionalContext(ctx, nil, func(tx *dbx.Tx) error {
		if _, err := tx.NewQuery("SET TRANSACTION ISOLATION LEVEL REPEATABLE READ, READ ONLY").
			WithContext(ctx).Execute(); err != nil {
			return err
		}
		var err error
		snapshot, err = Snapshot(ctx, tx)
		if err != nil {
			return err
		}
		if _, _, ok := snapshotBounds(snapshot); !ok {
			return ErrBaselineLimit
		}
		return read(tx, snapshot)
	})
	if err != nil {
		return "", err
	}
	return snapshot, nil
}

// BaselineIDs is an internal bounded materialization of record identifiers.
// It contains no row contents, is not authorized for a principal, and must
// never be returned directly to clients.
type BaselineIDs struct {
	Snapshot   string
	Generation string
	IDs        []string
}

// ReadBaselineIDs demonstrates a consistent baseline for an explicitly
// attached relation. No transaction is kept open between requests. A larger
// baseline must fail closed until a durable materialization strategy exists.
// The trusted owner must prevent capture/schema changes during the operation.
func ReadBaselineIDs(ctx context.Context, db *dbx.DB, collectionID string, limit int) (BaselineIDs, error) {
	if collectionID == "" || len(collectionID) > 128 || limit < 1 || limit > MaxBaselineIDs {
		return BaselineIDs{}, ErrBaselineLimit
	}
	result := BaselineIDs{IDs: make([]string, 0, limit)}
	snapshot, err := WithBaselineSnapshot(ctx, db, func(tx *dbx.Tx, _ string) error {
		var captured struct {
			Qualified  string `db:"qualified"`
			Generation string `db:"generation"`
		}
		err := tx.NewQuery(`
			SELECT format('%I.%I', n.nspname, c.relname) AS qualified, r.generation::text AS generation
			FROM public._sync_capture_registry r
			JOIN pg_catalog.pg_class c ON c.oid = r.relation_id
			JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
			WHERE r.collection_id = {:collection} AND n.nspname = 'public'
		`).Bind(dbx.Params{"collection": collectionID}).WithContext(ctx).One(&captured)
		if err != nil {
			return err
		}
		result.Generation = captured.Generation
		if err := validateCaptureTable(ctx, tx, captured.Qualified); err != nil {
			return err
		}
		var rows []struct {
			ID string `db:"id"`
		}
		// A maliciously long text ID cannot force unbounded materialization.
		// Reject oversized IDs rather than silently truncating their identity.
		err = tx.NewQuery("SELECT left(id, 257) AS id FROM " + captured.Qualified + " ORDER BY id COLLATE \"C\" LIMIT {:limit}").
			Bind(dbx.Params{"limit": limit + 1}).WithContext(ctx).All(&rows)
		if err != nil {
			return err
		}
		if len(rows) > limit {
			return ErrBaselineLimit
		}
		for _, row := range rows {
			if row.ID == "" || len(row.ID) > 256 {
				return ErrBaselineLimit
			}
			result.IDs = append(result.IDs, row.ID)
		}
		return nil
	})
	if err != nil {
		return BaselineIDs{}, err
	}
	result.Snapshot = snapshot
	return result, nil
}
