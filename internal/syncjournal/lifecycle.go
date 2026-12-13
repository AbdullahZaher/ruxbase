package syncjournal

import (
	"context"
	"errors"
	"fmt"

	"ganigeorgiev.com/pocketbase/dbx"
)

var ErrCaptureAttached = errors.New("sync capture must be detached before collection schema changes")

// Provision is the explicit transactional installation entry point for a
// future opt-in migration. Do not call it on a live database without a
// quiescent maintenance boundary. No system migration calls it yet.
func Provision(ctx context.Context, tx *dbx.Tx) error {
	if tx == nil {
		return errors.New("sync provisioning requires a transaction")
	}
	if err := Install(ctx, tx); err != nil {
		return err
	}
	if err := InstallCapture(ctx, tx); err != nil {
		return err
	}
	return installManifestStore(ctx, tx)
}

func lockRegistry(ctx context.Context, db dbx.Builder) error {
	_, err := db.NewQuery("LOCK TABLE public._sync_capture_registry IN SHARE ROW EXCLUSIVE MODE").
		WithContext(ctx).Execute()
	return err
}

// GuardCollectionChange is a no-op before explicit provisioning. Otherwise
// it serializes application DDL with attach/detach and refuses changes to a
// registered collection or physical relation. The caller must retain the
// transaction until the schema operation finishes.
func GuardCollectionChange(ctx context.Context, db dbx.Builder, collectionID, tableName string) error {
	if _, ok := db.Unwrap().(*dbx.Tx); !ok {
		return errors.New("sync schema guard requires a transaction")
	}
	var installed bool
	if err := db.NewQuery("SELECT to_regclass('public._sync_capture_registry') IS NOT NULL").
		WithContext(ctx).Row(&installed); err != nil {
		return err
	}
	if !installed {
		return nil
	}
	if err := lockRegistry(ctx, db); err != nil {
		return err
	}
	var attached bool
	err := db.NewQuery(`
		SELECT EXISTS (
			SELECT 1 FROM public._sync_capture_registry
			WHERE collection_id = {:collection}
				OR relation_id = to_regclass(format('%I.%I', 'public', CAST({:table} AS text)))
		)
	`).Bind(dbx.Params{"collection": collectionID, "table": tableName}).
		WithContext(ctx).Row(&attached)
	if err != nil {
		return err
	}
	if attached {
		return ErrCaptureAttached
	}
	return nil
}

// DetachCapture explicitly invalidates the registered generation and removes
// both triggers in the same transaction. Journal rows remain for retention
// processing; a later attachment requires a new baseline. This operation is
// for a trusted owner during maintenance, never an API caller.
func DetachCapture(ctx context.Context, tx *dbx.Tx, collectionID string) error {
	if tx == nil || collectionID == "" {
		return errors.New("sync detachment requires a transaction and collection")
	}
	if err := lockRegistry(ctx, tx); err != nil {
		return err
	}
	var qualified string
	err := tx.NewQuery(`
		SELECT format('%I.%I', n.nspname, c.relname)
		FROM public._sync_capture_registry r
		JOIN pg_catalog.pg_class c ON c.oid = r.relation_id
		JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
		WHERE r.collection_id = {:collection} AND n.nspname = 'public'
	`).Bind(dbx.Params{"collection": collectionID}).WithContext(ctx).Row(&qualified)
	if err != nil {
		return err
	}
	if _, err := tx.NewQuery("LOCK TABLE " + qualified + " IN ACCESS EXCLUSIVE MODE").
		WithContext(ctx).Execute(); err != nil {
		return err
	}
	if _, err := tx.NewQuery(fmt.Sprintf(`
		DROP TRIGGER ruxbase_sync_capture ON %s;
		DROP TRIGGER ruxbase_sync_no_truncate ON %s;
	`, qualified, qualified)).WithContext(ctx).Execute(); err != nil {
		return err
	}
	_, err = tx.NewQuery("DELETE FROM public._sync_capture_registry WHERE collection_id = {:collection}").
		Bind(dbx.Params{"collection": collectionID}).WithContext(ctx).Execute()
	return err
}
