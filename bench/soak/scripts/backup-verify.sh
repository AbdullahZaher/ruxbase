#!/usr/bin/env bash
# Executes Journey H / Hour 120 online backup under active writes, restores into
# an isolated PostgreSQL target cluster, idempotently provisions cluster-global RLS roles,
# restores ownership and least-privilege grants, validates roles/ownership/grants/policies/
# actual tenant isolation/data checksums, distinguishes DB vs storage-object payload scope,
# and always appends structured JSON evidence to <evidence>/<campaignId>/backups.jsonl.
set -euo pipefail

CALLER_CAMPAIGN_ID="${SOAK_CAMPAIGN_ID:-}"
SOAK_ROOT="${SOAK_ROOT:-/srv/ruxbase-soak}"
ENV_FILE="${ENV_FILE:-$SOAK_ROOT/.env.staging}"
if [[ -f "$ENV_FILE" ]]; then
  set -a
  # shellcheck disable=SC1090
  source "$ENV_FILE"
  set +a
fi

PRIMARY_PG_CONTAINER="${PRIMARY_PG_CONTAINER:-ruxbase-soak-postgres}"
RESTORE_PG_CONTAINER="${RESTORE_PG_CONTAINER:-ruxbase-soak-restore-pg}"
PRIMARY_DB="${PRIMARY_DB:-ruxbase_staging}"
PRIMARY_APP_ROLE="${PRIMARY_APP_ROLE:-ruxbase_app}"
RESTORE_APP_ROLE="${RESTORE_APP_ROLE:-ruxbase_app}"

# Caller-provided SOAK_CAMPAIGN_ID takes precedence over .env.staging so runs never collide.
CAMPAIGN_ID="${CALLER_CAMPAIGN_ID:-${SOAK_CAMPAIGN_ID:-}}"
if [[ -z "$CAMPAIGN_ID" || "$CAMPAIGN_ID" == "pilot-pending" || "$CAMPAIGN_ID" == "UNBOUND" || "$CAMPAIGN_ID" == "staging" ]]; then
  echo "ERROR: Valid SOAK_CAMPAIGN_ID is required (got '${CAMPAIGN_ID}')." >&2
  exit 2
fi

if [[ -z "${RUXBASE_APP_PASSWORD:-}" ]]; then
  echo "ERROR: RUXBASE_APP_PASSWORD is required for least-privilege online pg_dump." >&2
  exit 2
fi

EVIDENCE_DIR="${SOAK_EVIDENCE_HOST_DIR:-$SOAK_ROOT/evidence}/$CAMPAIGN_ID"
BACKUP_DIR="$EVIDENCE_DIR/backups"
mkdir -p "$BACKUP_DIR"

TS="$(date -u +%Y%m%dT%H%M%SZ)"
START_EPOCH="$(date -u +%s)"
DUMP_FILE="$BACKUP_DIR/ruxbase_staging_${TS}.dump"
RESTORE_DB="restore_verify_${TS,,}"

DUMP_SHA256=""
DUMP_BYTES=0
RESTORE_RC=1
MIG_COUNT=0
PRIMARY_MIG_COUNT=0
ITEM_COUNT=0
NULL_TENANTS=0
MISSING_CHECKSUMS=0
CORRUPT_CHECKSUMS=0
STORAGE_META_COUNT=0
STORAGE_META_ERRORS=0
RLS_ENABLED="f"
ROLES_VERIFIED="false"
OWNERSHIP_VERIFIED="false"
GRANTS_VERIFIED="false"
POLICIES_VERIFIED="false"
TENANT_ISOLATION_VERIFIED="false"
DATA_INTEGRITY_VERIFIED="false"
STORAGE_META_VERIFIED="false"
DATABASE_RESTORED="false"
PASSED="false"
ERR_DETAIL=""

cleanup_restore_db() {
  docker exec "$RESTORE_PG_CONTAINER" psql -U postgres -c "DROP DATABASE IF EXISTS \"$RESTORE_DB\";" >/dev/null 2>&1 || true
}
trap cleanup_restore_db EXIT

record_failure() {
  if [[ -z "$ERR_DETAIL" ]]; then
    ERR_DETAIL="$1"
  else
    ERR_DETAIL="$ERR_DETAIL; $1"
  fi
}

echo "[backup-verify] Campaign=$CAMPAIGN_ID Starting online PostgreSQL backup under active writes: $DUMP_FILE"
PRIMARY_MIG_COUNT="$(docker exec "$PRIMARY_PG_CONTAINER" psql -U postgres -d "$PRIMARY_DB" -Atc "SELECT count(*) FROM _migrations;" || echo 0)"

if docker exec -e PGPASSWORD="$RUXBASE_APP_PASSWORD" "$PRIMARY_PG_CONTAINER" \
  pg_dump -h 127.0.0.1 -U "$PRIMARY_APP_ROLE" -d "$PRIMARY_DB" -Fc --no-owner --no-acl \
  > "$DUMP_FILE"; then
  DUMP_SHA256="$(sha256sum "$DUMP_FILE" | awk '{print $1}')"
  DUMP_BYTES="$(stat -c%s "$DUMP_FILE")"

  echo "[backup-verify] Provisioning idempotent cluster-global RLS roles on $RESTORE_PG_CONTAINER and preparing $RESTORE_DB..."
  if docker exec -i "$RESTORE_PG_CONTAINER" psql -U postgres -v ON_ERROR_STOP=1 -v restore_app_role="$RESTORE_APP_ROLE" <<'SQL' \
    && docker exec "$RESTORE_PG_CONTAINER" psql -U postgres -v ON_ERROR_STOP=1 -c "DROP DATABASE IF EXISTS \"$RESTORE_DB\";" \
    && docker exec "$RESTORE_PG_CONTAINER" psql -U postgres -v ON_ERROR_STOP=1 -c "CREATE DATABASE \"$RESTORE_DB\" OWNER \"$RESTORE_APP_ROLE\";" \
    && docker exec "$RESTORE_PG_CONTAINER" psql -U postgres -v ON_ERROR_STOP=1 -c "REVOKE CONNECT ON DATABASE \"$RESTORE_DB\" FROM PUBLIC;" -c "GRANT CONNECT ON DATABASE \"$RESTORE_DB\" TO \"$RESTORE_APP_ROLE\";" \
    && docker exec "$RESTORE_PG_CONTAINER" psql -U postgres -d "$RESTORE_DB" -v ON_ERROR_STOP=1 -c "CREATE EXTENSION IF NOT EXISTS vector;" -c "CREATE EXTENSION IF NOT EXISTS pgcrypto;" -c "CREATE EXTENSION IF NOT EXISTS pg_stat_statements;"; then
SELECT set_config('ruxbase.restore_app_role', :'restore_app_role', false);
DO $rls_roles$
DECLARE
  r text;
  app_role text := current_setting('ruxbase.restore_app_role');
BEGIN
  FOREACH r IN ARRAY ARRAY['ruxbase_anon', 'ruxbase_authenticated', 'ruxbase_api'] LOOP
    IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = r) THEN
      EXECUTE format('CREATE ROLE %I NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS NOINHERIT', r);
    ELSE
      EXECUTE format('ALTER ROLE %I NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS NOINHERIT', r);
    END IF;
  END LOOP;

  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = app_role) THEN
    EXECUTE format('CREATE ROLE %I LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS', app_role);
  ELSE
    EXECUTE format('ALTER ROLE %I NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS', app_role);
  END IF;

  FOREACH r IN ARRAY ARRAY['ruxbase_anon', 'ruxbase_authenticated', 'ruxbase_api'] LOOP
    IF pg_has_role(app_role, r, 'MEMBER') THEN
      EXECUTE format('REVOKE %I FROM %I', r, app_role);
    END IF;
    EXECUTE format('GRANT %I TO %I WITH INHERIT FALSE, SET TRUE', r, app_role);
  END LOOP;
END
$rls_roles$;
SQL

    set +e
    docker exec -i "$RESTORE_PG_CONTAINER" pg_restore -U postgres -d "$RESTORE_DB" --no-owner --no-acl --exit-on-error < "$DUMP_FILE"
    RESTORE_RC=$?
    set -e

    if [[ "$RESTORE_RC" -eq 0 ]]; then
      echo "[backup-verify] Restoring non-superuser ownership and least-privilege RLS grants on $RESTORE_DB..."
      if ! docker exec -i "$RESTORE_PG_CONTAINER" psql -U postgres -d "$RESTORE_DB" -v ON_ERROR_STOP=1 -v restore_app_role="$RESTORE_APP_ROLE" <<'SQL'; then
SELECT set_config('ruxbase.restore_app_role', :'restore_app_role', false);
DO $post_restore$
DECLARE
  app_role text := current_setting('ruxbase.restore_app_role');
  rec record;
BEGIN
  -- Transfer schema ownership for Ruxbase schemas (leave public or transfer objects safely)
  IF EXISTS (SELECT 1 FROM pg_namespace WHERE nspname = '_aux') THEN
    EXECUTE format('ALTER SCHEMA _aux OWNER TO %I', app_role);
  END IF;
  IF EXISTS (SELECT 1 FROM pg_namespace WHERE nspname = 'ruxbase_rls') THEN
    EXECUTE format('ALTER SCHEMA ruxbase_rls OWNER TO %I', app_role);
  END IF;

  -- Transfer all non-extension tables/views/matviews/sequences to non-superuser app role
  FOR rec IN
    SELECT n.nspname AS schema_name, c.relname AS rel_name, c.relkind
    FROM pg_class c
    JOIN pg_namespace n ON n.oid = c.relnamespace
    LEFT JOIN pg_depend d ON d.objid = c.oid AND d.classid = 'pg_class'::regclass AND d.deptype = 'e'
    WHERE n.nspname IN ('public', '_aux', 'ruxbase_rls')
      AND c.relkind IN ('r', 'p', 'v', 'm', 'S', 'f')
      AND d.objid IS NULL
  LOOP
    IF rec.relkind = 'S' THEN
      EXECUTE format('ALTER SEQUENCE %I.%I OWNER TO %I', rec.schema_name, rec.rel_name, app_role);
    ELSIF rec.relkind = 'v' THEN
      EXECUTE format('ALTER VIEW %I.%I OWNER TO %I', rec.schema_name, rec.rel_name, app_role);
    ELSIF rec.relkind = 'm' THEN
      EXECUTE format('ALTER MATERIALIZED VIEW %I.%I OWNER TO %I', rec.schema_name, rec.rel_name, app_role);
    ELSE
      EXECUTE format('ALTER TABLE %I.%I OWNER TO %I', rec.schema_name, rec.rel_name, app_role);
    END IF;
  END LOOP;

  -- Transfer all non-extension functions/procedures (including SECURITY DEFINER ruxbase_rls functions!)
  FOR rec IN
    SELECT n.nspname AS schema_name, p.proname AS func_name, pg_get_function_identity_arguments(p.oid) AS args, p.prokind
    FROM pg_proc p
    JOIN pg_namespace n ON n.oid = p.pronamespace
    LEFT JOIN pg_depend d ON d.objid = p.oid AND d.classid = 'pg_proc'::regclass AND d.deptype = 'e'
    WHERE n.nspname IN ('public', '_aux', 'ruxbase_rls')
      AND d.objid IS NULL
  LOOP
    IF rec.prokind = 'p' THEN
      EXECUTE format('ALTER PROCEDURE %I.%I(%s) OWNER TO %I', rec.schema_name, rec.func_name, rec.args, app_role);
    ELSE
      EXECUTE format('ALTER FUNCTION %I.%I(%s) OWNER TO %I', rec.schema_name, rec.func_name, rec.args, app_role);
    END IF;
  END LOOP;

  -- Re-establish least-privilege privileges matching Ruxbase InstallRLS/syncRLSPolicies
  REVOKE ALL ON SCHEMA ruxbase_rls FROM PUBLIC;
  GRANT USAGE ON SCHEMA ruxbase_rls, public TO ruxbase_anon, ruxbase_authenticated, ruxbase_api;
  REVOKE ALL ON ALL FUNCTIONS IN SCHEMA ruxbase_rls FROM PUBLIC;
  GRANT EXECUTE ON ALL FUNCTIONS IN SCHEMA ruxbase_rls TO ruxbase_anon, ruxbase_authenticated, ruxbase_api;
  -- The policy functions call the snapshot check as their owner.
  IF to_regprocedure('ruxbase_rls.auth_checked(jsonb)') IS NOT NULL THEN
    REVOKE ALL ON FUNCTION ruxbase_rls.auth_checked(jsonb) FROM ruxbase_anon, ruxbase_authenticated, ruxbase_api;
  END IF;

  REVOKE ALL ON ALL TABLES IN SCHEMA public FROM PUBLIC, ruxbase_anon, ruxbase_authenticated, ruxbase_api;
  EXECUTE format('GRANT ALL ON ALL TABLES IN SCHEMA public TO %I', app_role);
  EXECUTE format('GRANT ALL ON ALL SEQUENCES IN SCHEMA public TO %I', app_role);

  FOR rec IN
    SELECT c.relname AS rel_name
    FROM pg_class c
    JOIN pg_namespace n ON n.oid = c.relnamespace
    WHERE n.nspname = 'public'
      AND c.relkind IN ('r', 'p')
      AND c.relrowsecurity = true
  LOOP
    EXECUTE format('GRANT SELECT ON TABLE public.%I TO ruxbase_api', rec.rel_name);
  END LOOP;
END
$post_restore$;
SQL
        record_failure "post-restore ownership/grant repair failed"
      fi

      # 1. Validate cluster & app role attributes (stdin required so psql expands :'restore_app_role')
      ROLE_OK="$(docker exec -i "$RESTORE_PG_CONTAINER" psql -U postgres -d "$RESTORE_DB" -v ON_ERROR_STOP=1 -v restore_app_role="$RESTORE_APP_ROLE" -At <<'SQL' || echo f
SELECT (
  SELECT count(*) = 3 FROM pg_roles r
  WHERE r.rolname IN ('ruxbase_anon', 'ruxbase_authenticated', 'ruxbase_api')
    AND NOT (r.rolcanlogin OR r.rolsuper OR r.rolcreaterole OR r.rolcreatedb OR r.rolreplication OR r.rolbypassrls OR r.rolinherit)
    AND pg_has_role(:'restore_app_role', r.oid, 'SET')
    AND NOT pg_has_role(:'restore_app_role', r.oid, 'USAGE')
) AND EXISTS (
  SELECT 1 FROM pg_roles a
  WHERE a.rolname = :'restore_app_role'
    AND NOT a.rolsuper
    AND NOT a.rolbypassrls
);
SQL
)"
      if [[ "$ROLE_OK" == "t" ]]; then
        ROLES_VERIFIED="true"
      else
        record_failure "role attribute/membership validation failed"
      fi

      # 2. Validate restored non-superuser ownership (zero superuser-owned tables or SECURITY DEFINER functions)
      OWN_OK="$(docker exec -i "$RESTORE_PG_CONTAINER" psql -U postgres -d "$RESTORE_DB" -v ON_ERROR_STOP=1 -v restore_app_role="$RESTORE_APP_ROLE" -At <<'SQL' || echo f
SELECT (
  SELECT count(*) = 0
  FROM pg_class c
  JOIN pg_namespace n ON n.oid = c.relnamespace
  JOIN pg_roles r ON r.oid = c.relowner
  LEFT JOIN pg_depend d ON d.objid = c.oid AND d.classid = 'pg_class'::regclass AND d.deptype = 'e'
  WHERE n.nspname IN ('public', '_aux', 'ruxbase_rls')
    AND c.relkind IN ('r', 'p', 'v', 'm', 'S', 'f')
    AND d.objid IS NULL
    AND (r.rolsuper OR r.rolname <> :'restore_app_role')
) AND (
  SELECT count(*) = 0
  FROM pg_proc p
  JOIN pg_namespace n ON n.oid = p.pronamespace
  JOIN pg_roles r ON r.oid = p.proowner
  LEFT JOIN pg_depend d ON d.objid = p.oid AND d.classid = 'pg_proc'::regclass AND d.deptype = 'e'
  WHERE n.nspname IN ('public', '_aux', 'ruxbase_rls')
    AND d.objid IS NULL
    AND (r.rolsuper OR r.rolname <> :'restore_app_role')
);
SQL
)"
      if [[ "$OWN_OK" == "t" ]]; then
        OWNERSHIP_VERIFIED="true"
      else
        record_failure "ownership validation failed (expected $RESTORE_APP_ROLE owner on all restored objects)"
      fi

      # 3. Validate restored grants
      GRANT_OK="$(docker exec "$RESTORE_PG_CONTAINER" psql -U postgres -d "$RESTORE_DB" -Atc "
        SELECT (
          NOT has_schema_privilege('public', 'ruxbase_rls', 'USAGE')
          AND has_schema_privilege('ruxbase_api', 'ruxbase_rls', 'USAGE')
          AND has_schema_privilege('ruxbase_api', 'public', 'USAGE')
          AND has_function_privilege('ruxbase_api', 'ruxbase_rls.auth()', 'EXECUTE')
          AND has_function_privilege('ruxbase_api', 'ruxbase_rls.set_claims(text, boolean)', 'EXECUTE')
          AND NOT has_function_privilege('public', 'ruxbase_rls.auth()', 'EXECUTE')
          AND has_table_privilege('ruxbase_api', 'public.soak_items', 'SELECT')
          AND has_table_privilege('ruxbase_api', 'public.soak_vectors', 'SELECT')
          AND has_table_privilege('ruxbase_api', 'public.users', 'SELECT')
          AND NOT has_table_privilege('public', 'public.soak_items', 'SELECT')
          AND NOT has_table_privilege('ruxbase_anon', 'public._migrations', 'SELECT')
          AND NOT has_table_privilege('ruxbase_authenticated', 'public._storage_objects', 'SELECT')
        );
      " || echo f)"
      if [[ "$GRANT_OK" == "t" ]]; then
        GRANTS_VERIFIED="true"
      else
        record_failure "least-privilege grants validation failed"
      fi

      # 4. Validate restored RLS enablement & policies across soak_items, soak_vectors, users
      POL_OK="$(docker exec "$RESTORE_PG_CONTAINER" psql -U postgres -d "$RESTORE_DB" -Atc "
        SELECT (
          SELECT count(*) = 3 FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
          WHERE n.nspname = 'public' AND c.relname IN ('soak_items', 'soak_vectors', 'users') AND c.relrowsecurity = true
        ) AND (
          SELECT count(*) = 15 FROM pg_policies
          WHERE schemaname = 'public'
            AND tablename IN ('soak_items', 'soak_vectors', 'users')
            AND policyname IN ('ruxbase_create', 'ruxbase_delete', 'ruxbase_list', 'ruxbase_update', 'ruxbase_view')
        );
      " || echo f)"
      RLS_ENABLED="$(docker exec "$RESTORE_PG_CONTAINER" psql -U postgres -d "$RESTORE_DB" -Atc "SELECT relrowsecurity FROM pg_class WHERE relname = 'soak_items';" || echo f)"
      if [[ "$POL_OK" == "t" && "$RLS_ENABLED" == "t" ]]; then
        POLICIES_VERIFIED="true"
      else
        record_failure "restored RLS policy count/enablement validation failed"
      fi

      # 5. Validate ACTUAL tenant isolation on the restored DB using non-superuser app role -> SET LOCAL ROLE ruxbase_api
      ISO_OUT="$(docker exec -i "$RESTORE_PG_CONTAINER" psql -U postgres -d "$RESTORE_DB" -v ON_ERROR_STOP=1 -v restore_app_role="$RESTORE_APP_ROLE" -At <<'SQL' 2>&1 || true
SELECT set_config('ruxbase.restore_app_role', :'restore_app_role', false);
DO $iso$
DECLARE
  app_role text := current_setting('ruxbase.restore_app_role');
  auth_col_id text;
  auth_secret text;
  t_a text;
  u_a text;
  tk_a text;
  t_b text;
  u_b text;
  tk_b text;
  tok_a text;
  tok_b text;
  header_b64 text := ruxbase_rls.base64url_encode(convert_to('{"alg":"HS256","typ":"JWT"}', 'UTF8'));
  pay_a text;
  pay_b text;
  cnt bigint;
  foreign_cnt bigint;
  err_code text;
BEGIN
  SELECT id, options -> 'authToken' ->> 'secret'
    INTO auth_col_id, auth_secret
    FROM public._collections WHERE name = 'users' AND type = 'auth';
  IF auth_col_id IS NULL OR coalesce(auth_secret, '') = '' THEN
    RAISE EXCEPTION 'missing users authToken secret in restored DB';
  END IF;

  SELECT u.tenant_id, u.id, u."tokenKey" INTO t_a, u_a, tk_a
    FROM public.users u
    WHERE coalesce(u.tenant_id, '') <> ''
      AND EXISTS (SELECT 1 FROM public.soak_items s WHERE s.tenant_id = u.tenant_id)
    ORDER BY u.tenant_id, u.id LIMIT 1;

  SELECT u.tenant_id, u.id, u."tokenKey" INTO t_b, u_b, tk_b
    FROM public.users u
    WHERE coalesce(u.tenant_id, '') <> ''
      AND u.tenant_id <> t_a
      AND EXISTS (SELECT 1 FROM public.soak_items s WHERE s.tenant_id = u.tenant_id)
    ORDER BY u.tenant_id, u.id LIMIT 1;

  IF t_a IS NULL OR t_b IS NULL THEN
    RAISE EXCEPTION 'need at least 2 populated distinct tenants in restored DB for isolation verification';
  END IF;

  pay_a := ruxbase_rls.base64url_encode(convert_to(
    jsonb_build_object('id', u_a, 'collectionId', auth_col_id, 'type', 'rls', 'exp', extract(epoch FROM clock_timestamp())::bigint + 300)::text,
    'UTF8'));
  tok_a := header_b64 || '.' || pay_a || '.' || ruxbase_rls.base64url_encode(
    hmac(convert_to(header_b64 || '.' || pay_a, 'UTF8'), convert_to(tk_a || auth_secret, 'UTF8'), 'sha256'));

  pay_b := ruxbase_rls.base64url_encode(convert_to(
    jsonb_build_object('id', u_b, 'collectionId', auth_col_id, 'type', 'rls', 'exp', extract(epoch FROM clock_timestamp())::bigint + 300)::text,
    'UTF8'));
  tok_b := header_b64 || '.' || pay_b || '.' || ruxbase_rls.base64url_encode(
    hmac(convert_to(header_b64 || '.' || pay_b, 'UTF8'), convert_to(tk_b || auth_secret, 'UTF8'), 'sha256'));

  -- Switch down to non-superuser runtime role, then ruxbase_api strict-RLS role
  EXECUTE format('SET LOCAL ROLE %I', app_role);
  SET LOCAL ROLE ruxbase_api;

  -- Empty token must expose 0 rows
  PERFORM set_config('ruxbase.rule', 'view', true);
  PERFORM set_config('ruxbase.token', '', true);
  SELECT count(*) INTO cnt FROM public.soak_items;
  IF cnt <> 0 THEN
    RAISE EXCEPTION 'RLS LEAK with empty token: saw % rows', cnt;
  END IF;

  -- Invalid token must fail with 28000
  BEGIN
    PERFORM ruxbase_rls.set_claims('bad.invalid.sig', true);
    RAISE EXCEPTION 'invalid token unexpectedly succeeded';
  EXCEPTION WHEN sqlstate '28000' THEN
    err_code := SQLSTATE;
  END;

  -- Tenant A view & list rules must isolate strictly to t_a
  PERFORM ruxbase_rls.set_claims(tok_a, true);
  PERFORM set_config('ruxbase.rule', 'view', true);
  SELECT count(*), count(*) FILTER (WHERE tenant_id <> t_a) INTO cnt, foreign_cnt FROM public.soak_items;
  IF cnt < 1 OR foreign_cnt <> 0 THEN
    RAISE EXCEPTION 'Tenant A view isolation breach: own=% foreign=%', cnt, foreign_cnt;
  END IF;
  PERFORM set_config('ruxbase.rule', 'list', true);
  SELECT count(*), count(*) FILTER (WHERE tenant_id <> t_a) INTO cnt, foreign_cnt FROM public.soak_items;
  IF cnt < 1 OR foreign_cnt <> 0 THEN
    RAISE EXCEPTION 'Tenant A list isolation breach: own=% foreign=%', cnt, foreign_cnt;
  END IF;

  -- Tenant B view & list rules must isolate strictly to t_b
  PERFORM ruxbase_rls.set_claims(tok_b, true);
  PERFORM set_config('ruxbase.rule', 'view', true);
  SELECT count(*), count(*) FILTER (WHERE tenant_id <> t_b) INTO cnt, foreign_cnt FROM public.soak_items;
  IF cnt < 1 OR foreign_cnt <> 0 THEN
    RAISE EXCEPTION 'Tenant B view isolation breach: own=% foreign=%', cnt, foreign_cnt;
  END IF;
  PERFORM set_config('ruxbase.rule', 'list', true);
  SELECT count(*), count(*) FILTER (WHERE tenant_id <> t_b) INTO cnt, foreign_cnt FROM public.soak_items;
  IF cnt < 1 OR foreign_cnt <> 0 THEN
    RAISE EXCEPTION 'Tenant B list isolation breach: own=% foreign=%', cnt, foreign_cnt;
  END IF;
END
$iso$;
SELECT 'ISO_PASS';
SQL
)"
      if [[ "$ISO_OUT" == *"ISO_PASS"* ]]; then
        TENANT_ISOLATION_VERIFIED="true"
      else
        record_failure "tenant isolation test failed on restored DB: $(printf '%s' "$ISO_OUT" | tr '\n' ' ' | sed 's/  */ /g')"
      fi

      # 6. Validate restored data integrity & storage metadata vs payload boundary
      MIG_COUNT="$(docker exec "$RESTORE_PG_CONTAINER" psql -U postgres -d "$RESTORE_DB" -Atc "SELECT count(*) FROM _migrations;" || echo 0)"
      ITEM_COUNT="$(docker exec "$RESTORE_PG_CONTAINER" psql -U postgres -d "$RESTORE_DB" -Atc "SELECT count(*) FROM soak_items;" || echo 0)"
      NULL_TENANTS="$(docker exec "$RESTORE_PG_CONTAINER" psql -U postgres -d "$RESTORE_DB" -Atc "SELECT count(*) FROM soak_items WHERE tenant_id IS NULL OR tenant_id = '';" || echo 999)"
      MISSING_CHECKSUMS="$(docker exec "$RESTORE_PG_CONTAINER" psql -U postgres -d "$RESTORE_DB" -Atc "SELECT count(*) FROM soak_items WHERE checksum IS NULL OR checksum = '';" || echo 999)"
      CORRUPT_CHECKSUMS="$(docker exec "$RESTORE_PG_CONTAINER" psql -U postgres -d "$RESTORE_DB" -Atc "
        SELECT count(*) FROM soak_items
        WHERE op_id <> ''
          AND checksum <> encode(digest(op_id || '|' || title, 'sha256'), 'hex')
          AND checksum <> encode(digest(id || '|' || title, 'sha256'), 'hex')
          AND NOT (op_id LIKE 'seed-%' AND checksum = encode(digest(title, 'sha256'), 'hex'));
      " || echo 999)"
      STORAGE_META_COUNT="$(docker exec "$RESTORE_PG_CONTAINER" psql -U postgres -d "$RESTORE_DB" -Atc "SELECT count(*) FROM _storage_objects;" || echo 0)"
      STORAGE_META_ERRORS="$(docker exec "$RESTORE_PG_CONTAINER" psql -U postgres -d "$RESTORE_DB" -Atc "
        SELECT count(*) FROM _storage_objects
        WHERE coalesce(bucket_id, '') = '' OR coalesce(name, '') = '' OR size < 0;
      " || echo 999)"

      if [[ "$MIG_COUNT" -gt 0 && "$MIG_COUNT" -ge "$PRIMARY_MIG_COUNT" && "$ITEM_COUNT" -gt 0 && "$NULL_TENANTS" -eq 0 && "$MISSING_CHECKSUMS" -eq 0 && "$CORRUPT_CHECKSUMS" -eq 0 ]]; then
        DATA_INTEGRITY_VERIFIED="true"
        DATABASE_RESTORED="true"
      else
        record_failure "restored data integrity check failed (mig=$MIG_COUNT/$PRIMARY_MIG_COUNT items=$ITEM_COUNT nullTenants=$NULL_TENANTS missingChecksums=$MISSING_CHECKSUMS corruptChecksums=$CORRUPT_CHECKSUMS)"
      fi

      if [[ "$STORAGE_META_ERRORS" -eq 0 ]]; then
        STORAGE_META_VERIFIED="true"
      else
        record_failure "_storage_objects metadata integrity failed ($STORAGE_META_ERRORS invalid metadata rows)"
      fi

      if [[ "$ROLES_VERIFIED" == "true" && "$OWNERSHIP_VERIFIED" == "true" && "$GRANTS_VERIFIED" == "true" && "$POLICIES_VERIFIED" == "true" && "$TENANT_ISOLATION_VERIFIED" == "true" && "$DATA_INTEGRITY_VERIFIED" == "true" && "$STORAGE_META_VERIFIED" == "true" ]]; then
        PASSED="true"
      fi
    else
      record_failure "pg_restore exited with code $RESTORE_RC"
    fi
  else
    record_failure "failed provisioning RLS roles or preparing isolated restore database $RESTORE_DB"
  fi
else
  record_failure "pg_dump failed"
fi

END_EPOCH="$(date -u +%s)"
RTO_SEC=$((END_EPOCH - START_EPOCH))

# Retain last 7 dumps to bound disk usage
ls -1t "$BACKUP_DIR"/ruxbase_staging_*.dump 2>/dev/null | tail -n +8 | xargs -r rm -f

RECORD="$(jq -nc \
  --arg ts "$(date -u +%Y-%m-%dT%H:%M:%SZ)" \
  --arg cid "$CAMPAIGN_ID" \
  --arg dump "$(basename "$DUMP_FILE")" \
  --arg sha "$DUMP_SHA256" \
  --arg scope "DATABASE_AND_STORAGE_METADATA_ONLY_EXCLUDES_OBJECT_PAYLOADS" \
  --arg err "$ERR_DETAIL" \
  --argjson bytes "$DUMP_BYTES" \
  --argjson restoreRc "$RESTORE_RC" \
  --argjson migrations "$MIG_COUNT" \
  --argjson primaryMigrations "$PRIMARY_MIG_COUNT" \
  --argjson items "$ITEM_COUNT" \
  --argjson nullTenants "$NULL_TENANTS" \
  --argjson missingChecksums "$MISSING_CHECKSUMS" \
  --argjson corruptChecksums "$CORRUPT_CHECKSUMS" \
  --argjson storageMetadataRows "$STORAGE_META_COUNT" \
  --argjson storageMetadataErrors "$STORAGE_META_ERRORS" \
  --argjson rlsEnabled "$( [[ "$RLS_ENABLED" == "t" ]] && echo true || echo false )" \
  --argjson databaseRestored "$DATABASE_RESTORED" \
  --argjson storagePayloadsRestored false \
  --argjson rolesVerified "$ROLES_VERIFIED" \
  --argjson ownershipVerified "$OWNERSHIP_VERIFIED" \
  --argjson grantsVerified "$GRANTS_VERIFIED" \
  --argjson policiesVerified "$POLICIES_VERIFIED" \
  --argjson tenantIsolationVerified "$TENANT_ISOLATION_VERIFIED" \
  --argjson dataIntegrityVerified "$DATA_INTEGRITY_VERIFIED" \
  --argjson storageMetadataVerified "$STORAGE_META_VERIFIED" \
  --argjson rtoSec "$RTO_SEC" \
  --argjson passed "$PASSED" \
  '{timestampUtc:$ts, campaignId:$cid, dumpFile:$dump, sha256:$sha, sizeBytes:$bytes, restoreExitCode:$restoreRc, recoveryScope:$scope, databaseRestored:$databaseRestored, storagePayloadsRestored:$storagePayloadsRestored, migrationsCount:$migrations, primaryMigrationsCount:$primaryMigrations, restoredItemsCount:$items, nullTenantRows:$nullTenants, missingChecksums:$missingChecksums, corruptChecksums:$corruptChecksums, restoredStorageMetadataRows:$storageMetadataRows, storageMetadataErrors:$storageMetadataErrors, rlsEnabled:$rlsEnabled, rolesVerified:$rolesVerified, ownershipVerified:$ownershipVerified, grantsVerified:$grantsVerified, policiesVerified:$policiesVerified, tenantIsolationVerified:$tenantIsolationVerified, dataIntegrityVerified:$dataIntegrityVerified, storageMetadataVerified:$storageMetadataVerified, rtoSeconds:$rtoSec, passed:$passed, error:$err}')"

echo "$RECORD" >> "$EVIDENCE_DIR/backups.jsonl"
echo "[backup-verify] Result: $RECORD"

if [[ "$PASSED" != "true" ]]; then
  exit 1
fi
