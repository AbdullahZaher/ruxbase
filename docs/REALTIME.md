# Realtime events

ruxbase has two sources for the realtime record events
(`RUXBASE_REALTIME_SOURCE`):

| Source            | Events                                                                                                                        | Requirements                                                             |
| ----------------- | ----------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------ |
| `hooks` (default) | The changes made through the app (REST API, hooks, migrations), the same as PocketBase.                                       | None                                                                     |
| `replication`     | All committed changes of the collection tables, including the ones made outside of the app (direct SQL, other services, ETL). | `wal_level=logical` and a database role with the `REPLICATION` attribute |

With `replication` the source falls back to `hooks` (with a warning in the logs)
if the server `wal_level` is not `logical` or the role doesn't have the
`REPLICATION` attribute. The replication is checked again every minute and the
instance switches to it once it is available.

All instances should use the same source. An instance logs a warning if it
receives the events of an instance with a different source (in that case the
clients of the `hooks` instances don't receive the changes made through the
`replication` instances).

## How the replication source works

- One app instance (the leader, elected with a Postgres advisory lock) consumes
  the logical replication slot `ruxbase_rt_<database>` (with a hash suffix if
  the database name has characters other than lowercase letters, digits and `_`)
  with the `pgoutput` plugin and the publication `ruxbase_rt_pub`. If the leader
  stops, another instance takes over and continues from the same slot. If the
  leader host dies without closing its connections, the server releases the lock
  after about a minute (the lock connection has an `idle_session_timeout`).
- The publication contains all collection tables (it is kept in sync when
  collections are created). The collection tables use `REPLICA IDENTITY FULL` so
  that the deleted records events have all fields.
- For each committed change the leader stores an event in the `_realtime_events`
  table and notifies all instances, which broadcast it to their own clients with
  the same API rules checks. The deleted records are checked against their last
  state (see the limitations below).
- Internal event delivery may be repeated. Instances suppress recent duplicates
  within their supported delivery scope; reconnects can repeat events, especially
  when the subscription response is interrupted. This is not an end-to-end
  exactly-once guarantee.
- The events are stored and published in batches while the transactions are
  decoded, so a large transaction doesn't need to fit in the leader memory. A
  single transaction sends at most 10 000 events: the changes above it don't
  send events (eg. a bulk delete of a million rows) and a warning is logged.

The events of the changes made through the API also come from the replication,
so they are sent after the transaction commit is decoded (usually a few
milliseconds later instead of right after the request).

## Monitoring

A replication slot retains the WAL until it is consumed. The superusers health
data (`GET /api/health`, see [OPERATIONS.md](OPERATIONS.md#health-checks)) and
the dashboard (Settings > Application > Realtime) show the slot status, the lag
and the retained WAL size, and a warning is logged if the retained WAL exceeds 1
GB.

It is recommended to set `max_slot_wal_keep_size` on the server (eg. `1GB`) so
that an unconsumed slot can't fill the disk. If the slot is invalidated because
of this limit, the leader recreates it with a warning and the events of the
changes in between are lost (PocketBase doesn't resend the missed events
either). The other instances also log a warning if no instance consumes the slot
for more than a minute.

### High availability

The slot is created with the `FAILOVER` option, so it can be synchronized to a
physical standby and the realtime events continue after a failover. This
requires the server configuration of the
[logical replication failover](https://www.postgresql.org/docs/current/logicaldecoding-explanation.html#LOGICALDECODING-REPLICATION-SLOTS-SYNCHRONIZATION)
(eg. `sync_replication_slots = on` and `hot_standby_feedback = on` on the
standby, and the standby slot in `synchronized_standby_slots` on the primary);
the managed services have their own settings for it. Without it the new primary
has no slot: the leader recreates it with a warning and the events of the
changes made around the failover are lost.

The slot is a server-wide object (see
[Multiple ruxbase databases on one server](OPERATIONS.md#multiple-ruxbase-databases-on-one-server)).
If the realtime replication is no longer used, drop it:

```sql
SELECT pg_drop_replication_slot(slot_name) FROM pg_replication_slots
WHERE database = current_database() AND slot_name LIKE 'ruxbase\_rt\_%';
```

## Reconnect, Cursor Replay & Authorization

For the hooks source, the ordered release loop can process independent clients
of a single journal row concurrently, bounded by the existing database pool
budget. Each client still undergoes fresh authorization and final admission
checks. The loop waits for every client before advancing its journal position;
this does not guarantee that the client has received the bytes on the network.
A failed single-row worker discards the affected connection rather than silently
advancing its delivery cursor. No public protocol or replay limit is changed.

Clients reconnecting to `GET /api/realtime` may supply a `Last-Event-ID` header or `?lastEventId=` query parameter:

- **No pre-auth or pre-subscription replay:** During `GET /api/realtime`, the server validates the cursor format and age before sending `PB_CONNECT`, and never replays record events before `POST /api/realtime` completes authentication, tenant binding, and subscription registration.
- **Tenant membership enforcement:** On `POST /api/realtime`, if `X-Tenant-Id` is provided (or derived from the authenticated record), non-superuser requests require an active membership (`GetTenantMembership`) and fail closed with `403 Forbidden` if unauthenticated or unauthorized. Live broadcasts and replayed events enforce active tenant membership and collection/record access rules (`ListRule`/`ViewRule` and subscription filters).
- **Per-delivery authorization:** Record broadcasts and cursor replay do not share positive session or membership decisions across subscribers or messages. The current token key and tenant membership are checked before preparing each delivery and again before queueing it. Deferred delete messages retain the authorizing session identity and tenant and are rechecked after commit. Guest and explicitly foreign-tenant short-circuits are retained. This deliberately increases database lookups; prior broadcast deduplication performance evidence is not transferable. The check is not an atomic database-revocation/SSE-write fence, and bytes already queued or transmitted cannot be recalled. These changes do not establish production certification.
- **Cursor validation & bounded replay window:** Cursors must be at most 128 bytes in `<timestamp_ms>_<suffix>` format, within the 5-minute retention window (`_realtime_events`), and not more than 5 seconds in the future. Echo the event ID unchanged; the timestamp prefix is not a replay cutoff for journal-backed IDs. New journal-backed live frames use the persisted event's ID and database timestamp on both the originating and receiving nodes. Replay resolves an exact cursor in the subscribed scope and starts after its full journal position. An absent or unverifiable anchor returns `replay_unavailable`. Legacy timestamp cursors remain supported. The timestamp prefix is the database clock and is compared with the application clock, so the two must agree well within the retention window (a larger skew makes every reconnect a `cursor_expired` or `invalid_cursor` resynchronization). Replay is batch-loaded per collection, capped at **100 events**, and ordered by the journal position (below) for exact cursors or by `(created ASC, id ASC)` for legacy timestamp cursors. A connection suppresses recent replay/live duplicates of the same journal event and topic; this does not imply exactly-once delivery.
- **Resume frontier (hooks source):** The journal position is the total order `(commit_xid, created, id)`, where `commit_xid` is the PostgreSQL `xid8` of the journal insert (`_realtime_events.commit_xid`, default `pg_current_xact_id()`; rows written before the migration keep `0`; ids compare in byte order). A row is released to live clients only below the *journal horizon*: the lowest transaction id that a backend of this database (or a prepared transaction of it) has been assigned and has not finished, read from `pg_stat_activity.backend_xid` and `pg_prepared_xacts` and bounded by the xmax of the statement snapshot; the horizon is read in its own statement before the rows, and if it cannot be read the global snapshot `xmin` is used instead. Transactions of other databases on the same server do not hold live delivery back. An earlier version derived the horizon from the lock table (`pg_locks`); it was dropped because under load it let committed rows be skipped (a regression test reproduces the case of a transaction that was assigned its id before it inserts its journal row). A per-node release loop reads the journal itself past its position and fans each batch out in order (clients in parallel, each client in journal order); NOTIFY and local writes only wake it, so a lost notification delays delivery but cannot skip a row. A frame's cursor therefore means that every applicable earlier row was already queued on that connection, and resuming from the cursor of any frame the client parsed cannot skip a row. A reconnecting client is gated: its live frames are held (bounded by the channel buffer and ten seconds) while the replay covers everything up to the greatest resolved row read after its subscription was registered (the *fence*), then flushed in order with authorization rechecked; live frames at or before the fence are dropped for the rest of the connection because the replay or the earlier connection already delivered them (a node whose loop lags behind another node would otherwise repeat older rows). If the hold expires, the connection closes without flushing held live frames; the client can resume from its last received cursor. The gate does not change the SSE or REST wire format. Without a cluster a node delivers only the rows it wrote itself. Local writers wait up to two seconds for their own row to be released so an event is normally queued before the API call returns; they do not wait while the loop is held. **Operational cost:** a stalled journal insert, or any write transaction of this database that has been assigned an id and stays open, delays live delivery for every client until it ends; this is logged after five seconds and counted as a realtime failure, and it is not bypassed because bypassing it would reintroduce the lost-event window. The insert itself is bounded (15 seconds); when a stalled insert ends by rollback, a lost backend or that timeout, the later rows are released, the writer whose insert failed delivers its own event on a cursor that cannot resume (resuming from it is an explicit resync) and a replay gap is recorded. A journal row whose transaction id is above anything this cluster has assigned (a backup restored from another cluster) is ignored and cannot be used as a replay anchor. A database failure while authorizing a delivery closes the connection (the client reconnects from its last parsed cursor); a failed access check withholds the event and records a replay gap; neither is a silent denial the cursor advances past. A batch whose collections or records cannot be read (a database interruption) is retried from the same position instead of being skipped, for at most 30 seconds; after that the rows are skipped and a replay gap is recorded. The journal row is written after the record commits, not in the same transaction: a committed write whose journal insert fails (for example during a database interruption) is delivered best-effort on the writing node, is not delivered to clients connected to other nodes, and is recorded as a replay gap (kept in memory and retried until it is persisted), so a client that resumes from an older cursor is told to resynchronize. A delete is released from the messages authorized before it for the clients that existed then, and from the delete snapshot for a client that subscribed afterwards. Saturated write throughput with a production-sized connection pool is within the measured budget of the previous per-writer fan-out and lower with a very small pool (see the AUDIT-10 containment note for measurements). Killing a node (SIGKILL) does not lose journaled rows: the other nodes deliver them from the journal, and a client that reconnects with its cursor is replayed what it missed; a replay interrupted by the kill is repeated, so a frame can arrive twice (delivery is at-least-once). A write that was committed but not acknowledged because its node died between the commit and the journal insert has no journal row: the client that issued it saw a connection error and subscribers see the record at their next resynchronization. A paused database link delays delivery and heals without a resynchronization; a node whose database connections were reset answered authenticated requests with 401 in the fault lab (the token cannot be resolved without the database) and delivers nothing until the connection returns. This does not provide exactly-once delivery and does not cover the replication source.
- **Fail-closed resynchronization (`PB_RESYNC_REQUIRED`):** The server emits `PB_RESYNC_REQUIRED` (with codes `invalid_cursor`, `cursor_expired`, `replay_window_exceeded`, `replay_unverifiable`, or `replay_unavailable`) whenever a cursor is invalid, future-dated, expired, exceeds 100 missed events, or a deleted event lacks a verifiable snapshot (including `id` and `tenant_id` on tenant-scoped collections). A create/update in a subscribed topic whose current record is absent also requires `replay_unavailable` before any application frame in that replay window: the journal identifier alone cannot reconstruct or authorize the historical payload. This conservative check may require a baseline even when the missing record would have failed an access rule; the control carries no record identity or content. Record-specific subscriptions to unrelated records are not blocked by that missing record. This is not a historical event-log guarantee.

## Limitations

- Reconnect replay is bounded to 5 minutes and at most 100 events per subscribed client; gaps beyond either bound require a full REST resynchronization upon `PB_RESYNC_REQUIRED`.
- The API rule of a deleted record is checked against its last state. A rule
  that relies on a parent record deleted in the same transaction (eg. a cascade
  delete) doesn't match.
- The logical decoding starts only after a consistent point of all the server
  transactions. After a start or a leader change the first events could be
  delayed by up to about 15 seconds if there were long running transactions
  (they are not lost).
- `TRUNCATE` doesn't send events.


### Offline sync safety boundaries

For `GET /api/realtime/sync`, the legacy timestamp response supports at most
500 authorized live records and 500 authorized deleted identifiers per
response. If either result exceeds the limit, the server returns HTTP 409
without a new `syncedAt`. Clients must retain the old cursor and use the
paginated REST list API to rebuild the collection state. This is a fail-closed
overflow boundary, not a resumable snapshot pagination or durable changefeed
guarantee. Timestamp cursors do not guarantee complete delivery across
concurrent commits; a commit-ordered changefeed requires separate qualification.

Collections with a `tenant_id` field require active tenant membership for
non-superuser sync, including live records, deleted identifiers and mutations.
The selected tenant is the explicit `X-Tenant-Id` or the authenticated record's
tenant. The collection rules remain enforced. Superusers retain their bypass.

`POST /api/realtime/sync` applies the ordinary record create, update and delete
request pipeline, including collection rules, form validation and request
hooks. Each rejected mutation is isolated with a savepoint. An existing-record
create uses update authorization. Conflict responses do not expose record
contents to non-superusers; clients should retrieve the record through its
authorized view endpoint.

Suspended and archived tenants are rejected by the central IAM validation.
Delta records run regular record-enrichment hooks. Batch requests check access
before locking a row and again after locking; a missing delete target is
rejected like an unavailable target. Sync has a 15-second database operation
budget, and the batch transaction has a two-second lock timeout and five-second
statement timeout. These limits do not guarantee arbitrary user hooks or
external services terminate within the budget.

The legacy timestamp protocol still does not establish commit-order coverage.
Concurrent-commit completeness remains an open qualification requirement.

### Experimental sync journal foundation (AUDIT-10, not enabled)

The existing `_realtime_events` table is an unlogged realtime delivery cache.
Hook events may be written after commit, replication limits the number of
events in large transactions, and slot recreation may lose history. It is not
a durable offline-sync journal. A timestamp, WAL position alone, or largest
allocated sequence must not be advertised as a complete changefeed cursor.

The internal `internal/syncjournal` package provides a prototype logged
PostgreSQL journal and fixed MVCC snapshot windows. It is provisioned only by
disposable qualification tests; it does not register an application migration,
automatically install capture triggers, or change any public endpoint.

Each journal row must be inserted inside the same physical transaction as its
source mutation and uses the top-level `pg_current_xact_id()`. Given a lower
and an upper database snapshot, pages enumerate only rows visible in the
upper snapshot but not the lower snapshot, using
`pg_visible_in_snapshot`. A transaction allocated before the lower boundary
but still running at that boundary can be included after its eventual commit.
An aborted transaction cannot leave a journal row. The pair of snapshots stays
fixed throughout pagination; the page position is the numeric transaction ID
and journal sequence, and the upper snapshot is promoted only after the final
page. This is committed-set coverage, not a total chronological commit order.

This primitive is intentionally internal and assumes one primary, one journal
generation, chronological server-issued snapshots, and no pruning of referenced
rows. It records identifiers and operation types only. Its collection predicate
does not authorize a caller to see record IDs. Do not expose the journal,
snapshots or page positions directly to API clients. It does not yet guarantee
complete change capture or authorized tombstone delivery.

Required before enabling a versioned offline-sync endpoint:

- Transactional capture for every supported write path (including native SQL,
  cascades and primary-key changes), schema lifecycle and unsupported operations
  such as TRUNCATE; no modifications to already applied migrations.
- A consistent full baseline and snapshot from the same database read
  transaction, generation-bound authenticated cursors, bounded snapshot token
  size, fixed pagination windows and explicit expiration/resynchronization.
- Authorization of both live records and deletion information, tenant and
  principal binding, revocation and rule-change handling, without persisting
  or exposing hidden auth data.
- Explicit retention/compaction and restore/failover invalidation contracts.
- Restricted-role privilege checks, upgrades, crash recovery, multi-node
  and client protocol tests, and matched load/latency evidence.

The legacy timestamp API remains unchanged and retains its documented
concurrent-commit limitation. AUDIT-10 remains open pending end-to-end
integration and independent runtime qualification.

### Experimental transactional capture (not enabled)

The internal journal now includes an explicit test-only capture installer.
It creates a logged registry binding PostgreSQL relation OIDs to collection
IDs, an owner-controlled trigger function, and two triggers per attached table.
The row trigger captures INSERT, UPDATE and DELETE in the source transaction,
including native SQL, ordinary model writes and foreign-key cascade actions.
A primary-key change records a delete of the old ID and a create of the new ID.
A failed journal append aborts the source statement; rollback and savepoint
rollback remove the journal entries as well. TRUNCATE is rejected on attached
tables until a generation-invalidation protocol exists.

Capture is limited to explicitly attached permanent ordinary public-schema
tables with a single-column text or varchar `id` primary key. Partitioned,
inherited and temporary tables, views, and duplicate attachments are rejected.
Installation and attachment are transactional DDL, require a trusted owner,
and must only be performed in disposable qualification databases for now.
The trigger uses a fixed search path and schema-qualified journal/registry
targets; public and built-in RLS roles are denied direct access to the
journal, registry, identity sequence and trigger function. The journal
contains IDs and operation names, not record bodies or deleted snapshots.

This is not automatic change capture across the application. A trusted owner
can disable triggers or change/drop source relations, so deployment must
eventually enforce schema lifecycle and capture coverage, generation
invalidation, privileges and retention. No migration, bootstrap, collection
schema synchronization, public route or production capture behavior has been
changed. Native replication/import pathways, upgrade and recovery semantics,
and measured write amplification still require qualification. Before a
versioned public cursor API is enabled, complete the baseline, cursor binding,
authorization, tombstone and retention contracts described above.

### Experimental versioned cursor and baseline primitives (not enabled)

The internal cursor codec encrypts and authenticates version-1 cursor state
using AES-256-GCM with a fresh random nonce. Its associated data binds the
cursor to the server-derived database generation, principal, tenant,
collection and policy revision. A wrong key, altered cursor, unknown
version or scope mismatch fails closed. Cursor payloads are opaque to
clients; the codec does not authenticate the user or authorize any rows.

The prototype bounds a snapshot to 4096 bytes, a serialized cursor to
16 KiB, and the validity window to at most 15 minutes. The original expiry
is preserved during page advancement. These are experimental safety
defaults, not measured product limits. An oversized snapshot or expired
cursor requires resynchronization rather than silent truncation. The
caller must supply a dedicated random 256-bit key, authoritative scope and
clock; key storage/rotation and generation/policy-revision lifecycle
remain unimplemented.

A checkpoint starts a fixed upper/lower MVCC window. Continuations retain
both boundaries and progress in numeric xid/sequence order. The upper
boundary is promoted only after the trusted reader reports the final page
and the authorized response has been prepared. Replay of an unexpired
cursor is not prevented; a future client must process responses idempotently.

The baseline helper runs its reads and captures the initial snapshot in
one read-only REPEATABLE READ PostgreSQL transaction, publishing a
checkpoint only after the transaction succeeds. The test-only
ReadBaselineIDs helper materializes at most 5000 identifiers, each at most
256 bytes, from an explicitly registered source relation. It rejects
overflow instead of returning a partial checkpoint. No transaction or
exported database snapshot is held open across HTTP requests.

This is an internal identifier-only fixture, not an authorized full-record
baseline or a public cursor API. Do not send its IDs, raw snapshots or
journal rows to a client. Durable baseline pagination, authorization,
tombstone visibility, schema lifecycle, retention and restore/failover
generation management still need implementation. No migrations, bootstrap,
public routes, existing timestamp protocol or automatic capture behavior
were changed by this stage.

### Experimental tenant visibility and removal manifests (not enabled)

Do not expose raw journal deletion IDs. A deletion record does not establish
that its former contents were visible to a particular principal. Persisting
complete deleted record snapshots would introduce additional sensitive-data
retention and authorization problems.

The internal visibility manifest prototype instead reconciles a complete,
previously authorized and acknowledged identifier set with a fresh bounded
authorized set. It returns the current visible IDs and the set difference
of prior IDs absent from that set. A removal means "remove from the local
view", not necessarily a physical delete; it can also be a tenant transfer.
An identifier never delivered to that scope cannot become a removal.
The manifest copies its IDs, rejects duplicates or oversized IDs, and
requires the same generation, principal, tenant, collection and policy
revision. Scope mismatch returns a reset error without either set.

The experimental core reader is deliberately restricted to authenticated
users of the canonical users collection and explicitly registered,
non-system base collections with a text tenant_id field and an empty
ListRule. Other principal types, arbitrary ListRules, auth collections,
custom list/enrichment hooks and record bodies are outside its supported
contract. Unsupported rules fail closed, not by approximating authorization.
The caller must authenticate the user for every request, supply the
authoritative generation and external policy revision, and use this reader
only for disposable qualification. The reader refreshes collection and
auth metadata, verifies the current auth token key and token secret against
the authenticated record, checks the exact tenant ID and active membership and tenant status
using read-only queries. Identity metadata and the visible IDs
are read in the same read-only repeatable-read transaction. Strict RLS
executes the record-ID query using the existing RLS API-role path; a
nontranslatable strict policy is denied. A bounded authorization fingerprint
includes current membership identity/role, tenant and collection revisions
and credential revisions. The fingerprint does not replace the required
authoritative policy-generation lifecycle.

This uses full bounded re-evaluation (at most 5000 IDs) rather than filtering
historical tombstones. It is not a production-scale incremental changefeed.
The previous manifest must be retained only after the authorized response
was acknowledged; it must never be reconstructed from client-supplied IDs.
A later experimental store persists pending and acknowledged manifests separately.
Cursor/manifest transport integration and public full-record endpoints remain open.
A read reflects authorization at its transaction snapshot, not an
instantaneous revocation guarantee after that snapshot. Schema replacement,
capture integrity, authorization dependencies beyond this supported subset,
retention, restore/failover invalidation and large-baseline pagination
remain separate qualification gates. No existing HTTP routes, migrations,
bootstrap behavior or live production sync semantics have changed.

### Experimental schema lifecycle and transactional provisioning

The explicit Provision entry point installs the journal, registry and trigger
function in a single caller-owned transaction. It is suitable for a future
opt-in migration during quiescent maintenance, and is tested for full rollback.
No automatic system migration installs it yet.

Each attachment now has a database-generated UUID generation. Collection
save/delete hooks and direct record-table schema synchronization refuse
operations against a registered collection or relation. The guard is a
no-op when the experimental registry does not exist. Lifecycle operations
serialize using a registry lock acquired before source-table DDL. A trusted
owner must explicitly detach capture, change the schema, and reattach in a
controlled transaction. Reattachment generates a new generation and requires
a new baseline. Detachment rollback restores the old triggers and registration.
The visibility reader binds the external restore generation together with the
registered attachment generation and verifies the expected trigger function,
events and enabled state. Old manifests cannot be reconciled across a new
attachment generation.

This is deliberately fail-closed for application-managed collection changes.
Direct owner SQL DDL, schema/trigger tampering, restore and failover remain
trusted maintenance operations requiring separate invalidation controls.
The guard does not make arbitrary owner DDL safe, or enforce all lifecycle
dependencies outside the supported collections. Detached journal rows remain
internal pending retention policy; do not read a raw journal window across
generations. No public endpoint, automatic capture, or production migration
has been activated.

### Experimental retention reset and recovery boundary (not enabled)

History can be reset explicitly by a trusted owner in a fresh READ
COMMITTED transaction. ResetCaptureHistory rotates one attachment UUID and
deletes at most 10000 journal rows in that same transaction; zero deletes
nothing and only rotates the generation. Source records and other
collections are preserved. The operation serializes against journal
appenders and lifecycle changes. MVCC DELETE preserves older readers'
snapshots. Rollback preserves both the old generation and its history.
A reset invalidates outstanding checkpoints for that collection; it is
not seamless TTL compaction. No automatic pruning runs.

ReadBaselineIDs returns the attachment generation from its baseline
snapshot. ReadGenerationPage verifies the expected generation and reads the
fixed window in the same read-only repeatable-read transaction. A missing
or changed attachment requires a new baseline. The raw ReadPage primitive
remains for isolated qualification, not a safe external protocol.
Authenticate the baseline generation and server-issued snapshots in any
future cursor; never accept a raw client generation.

Restore and failover remain separate operational gates: keep a deployment
epoch outside the restored database, rotate it before admitting sync
traffic after restore or uncertain failover, validate physical relation
registrations and trigger identities (logical restores may change OIDs),
and require a new baseline. Attachment UUID rotation alone does not
protect against reverting the database to an older backup.
No automatic recovery orchestration, cursor transport integration,
transparent TTL retention or public endpoint is included.

### Experimental durable manifest acknowledgment (not enabled)

Explicit disposable provisioning creates a logged, owner-only manifest
stream table. Each server-generated stream is bound to a digest of the
authenticated generation, principal, tenant, collection and policy revision.
It holds at most one acknowledged and one pending identifier-only manifest.
Each manifest is bounded by the visibility limits and an 8 MiB encoded
payload ceiling. No record bodies or credential secrets are persisted.
Built-in RLS roles cannot access the table directly.

Staging locks the stream row, checks the last acknowledged ID, and commits
a pending delivery before returning its opaque acknowledgment ID. Only an
explicit matching acknowledgment promotes the pending manifest. Repeating
the latest acknowledgment is idempotent; stale or foreign IDs are rejected.
Concurrent staging of the same authorized identifier set reuses the pending
ID. A retry must use a fresh authorized read: if the visible set differs,
the pending response is not replayed and a new baseline is required.
The store cannot authenticate callers or establish that a client actually
received the response. The caller must derive fresh scope on every request
and must not use client-supplied visibility, scope or snapshots.

Streams expire 15 minutes after creation without sliding renewal. Explicit
bounded cleanup removes expired rows and skips locked rows. The initial store had no automatic cleanup or per-principal quota; the
qualification adapter below adds bounded admission. Durable record-body
response replay and default public routes remain unavailable. Future
production integration must use fresh authorization, bind a non-restored
deployment epoch, and handle client reset and lost responses.
The prototype provides transactional acknowledgment, not exactly-once
delivery or instantaneous post-snapshot revocation.

### Explicit qualification-only visibility HTTP adapter (V1)

BindExperimentalSyncVisibilityV1 registers three POST routes under
/api/realtime/sync/v1/visibility: open, pull and ack. NewRouter and the
normal server do not register them. A disposable harness must explicitly
bind one server-approved collection and external deployment/policy
revisions. Every request reauthenticates the actual user token and
rechecks tenant access and visibility; the X-Tenant-Id header is required.
Bodies are restricted to 4096 bytes and known fields. Responses are
non-cacheable. No raw snapshots, journal rows or record bodies are exposed.
The opaque stream and acknowledgment UUIDs are server-side state handles,
not a stateless encrypted cursor or proof of actual client receipt.

Open accepts an empty JSON object and returns a stream. Pull accepts
stream and the last acknowledged ackId (empty initially), returns
ackId, visible and removed. Ack accepts stream and the pending ackId.
A repeated pull is stable only while the authorized ID set remains
unchanged. Conflict or expiry requires a reset and replacement baseline.
The client must apply the entire identifier set before acknowledging.
This is NOT an incremental full-record sync API.

Admission is bounded to 4 streams per principal across scopes and 64
streams per database, enforced by a serialized PostgreSQL open operation.
Expired streams are removed during admission; the explicit bounded cleanup
helper also remains available. Each bound router permits 8 concurrent
requests with 15-second context deadlines. These are experimental limits,
not measured production capacity. No general per-request cluster rate
quota, background cleanup scheduler, encrypted snapshot cursor transport,
SDK contract, public default route or automatic migration is enabled.
Custom authorization/enrichment hooks, arbitrary policies, restore/failover
epoch orchestration and full-record consistency require separate work.

### Experimental JavaScript visibility client

The dependency-free reference client is in
`clients/js/experimental-sync-visibility.mjs`. It is not published as a
package and does not change the official PocketBase JS SDK. It uses the
qualification-only V1 visibility routes, not the legacy timestamp API.

Construct it with a trusted server origin, tenant, authenticated principal
label, approved collection label, current user token and a storage adapter.
Only HTTPS (or HTTP loopback for disposable tests) is accepted; redirects
are refused. The local namespace includes origin, principal, tenant and
collection. These labels are local storage boundaries, not authorization
claims; the server still authorizes every request.

The storage adapter MUST implement runExclusive(key, callback) across all
client instances sharing that storage, including tabs/processes. It gives
the callback load() and save(value); save must atomically and durably
replace the whole local state before resolving. Holding an uncommitted
storage transaction until the callback exits is unsafe. A null save clears
the namespace. The client does not ship a production browser storage or
locking implementation, and does not persist tokens. An application must
protect the local state, recreate the client when authentication changes,
and clear its previous namespace at logout.

Each sync() stages the entire authorized identifier set and pending ACK
locally before requesting ACK. A failed durable save prevents ACK. A lost
ACK response is retried from persisted state on the next call before any
new pull. A 401/403/409 clears the scoped local state and surfaces a reset;
429, transient failures and malformed responses do not advance the
checkpoint. No unbounded automatic retry or background polling runs.
Explicit clear() discards local state; abandoned server streams expire.

This is identifier visibility reconciliation, not full-record replication.
The returned array is a snapshot of the locally committed IDs. Fetching,
persisting and enriching record bodies, encrypted cursor transport,
record-version consistency and durable browser/React Native adapters
remain separate work. The protocol has no immediate revocation guarantee
between requests. Treat old local data as sensitive and synchronize again
before use where authorization freshness matters.

Unit tests under tests/sdk/js cover ACK ordering, local storage failures,
lost responses, reset handling, invalid deliveries, scope separation and
shared-storage serialization. They run as part of the existing SDK CI job.

### Experimental recovery qualification

Two focused regression tests exercise PostgreSQL backend termination and
application-node handoff. TestPostgreSQL_SyncJournalBackendTermination
terminates the specific backend of an in-flight transaction in a
disposable fixture. It checks rollback of the source change, journal row
and uncommitted acknowledgment, preservation of a previously committed
pending delivery, idempotent acknowledgment and pool recovery.
TestExperimentalSyncVisibilityV1NodeRecovery closes one application
instance after staging a delivery, resumes on an independent application
and pool, checks removal isolation, and rejects old handles after changing
the configured external epoch. Neither test represents a PostgreSQL host
crash or actual standby promotion.

For physical crash/restore/failover qualification, use an isolated
deployment, never the live database. Preserve the exact candidate SHA,
database version, configuration, workload and pre-fault checkpoints.
Exercise process loss before/after stage and ACK commits, immediate
PostgreSQL shutdown followed by WAL recovery, and a fenced standby
promotion with measured replication lag. Verify source/journal atomicity,
pending/ack state, RLS isolation, and reconnect behavior against an
independent expected-state inventory. Record RPO/RTO rather than assuming
zero loss for asynchronous replication.

A restore or uncertain promotion requires a maintenance fence on ALL
old application nodes, rotation of the external deployment epoch before
reopening requests, and a new baseline. A logical dump/restore can change
relation OIDs in the capture registry. The existing backup implementation
also deliberately omits object privileges. Therefore an operator must
validate registry mappings and trigger identities against the restored
catalog, re-establish and verify restricted-role ACLs (including function
EXECUTE), and explicitly repair/reprovision capture before admitting
traffic. Do not copy old relation OIDs or trust old manifest handles.
Automatic recovery fencing, logical-restore repair and actual PostgreSQL
host crash/standby qualification are not implemented or certified here.

### Bounded load regression and remaining qualification gates

TestPostgreSQL_SyncJournalBoundedLoad uses only a disposable test database.
It inserts 5000 rows in an uncaptured control table and an equivalent
captured table, verifies the complete 5000-ID baseline, traverses all
5000 journal entries in ten 500-entry pages, and checks each identifier
exactly once. Eight competing opens across two connection pools must
admit four streams and reject four for a single principal. Four streams
then stage and acknowledge two complete identifier sets, including a
known removal and replacement. The test verifies committed manifest
state and reports microsecond timings for bulk insert, baseline, page,
stage and acknowledgment. Timings have no pass/fail latency threshold.
CI requires an explicit pass under the race detector on PostgreSQL 17
and 18 and preserves the raw JSONL output.

These are deliberately small synthetic database-level measurements:
one bulk insert per table, ten page samples and eight stage/ACK samples.
Fixed execution order, shared CI hardware, race instrumentation and
synthetic visibility exclude these results from formal performance claims.
The test does not measure public HTTP authorization latency, SSE delivery,
record-body synchronization, CPU/RSS peaks or actual standby promotion.

For independent qualification, pin the exact candidate commit/tree,
disposable environment, tool versions, PostgreSQL settings and workload.
Run matched capture-disabled/enabled write trials with randomized or
alternating order, warmups and at least three measured trials. Measure
committed writes per second, p50/p95/p99, CPU, memory, WAL bytes, journal
and manifest relation sizes, lock waits, and reconnect/ACK error counts.
Exercise authorized HTTP pull/ACK with both ordinary and strict RLS,
multiple principals and nodes, sustained churn and quota saturation.
Reconcile every expected source change and visibility set independently;
zero missed or duplicate changes and zero cross-tenant disclosures are
mandatory. Physical crash, restore, fenced standby promotion and measured
RPO/RTO remain required. Agree on numeric performance budgets before
formal measurement; do not invent or relax thresholds from CI timings.

The cold-node authorization reader now checks the exact tenant ID and
active membership in its read-only snapshot without invoking lazy IAM DDL.
Missing rows or tables fail closed. The recovery regression exercises
cold-node denial and revocation as well as successful handoff.

The current prototype is restricted to identifier visibility. Full-record
replication, durable browser storage, external epoch fencing automation
and production rollout are still open. No CI result or self-review
constitutes independent A11 acceptance or authorization to retry M07-A.

### Isolated physical PostgreSQL crash regression

The opt-in `TestPostgreSQL_SyncJournalPhysicalCrash` creates its own disposable
PostgreSQL 17 or 18 container with a loopback-only random port and durable
settings. It does not accept an existing database URL or container ID. The test
uses a non-superuser owner, commits a captured source row and two manifest
streams (one pending, one acknowledged), and kills the newly created container
with SIGKILL during an uncommitted source write and ACK promotion. Restart of the
same container must demonstrate exit 137, a changed postmaster start time and
PostgreSQL automatic recovery. It checks exact source and journal contents,
pending delivery identity, repeated ACKs and a new post-recovery write. CI runs
it explicitly on both database versions and retains JSONL evidence. The observed
crash-to-reconciliation duration and zero fixture losses are diagnostic only;
no formal RPO/RTO budget or independent certification is implied. This is a
container process crash with retained storage, not host/power loss, disk loss,
backup restoration, standby promotion or a production qualification campaign.

### Isolated physical standby promotion regression

The opt-in `TestPostgreSQL_SyncJournalStandbyPromotion` uses an independent
Docker network, a fresh primary and a physical `pg_basebackup -R -X stream`
standby. It verifies streaming and read-only recovery, commits source and
manifest state after the base backup, and requires the standby to replay a
measured primary WAL flush LSN before fault injection. The primary is killed
and removed with its anonymous storage before promotion; the old endpoint
must be unreachable. The promoted node must preserve the exact source,
journal and manifest state, excluding an uncommitted source mutation.

The test supplies a new epoch scope, requires old stream and ACK rejection,
and verifies a fresh baseline, idempotent ACK and post-promotion capture.
No old journal snapshot window is reused across the timeline change.
CI retains JSONL on PostgreSQL 17 and 18. The measured fence-to-reconciled
duration and zero losses at the deliberate catch-up barrier are diagnostic,
not a general RPO/RTO guarantee. This fixture does not establish automatic
failover, distributed fencing under network partition, application-node
routing, disaster recovery, or production readiness. Epoch rotation is
externally simulated; it is not a distributed epoch authority.

### Matched capture performance diagnostics

`TestPostgreSQL_SyncJournalMatchedPerformance` runs in its own PostgreSQL
17/18 container, with durable commits, a non-superuser role, and autovacuum
disabled for this bounded fixture only. It compares identical inserts with
and without transactional capture at concurrency 1 and 8, in AB/BA order
with fresh source tables and 16 warm-up transactions per phase. Each of the
eight measured phases contains 256 autocommitted inserts of a 128-byte
payload. Exact source IDs, payloads, total counts and journal rows must
reconcile. It records nearest-rank P50/P95/P99/max, elapsed time, TPS, WAL
insert-LSN delta, cgroup v2 CPU usage delta and memory endpoints plus
container-lifetime peak. CPU counters include measurement overhead; WAL is
cluster-wide within the dedicated container; memory is not per-phase RSS.
Shared caches, sequence allocation and cumulative journal growth remain
possible confounders. CI saves raw Go JSONL and prints phase metrics.

The existing benchmark baseline supplies HTTP and SSE diagnostics, while
the crash and promotion tests supply bounded recovery observations. These
are not a matched pre/post security-revision comparison, a dedicated VPS
campaign, sustained load certification, or an approved performance budget.
Formal acceptance requires a frozen workload, matched environment, approved
numeric budgets and independent review before execution. No production
authorization follows from these diagnostic results.

### Matched authenticated realtime revision diagnostics

The same test fixture is run on the pinned pre-remediation revision
`80fdc2be8cd00cbc3ccab199bed691284ce72285` and the candidate in AB/BA order on the
same PostgreSQL matrix runner. Each run owns a fresh fixture database and
uses real authenticated tenant members, 16 authorized subscribers and
8 forbidden (foreign tenant or guest) subscribers. The workload measures
64 committed creates after 8 warm-up events and validates every expected
record identity and tenant, with no unexpected deliveries observed.
P50/P95/P99/max and active event rate describe model-save-to-broker-drain
time, not SSE socket latency or sustained HTTP RPS. Direct subscriber
registration excludes the HTTP authentication handshake; real database
authorization and rule checks remain in the broadcast path. The historical
revision is only executed in disposable CI fixtures, never deployed.
No performance threshold, production security certification, or VPS
qualification is asserted. Raw JSONL and exact revision/fixture provenance
are preserved in CI.

### Dedicated host diagnostic campaign (not formal qualification)

The opt-in `scripts/audit10-vps-diagnostics.sh EXACT_HEAD 17|18` requires an
explicit `AUDIT10_DISPOSABLE_HOST=YES` declaration, a clean exact checkout,
the historical ancestor present locally, a local cgroup-v2 Docker socket
and no running containers at preflight. The operator must independently
confirm exclusive non-production host use and sufficient resources.
Run the majors sequentially. Each run creates a fresh evidence directory
outside the checkout and uses only newly created disposable containers.

The longer diagnostic profile measures 16,384 inserts per capture phase
and 2,048 events per authenticated fanout arm (AB/BA), plus bounded crash
and standby promotion observations. Default CI sample sizes remain unchanged.
The runner checks explicit test passes and metric cardinalities, retains
raw logs and source/image provenance and hashes the evidence. It does not
evaluate approved SLOs, measure sustained open-loop SSE traffic, or certify
peak memory per phase. No production or M07-A retry authorization follows.
The larger sample counts are proposed diagnostic workload choices, not
owner-approved performance acceptance budgets.

### Pre-VPS hardening

The runner fails closed on Docker inspection errors, uses the exact Linux x86-64
image configuration IDs observed in CI, strips inherited application/test/PG
configuration, and labels disposable resources for scoped cleanup. A longer
capture deadline is used only for explicit extended samples. The evidence
verifier uses explicit exceptions, not Python assertions. Physical crash recovery
compares the persisted ACK and pending payloads before any retry. These changes
remain diagnostic and require CI and dedicated-host preflight before use.

The default VPS profile is now `preflight` (256 inserts per phase, 64
fanout events per arm); `AUDIT10_PROFILE=extended` selects the longer
profile. Both use explicit metric validation and reject failed cleanup.
The local operator lock coordinates invocations by the same user only;
exclusive host operation remains an external requirement.

Authenticated record fanout now combines the current auth lookup with a
fresh active membership and tenant predicate in a single SQL statement
per authorization check. Both preparation and final delivery still check
independently. This does not provide an atomic SSE wire revocation fence.

The preflight found a functional regression in the mounted broadcast and
presence endpoints. Restore them using the versioned `rt_ephemeral_v2`
cluster topic, exact tenant scopes and fresh recipient authorization.
Legacy cluster topics are not accepted; mixed-version nodes cannot
exchange ephemeral events. Tenant-scoped senders require active membership.
Public unscoped broadcasts remain possible, but are delivered only to
unscoped subscribers. Presence requires an authenticated registered
client matching the request's identity, tenant and subscription. Guest
presence is no longer allowed because session IDs are disclosed in
presence snapshots. Presence snapshots are node-local, not a globally
consistent roster; queued messages and network delivery are not fenced
atomically with database revocation.

The candidate-only concurrent fanout fixture adds eight separately
identified authorized clients, four forbidden clients, four writers and
an exact per-client event-ID reconciliation. The extended profile paces
1,200 events at 20/s (nominally 60 seconds); the preflight uses 40 events.
This is a bounded in-process broker diagnostic, not an SSE/network SLO
or a maximum-throughput test. A separate disposable hosted-runner workflow
executes the complete preflight wrapper on both PostgreSQL majors before
any owner VPS run. Its result is not a dedicated VPS qualification.

Presence state is bound to a private digest of the exact authentication
collection, record and token generation; the digest is never serialized.
A previously tracked state is excluded after token rotation and subsequent
reauthentication unless tracked again. The local presence mutation path
serializes prospective snapshots and rejects oversized envelopes (6,000
bytes, including framing) before changing stored state. Both local and
cluster broadcast use the same limit. A rejected request leaves the local
roster intact. Cluster delivery remains best-effort, not an atomic
cross-node transaction or a globally merged presence view.

### AUDIT-10 independent findings remediation (bounded)

Required SSE coverage rejects absent clients or empty evidence, and custom
thresholds cannot weaken the workload-derived coverage floors. Committed
create/update hooks notify peer nodes even if the replay journal insert fails;
the failure is logged and counted separately. This restores live delivery,
not historical replay completeness: a durable gap fence is still required
for a formal replay guarantee. Deletes of absent records are idempotent
only for a superuser or an unscoped collection with unconditional delete
permission. Other absent records remain generically rejected pending a
reviewed durable authorization-receipt design. Auth mail admission rejection
is explicitly logged; the public 204 remains intentionally non-enumerating
and does not promise scheduling or delivery. Rejected admission does not
set a cooldown; verification send errors do not set a successful-send
cooldown. These contract choices require independent review.

### Legacy replay durability and opt-in delete receipts

The migration converts the legacy `_realtime_events` table to LOGGED. This
requires an exclusive lock and rewrite; no production migration is authorized.
A durable per-collection watermark records observed hook insert/snapshot
failures. Replay and timestamp delta requests spanning that watermark fail
closed rather than returning a known incomplete history. Timestamp deltas
also reject windows beyond the five-minute retention period. The watermark
is checked before and after reading. In hooks mode, after commit the writer
attempts to persist the replay row before local fan-out or cluster
notification. On journal failure, create and update still have best-effort
live delivery after the gap-marker attempt. A local delete still requires
its pre-delete authorization and post-commit session check; a remote delete
requires the stored snapshot.

The journal write is not atomic with the application mutation. A crash
before recording an event or a gap, direct SQL writes, and failure of the
gap write itself remain outside this guarantee. Exact cursor identity fixes
the mismatch between journal publication time and the time a live frame
was prepared. It does not prove commit order or that earlier journal rows
reached the client. Concurrent publishers or fan-out can still reorder
frames across a disconnect. Journal-before-fan-out and duplicate suppression
do not establish concurrent replay completeness. The experimental transactional
Journal is distinct.

The opt-in qualification observer remains disabled in normal deployments.
Only on isolated qualification servers, set
`RUXBASE_REALTIME_QUALIFICATION_OBSERVER=true` before starting the stock
server to bind the superuser-only observation route. Never enable it on
production or use production credentials for qualification. When bound, it
records pre-subscription resync frames at the SSE writer.
It does not export subscription query options, which can contain credentials;
a redacted observation cannot prove completeness for qualification.

Authenticated delete requests may opt into `mutationId` (16–128 ASCII
letters/digits, hyphen, underscore). The original successful authorized
mutation and hashed receipt commit in the same transaction. A retry checks
current auth generation, tenant membership, collection and rule, exact
mutation parameters and the reserved principal/key. It acknowledges the
original operation before loading any record and cannot delete a recreated
record with that key. Unknown scoped keys do not authorize an absent record.
Keys are reserved durably; there is intentionally no automatic receipt
purge yet, pending a reviewed retention/capacity policy. Clients must use
a fresh unique key for a new operation. The migration rejects automatic
rollback that would discard receipts. These decisions require owner and
independent DBA review before deployment.

The physical crash and fenced-promotion fixtures now exercise the exact
realtime durability migration implementation, starting with an UNLOGGED
legacy table containing a pre-migration row. They check table persistence,
API-role denial, exact committed replay/gap/receipt values, and absence of
uncommitted rows after recovery and promotion. The evidence validator
requires `legacy_durability_verified=true` in both observations. This tests
storage and transaction durability, not atomic capture of every application
write. The existing experimental transactional capture remains separate.

### AUDIT-10 architectural decision proposal: atomic capture boundary

Status: PROPOSED; independent architecture/DBA/owner approval required.
No default API, replication source, capture attachment or bootstrap change
is made by this proposal. The legacy hook-based replay path remains
best effort with observed-gap detection, not a complete durable stream.

Prefer the existing transactional Sync Journal for a future bounded
opt-in capture cohort instead of installing a second general-purpose
trigger pipeline that duplicates legacy hooks. `syncjournal.Provision`,
`AttachCapture`, `GuardCollectionChange` and `DetachCapture` already
provide explicit maintenance lifecycle primitives. The internal
`ReadExperimentalSyncVisibility` adapter accepts only captured base
collections with a tenant text field and empty ListRule, canonical human
users, fresh membership and the authoritative generation/policy revision.
It is identifier-only, not a legacy replay/API implementation.

Before any integration is authorized:

1. Approve the restricted collection and principal scope, and define the
   compatibility contract (no silent substitution for legacy timestamps).
2. Use an exclusive maintenance boundary, verify role/trigger identity,
   establish a consistent baseline, bind a new generation, and invalidate
   old cursors. Never interpret an old timestamp as a Journal cursor.
3. Keep live notifications separate from durable changes. Test direct SQL,
   hook writes, transaction rollback, commit-order inversion, schema and
   policy changes, token rotation and tenant removal against exact windows.
4. Define retention, capacity and promotion epoch ownership; test physical
   crash, fencing, replay and ACK retries and reject expired generations.
5. Obtain independent review of the full lifecycle, then compare matched
   performance using approved budgets before expanding the cohort.

Alternative: make legacy event storage atomic for every eligible collection.
This needs collection DDL lifecycle, nonduplicating hook/WAL routing,
current snapshot authorization, commit-consistent cursors and migration
compatibility; merely wrapping a post-commit insert in a transaction or
changing UNLOGGED to LOGGED is insufficient. Do not claim this alternative
is implemented. Acknowledged storage durability does not prove atomic
legacy capture or delivery. Until a reviewed implementation exists or an
explicit scope decision is approved, the atomic capture gate remains OPEN.

The physical durability fixture also forces a late installation failure
and verifies the original table remains UNLOGGED, the preexisting row
survives, and the gap table was not partially installed before retrying
successfully. This is transactional DDL rollback, not approval of a
production downgrade after deployment.

The explicitly bound visibility V1 adapter re-reads the authorized snapshot
after staging a pull and before returning identifiers. Scope or visible-set
changes fail closed. This reduces the stale snapshot window while waiting
on a manifest lock, but cannot atomically fence an HTTP response against
concurrent revocation. The restricted cohort regression compares exact
journal windows and authenticated visibility across direct SQL writes,
inverted commit order, rollback and explicit capture reattachment. No
default route or global legacy capture is enabled by these changes.
