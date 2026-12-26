## Unreleased

- Fixes: concurrent record updates no longer overwrite each other. An API update
  writes only the changed columns and applies `+`/`-` modifiers on the stored
  value; auth confirmations and session revocation no longer save the whole record.
  The API rules and the tenant relation check also apply to the values that the
  modifiers produce at write time, and only a proven email is marked as verified.
- Fixes: a record can't be saved with a reference to a record that is being
  deleted, and cascade deletes no longer overwrite concurrent changes of the
  related records.
- **Status code change:** an update of a record that is deleted during the request
  answers `404` instead of `200`. See
  [concurrent writes](docs/COMPATIBILITY.md#concurrent-writes).
- **Status code change:** a login token or service account key that can't be checked
  because the database lookup failed is answered with `503` instead of `401`.
- **Status code change:** record create, update, delete and batch requests that fail
  with a database connection, pool or timeout error answer `503` instead of `400` or
  `404`. The write may still have been stored if the connection was lost at commit.
- Files: after a commit with an unknown outcome the new files are kept and logged,
  instead of being deleted from a record that may have been stored.
- Logs: when a log batch can't be stored, its errors are printed to stderr (bounded,
  message and error only, with common credential formats and query strings removed).
- Operations: the `db_pool_wait` alert follows the waits since the previous check, and
  `withinServerBudget` counts the running nodes, the reserved delete-check pool and the
  reserved server connections.
- Fixes: the HTTPS redirect listener error is logged; a database failure in a realtime
  back-relation check is no longer treated as a denial; a timed out batch waits for its
  running request before the rollback hooks run.
- **Action required:** SQL RPC functions are resolved by schema and name. An exposed
  function with overloads stops being callable, and a name in several schemas runs the
  registered one instead of the one found by `search_path`. Run the read-only
  [upgrade check](docs/OPERATIONS.md#check-exposures-before-and-after-upgrading) first.
- Operations: unread values raise `metrics_unavailable` and their Prometheus series are
  omitted instead of showing zero. `GET /api/ops/capacity` fails instead of assuming a
  connection limit.
- Starters: the list stays in sync across windows, a revoked session signs out, and typed
  form values are cleared when the identity ends.
- SQL Console: read-only browser of table and function metadata, with search,
  extension ownership, schema-qualified foreign keys and copyable names. The
  dialog covers the `public` schema.
- Getting started: the first-superuser link prints a local address instead of
  `0.0.0.0`, and `ruxbase-doctor` explains why a check failed.
- SQL RPC: the function list returns an error when the registry can't be read,
  instead of showing exposed functions as not exposed.
- Backups: files deleted or replaced while a backup is running stay in the archive,
  and such changes or a finishing upload no longer make the backup fail.
- Backups: a failed backup leaves no partial archive or database dump in `pb_data`.
- Restore: the old data files are deleted only after the new ones are in place. If the
  file step fails, keep the app stopped and run the restore of the same backup again.
- Local storage: uploaded files and local backups are synced to disk before they are
  reported as stored, which adds some time to every write.

## Ruxbase v0.43.4

- Security: realtime delete events and delta sync fail closed: a deleted record whose access
  can't be established is not delivered or listed, the client is asked to
  resynchronize (`PB_RESYNC_REQUIRED` `delete_unverifiable`, or `409`). This
  affects rules that read related data, and records changed by the deleting
  transaction before their removal.
- **Client action required:** reload the collection on `PB_RESYNC_REQUIRED` and on
  every reconnect (see the
  [Realtime client migration guide](docs/REALTIME-MIGRATION.md)).
- Delta sync checks and lists deleted record ids from one database snapshot.
- Expanded records, enrich hooks and the subscriber's identity of a delete event
  are read from the state before the delete on the deleting server. Where that
  state is not available for a collection with enrich hooks, and for records that
  the deleting transaction changed (auth collections, or with enrich hooks), the
  delete event has only `id`, `collectionId` and `collectionName`.
- Create and update events of auth collections and of collections with enrich
  hooks carry the current stored record. A version that was already replaced or
  deleted is not sent, so several quick updates can arrive with the same content.
  Enrich hooks should not write or be slow, and fields that must stay secret
  should be `hidden` fields.
- Replication source on PostgreSQL 18: tables with stored generated columns,
  including search fields, accept updates and deletes again. Operator-prepared
  publications need `publish_generated_columns = stored` (see docs/REALTIME.md).
- Performance: recovers the realtime delivery throughput of signed-in subscribers
  lost in v0.43.3.
- Upgrade: a system migration replaces the realtime capture trigger function.
  Upgrade all instances together, older instances ignore the new capture mark.

## Ruxbase v0.43.3

- Security: realtime event delivery now applies the collection access rules to record
  content more strictly. See the security advisory of this release.

Synchronized with upstream PocketBase `v0.43.3`. The file handling security fix of
PocketBase v0.43.2 and v0.43.3 already shipped in Ruxbase v0.43.1.

- Superuser realtime subscription filters can use hidden fields, also for events
  from other instances. Other clients still cannot.
- `record.GetUnsavedFiles(field)` always returns a list, also for JS hooks.
- Updated `golang.org/x/crypto`, `image`, `net`, `sys` and `text`.
- Realtime: when another instance cannot load the stored copy of a deleted record, clients
  now resynchronize on reconnect instead of silently missing the delete.

## Ruxbase v0.43.1

The first public release of Ruxbase. Upstream PocketBase changes are listed in the sections below.

- Security: fixed outdated collection access rules remaining in effect after a change
  ([GHSA-wx6v-3q45-8q4w](https://github.com/ruxbase/ruxbase/security/advisories/GHSA-wx6v-3q45-8q4w), High).
- Security: ported the file handling fix of PocketBase v0.43.2, with its v0.43.3 correction.
  File operations of a new record now require a valid and unused record id.
- Updated `golang.org/x/net` to v0.64.0 (GO-2026-7051); release binaries are built with Go 1.27.5
  without build-machine paths and ship third-party license texts.

- Realtime: a record write made by a hook during live delivery no longer deadlocks the node, and a slow delivery no longer delays writes beyond the two second bound.

- Realtime: deleting, recreating and deleting one record id again no longer loses the second delete event.

- Realtime: a delete inside a transaction no longer queries on the transaction
  connection for several subscribers at once.

- Realtime: many simultaneous deletes with subscribed clients could use up every
  database connection and stall the server. The access checks of a delete now use up
  to 4 additional connections per instance and time out after 10 seconds, after
  which the affected clients reconnect.

- Realtime: a transaction that deletes a record id, creates it again and deletes it
  again now announces both deletes to the subscribers its rules allow.

- Realtime: concurrent deletes of one record id no longer race on a subscriber's prepared messages.

- Realtime: a resume subscription forwarded to another node now waits for the replay, and answers 503 instead of an unknown client 404 when it times out.

- Realtime: other tenants' records, and subscription filters or request values that cannot be evaluated, no longer force a client to resynchronize.

- Synchronized upstream PocketBase fixes and features from `v0.40.6` through
  `v0.42.3` (`ganigeorgiev.com/pocketbase/pocketbase`):
  - **Security & API:** Added `rejectUnknownToken` global middleware returning
    `401` on unknown/expired `Authorization` tokens (preserving Ruxbase Service
    Account `rx_svc_...` principals); lowered default `PB_THUMBS_MAX_SOURCE_PIXELS`
    to `100<<20` with env configuration hint; upgraded external dependencies
    (`ganigeorgiev.com/*`, `goja`, `mimetype`, `golang.org/x/*`, and importer
    `modernc.org/sqlite v1.62.0`).
  - **Core, Storage & Mailer:** Added `core.App.CountLogs()`, `hook.Event.Extra`,
    `ServeEvent.StartBannerFunc`, S3 `CompleteMultipartUpload` HTTP 200 XML
    `<Error>` detection, benign client-disconnect `INFO` request logging,
    hex encoding optimization in `tools/security`, and Sendmail/SMTP empty HTML
    & `Message-ID` fixes (excluding SQLite log `VACUUM` / `PRAGMA` cleanup).
  - **Realtime & OAuth2:** Relaxed realtime subscription IP checks with
    `@oauth2` fallback IP validation (`RealtimeOAuth2SubscriptionClientIPKey`).
  - **Admin UI & SDK:** Updated PocketBase JS SDK to `^0.29.0` (UI and SDK test
    suite), removed `dprint` build dependency, added vendored font `README.md`
    notices (`ibm-plex-sans`, `ibm-plex-mono`, `remixicon`), sortable OAuth2
    provider reordering, `.jxl`/`.webm` preview support, logs chart Y-axis
    scaling, and 401 `authStore` fallback handling.
- Added automated daily PocketBase release monitoring workflow and
  upstream synchronization governance ledger/ADRs.
- Synchronized upstream PocketBase `v0.43.1` (14 upstream commits beyond the
  `v0.42.3` baseline; 63 cumulative in the ledger): context API migration
  (`app.WithContext`), hidden-relation expand authorization fix, OAuth2
  redirect handler refactor, dependency updates (`dbx v1.14.0`,
  `modernc.org/sqlite v1.64.0`, `golang.org/x/*`), preserving PostgreSQL
  transactional capture, tenant isolation, strict RLS and cluster behavior.
  See `upstream/ledger/v0.40.6-to-v0.43.1.json` (issue #83).

- New `search` field type for the full text search of the text fields of a
  collection (a generated `tsvector` column with a GIN index, always in sync
  also for the SQL changes), with the word stemming of a Postgres text search
  language. Filter with `field ~ 'words'` (web search syntax: phrases, `or` and
  `-word`) and sort by relevance with `-@textRank(field, 'words')`. See
  [SEARCH.md](docs/SEARCH.md).
- Fixed the first records query of each database connection failing after a
  collection field change ("cached plan must not change result type"): the query
  is retried (outside of a transaction).

## v0.43.1

- Disallow expand of hidden `relation` fields for non-superusers.
    This was reported as security issue by LLM bot but it is treated as regular bug fix because it has little to no implications _(we already require the user to satisfy the View API rule of the related collection on expand enriching)_.
    The new extra checks simply prevent exposing that X is related to Y via hidden `relation` field for the case when the user has access to both records.
    ⚠️ The fix required minor breaking change to the definition of the last optional custom function argument of `app.ExpandRecord(record, expands, optFetchFunc)`/`app.ExpandRecords(records, expands, optFetchFunc)`:
    ```go
    // old
    optFetchFunc func(relCollection *core.Collection, relIds []string) ([]*Record, error)

    // new (you can access the related collection via relField.CollectionId)
    // note that for back-relations relField is a "fake" field constructed only for the expand
    optFetchFunc func(relField *core.RelationField, relIds []string) ([]*Record, error)
    ```

- Fixed UI logs "Load more" overlap on heavy logging.

- Bumped `modernc.org/sqlite` to 1.64.0 _(minor performance improvements)_.

- Bumped `golang.org/x/*` dependencies and use Go 1.27.5 to generate the prebuilt binaries since it has some [minor security fixes](https://groups.google.com/g/golang-announce/c/m-SiZ8ZdQyI/m/aUSQXs10AQA) _(mostly resource exhaustion related)_.


## v0.43.0

- Added new `app.Context()` and `app.WithContext(ctx)` methods to normalize how `context.Context` is passed to the `core.App` related methods ([#8374](https://ganigeorgiev.com/pocketbase/discussions/8374)).
    ⚠️ To avoid duplication and ambiguity, the following minor breaking changes were introduced:
    ```
    // removed core.App methods
    app.DeleteWithContext(ctx, m)            -> app.WithContext(ctx).Delete(m)
    app.AuxDeleteWithContext(ctx, m)         -> app.WithContext(ctx).AuxDelete(m)
    app.SaveWithContext(ctx, m)              -> app.WithContext(ctx).Save(m)
    app.SaveNoValidateWithContext(ctx, m)    -> app.WithContext(ctx).SaveNoValidate(m)
    app.AuxSaveWithContext(ctx, m)           -> app.WithContext(ctx).AuxSave(m)
    app.AuxSaveNoValidateWithContext(ctx, m) -> app.WithContext(ctx).AuxSaveNoValidate(m)
    app.ValidateWithContext(ctx, m)          -> app.WithContext(ctx).Validate(m)
    app.CreateBackup(ctx, name)              -> app.WithContext(ctx).CreateBackup(name)
    app.RestoreBackup(ctx, name)             -> app.WithContext(ctx).RestoreBackup(name)

    // removed hook events Context field
    core.ModelEvent.Context      -> removed in favour of core.ModelEvent.App.Context()
    core.RecordEvent.Context     -> removed in favour of core.RecordEvent.App.Context()
    core.CollectionEvent.Context -> removed in favour of core.CollectionEvent.App.Context()
    core.BackupEvent.Context     -> removed in favour of core.BackupEvent.App.Context()

    // miscellaneous
    forms.RecordUpsert.SetContext(ctx)                -> removed and uses the app context
    core.PreValidator.PreValidate(ctx, app)           -> core.PreValidator.PreValidate(app)
    core.PostValidator.PostValidate(ctx, app)         -> core.PostValidator.PostValidate(app)
    core.Field.ValidateValue(ctx, app, record)        -> core.Field.ValidateValue(app, record)
    core.Field.ValidateSettings(ctx, app, collection) -> core.Field.ValidateSettings(app, collection)
    core.RecordInterceptor.Intercept(ctx, app, ...)   -> core.RecordInterceptor.Intercept(app, ...)

    // (very unlikely) because when a custom app context is set we wrap the DB builders,
    // if you have somewhere in your Go code that do direct type assertions against
    // the dbx.Builder interface you can use the new Unwrap() method to ensure that
    // it always resolves to the underlying *dbx.DB/*dbx.Tx value:
    app.ConcurrentDB().(*dbx.DB) -> app.ConcurrentDB().Unwrap().(*dbx.DB)
    ```

- Added `new TimeoutContext(sec, [parentCtx?])` JSVM binding so that it can be used with `$app.withContext(ctx)`.

- Refactored the "All-in-one" redirect processing to more gracefully handle client IP address changes during OAuth2 auth.
    _This is related to [#7758](https://ganigeorgiev.com/pocketbase/discussions/7758) and now instead of throwing an error, in case of a difference between the IP that started the OAuth2 auth and the IP that finalized it, we now show a confirmation page to ask the user if they want to proceed or cancel the authentication entirely._

- Changed the internal JOIN alias concatenation delimiter to prevent accidental collisions with the collection and field names _(thanks D.Wu for reporting it)_.

- Other minor changes (bumped `golang.org/x/*` dependencies, fixed the search dropdown width to avoid layout jumps, added `noscript` tag, etc.).


## v0.42.3

- Increased the auto `VACUUM` deleted logs threshold to 50k to avoid unnecessery running too often.

- Explicitly check for error body in the [S3 CompleteMultipartUpload call](https://docs.aws.amazon.com/AmazonS3/latest/API/API_CompleteMultipartUpload.html) because chunks post-processing can still fail even with 200 responses.

- Added `write error: client disconnected` to the benign log errors list.

- Added `.webm` to the UI video extensions list.

- Changed the OAuth2 redirect failure logs from DEBUG to WARN level for better visibility.

- Relaxed the extra IP realtime check to allow subscription requests for a single client to originate from different IPs ([#7758](https://ganigeorgiev.com/pocketbase/discussions/7758#comment-7ccdsr6gi1nd0y3)).
    _Note that authenticated realtime subscribers are still protected from bruteforce subscription change attempts because we still enforce a same auth requirement._
    _Since v0.38.2 realtime connections are also restricted to max 30min by default no matter whether they are idle or not forcing the client id to reset on reconnect which further makes such enumaration related attacks very unlikely._
    _You can technically also completely disable all realtime IP checks as shown in the related discussion but I'd advice against doing that unless you have a very good reason._

- Bumped `golang.org/x/*` dependencies.


## v0.42.2

- Fixed another UI regression causing wrong redirect page on OAuth2 success ([bugstage#14](https://ganigeorgiev.com/bugstage/discussions/14)).


## v0.42.1

- Fixed superuser UI regression as a result of the extra `Authorization` checks in v0.42.0 ([#8368](https://ganigeorgiev.com/pocketbase/discussions/8368)).


## v0.42.0

- Allow previewing JPEG XL images (`.jxl`) in the superuser UI.
    _Note that there is no thumbs support for JPEG XL yet._

- Allow reordering the configured OAuth2 providers in the UI _(mostly for the `listAuthMethods()` response)_.

- Added helper `app.CountLogs()` query method.

- Auto run `VACUUM` for the `auxiliary.db` after deleting more than 20k logs [#7854](https://ganigeorgiev.com/pocketbase/discussions/7854#comment-8lea6s7xy8x4abs).
    _It runs as part of the `__pbLogsCleanup__` cron job and it is an extra optimization to more eagerly free up unused disk space after large logs rotation._

- Fixed logs chart y-axis overlap when numbers with more than 5 digits are shown.

- Replaced `fmt.Sprintf("%x")` with the slightly more performant `encoding/hex.EncodeToString()`.

- Added guard for a `cron.Stop()` race in case it happens to be called right before the ticker initialization _(unlikely to trigger in real usage)_.

- Allowed the `update/Config.Channel` field to be optional so that it can be configured to fetch the latest release from any of the repo release channels.

- Added a global middleware to reject with 401 unknown or expired `Auhorization` tokens so that client-side apps can more easily handle auth state changes _(e.g. invalidating session screens after the user has changed password on another device)_. As a side-effect this also enables practically any endpoint, not just `authRefresh()`, to be used as a very rudimentary auth token verification.
    _⚠️ For most applications this should be a none breaking change but note that previously such `Authorization` header values were silently ignored to allow custom token handling because pre v0.23 middlewares didn't have a way to control the execution priority. Now this global middleware acts as a catch-all fallback and applies as latest as possible and only if `e.Auth` is not already loaded._

- Log harmless mid-response network errors with level `INFO (0)` ([#8361](https://ganigeorgiev.com/pocketbase/discussions/8361)).

- Bumped `modernc.org/sqlite` to 1.62.0 _([SQLite 3.54.1](https://sqlite.org/src/timeline?from=version-3.54.0&to=version-3.54.1&y=ci) and other minor fixes)_.

- Bumped `golang.org/x/*` dependencies and use Go 1.27.4 to generate the prebuilt binaries since it has some [minor security fixes](https://groups.google.com/g/golang-announce/c/iY8TY0wWgbM) _(none of them are critical for PocketBase but nevertheless it is advised to update)_.


## v0.41.1

- Added missing license info to the vendored fonts ([#8352](https://ganigeorgiev.com/pocketbase/discussions/8352)).

- Bumped `golang.org/x/net` since it has some [minor security fixes](https://groups.google.com/g/golang-announce/c/sqrs2vTx_Xs).

- Other minor fixes (readme broken link fix, updated npm dev deps to silence security reports, etc.).


## v0.41.0

- ⚠️ Migrated the Go module from GitHub to the new host `https://ganigeorgiev.com`.
    To migrate your existing Go projects:
    - replace all occurances of `https://ganigeorgiev.com/pocketbase/` with `https://ganigeorgiev.com/pocketbase/` in your `.go` source files
    - replace the pocketbase `require` statement in your `go.mod` with `ganigeorgiev.com/pocketbase v0.41.0`
    - run `go mod tidy`

    If you are maintaining a Docker image that relies on a predictable download release URL, you can use:
    `https://ganigeorgiev.com/meta/pocketbase/pocketbase/download/{releaseTag}/{filename}` _(it redirects to the actual API file URL)_.

- Added `Extra` map field to all hook events to allow sharing arbitrary data between non-record hook handlers.

- Added `ServeEvent.StartBannerFunc` field to customize the default startup console message.

- Replaced the tree-like console characters with simple `>` in the startup console message since a user reported poor font rending.

- Changed the default value of the recent `PB_THUMBS_MAX_SOURCE_PIXELS` limit to `100 << 20` since the old `250 << 20` was unnecessery too high _(there will be a warning log if it is ever exceeded and we can further adjust based on the reported use cases)_.

- Minor mailer fixes for [#7871](https://github.com/pocketbase/pocketbase/issues/7871):
    - (SMTP) skip `Message.HTML` multipart assignment if empty
    - (`sendmail`) set `Content-Type:text/plain` instead of `text/html` if the `Message.HTML` field is empty _(`multipart/mixed` and attachments support for the sendmailer will be further evaluated in the future)_
    - (`sendmail`) set a random `Message-ID` and load the custom user provided mail headers for consistency with the SMTP implementation.

- Minor UI fixes _(removed extra preview popup horizontal scroll for very small images, replaced github.com urls with the new host, etc.)_.

## ruxbase v1.1.0

- The cluster messages (LISTEN/NOTIFY) use a channel derived from a random
  secret stored in `_params` and they are signed with it, so the other roles of
  the database (eg. the direct SQL clients) can't read or forge them. **Upgrade
  note:** stop all the nodes before starting v1.1 (the v1.0 and v1.1 nodes can't
  exchange messages).
- The nodes compare their cached collections and settings with the database
  after each LISTEN (re)connection, after a dropped message and every minute, so
  a lost change message can't leave a node with stale API rules.
- The realtime events are dispatched separately from the collections and
  settings changes.
- The replication leader lock connection has an `idle_session_timeout`, so the
  leadership is released about a minute after the leader host dies (instead of
  the server TCP keepalive timeout).
- The backup restore creates the RLS roles if they are missing (eg. on a new
  server) and the next app start reinstalls the RLS privileges and policies (the
  dumps don't include the privileges). The backups don't include the data of the
  temporary `UNLOGGED` cluster tables.
- The replication leader stores and publishes the events in batches while it
  decodes a transaction (a large transaction doesn't need to fit in memory) and
  a single transaction sends at most 10 000 events. The batches are flushed at
  most 5ms after their first event (instead of after 5ms without new changes,
  which delayed the events under a steady load).
- The realtime replication slot is created with the `FAILOVER` option (and the
  existing slot is altered), and a warning is logged if the slot is missing (eg.
  after a failover to a standby without it). The other instances warn if no
  instance consumes the slot.
- An instance that falls back to the `hooks` realtime source checks the
  replication again every minute, and the instances warn if they use different
  realtime sources.
- **Breaking (direct SQL clients):** `ruxbase_rls.set_claims` accepts only the
  new short-lived RLS tokens (`POST /api/rls/token`, 15 minutes by default)
  instead of the API auth tokens. The RLS tokens are rejected by the API, so a
  token that leaks from a database session can't be used against the API. The
  token expiration is checked with the clock time (also inside a long
  transaction).
- **Breaking (direct SQL clients):** the external roles read only the records
  allowed by the list rule (before: the list or the view rule). The view rule
  policy applies only to the strict mode API role, so a `SELECT` can't read all
  the records of a "view only by id" collection.
- The `hmac` call of `ruxbase_rls.auth()` and the `ruxbase_strftime` SQL
  functions are schema qualified (they don't depend on the search_path of the
  caller).
- Added the readiness check `GET /api/health?ready` (`503` if the database or
  the cluster LISTEN connection is not available) and the cluster counters and
  the database pool stats to the superusers health data.
- The main pool size can be set with `RUXBASE_DB_MAX_CONNS` and the connections
  are closed after 30 minutes (`RUXBASE_DB_CONN_MAX_LIFETIME`).
- The collection changes wait at most 5 seconds for the table locks (eg. a table
  used by a long running direct SQL transaction), instead of blocking all the
  queries of the table while they wait.
- The realtime slot name of a database whose name has characters other than
  `[a-z0-9_]` has a hash suffix (eg. the `my-db` and `my_db` databases had the
  same slot). The existing slots keep their name.
- New [UPSTREAM.md](UPSTREAM.md) guide: the changes of ruxbase to the PocketBase
  code and how to merge a new PocketBase version. The changes in the inherited
  Go files are marked with `// ruxbase:` comments.
- New [OPERATIONS.md](docs/OPERATIONS.md) guide: health checks, database
  connections, poolers and multiple databases on one server.
- The release archives have an SPDX SBOM and the checksums file is signed with
  cosign keyless (see
  [verifying a release](.github/SECURITY.md#verifying-a-release)). A release is
  published only for a commit with a successful CI run, and the GitHub Actions
  are pinned by commit SHA.
- **Docker:** the image runs as the non-root user `ruxbase` (uid/gid 10001) and
  its base images are pinned by digest. **Upgrade note:** the data directory or
  volume used by a previous image (owned by root) must be made writable by it,
  eg.
  `docker run --rm -u 0 -v ruxbase_data:/app/ruxbase_data --entrypoint chown ruxbase -R 10001:10001 /app/ruxbase_data`.
- The dev mode verifies the downloaded embedded Postgres binaries with the
  SHA-256 checksums built into ruxbase (Linux and macOS on amd64/arm64, Windows
  on amd64) and caches them in the user cache directory.
- The development `docker-compose.dev.yml` exposes Postgres only on `127.0.0.1`.
- Fixed the parsing of the embedded Postgres port (dev mode).
- The vector search `filter` accepts the `@collection.*` and `@request.*` fields
  only from the superusers (the same as the records list).
- The MCP `ruxbase://schema` resource lists the collections without any allowed
  operation only for the superusers.
- A realtime request for a client of a node that is not connected to the cluster
  is not forwarded (the nodes store a heartbeat in the shared key-value store),
  so it fails right away instead of waiting for the forward timeout.
- The realtime access checks of the guests with the same subscription options
  are executed once per record event (instead of one query per guest with a
  non-public rule).
- Fixed the views that use another view collection being dropped when the fields
  of that view collection change (eg. after a field change of its source
  collection), and the restore of the views in their dependency order after a
  single/multiple field change.

## ruxbase v1.0.0

The first ruxbase release, a fork of PocketBase v0.40.6 that runs on PostgreSQL
17+. See the [release notes](docs/releases/v1.0.0.md) and
[COMPATIBILITY.md](docs/COMPATIBILITY.md).

The entries below are the PocketBase changelog until the fork.

---

## v0.40.6

- Replaced the GitHub update command with update from the new host in relation
  to [#7841](https://github.com/pocketbase/pocketbase/discussions/7841). Note
  that this will be most likely the last release here on GitHub. The next time
  when you run update, new releases will be fetched from
  `https://ganigeorgiev.com` _(there is nothing there yet)_.

- Additional fileblob bucket escape checks for just in case if the filesystem
  abstraction is used as standalone without the PocketBase validations.

- Added a global restriction for the max `WxH` pixels size when generating a
  thumb to reduce the risk of excessive memory usage. The issue was initially
  privately reported by [@reload3d](https://github.com/reload3d) but it is
  treated as regular public issue since it is a
  [known Go caveat](https://github.com/golang/go/issues/27830). The default
  limit is pretty generous and currently set to max `250<<20 (262144000)` pixels
  and can be changed with the env `PB_THUMBS_MAX_SOURCE_PIXELS`. **The
  workaround is not bulletproof and thumbs generation remains one of the main
  culprit for potential OOMs in PocketBase**, so better solutions will have to
  be investigated in the future, including eventually switching to
  [libvips](https://github.com/libvips/libvips) or other similar library once
  there is [better CGO portability](https://github.com/golang/go/issues/81450)
  _(if you have better suggestions, please open a discussion)_.

- Bumped the min Go GitHub action version to 1.27.3 as it includes a
  [security fix](https://groups.google.com/g/golang-announce/c/66pojueaQek)
  related to the recent eMudhra CA compromise. _I didn't rush a fix 2 days ago
  as the impact for most PocketBase servers is not that serious and requires to
  already have a MiTM, but nonetheless it is recommended to update. Please make
  sure to also check for OS/Docker image updates to make sure that you have the
  latest `ca-certificates` bundle._

- Bumped `golang.org/x/` dependencies
  ([#7865](https://github.com/pocketbase/pocketbase/discussions/7865)).

- Bumped goja and its related dependencies _(string allocations optimization,
  `Date.getYear/setYear` support and other minor correctness fixes)_.

- Minor UI fixes - superuser IPs description grammar fix, rotating btn loader
  icon alignment fix, slight dark background correction in attempt to minimize
  the color profile differences between Chrome and Firefox, etc.

## v0.40.5

- Minor improvements for the JSVM migration error handling:
  - Included the recovered panic stack trace of `routine.SafeWrap` in the
    returned error (max 2KB).
  - Wrap the individual `up`/`down` JSVM migration arguments in
    `routine.SafeWrap` so that in case of panic we can still print the failed js
    migration filename.

- Updated `modernc.org/sqlite` to 1.60.1 _(minor performance improvements for
  queries with large text fields and/or many params)_.

- Bumped the min Go GitHub action version to 1.27.2 as it includes several
  [`net/http` security fixes](https://github.com/golang/go/issues?q=milestone%3AGo1.27.2).
  _One of the fixes is for a DoS that could potentially affect PocketBase
  applications and it is advised to update._

- Other minor fixes _(godoc typos, normalized negative jsvm pool size, extra
  CORS wildcard subdomain checks to prevent misuse, support `Promise` as
  autocomplete suggestions return, autoexpand textarea scrollbar-gutter fix,
  etc.)_.

## v0.40.4

- Fixed migration deadlock if a logs db write happens to run while the migration
  is still executing
  ([#7836](https://github.com/pocketbase/pocketbase/issues/7836)).

- `app.ResetBootstrapState()` was soft-deprecated in favour of
  `app.ClearBootstrap()`. _Additionally a new `app.OnBootstrapClear()` hook was
  added to allow clearing custom allocated `OnBootstrap` resources in case the
  app uses a non-standard initialization (e.g. doesn't call `Start()` or
  intentionally skip the `OnTerminate` hook)._

- Bumped `golang.org/x/*` dependencies.

## v0.40.3

- Write the status header for JSON responses only if the fields picker succeed
  or has acceptable fallback. _This is to allow custom response status code for
  failed json writes._

- Fixed collection index validator to allow expressions with parenthesis in the
  optional `WHERE` clause.

- Clamped arccosine to [-1,1] in the Harvesine formula for the `geoDistance()`
  filter function to workaround edge case related to float rounding errors for
  some coordinates.

- Prevent unnecessary body chunk read if we already known that we are beyond the
  allowed limit.

- Updated the `json` field validator to check the `encoding/json/v2` semantics
  and allow duplicated keys on record marshalize for compliance with old jsonv1
  data.

- Fixed nested cascade delete of self-referenced relation records.

- Minor UI fixes (updated dark primary btn color contrast, force reload the
  records list if the deleted record has self-referenced cascade relation field,
  etc.).

- Changed JSVM `$app` variable definition from TS type to interface
  ([#7834](https://github.com/pocketbase/pocketbase/issues/7834)).

- Bumped `golang.org/x/*` dependencies to silence security scanners
  ([#7829](https://github.com/pocketbase/pocketbase/discussions/7829)).

## v0.40.2

- Return an error when filter params fallback fails to json serialize and
  optimized params replacement to execute in a single pass.

- Fixed collection index parsing error for indexes with missing name.

- Minor UI autocomplete optimizations _(prefix match, autocomplete debounce,
  etc.)_.

- Fixed linter warnings and comment typos.

- Bumped goja and its related dependencies _(regex unescaped dash error fix and
  base64 optimizations)_.

- Bumped the min Go GitHub action version to 1.27.1 as it includes some
  [minor `database/sql` and `enconding/json/v2` bug fixes](https://github.com/golang/go/issues?q=milestone%3AGo1.27.1).

## v0.40.1

- Fixes for some reported regressions related to the `encoding/json/v2` update:
  - allow mangling invalid UTF8 characters when serializing json data
    ([#7814](https://github.com/pocketbase/pocketbase/issues/7814))
  - fixed OAuth2 providers config merge incorrectly replacing the entire slice
    ([#7815](https://github.com/pocketbase/pocketbase/issues/7815))

## v0.40.0

- Propagate console command errors and recovered panics to `app.Start()` so that
  the program can exit with non-zero code while still ensuring that
  `app.OnTerminate` hook was triggered _(responsible for the app graceful
  shutdown handling)_. _⚠️ Note that this could be a slight breaking change in
  case you are chaining PocketBase commands and relied on the previous `0` exit
  status for `Command.RunE` returned errors._ _Or in other words, if you have
  `./pocketbase invalid && someothercommand` and previously relied that
  `someothercommand` will be always executed then this is no longer the case and
  you'll have to adjust it or replace `&&` with `;`._

- Added quotes around the default `Content-Disposition` serving filename in case
  custom name with special characters is provided.

- Added `Cross-Origin-Opener-Policy:same-origin` to the default security
  response headers. _This is an extra precaution to prevent tab-nabbing in case
  custom UI plugins use `target="_blank"` without `rel="noopener"`._

- Added `Record.GetInt64(field)` helper (note that the serializable max safe
  integer of the `number` field is ~2^53-1).

- Added `Store.Keys()` method that returns a slice with all of the store keys.

- Added new `DELETE /api/logs` endpoint and UI control to delete all logs
  without changing the `maxDays` retention setting.

- Added new log settings option to limit the max `Log.Data` size that will be
  saved in the database (default to ~16KB). _This is an extra precaution for the
  cases when logging user supplied data without validating it beforehand._ _If
  the resulting `Log.Data` json is above the limit, it is truncated to the last
  valid decoded character and an extra `"__pb_truncated__":true` log data entry
  will be added.`_ _Additionally, for just in case the log message is also
  truncated at max 8k characters._

- Added new `filesystem` low-level helper methods:
  - `filesystem.NewWriter(key, opts)` to allow direct file create from an
    `io.Reader` value.
  - `filesystem.OnNewWriter()` hook to allow listening for new/to-be-created
    files _(it is not exposed in `core.App` instance for now to avoid
    introducing breaking changes)_.
  - `filesystem.OnDelete()` hook to allow listening for deleted files _(it is
    not exposed in `core.App` instance for now to avoid introducing breaking
    changes)_.

- Optimized backups to no longer transaction lock the database during backup
  generation
  ([#7799](https://github.com/pocketbase/pocketbase/discussions/7799#discussioncomment-18108244)).

- Updated `modernc.org/sqlite` to 1.57.0 and registered by default the new
  `_defensive=1` DSN query parameter to enable
  [SQLite's defensive mode](https://sqlite.org/c3ref/c_dbconfig_defensive.html#sqlitedbconfigdefensive).

- Bumped the min Go version to 1.27.0 and migrated to the new `encoding/json/v2`
  package. _⚠️ Please note that Go 1.27.0 retrofitted `encoding/json` to use the
  v2 package under the hood but unfortunately is not fully backward compatible._
  _I recommend to not push blindly an update on production and to test your
  PocketBase application first locally to see if everything works correctly._
