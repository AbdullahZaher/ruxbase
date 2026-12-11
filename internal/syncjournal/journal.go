// Package syncjournal implements the database-side foundation of a future
// loss-resistant offline sync protocol. It is not wired to public routes.
// Callers must keep capture, authorization, generation and retention contracts
// separate from the snapshot-window primitive.
package syncjournal

import (
	"context"
	"errors"

	"ganigeorgiev.com/pocketbase/dbx"
)

const MaxPageSize = 500

// Install creates a logged journal for explicitly provisioned test or
// qualification environments. It is not called by application bootstrap.
// No record contents, credentials or deleted snapshots are stored here.
func Install(ctx context.Context, db dbx.Builder) error {
	_, err := db.NewQuery(`
		CREATE TABLE public._sync_journal (
			[[sequence]] bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
			[[transaction_id]] xid8 NOT NULL,
			[[collection_id]] text NOT NULL,
			[[record_id]] text NOT NULL,
			[[operation]] text NOT NULL CHECK ([[operation]] IN ('create', 'update', 'delete'))
		);
		CREATE INDEX {{idx__sync_journal_window}}
			ON public._sync_journal ([[collection_id]], [[transaction_id]], [[sequence]]);
		REVOKE ALL ON TABLE public._sync_journal FROM PUBLIC;
	`).WithContext(ctx).Execute()
	return err
}

// Append records a change in the same physical transaction as the source
// mutation. The top-level xid is required by pg_visible_in_snapshot.
// Never invoke this as an after-commit hook.
func Append(ctx context.Context, tx *dbx.Tx, collectionID, recordID, operation string) error {
	if tx == nil || collectionID == "" || recordID == "" {
		return errors.New("sync journal requires a transaction and nonempty identifiers")
	}
	_, err := tx.NewQuery(`
		INSERT INTO public._sync_journal ([[transaction_id]], [[collection_id]], [[record_id]], [[operation]])
		VALUES (pg_current_xact_id(), {:collection}, {:record}, {:operation})
	`).Bind(dbx.Params{
		"collection": collectionID,
		"record":     recordID,
		"operation":  operation,
	}).WithContext(ctx).Execute()
	return err
}

// Snapshot captures the visibility boundary, including in-progress top-level
// transactions. Keep it opaque; a timestamp or a maximum sequence cannot
// substitute for this boundary. A full-sync caller must capture its baseline
// records and snapshot within the same repeatable-read transaction.
func Snapshot(ctx context.Context, db dbx.Builder) (string, error) {
	var snapshot string
	err := db.NewQuery("SELECT pg_current_snapshot()::text").WithContext(ctx).Row(&snapshot)
	return snapshot, err
}

// Position orders entries within a fixed window; it does not describe commit
// order. Use the zero value only to start a window, not as a durable cursor.
type Position struct {
	TransactionID string
	Sequence      int64
}

type Change struct {
	TransactionID string `db:"transaction_id"`
	Sequence      int64  `db:"sequence"`
	RecordID      string `db:"record_id"`
	Operation     string `db:"operation"`
}

type Page struct {
	Changes []Change
	More    bool
	Next    Position
}

// ReadPage enumerates the changes visible in upper but not in lower. Both
// snapshots must originate from the same primary and journal generation, in
// chronological order. The caller must keep both fixed across pages and only
// promote upper to the next lower boundary after the final page succeeds.
// Entries must not be pruned while any window can still refer to them.
// This internal primitive performs no user authorization.
func ReadPage(ctx context.Context, db dbx.Builder, collectionID, lower, upper string, after Position, limit int) (Page, error) {
	if collectionID == "" || lower == "" || upper == "" || limit < 1 || limit > MaxPageSize {
		return Page{}, errors.New("invalid sync journal window")
	}
	if after.TransactionID == "" {
		if after.Sequence != 0 {
			return Page{}, errors.New("invalid sync journal position")
		}
		after.TransactionID = "0"
	} else if after.Sequence <= 0 {
		return Page{}, errors.New("invalid sync journal position")
	}
	page := Page{Changes: make([]Change, 0, limit+1)}
	err := db.NewQuery(`
		SELECT [[transaction_id]]::text AS [[transaction_id]], [[sequence]], [[record_id]], [[operation]]
		FROM public._sync_journal [[j]]
		WHERE [[collection_id]] = {:collection}
			AND [[transaction_id]] >= pg_snapshot_xmin(CAST({:lower} AS pg_snapshot))
			AND [[transaction_id]] < pg_snapshot_xmax(CAST({:upper} AS pg_snapshot))
			AND pg_visible_in_snapshot([[transaction_id]], CAST({:upper} AS pg_snapshot))
			AND NOT pg_visible_in_snapshot([[transaction_id]], CAST({:lower} AS pg_snapshot))
			AND ([[transaction_id]], [[sequence]]) > (CAST({:afterXID} AS xid8), {:afterSequence})
		ORDER BY [[j.transaction_id]], [[j.sequence]]
		LIMIT {:limit}
	`).Bind(dbx.Params{
		"collection":    collectionID,
		"lower":         lower,
		"upper":         upper,
		"afterXID":      after.TransactionID,
		"afterSequence": after.Sequence,
		"limit":         limit + 1,
	}).WithContext(ctx).All(&page.Changes)
	if err != nil {
		return Page{}, err
	}
	if len(page.Changes) > limit {
		page.More = true
		page.Changes = page.Changes[:limit]
	}
	if len(page.Changes) > 0 {
		last := page.Changes[len(page.Changes)-1]
		page.Next = Position{TransactionID: last.TransactionID, Sequence: last.Sequence}
	}
	return page, nil
}
