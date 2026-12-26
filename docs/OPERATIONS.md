# Operations

## Health checks

| Request                 | Use                                                               | Response                                                                                                             |
| ----------------------- | ----------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------- |
| `GET /api/health`       | liveness (the process serves requests)                            | always `200`, the same as PocketBase                                                                                 |
| `GET /api/health?ready` | readiness (eg. the load balancer or a Kubernetes readiness probe) | `200`, or `503` if the database doesn't answer in 3 seconds or the cluster LISTEN connection of the instance is down |

```json
{
  "message": "API is not ready.",
  "code": 503,
  "data": { "ready": { "database": true, "cluster": false } }
}
```

An instance without its LISTEN connection doesn't receive the collections and
settings changes of the other instances (it reloads them when it reconnects), so
it is better to stop sending it traffic.

For the superusers the health data also has:

- `realtime`: the realtime source and the replication slot metrics (see
  [REALTIME.md](REALTIME.md#monitoring));
- `cluster`: the instance id, whether the LISTEN connection is connected,
  whether the instance is the replication leader and the counters of the dropped
  cluster messages (a dispatch queue was full), of the invalid ones (wrong
  signature) and of the realtime events that couldn't be broadcasted;
- `dbPool`: the main pool connections (max, open, in use, idle) and how many
  times and how long (milliseconds) the requests waited for a free connection.

The counters are per instance and they are reset on restart.

## Database connections

Each instance opens:

| Connections                                                                       | Default  | Setting                                                       |
| --------------------------------------------------------------------------------- | -------- | ------------------------------------------------------------- |
| Main pool                                                                         | up to 20 | `RUXBASE_DB_MAX_CONNS` (or `ruxbase.Config.DataMaxOpenConns`) |
| Delete access checks (opened on demand while clients are subscribed)              | up to 4  |                                                               |
| Logs pool                                                                         | up to 5  | `core.BaseAppConfig.AuxMaxOpenConns`                          |
| Cluster LISTEN                                                                    | 1        |                                                               |
| Realtime replication (only the leader with `RUXBASE_REALTIME_SOURCE=replication`) | 2        |                                                               |

The total for all instances must fit in the server `max_connections` (100 by
default, shared with the other clients and minus the reserved ones). For example
3 instances use up to 3 × (20 + 4 + 5 + 1) + 2 = 92 connections.

The idle connections are closed after 3 minutes and each connection is closed
after 30 minutes (`RUXBASE_DB_CONN_MAX_LIFETIME`, a Go duration like `1h`, `0`
disables it), so that the connections are rebalanced after a failover and the
server processes don't grow forever.

A larger pool doesn't make the queries faster once the server CPUs are busy. If
`dbPool.waitCount` keeps growing and the server has spare CPU, increase
`RUXBASE_DB_MAX_CONNS`.

## Connection poolers

Connect the app instances **directly** to Postgres or through a pooler in
**session mode** (eg. PgBouncer `pool_mode = session`). The transaction mode is
not supported for the app connections because they use session features:

- the cluster `LISTEN` connection;
- the session advisory locks (eg. the migrations, the backups and the
  replication leader);
- the `search_path` startup parameter of the logs pool;
- the prepared statements of the driver.

The realtime replication connection uses the replication protocol, which the
poolers don't support: with `RUXBASE_REALTIME_SOURCE=replication` the
`DATABASE_URL` must point to the Postgres server (otherwise the leader can't
start the replication: it logs the error and retries, and the realtime events
are not sent).

The pools of ruxbase are small, so a pooler in front of the app is usually not
needed. The [direct SQL clients](RLS.md) can use a pooler in transaction mode if
they set the RLS token for each transaction
(`ruxbase_rls.set_claims($1, true)`).

## Collection changes and table locks

Creating, updating or deleting a collection changes its table and the RLS
policies. These statements need an exclusive lock of the table, and while they
wait for it all other queries of the table wait too. So they wait at most 5
seconds (unless the app role has its own `lock_timeout`) and the collection
change fails with the error "the collection table is locked by another
transaction" (eg. a long running direct SQL query or an idle open transaction).
Retry it after the other transaction ends.

Limit the transactions of the direct SQL clients (see
[Untrusted database roles](CLUSTER.md#untrusted-database-roles)).

## Upgrading a large realtime journal

The upgrade adds two indexes on `_realtime_events`. All pending migrations run
in one transaction and build their indexes with a plain `CREATE INDEX`, which
blocks writes to the journal (and so writes of realtime captured collections)
until that transaction commits. On a large journal, build **both** indexes
before upgrading, as the table owner, one statement at a time and outside a
transaction:

```sql
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx__realtime_events_hooks_lookup
  ON _realtime_events (collection_id, record_id, op, commit_xid DESC, created DESC, (id COLLATE "C") DESC)
  WHERE source = 'hooks';

CREATE INDEX CONCURRENTLY IF NOT EXISTS idx__realtime_events_capture_pending
  ON _realtime_events (commit_xid, created, (id COLLATE "C"))
  WHERE id LIKE 'rt.capture.%' AND capture_expires_at IS NULL;
```

Then check that both are valid:

```sql
SELECT c.relname, i.indisvalid FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
WHERE c.relname IN ('idx__realtime_events_hooks_lookup', 'idx__realtime_events_capture_pending');
```

A failed concurrent build leaves an invalid index that the upgrade would keep.
Drop it (`DROP INDEX CONCURRENTLY <name>`) and build it again.

The upgrade still takes a short `SHARE` lock on `_realtime_events`, even when
both indexes exist, and holds it until the upgrade transaction commits. The
pre-build removes the index build time from that window, not the lock, so
upgrade when writes can wait. This procedure has not been measured on a large
journal.

## Multiple ruxbase databases on one server

Some objects of Postgres are server-wide, so the databases of the same server
are not fully isolated:

- **The RLS roles** (`ruxbase_anon`, `ruxbase_authenticated` and `ruxbase_api`)
  are shared by all ruxbase databases. A login role granted
  `ruxbase_authenticated` for one database can connect to the other databases
  where it has the `CONNECT` privilege and read their public (`""` rule)
  records. New databases grant `CONNECT` to `PUBLIC` by default, so revoke it
  and grant it only to the roles of each database:

  ```sql
  REVOKE CONNECT ON DATABASE app1 FROM PUBLIC;
  GRANT CONNECT ON DATABASE app1 TO app1_owner, app1_reporting;
  ```

- **The `REPLICATION` attribute** (required by the `replication` realtime
  source) allows the role to stream the changes of any database and to take a
  physical copy of the whole server (eg. with `pg_basebackup`). Use a separate
  app role per database and restrict its replication connections in
  `pg_hba.conf`, or don't give it the attribute (the realtime events come from
  the hooks).
- **The replication slots** are per server. Each database has its own slot
  (`ruxbase_rt_<database>`, with a hash suffix if the database name has
  characters other than lowercase letters, digits and `_`), so
  `max_replication_slots` and `max_wal_senders` must allow one per database that
  uses the `replication` source.
- The advisory locks and the cluster channels are per database, so the instances
  of different databases don't interfere.

If the apps of the databases don't trust each other, use separate Postgres
servers.

### Background authentication mail during shutdown

OTP, password-reset and verification requests retain their asynchronous,
account-enumeration-resistant HTTP responses. Their admitted tasks carry the
application's background-task context through the mail hooks to the built-in
transports. On shutdown, admission closes and the application first waits for
the admitted work. Cancellation after the drain deadline closes an active
SMTP socket or terminates the direct sendmail subprocess. SMTP still validates
TLS certificates and uses the configured authentication mechanism. A message
accepted by SMTP before a disconnect may already have been delivered, so
cancellation does not promise exactly-once mail delivery.

Custom implementations of the existing Mailer interface remain supported.
Implement the optional ContextMailer interface for cooperative cancellation.
Legacy custom senders, arbitrary hooks, and attachment readers can still
block; if a task does not finish, shutdown must report the drain failure and
retain resources rather than claim a clean teardown. This is not a durable
email queue or a general cancellation guarantee for third-party code.

Authentication mail is admitted only after a successful enclosing transaction.
Each authentication task receives a 30-second context deadline, and the
application admits at most 32 tracked background tasks concurrently. Excess
work is rejected without exposing account existence; rejected OTP deliveries
are cleaned up on a best-effort basis. This is bounded admission, not a
durable queue. Legacy custom mailers or hooks can ignore cancellation, but
they still occupy their admission slot until they finish. Custom App
implementations without the background-task tracking extension are not
covered by the application admission limit. The cancellable SMTP path
rejects more than 8 MiB of aggregate raw input (before MIME encoding)
or more than 256 recipient/header/attachment entries. Arbitrary attachment
readers may still block inside Read. QUIT is best effort, bounded to one
second after DATA acceptance.

## RLS policy functions: upgrade, rollback and restore

Policy functions for rules that need a join (eg. a relation rule) take a signed
auth snapshot once per statement. The objects are `ruxbase_rls.auth_snapshot()`,
`ruxbase_rls.auth_checked(jsonb)` and the table `ruxbase_rls.snapshot_key` (the
signing key, readable by the owner only). Migration `1763100000` installs them
and regenerates the policies on an existing database.

Databases that ran the intermediate builds `8f7a9fd1` or `8e574ccd` are not
supported. Discard them and restore from a backup taken on a released build.

**Destructive operations below are operator procedures.** Run them only with a
verified backup of the database, and never against a shared or production
database as part of an automated downgrade.

### Upgrade

1. Take a backup and verify it can be restored on a scratch database.
2. Stop the old app instances and start the new binary (migrations run on start).
3. Check the objects:

   ```sql
   SELECT to_regprocedure('ruxbase_rls.auth_snapshot()') IS NOT NULL;  -- t
   ```

4. Check one strict API read of a join-rule collection as an owner.

Verified with real binaries on PostgreSQL 17 and 18: install with the old binary,
start the new one, save an unrelated collection, read through the strict API.

### Rollback to the previous binary

Tested: one collection with a join rule, strict reads and writes as the owner, and
one unrelated collection save, with the real binaries on PostgreSQL 17 and 18.
Starting the previous binary on the upgraded database kept the strict API working,
and the next collection save regenerated the policies with the previous binary's
function signatures.

The objects `auth_snapshot`, `auth_checked` and `snapshot_key` stay after a
rollback, unused. Don't drop the `ruxbase_rls` schema for a rollback.

Not tested: a rollback after collections were changed on the new binary, rule
shapes other than the one above, and rolling rollbacks across several nodes.

### Restoring a backup

- A backup taken before the upgrade restores with the **new** binary, into the
  upgraded database, or into a database the `ruxbase restore` command has just
  initialised (the command runs migrations before it restores). Verified on
  PostgreSQL 17 and 18: restore, then strict create, read, update and delete as
  the owner.
- A backup also restores with `ruxbase restore` into an empty database that has
  only the `vector` and `pgcrypto` extensions. Verified on PostgreSQL 17 and 18,
  with backups taken before and after the upgrade. **Start the app after the
  restore:** the dump has no privileges (`pg_restore --no-privileges`), so until
  the app starts again the restored database denies the restricted roles.
- Restoring through the dashboard or the API is not supported.
- The restore keeps the `ruxbase_rls` schema (it doesn't drop it), because a
  dump taken before the upgrade doesn't know the new objects.
- A backup older than the newest collection of the database fails, and the
  database is left unchanged. This limit existed before the upgrade.
- A restore with a **previous** binary over an upgraded database fails with
  `cannot drop schema ruxbase_rls because other objects depend on it`. Only if
  that is needed, and with a verified backup of the current state:

  1. Stop the app.
  2. Take a backup of the current database. It is the fallback.
  3. `DROP SCHEMA ruxbase_rls CASCADE;` This removes the RLS functions, the
     policies that use them and their grants. Nothing recreates them on the next
     start: if step 4 fails, the database has an empty `ruxbase_rls` schema and no
     policies, and the list requests return an empty result with HTTP 200.
  4. Restore the wanted backup with the binary you need. The backup must include
     every current collection.
  5. If step 4 fails, **don't start the app**. Restore the backup from step 2
     (it restores with either binary, even if the app was started in between).

  Verified on PostgreSQL 17 and 18 with real binaries: step 4 succeeds after step
  3 and the strict API works after the next start; step 4 fails when the database
  has a collection newer than the backup; restoring the step 2 backup then
  succeeds with the new or the previous binary, and the strict API works.

  Not verified: a failed restore because of a full disk and restores of very
  large databases.

#### Interrupted restore

On SIGINT (Ctrl-C) or SIGTERM `ruxbase restore` stops `pg_restore`, removes its
temporary directory and exits with a non-zero status. The database may or may
not have been changed, and the data files may not match it. **Don't start the
app: run the restore of the same backup again.**

After a SIGKILL or a host crash, additionally:

1. Check that no `pg_restore` of the interrupted command is still running
   (`pgrep -fl pg_restore`). It can commit the database after the command died.
   Wait for it or stop it.
2. Run the restore of the same backup again.

A killed restore leaves a `.ruxbase_restore_*` directory in the data directory.
It holds a database dump with the signing keys. The next restore or app start
removes it; it is kept while a restore is running (`.restore.lock`). Directories
named `.ruxbase_replaced_*` are never removed automatically: they can hold the
only copy of the previous files.

### Backup verification prerequisites

`bench/soak/scripts/backup-verify.sh` restores into a scratch Postgres container
and then re-applies the ownership and privileges. Its grant block grants EXECUTE
on every `ruxbase_rls` function, and then revokes `auth_checked(jsonb)` from the
restricted roles as defence in depth. `auth_checked` only verifies a snapshot, so
a grant alone doesn't let a role choose the identity. Checked: the grant and
revoke statements run on a scratch database, and the resulting privileges on
PostgreSQL 17 and 18. The full script was not run.

Between a restore and the next start, the restored database can have the
`PUBLIC` execute privilege on the restored functions and the schema `USAGE`
grants. Nothing exploitable was found, but start the app promptly after a restore.

### Limitations not verified

- **Rolling multi-node upgrade:** nodes on different binaries write the policy
  definitions with different function signatures. Upgrade all nodes in one
  maintenance window and don't mix versions. Not tested.
- **Connection poolers:** the snapshot is per statement and the token is
  transaction-local (`set_claims($1, true)`). Not tested with PgBouncer or
  another pooler; qualify your pooler before using it for direct SQL clients.
- **Key rotation and backups:** there is no supported procedure to rotate
  `ruxbase_rls.snapshot_key`. The key is a table row, so every logical dump
  (`pg_dump`), physical backup, replica and clone contains it. Whoever can read
  a dump can compute valid auth snapshot signatures for that database. Store
  dumps and clones with the protection of a credential, don't copy them into
  less protected environments, and delete clones you no longer need. Restoring
  a dump into a new environment keeps the same key.
  Local backup archives are created with mode `0600`, so another OS user (for
  example a separate copy job) can't read them. Archives made by earlier builds
  keep their mode, and S3 objects follow the bucket's access policy.
- **Cursors and large snapshots:** after the first fetch a cursor falls back to
  the full `auth()` check, and the snapshot text grows with the number of
  transactions in progress. Performance only, not measured.
- **Performance:** only the local count and single-row diagnostics in
  `docs/performance/extreme-efficiency/README.md` apply. Rules without an auth
  reference, writes, mostly hidden rows and the strict API role were not
  measured. No API or production claim.
- **Owner mismatch:** restoring into a database whose function owner differs
  falls back to the full `auth()` check (slower). It was not tested.

## SQL RPC function names

A function is exposed and called by its schema and name:

- The name must match exactly one function. Overloads are rejected.
- A name that exists in several schemas needs `"schema"` in the expose request.
- Calls run `schema.name` from the registry. `search_path` no longer chooses the function.
- A later change that makes the name ambiguous, or removes the function from the
  registered schema, stops the calls.

| Request | Response for an affected name |
| --- | --- |
| `POST /api/ruxbase/rpc/{name}` | `404`, not found or not exposed |
| `GET /api/ruxbase/rpc/functions/{name}` | `400` when ambiguous, `404` when missing |
| `POST /api/ruxbase/rpc/expose` | `400` |

### Check exposures before and after upgrading

This query only reads. Run it in the Ruxbase database with the application role. An error
that `_rpc_functions` does not exist means nothing was ever exposed.

<!-- rpc-upgrade-diagnostic -->
```sql
SELECT r.name, r.schema,
  CASE
    WHEN f.total = 0 THEN 'missing'
    WHEN f.here = 0 THEN 'wrong schema'
    WHEN f.here > 1 THEN 'overloaded'
    WHEN translate(r.schema, '"\{}[]', '') <> r.schema THEN 'unsupported schema name'
    WHEN NOT f.plain THEN 'procedure or window function'
    WHEN f.total > f.here THEN 'check: same name in another schema'
    ELSE 'ok'
  END AS status,
  f.signatures
FROM _rpc_functions r
CROSS JOIN LATERAL (
  SELECT count(*) AS total,
    count(*) FILTER (WHERE n.nspname = r.schema) AS here,
    coalesce(bool_and(p.prokind IN ('f', 'a')) FILTER (WHERE n.nspname = r.schema), false) AS plain,
    string_agg(format('%I.%I(%s)', n.nspname, p.proname,
      pg_get_function_identity_arguments(p.oid)), '; ' ORDER BY n.nspname, p.oid) AS signatures
  FROM pg_proc p
  JOIN pg_namespace n ON n.oid = p.pronamespace
  WHERE p.proname = r.name AND n.nspname NOT IN ('pg_catalog', 'information_schema')
) f
ORDER BY r.name;
```

### Fix an affected exposure

Ruxbase changes nothing by itself. Test a fix on a copy of the database first.

| Status | Meaning | Fix |
| --- | --- | --- |
| `missing` | No function has this name | Recreate it, or unexpose the name |
| `wrong schema` | It exists, but not in the registered schema | Expose it again with the right `schema` |
| `overloaded` | Several functions in the registered schema | Give each one its own name |
| `unsupported schema name` | The schema name has `"`, `\`, braces or brackets | Move or wrap the function in a plainly named schema, then expose it again |
| `procedure or window function` | It cannot be called this way | Wrap it in a function, or unexpose it |
| `check: same name in another schema` | Calls now run the registered one. An earlier version may have run another | Confirm that the registered function is the one you want |

For overloads, rename all but one, after checking what else calls them. The function that
keeps the registered name becomes callable again under the **access rule already stored**,
which may have been written for a different overload. Unexpose the name first, then expose
the remaining function with a rule you have reviewed for it:

```sql
ALTER FUNCTION public.report(integer) RENAME TO report_by_id;
```

Exposing again replaces the access rule, so send the rule you want to keep. Without
`accessRule` only superusers can call the function.

```bash
curl -X POST "$RUXBASE_URL/api/ruxbase/rpc/expose" \
  -H "Authorization: $SUPERUSER_TOKEN" -H "Content-Type: application/json" \
  -d '{"functionName":"report","schema":"reporting","accessRule":"@request.auth.id != \"\""}'

curl -X POST "$RUXBASE_URL/api/ruxbase/rpc/unexpose" \
  -H "Authorization: $SUPERUSER_TOKEN" -H "Content-Type: application/json" \
  -d '{"name":"old_report"}'
```

## Unread metrics

A value that cannot be read is not reported as zero. It is listed in `metrics.unavailable`,
raises the `metrics_unavailable` warning in `GET /api/ops/alerts` and the studio overview,
and its Prometheus series is left out. Alert on an absent series as well as on its value.
`GET /api/ops/capacity` fails when `max_connections` cannot be read.
