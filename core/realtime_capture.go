package core

import (
	"fmt"

	"ganigeorgiev.com/pocketbase/dbx"
)

// RealtimeModifiedKey marks the captured row of a record that the deleting
// transaction changed before it removed it.
const RealtimeModifiedKey = "@rb_modified"

// InstallRealtimeCapture makes the existing WAL-logged realtime journal part of
// every collection mutation. Failure to capture aborts the source statement.
// It runs only in the system migration transaction, never in a serving worker.
func InstallRealtimeCapture(app App) error {
	_, err := app.DB().NewQuery(`
 ALTER TABLE public._realtime_events ADD COLUMN capture_expires_at timestamptz;
 CREATE INDEX idx_realtime_capture_expiry ON public._realtime_events(capture_expires_at) WHERE id LIKE 'rt.capture.%';
 CREATE SEQUENCE public._realtime_capture_sequence;
 REVOKE ALL ON SEQUENCE public._realtime_capture_sequence FROM PUBLIC, ruxbase_anon, ruxbase_authenticated, ruxbase_api;
 CREATE FUNCTION public._realtime_capture_row() RETURNS trigger
 LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp SET lock_timeout = '15s' AS $capture$
 DECLARE cid text;
 BEGIN
  SELECT id INTO STRICT cid FROM public._collections
   WHERE id = TG_ARGV[0] AND type IN ('base', 'auth');
  IF TG_TABLE_SCHEMA <> 'public' THEN RAISE EXCEPTION 'invalid realtime capture attachment'; END IF;
  IF TG_OP = 'TRUNCATE' THEN
   RAISE EXCEPTION 'TRUNCATE is outside the realtime recovery contract' USING ERRCODE = '0A000';
  END IF;
  IF TG_OP = 'DELETE' OR (TG_OP = 'UPDATE' AND OLD.id IS DISTINCT FROM NEW.id) THEN
   INSERT INTO public._realtime_events(id, source, op, collection_id, record_id, snapshot)
   VALUES ('rt.capture.' || lpad(nextval('public._realtime_capture_sequence')::text, 20, '0'),
    'hooks', 'delete', cid, OLD.id::text, to_jsonb(OLD));
  END IF;
  IF TG_OP <> 'DELETE' THEN
   INSERT INTO public._realtime_events(id, source, op, collection_id, record_id, snapshot)
   VALUES ('rt.capture.' || lpad(nextval('public._realtime_capture_sequence')::text, 20, '0'),
    'hooks', CASE WHEN TG_OP = 'INSERT' OR OLD.id IS DISTINCT FROM NEW.id THEN 'create' ELSE 'update' END,
    cid, NEW.id::text, to_jsonb(NEW));
  END IF;
  RETURN NULL;
 END; $capture$;
 REVOKE ALL ON FUNCTION public._realtime_capture_row() FROM PUBLIC, ruxbase_anon, ruxbase_authenticated, ruxbase_api;
 `).Execute()
	if err != nil {
		return err
	}
	collections, err := app.FindAllCollections(CollectionTypeBase, CollectionTypeAuth)
	if err != nil {
		return err
	}
	for _, collection := range collections {
		if err := syncRealtimeCapture(app, collection); err != nil {
			return err
		}
	}
	return nil
}

// MarkModifiedRealtimeCaptures replaces the capture function, so that the
// deleted rows that their own transaction had changed are marked.
//
// age() is zero or negative for the transaction itself and for its
// subtransactions. It is also negative for a change committed by a younger
// transaction, which only results in an unneeded resynchronization.
func MarkModifiedRealtimeCaptures(app App) error {
	_, err := app.DB().NewQuery(`
 CREATE OR REPLACE FUNCTION public._realtime_capture_row() RETURNS trigger
 LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp SET lock_timeout = '15s' AS $capture$
 DECLARE cid text; old_row jsonb;
 BEGIN
  SELECT id INTO STRICT cid FROM public._collections
   WHERE id = TG_ARGV[0] AND type IN ('base', 'auth');
  IF TG_TABLE_SCHEMA <> 'public' THEN RAISE EXCEPTION 'invalid realtime capture attachment'; END IF;
  IF TG_OP = 'TRUNCATE' THEN
   RAISE EXCEPTION 'TRUNCATE is outside the realtime recovery contract' USING ERRCODE = '0A000';
  END IF;
  IF TG_OP = 'DELETE' OR (TG_OP = 'UPDATE' AND OLD.id IS DISTINCT FROM NEW.id) THEN
   old_row := to_jsonb(OLD);
   IF age(OLD.xmin) <= 0 THEN
    old_row := old_row || '{"@rb_modified": true}'::jsonb;
   END IF;
   INSERT INTO public._realtime_events(id, source, op, collection_id, record_id, snapshot)
   VALUES ('rt.capture.' || lpad(nextval('public._realtime_capture_sequence')::text, 20, '0'),
    'hooks', 'delete', cid, OLD.id::text, old_row);
  END IF;
  IF TG_OP <> 'DELETE' THEN
   INSERT INTO public._realtime_events(id, source, op, collection_id, record_id, snapshot)
   VALUES ('rt.capture.' || lpad(nextval('public._realtime_capture_sequence')::text, 20, '0'),
    'hooks', CASE WHEN TG_OP = 'INSERT' OR OLD.id IS DISTINCT FROM NEW.id THEN 'create' ELSE 'update' END,
    cid, NEW.id::text, to_jsonb(NEW));
  END IF;
  RETURN NULL;
 END; $capture$;
 `).Execute()
	return err
}

// syncRealtimeCapture follows collection DDL in its existing transaction. Early
// bootstrap predates the forward migration and is covered by its final sweep.
func syncRealtimeCapture(app App, collection *Collection) error {
	var installed bool
	if err := app.DB().NewQuery("SELECT to_regprocedure('public._realtime_capture_row()') IS NOT NULL").Row(&installed); err != nil {
		return err
	}
	if !installed {
		return nil
	}
	var ddl string
	err := app.DB().NewQuery(`SELECT format(
 'CREATE OR REPLACE TRIGGER ruxbase_realtime_capture AFTER INSERT OR UPDATE OR DELETE ON %I.%I FOR EACH ROW EXECUTE FUNCTION public._realtime_capture_row(%L)',
 'public', CAST({:table} AS text), CAST({:collection} AS text))`).Bind(dbx.Params{"table": collection.Name, "collection": collection.Id}).Row(&ddl)
	if err != nil {
		return err
	}
	if _, err = app.DB().NewQuery(ddl).Execute(); err != nil {
		return fmt.Errorf("attach realtime capture: %w", err)
	}
	err = app.DB().NewQuery(`SELECT format(
 'CREATE OR REPLACE TRIGGER ruxbase_realtime_no_truncate AFTER TRUNCATE ON %I.%I FOR EACH STATEMENT EXECUTE FUNCTION public._realtime_capture_row(%L)',
 'public', CAST({:table} AS text), CAST({:collection} AS text))`).Bind(dbx.Params{"table": collection.Name, "collection": collection.Id}).Row(&ddl)
	if err != nil {
		return err
	}
	_, err = app.DB().NewQuery(ddl).Execute()
	return err
}
