package syncjournal

import (
	"context"
	"errors"
	"fmt"
	"regexp"

	"ganigeorgiev.com/pocketbase/dbx"
)

var captureIdentifier = regexp.MustCompile("^[a-zA-Z][a-zA-Z0-9_]{0,62}$")

// InstallCapture provisions experimental capture in an already installed
// public-schema journal. The caller must own the objects and commit or roll
// back all of this DDL in one transaction. No application bootstrap calls it.
func InstallCapture(ctx context.Context, tx *dbx.Tx) error {
	if tx == nil {
		return errors.New("sync capture installation requires a transaction")
	}
	_, err := tx.NewQuery(`
		CREATE TABLE public._sync_capture_registry (
			relation_id oid PRIMARY KEY,
			collection_id text NOT NULL UNIQUE CHECK (collection_id <> ''),
			generation uuid NOT NULL DEFAULT pg_catalog.gen_random_uuid()
		);
		REVOKE ALL ON TABLE public._sync_capture_registry, public._sync_journal
			FROM PUBLIC, ruxbase_anon, ruxbase_authenticated, ruxbase_api;
		REVOKE ALL ON SEQUENCE public._sync_journal_sequence_seq
			FROM PUBLIC, ruxbase_anon, ruxbase_authenticated, ruxbase_api;

		CREATE FUNCTION public._sync_capture_row() RETURNS trigger
		LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp
		AS $capture$
		DECLARE
			cid text;
		BEGIN
			IF TG_TABLE_SCHEMA <> 'public' OR TG_NARGS <> 0 THEN
				RAISE EXCEPTION 'invalid sync capture attachment';
			END IF;
			SELECT collection_id INTO STRICT cid FROM public._sync_capture_registry
				WHERE relation_id = TG_RELID;

			IF TG_OP = 'TRUNCATE' THEN
				RAISE EXCEPTION 'TRUNCATE requires sync generation invalidation'
					USING ERRCODE = '0A000';
			END IF;

			IF TG_OP = 'DELETE' THEN
				INSERT INTO public._sync_journal (transaction_id, collection_id, record_id, operation)
				VALUES (pg_current_xact_id(), cid, OLD.id::text, 'delete');
				RETURN OLD;
			ELSIF TG_OP = 'INSERT' THEN
				INSERT INTO public._sync_journal (transaction_id, collection_id, record_id, operation)
				VALUES (pg_current_xact_id(), cid, NEW.id::text, 'create');
			ELSIF TG_OP = 'UPDATE' THEN
				IF OLD.id IS DISTINCT FROM NEW.id THEN
					INSERT INTO public._sync_journal (transaction_id, collection_id, record_id, operation)
					VALUES (pg_current_xact_id(), cid, OLD.id::text, 'delete'),
						(pg_current_xact_id(), cid, NEW.id::text, 'create');
				ELSE
					INSERT INTO public._sync_journal (transaction_id, collection_id, record_id, operation)
					VALUES (pg_current_xact_id(), cid, NEW.id::text, 'update');
				END IF;
			ELSE
				RAISE EXCEPTION 'unsupported sync capture operation';
			END IF;
			RETURN NEW;
		END;
		$capture$;
		REVOKE ALL ON FUNCTION public._sync_capture_row()
			FROM PUBLIC, ruxbase_anon, ruxbase_authenticated, ruxbase_api;
	`).WithContext(ctx).Execute()
	return err
}

// AttachCapture installs transactional row triggers on one explicitly chosen
// permanent, non-partitioned public table with a single-column text id primary
// key. DDL and registration are atomic when the caller commits the supplied
// transaction. Existing records need a separate consistent baseline.
// The trusted owner must not disable triggers or drop/recreate registered
// relations. Application collection changes require explicit detachment.
func AttachCapture(ctx context.Context, tx *dbx.Tx, tableName, collectionID string) error {
	if tx == nil || !captureIdentifier.MatchString(tableName) || collectionID == "" || len(collectionID) > 128 {
		return errors.New("invalid sync capture attachment")
	}

	// Serialize registry lifecycle changes before acquiring source table locks.
	if err := lockRegistry(ctx, tx); err != nil {
		return err
	}

	// PostgreSQL formats the identifier; collectionID is always a bound value.
	var qualified string
	if err := tx.NewQuery("SELECT format('%I.%I', 'public', CAST({:table} AS text))").
		Bind(dbx.Params{"table": tableName}).WithContext(ctx).Row(&qualified); err != nil {
		return err
	}

	// Exclude system objects, views, inheritance and partitioned relations
	// before attaching. Lock against concurrent DDL and recheck afterwards.
	if err := validateCaptureTable(ctx, tx, qualified); err != nil {
		return err
	}
	if _, err := tx.NewQuery("LOCK TABLE " + qualified + " IN SHARE ROW EXCLUSIVE MODE").
		WithContext(ctx).Execute(); err != nil {
		return err
	}
	if err := validateCaptureTable(ctx, tx, qualified); err != nil {
		return err
	}

	if _, err := tx.NewQuery(`
		INSERT INTO public._sync_capture_registry (relation_id, collection_id)
		VALUES (CAST({:table} AS regclass), {:collection})
	`).Bind(dbx.Params{"table": qualified, "collection": collectionID}).WithContext(ctx).Execute(); err != nil {
		return err
	}
	_, err := tx.NewQuery(fmt.Sprintf(`
		CREATE TRIGGER ruxbase_sync_capture AFTER INSERT OR UPDATE OR DELETE ON %s
			FOR EACH ROW EXECUTE FUNCTION public._sync_capture_row();
		CREATE TRIGGER ruxbase_sync_no_truncate BEFORE TRUNCATE ON %s
			FOR EACH STATEMENT EXECUTE FUNCTION public._sync_capture_row();
	`, qualified, qualified)).WithContext(ctx).Execute()
	return err
}

func validateCaptureTable(ctx context.Context, tx *dbx.Tx, qualified string) error {
	var supported bool
	err := tx.NewQuery(`
		SELECT EXISTS (
			SELECT 1 FROM pg_catalog.pg_class c
			JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
			JOIN pg_catalog.pg_index i ON i.indrelid = c.oid
			JOIN pg_catalog.pg_attribute a ON a.attrelid = c.oid AND a.attname = 'id'
			WHERE c.oid = to_regclass({:table}) AND n.nspname = 'public'
				AND c.relkind = 'r' AND c.relpersistence = 'p' AND NOT c.relispartition
				AND i.indisprimary AND i.indnkeyatts = 1 AND i.indkey[0] = a.attnum
				AND NOT a.attisdropped AND a.attnotnull
				AND a.atttypid IN ('text'::regtype, 'varchar'::regtype)
				AND NOT EXISTS (
					SELECT 1 FROM pg_catalog.pg_inherits h
					WHERE h.inhrelid = c.oid OR h.inhparent = c.oid
				)
		)
	`).Bind(dbx.Params{"table": qualified}).WithContext(ctx).Row(&supported)
	if err != nil {
		return err
	}
	if !supported {
		return errors.New("sync capture requires a permanent ordinary public table with a text id primary key")
	}
	return nil
}
