# Compatibility with PocketBase

ruxbase is a fork of PocketBase (canonical upstream `ganigeorgiev.com/pocketbase/pocketbase`, synchronized through `v0.43.3` from initial `v0.40.6` ancestry) that runs only on PostgreSQL 17+.

The REST API, the JSON responses, the filter syntax and the official JS and Dart
SDKs are compatible with PocketBase. This document lists the known differences.

How the compatibility is checked:

- the API test scenarios are compared with the responses of PocketBase v0.43.3
  (`tests/golden/api`); the accepted differences are listed in
  `tests/golden/accepted.txt` and each of them is explained here;
- every test of PocketBase v0.43.3 must pass in ruxbase or be skipped with a
  documented reason (`tests/golden/pocketbase-v0.43.3-tests.txt`);
- the official JS SDK (`pocketbase` 0.29.x) runs its compatibility suite against
  a ruxbase server in the CI (`tests/sdk/js`): auth, records CRUD with the API
  rules, files, filters, expand and realtime.

## Client libraries

| Client | Tested at runtime in this repository | Code examples | Expected, not tested |
| --- | --- | --- | --- |
| JavaScript (`pocketbase`) | 0.29.x: compatibility suite in CI (`tests/sdk/js`). 0.28.1: the React and Next.js starters. | Dashboard API Preview, integration guides, starters | Other 0.x versions |
| Dart (`pocketbase`) | None. There is no Dart test in this repository. | Dashboard API Preview | Upstream Dart SDK against the documented REST API |
| Go | Ruxbase is used as a Go library; there is no official Go client SDK. | [Go extension guide](https://ruxbase.github.io/ruxbase/extend-go/overview/) | Any HTTP client against the REST API |

## Versioning

Ruxbase follows **upstream-aligned versioning** tied 1:1 to the qualified PocketBase release (`v0.43.3` for this baseline). Ruxbase-only patch releases take the next unused patch number (`v0.43.4`) and keep the recorded PocketBase baseline; the number alone does not mean that PocketBase release is integrated (see `docs/architecture/decisions/ADR-UPSTREAM-VERSION-ALIGNMENT.md` and `docs/releases/RELEASE-PROCESS.md` in the repository). The compatibility target is the PocketBase v0.43.3 REST API and the JS SDK 0.29.x; Go library consumers should pin the exact tag of a published release. Historical pre-policy Git tags (`v1.0.0`, `v1.1.0`) remain immutable archive releases anchored on PocketBase `v0.40.6`.

## Database

- The data is stored in a Postgres database (`DATABASE_URL`). The logs are
  stored in the `_aux` schema of the same database or in a separate database
  (`RUXBASE_LOGS_URL`).
- There are no `data.db` and `auxiliary.db` files in `pb_data`. The directory
  keeps only the local files (storage, backups, etc.).
- To migrate an existing `pb_data` use the `ruxbase-import` command (see
  [MIGRATING.md](MIGRATING.md)).
- `serve --dev` without a `DATABASE_URL` starts an embedded Postgres in the data
  directory (development only, without pgvector and `pg_dump`, see
  [DEV.md](DEV.md)).

### Column types

| Field                                                           | SQLite (PocketBase) | Postgres (ruxbase)                      |
| --------------------------------------------------------------- | ------------------- | --------------------------------------- |
| text, email, url, editor, password, single select/file/relation | `TEXT`              | `TEXT`                                  |
| number                                                          | `NUMERIC`           | `DOUBLE PRECISION`                      |
| bool                                                            | `BOOLEAN` (0/1)     | `BOOLEAN`                               |
| date, autodate                                                  | `TEXT`              | `TIMESTAMPTZ` (an empty date is `NULL`) |
| json, geoPoint, multiple select/file/relation                   | `JSON` (text)       | `JSONB`                                 |

The API still returns an empty date as `""`.

`TableInfo()` (and `PRAGMA table_info` based code) reports the Postgres column
types and default expressions, for example `'[]'::jsonb`.

### JSON values

The json field values are stored as `jsonb`. Postgres doesn't keep the original
formatting of the value:

- the object keys are returned sorted by their length and then by their bytes
  (`{"b":1,"aa":2,"a":3}` is returned as `{"a":3,"b":1,"aa":2}`);
- duplicated object keys are removed (the last one is kept);
- the whitespace between the tokens is not preserved.

### Database errors

The error messages that include a raw database error (eg. an invalid view query,
an invalid index or a failed SQL console query) contain the Postgres error
instead of the SQLite one, for example
`ERROR: syntax error at or near "CREATE" (SQLSTATE 42601)` instead of
`SQL logic error: near "CREATE": syntax error (1)`.

## Concurrent writes

An API record update (also in batch and upsert requests) writes only the columns
that the request or its hooks changed, and applies the `+` and `-` modifiers on
the value stored at the time of the write. The response may therefore include
changes of concurrent requests, and an update of a record that was deleted
during the request answers `404` instead of `200`.

- Two updates that set the same field to plain values: the last one wins.
- `app.Save()` in Go and JS writes all columns, as in PocketBase.
  `record.IgnoreUnchangedFields(true)` limits it to the columns that differ from
  the values that the record instance loaded or last wrote.
- After an API update or an auth confirmation, `e.Record` keeps that setting, so
  a later `app.Save(e.Record)` in a hook writes only what changed since that
  write. Columns that someone else changed meanwhile keep their stored value.
- An update writes a file field only if it changes it.
- Values computed by hooks from other fields use the record as it was loaded by
  the request. `OnRecordValidate` handlers see that value too; only the built-in
  field validators run again after the modifiers are reapplied.
- If an update with modifiers would write another value than the checked one, or
  the record changed after it was loaded (also when a submitted file was removed
  meanwhile), the update rule, the manage rule (when the request needs it) and the
  tenant relation check of a non-superuser run again on the locked record with the
  values to be written. A rejection stores nothing and answers `404` for a rule or
  `400` for a relation.
- Auth confirmations, OTP and OAuth2 logins don't mark as verified an email that
  changed during the request. Confirm-verification and OAuth2 then fail with `400`.
- A hook that replaces `e.Record` loses the modifiers of the request.
- A relation field can't be saved with a record that is being deleted. References
  in other field types, `SaveNoValidate()` and direct SQL can still create orphans.
- A child record saved through the global app from inside its parent's delete
  hooks waits for that delete and can't finish. Use the event's `e.App`.
- With cascade delete, a child that removes its reference while the parent is
  being deleted can still be deleted.
- Concurrent deletes of records that reference each other can deadlock. The
  database then fails one of them, which is not retried and leaves no orphan.

Orphans that already exist are not repaired. This query lists them for a single
relation field `rel` of the `posts` collection that points to `authors`:

```sql
SELECT p.id, p.rel FROM posts p
WHERE p.rel <> '' AND NOT EXISTS (SELECT 1 FROM authors a WHERE a.id = p.rel);
```

For a multiple relation field:

```sql
SELECT p.id, r.value FROM posts p, jsonb_array_elements_text(p.rel) AS r(value)
WHERE NOT EXISTS (SELECT 1 FROM authors a WHERE a.id = r.value);
```

## Filters and sorting

The filter syntax is the same. The differences come from the stricter Postgres
type system:

- `~` and `!~` use `ILIKE`, which is case-insensitive also for the non-ASCII
  characters (the SQLite `LIKE` is case-insensitive only for ASCII).
- `true` and `false` compared with a non-bool field are converted to `1` and `0`
  as in SQLite (eg. `title = true` matches the title `"1"`).
- A value that is not valid for the type of the other operand (eg.
  `number = "abc"` or `created > "abc"`) is compared as text instead of failing.
- `strftime()` is emulated with a Postgres function. It supports the same format
  specifiers and modifiers as the SQLite function for the values used by
  PocketBase (dates, unix timestamps and julian days).
- Sorting by `@rowid` is not supported and returns a `400` error. Use for
  example `sort=-created,id`.
- A list request without `sort` returns the records in the Postgres physical
  order. It is the insertion order for new tables but it changes after updates
  (SQLite returns the rowid order). Use `sort` when the order matters.

## View collections

The view queries are executed by Postgres and must be written in Postgres SQL:

- identifiers are quoted with double quotes (`"demo1"."number"`), not backticks
  or brackets. Mixed case column names must be quoted (`a."emailVisibility"`);
- every `JOIN` needs an `ON` clause (`LEFT JOIN demo2 b ON true`);
- the `GROUP BY` rules are stricter: every selected column must be grouped or
  aggregated (grouping by the primary key is enough for the other columns of the
  same table);
- there is no `total()` function and the numeric aggregations of text values
  need an explicit cast;
- an unnamed expression is named by Postgres (`count(*)` is named `count`,
  `1 + 1` is named `?column?`), so always use an alias.

The `id` column of a view is wrapped with `CAST(id as TEXT)` when it is not a
text column (for example a number, bool, date or json value).

The field types are detected from the referenced collection fields and from the
Postgres column types of the view.

## Indexes

The collection indexes are stored and returned in the PocketBase format
(``CREATE INDEX `idx` ON `table` (`column`)``). When they are created in the
database:

- the identifiers are quoted with double quotes;
- `COLLATE NOCASE` is replaced with a `lower()` expression index.

The custom index expressions must be valid Postgres SQL.

## SQL in hooks and migrations

`$app.db()`, `app.DB()` and the raw SQL of the JS and Go migrations run on
Postgres. The dbx placeholders are the same (`{{table}}`, `[[column]]` and
`{:param}`) but the SQL must be Postgres SQL (no `json_each`, `strftime`,
`PRAGMA`, `sqlite_master`, etc.).

`app.ConcurrentDB()` and `app.NonconcurrentDB()` return the same Postgres
connection pool, and the same applies to the auxiliary (logs) builders.

## SQL console

The SQL console (`POST /api/sql`) runs Postgres SQL. The write statements
(`INSERT`, `UPDATE`, `CREATE`, `TRUNCATE`, etc.) run in a transaction. When a
read query has several statements separated by `;`, they are executed in a
transaction and the rows of the last one are returned.

The result columns are described by Postgres:

- an unnamed expression is named by Postgres (`SELECT 1` returns the column
  `?column?`, SQLite returns `1`);
- the column `type` is the Postgres type name (eg. `INT4`, `TEXT`), SQLite
  returns the declared column type or an empty string for the expressions;
- the column `nullable` is `false` when Postgres doesn't report it (the
  expressions), SQLite always reports `true`.

## Backups

- A backup contains a `pg_dump` of the database (so the backup sizes differ from
  the PocketBase ones) (`data.dump`, plus `auxiliary.dump` when the logs are in
  a separate database) and the local files of `pb_data`.
- The backups require `pg_dump` (and `pg_restore` to restore) in the `PATH`,
  with the same or a newer major version than the server. The paths can be
  changed with `RUXBASE_PG_DUMP` and `RUXBASE_PG_RESTORE`.
- A backup can be restored only from the command line with
  `ruxbase restore <backup> --yes` (stop all the app instances first). The
  restore API (`POST /api/backups/{key}/restore`) and the dashboard button
  return an error.
- The dumps don't include the database privileges (they depend on the roles of
  the server) and the data of the temporary `UNLOGGED` cluster tables. The
  restore creates the RLS roles if they are missing (eg. on a new server) and
  the next app start reinstalls the RLS privileges and policies.

## Realtime

Record events differ from PocketBase where the access or the visible fields of a
record can't be established for the content that would be sent:

- A deleted record whose access can't be verified, for example because the rule
  reads related data that the same delete removed, gives a `PB_RESYNC_REQUIRED`
  event (code `delete_unverifiable`) instead of the delete event.
- Some delete events have only `id`, `collectionId` and `collectionName`: those of
  collections with enrich hooks where the state before the delete is not
  available, and those of records that the deleting transaction changed first, in
  auth collections and collections with enrich hooks.
- Create and update events of auth collections and of collections with enrich
  hooks carry the current stored record, and are skipped once it was deleted.
- `OnRecordEnrich` hooks of a delete event run outside of the deleting transaction.

Clients should remove records by `id` and reload on `PB_RESYNC_REQUIRED`, see the
[realtime migration guide](REALTIME-MIGRATION.md).

Otherwise the events of the default `hooks` source work as in PocketBase. With
`RUXBASE_REALTIME_SOURCE=replication` (see [REALTIME.md](REALTIME.md)):

- the changes made outside of the app (eg. with direct SQL) are also
  broadcasted;
- the events are sent after the transaction commit is decoded from the WAL (a
  few milliseconds later than with the hooks).

The superusers health data (`GET /api/health`) has an extra `realtime` object
with the realtime source and the replication slot metrics.

## Collection definitions cache and live delivery

A main database transaction that changes collections, including through an
auxiliary transaction nested in it, reads them from the database. The shared
collections cache changes when that transaction ends.

Realtime delivery uses the cached collection definition instead of the one of
the saved record object. A field that the object has no compatible value for (for
example a field added after the object was loaded) is omitted from the message.
A collection object taken from the shared cache and modified in place is not
covered, so don't modify cached collections.

## Row level security

The collection API rules are also compiled to Postgres RLS policies for the
external roles `ruxbase_anon` and `ruxbase_authenticated` (see
[RLS.md](RLS.md)). The app connection role owns the tables and bypasses them, so
the API behaves as in PocketBase. Other differences:

- The database has the `ruxbase_rls` schema (the auth token functions and the
  policy functions of the rules with relations), the RLS state in the
  `ruxbaseRLS` row of `_params`, and the server-wide roles `ruxbase_anon`,
  `ruxbase_authenticated` and `ruxbase_api`.
- The app database role needs the `CREATEROLE` attribute (or a database
  administrator must create the roles first).
- `GET /api/collections/{collection}/rls` (superusers only) returns the compiled
  policies; the dashboard shows them in the collection "RLS" tab.
- With `RUXBASE_RLS_STRICT=true` the list and view rules of the non-superusers
  are enforced by the RLS policies (the main record query runs as
  `ruxbase_api`).

### Tenant-scoped collections and legacy SQL authority

Base collections can opt into tenant isolation with `tenantScoped`; their
record APIs require an active tenant membership and scope reads and writes to
that tenant (see [RLS.md](RLS.md#tenant-scoped-collections)). This is an
additive collection contract. The upgrade intentionally changes the older
`EnableTenantRLS` behavior for direct SQL clients: setting
`ruxbase.tenant_id` alone no longer proves tenant membership. External user
access requires a valid RLS token and active membership, and external grants
are limited to exposed public columns. Trusted tokenless service access is
limited to the verified application role and its tenant authority.

Migration `1762600000_ruxbase_verified_tenant_authority.go` preserves existing
rows but has no down migration because that would restore caller-controlled
tenant authority. Plan a reviewed backup and coordinated application upgrade;
stop all cluster nodes before switching versions, as described in
[CLUSTER.md](CLUSTER.md#upgrades). Do not run an older node against the new
tenant policies.

The SQL console runs as the app connection role, so the policies don't apply to
it (the same as the superusers bypass the API rules).

## Vector search

ruxbase adds the `vector` field type (pgvector), the
`POST /api/collections/{collection}/vector-search` endpoint and the
`@vectorDistance(field, [...])` sort field (see [VECTOR.md](VECTOR.md)). A sort
expression is split only by the commas outside of parenthesis, brackets and
quotes.

## Full text search

ruxbase adds the `search` field type (a generated `tsvector` column that is
never returned in the records), the `~` and `!~` operators for it in the filters
and the `@textRank(field, 'query')` sort field (see [SEARCH.md](SEARCH.md)).

## MCP server

ruxbase adds the `/mcp` endpoint (disabled by default, see [MCP.md](MCP.md)).
The settings have the extra `mcp` object (`{"enabled": false}`).

## Multiple instances

- Cluster settings reload notifications are not an exactly-once hook contract: a local save and asynchronous resynchronization may both reload the same state. Hooks should be idempotent. The cluster test verifies bounded convergence to the saved settings on both nodes; direct `ReloadSettings` hook-count tests remain unchanged.

ruxbase can run multiple instances with the same database (see
[CLUSTER.md](CLUSTER.md)). This adds a few differences even for a single
instance:

- `GET /api/crons` lists the `__ruxbaseClusterCleanup__` system job, which
  deletes the expired rows of the cluster tables every 5 minutes.
- The database has the `UNLOGGED` tables `_kv_ttl`, `_cron_runs`, `_rate_limits`
  and `_realtime_events`.
- The resend timeouts of the password reset and verification emails and the
  Apple OAuth2 user name are stored in the `_kv_ttl` table instead of the app
  memory store (`$app.store()`).

In cluster mode (`RUXBASE_CLUSTER=true`) the realtime client ids start with the
id of their node (`<node>_<random>`, with the same length of 40 characters).

In cluster mode a realtime subscription request that is forwarded to the node
holding the connection fails with `503` when that node does not answer within
15 seconds (see [REALTIME.md](REALTIME.md#limitations)). PocketBase has no
cluster mode, and earlier Ruxbase versions answered `404` ("Missing or invalid
client id.") after 5 seconds in this case.

## Health

`GET /api/health` returns the same response as PocketBase, and for the
superusers the data has the extra `realtime`, `cluster` and `dbPool` objects.
With the `ready` query parameter (`GET /api/health?ready`) it also checks the
database and the cluster LISTEN connection, returns `503` if any of them is not
available and adds the `ready` object to the data (see
[OPERATIONS.md](OPERATIONS.md#health-checks)).

## Authentication and Service Accounts

- Ruxbase adopts PocketBase v0.42.0+ `rejectUnknownToken` middleware: requests supplying a non-empty `Authorization` token that fails verification fail closed with `401` (`Missing or invalid authentication.`) rather than silently continuing as an anonymous guest.
- Valid Ruxbase Service Account API keys (`Authorization: Bearer rx_svc_...`), stored as an authenticated `core.Principal` on the request context (`e.Get("principal")`), are explicitly preserved by `rejectUnknownToken`; unknown, expired, or revoked `rx_svc_` keys still fail closed with `401`.
- A token or service account key that can't be checked because the lookup itself failed (eg. the database is unreachable) is answered with `503` instead of `401`, so that clients don't discard a valid login. Access is not granted.
- Record create, update, delete and batch requests that fail because of a database connection, pool or timeout error are answered with `503` instead of `400` or `404`, so that clients can retry. A `503` of a write doesn't prove that nothing was stored: the connection can be lost after the commit. Validation errors stay `400`.

## Removed features

- The `__pbDBOptimize__` cron job (`PRAGMA optimize`, `VACUUM`). Postgres
  autovacuum is used instead, so the job is not listed by `GET /api/crons`.
- The logs SQLite `VACUUM` and `PRAGMA wal_checkpoint(TRUNCATE)` cleanup (PocketBase `v0.42.0`+#7854 / `v0.42.3`); PostgreSQL autovacuum handles `_logs` tuple reclamation while `CountLogs` remains available.
- The `update` command (the self-update from the PocketBase releases). Update
  ruxbase with a new release binary or Docker image.


### Ruxbase-specific offline sync safety

The Ruxbase offline sync extension is intentionally fail-closed: an over-limit
delta returns HTTP 409 without advancing the timestamp, tenant-scoped sync
requires active membership, and mutation authorization uses the ordinary
CRUD pipeline. Non-superuser conflict responses omit the optional `current`
payload; use the normal view API to retrieve authorized record contents. See
[REALTIME.md](REALTIME.md#offline-sync-safety-boundaries). This does not change
the PocketBase CRUD route response contracts.

Offline sync rejects future timestamps and missing delete targets; missing
and inaccessible mutation targets use the same rejection result. Tenant
lifecycle checks and record enrichment apply to sync. These restrictions
affect the Ruxbase-specific extension, not ordinary CRUD golden responses.

### Atomic realtime capture

The cumulative F01 correction installs transactional row triggers on base and
Auth collection tables. Collection DML now fails if its realtime journal insert
fails; it cannot succeed with only a volatile replay-gap marker. Go/JS model
writes, API/sync/batch operations, SQL Gateway/RPC collection DML, native bulk
writes and cascades all use that same journal. SQL RPC remains subject to its
existing trusted-function boundary; capture does not grant SQL privileges.
Standalone hooks nodes discover all committed collection journal rows, including
SQL writes without an application publication callback.

Capture uses the existing logged journal, xid horizon and cursor fences.
A sequence orders rows only within a transaction, never as a commit-order proof.
Snapshots are internal and remain inaccessible to external SQL roles. Capture
journal lock waits are bounded to 15 seconds; failure rolls back the statement.
Collection-table TRUNCATE is rejected because it cannot produce the required
row events. Tables not exposed as collections and view definitions remain outside
row-event capture. Trusted owners must not disable triggers or modify internal
journal objects. Delivery remains at least once, with existing replay bounds.

The forward migration takes collection DDL locks, preserves data and history,
and deliberately rejects generic downgrade. Stop all application nodes before
migrating; use a reviewed backup/recovery plan for rollback. Replay retention for
captured rows starts when maintenance first observes a committed row, preventing
an old transaction-start timestamp from immediately deleting fresh history.

Legacy timestamp deltas and replay use the journal's first post-commit
observation time. Unobserved captures are included conservatively within the
existing response bounds, so a transaction that starts before a baseline and
commits afterward cannot disappear from its next delta. A delayed observation
can repeat a change; consumers must retain the existing idempotent reconciliation
behavior. Overflow and unverifiable history still require resynchronization.
The existing per-node frontier observes captures in bounded batches, including
when no subscribers are connected; no per-subscriber polling is introduced.
Exact journal cursors continue to use the xid horizon and original journal key.
Their existing timestamp-age limits still apply to long-held transactions.

The follow-up retention-fence migration extends the existing logged collection
recovery registry. Expired capture deletion and its highest pruned journal
position commit atomically. A node reads this fence after loading its journal
batch, so pruning cannot silently let a lagging connected stream advance across
missing history. Affected record subscriptions receive `PB_RESYNC_REQUIRED` and
close; fresh bindings record the already-pruned baseline. Exact replay checks
the journal position, while timestamp recovery checks the pruned observation
time. This retains bounded payload history and one recovery marker per affected
collection, rather than retaining pending payloads without a bound. The marker
is conservative at collection scope when that history is unavailable.

Snapshot rule/filter, current-record replay, tenant-authority lookup, manage-rule
and enrichment failures now remain errors through realtime delivery. A failed
database lookup closes the uncertain stream before a later cursor can hide a
skipped event. Definite authorization denials remain denials; legacy tenant
helper signatures remain fail closed. These corrections do not close historical
R05 or A11 findings without fresh independent evidence.
