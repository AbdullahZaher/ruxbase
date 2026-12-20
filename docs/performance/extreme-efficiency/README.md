# Ruxbase — Extreme Performance & Resource Efficiency (execution record)

Phase branch: `perf/extreme-performance-efficiency`.
Governing package: `PLAN.md`, `CHECKLIST.md`, `BUDGET.json` in this directory (sanitized copy of
owner execution pack revision 1.0; task IDs and targets unchanged). This phase is one bounded
engagement with work packages WP00–WP08, not separate releases.

## Outcome

**Verdict: `EXTREME_PERFORMANCE_PARTIAL_SUCCESS`** (`ranked_ready=false`,
`production_certified=false`).

The phase preserved the reviewed guarded `COUNT(*)` base candidate
`57ebb31d5ae06abf872c12384b88c887dba8f0bf` (tree `ab033786db6a0e5b655b555ff1c8e3ffb796aec5`)
without new production-code changes, verified it locally on disposable PostgreSQL 17 and 18,
and attributed the strict-RLS count overhead to per-row `SECURITY DEFINER` policy functions.
Live matched LAN load, fresh baseline and paired trials were blocked because the owner-approved
SUT was unreachable (ICMP and TCP/22 failed), so all scheduled-load buckets remain unstarted and
zero scheduled-load seconds were charged against the new 1,800-second cap.

Known unmet prior targets (legacy owner-capable profile, not re-measured): Read P95 1.285 ms vs
<= 1.20; Mixed P95 43.9 ms vs <= 20; Mixed P99 50.186/55.387 vs <= 50; within-SLO 98% vs >= 99%.
No new target is claimed met. Strict-RLS optimization remains blocked pending owner security
decision, equivalence proof and independent review. Crash-recovery tests requiring `/scratch`
were not run and no privileged workaround was used.

## Work package status

| WP | Status | Note |
|---|---|---|
| WP00 | Completed (docs) | Sanitized plan/checklist/budget saved here; no public manifest entry; no code change. |
| WP01 | Preserved / verified locally | Reviewed count guard unchanged; local PG17/18 regression and guard tests passed. |
| WP02 | Blocked | Fresh LAN baseline and runtime/image/fixture identity re-verification blocked by unreachable SUT. |
| WP03 | Blocked / rejected unsafe design | No equivalent write/realtime patch; prior no-stamp change remains reverted; crash proofs unavailable (`/scratch` missing). |
| WP04 | Not applicable / blocked | No measured live journal bottleneck; no query/index changes made. |
| WP05 | Not measured | No representative profile; no speculative runtime/pool/log change. |
| WP06 | Rejected cache | Catalog lookup reuse not safely invalidatable (raw/multi-node DDL); no cache added. |
| WP07 | Not measured / blocked | No safe additional optimization with attributable live evidence. |
| WP08 | Completed as closure evidence (private) | Raw/sanitized evidence sealed privately; no push, merge, PR or deploy. |

## Budget

New phase cap 1,800 s; planned 1,740 s + 60 s reserve; **0 s charged**, no live bucket reserved or
started. Unit/integration verification on disposable local databases is not scheduled active load.
Prior phase ledger remains separate and untouched.

## Boundaries respected

- No changes to API semantics, authorization/RLS policies, WAL/fsync/synchronous_commit, audit or
  realtime recovery paths, schema/migrations, dependencies, caches, or host/firewall settings.
- No push, merge, PR, deployment, release or production certification.
- Private evidence (raw logs, sanitized derivative, manifest) is stored outside the repository
  under the sealed run root; it is not committed here.

## Continuation update (2026-12-19, local only)

After the sealed phase above, the owner-directed continuation retained one local
source slice on `perf/extreme-performance-efficiency`:
`897dec327f316c98e16929423f178b75ced22177` / tree
`9df819fb12a58ed2b528216b1e9c32d82634c2a6` skips the
`TableIdIsPrimaryKey` catalog lookup when the parsed search request has
`skipTotal=true` (new regression test included).

- Local loopback PG18 diagnostic microbenchmarks: skipTotal list median
  1.99 ms -> 1.44 ms (-27.4%, beyond run noise) and 10 catalog probes removed
  per 10 requests; non-skipTotal, view and PATCH code paths unchanged.
- Focused PG17/18 CRUD/list/search/realtime/RLS suites, focused `-race`,
  `go vet` and `go build ./...` passed on disposable local databases.
- This is local diagnostic evidence only: `ranked_ready=false`,
  `production_certified=false`, independent A11 review NOT PERFORMED, LAN/SUT
  blocked, no push/merge/deploy. Private evidence is in the continuation root
  `local-tests/READ-PATCH-LOCAL-PROFILE.md`; continuation ledger remaining
  balance 1,777.69 s of the original 1,800 s cap.

A second local source slice was retained on the same branch:
`4c40ebe5a7e4e12a273e57484eb369bcea4c5867` / tree
`cc6f3dcaf6f9b8721ef71ed598f23843a38510b9` resolves plain JSON record
updates against a blank record instead of eagerly fetching the stored row
(stored fallback remains for modifiers, autodate keys, file multipart, custom
fields and tenant-check failures).

- Local loopback PG18 matched microbenchmark: PATCH median 12.62 ms ->
  11.75 ms/op (-6.9%), 141,981 -> 137,598 B/op (-3.1%), 2,252 -> 2,100
  allocs/op (-6.8%); SQL attribution 123 -> 113 DB calls per 10 PATCHes
  (10 eager stored-record SELECTs removed).
- Focused PG17/18 tests and PG18 `-race` passed on disposable local databases.
- Local diagnostic only: independent A11 review NOT PERFORMED, LAN/SUT and
  ranked/production claims blocked, no push/merge/deploy. Continuation ledger
  remaining balance 1,772.22 s after charged local PATCH and realtime
  attribution runs; details in the private continuation
  `local-tests/READ-PATCH-LOCAL-PROFILE.md`.

A third local source slice was retained on the same branch:
`8df28cfdec5f0cee5bd86addb918c97c6fae960f` / tree
`0181daae45578ee48af2c063785f8057d89f6e50` skips the previous-settings
snapshot and restore in `runAsRLSAPIRole` and `RunWithTenantWriteGuard` for
top-level transactions (transaction-local `set_config(..., true)` values
revert at commit/rollback; nested savepoint calls keep snapshot+restore).

- Local loopback PG18 helper benchmark medians: guest `RunAsRLSRole`
  1.95 -> 1.16 ms/op (-40.4%, 164 -> 68 allocs/op), authenticated
  1.91 -> 1.19 ms/op (-37.5%, 216 -> 120 allocs/op), tenant write guard
  1.92 -> 1.07 ms/op (-44.1%, 110 -> 49 allocs/op); each top-level call
  executes 1 `set_config` statement instead of 3 (2 round-trips removed).
- New `core/rls_settings_restore_test.go` asserts statement counts, pool
  hygiene, error paths and nested restore; focused PG17/18, PG18 `-race`,
  focused PG17/18 e2e RLS tests, `go build` and `go vet` passed on
  disposable local databases.
- Local diagnostic only: independent A11 review NOT PERFORMED, LAN/SUT and
  ranked/production claims blocked, no push/merge/deploy. Continuation ledger
  remaining balance 1,764.59 s after closing the 14 s reserve (7.63 s
  charged, 6.37 s released); details in the private continuation
  `local-tests/READ-PATCH-LOCAL-PROFILE.md`.

Seven further local optimization slices were retained on
`perf/extreme-performance-efficiency`:

- `b10d872650c7354a6fe0db7c6e3fb6427e060360` / tree
  `48133abcdfa3b2bc125fe07f0dbb2d50aac31bed`: copy-on-write handler slice and
  single-cursor closure in `tools/hook.Hook.Trigger` (0 allocs for 0/1 total
  handlers, scalar capture for 1 one-off handler, <=2 allocs for 8+1 handlers).
- `90f0550cb32129d953490332090a6daa12fe6740` / tree
  `3f4ec82d2b7fa9e3622988dfd264d2944a6f6738`: nil empty map in
  `tools/store.Store.Reset`, skip redundant `NewRecord` default-fill pass in
  `core.newRecordFromNullStringMap`, skip empty `customVisibility.GetAll()` and
  O(fields^2) `GetterFinder` scan in `core.(*Record).PublicExport`.
- `f53c0dfba1d7180e248dd3da786c95d3bdba56a1` / tree
  `bbee97d46e306e6c558f39aaf5a0f27667bcd8d3`: fast path in
  `apis.triggerRecordEnrichHooks` when `app.OnRecordEnrich().Length() == 0`
  (1 alloc vs 125 allocs for 30 records; empty records still return nil without
  calling finalizer).
- `7fa579572adc8729c5022dfaa7a2c48d839f9a10` / tree
  `e43e44081ee4c87faee90429ce0bbfc9b8150dcc`: single-pass JWT parse and
  verification via `tools/security.ParseJWTWithKeyFunc` in
  `core.(*BaseApp).FindAuthRecordByToken` (enforces `alg == HS256` and
  `exp`/`iat`/`nbf` before invoking the DB lookup callback).
- `4d01a43e5c9f253185b849282aef531d5886375a` / tree
  `214834a7251a769c0569a9a5101b76fb9853f1af`: shared default allowed-fields
  slice and lazy `staticRequestInfo`/auth export in
  `core.NewRecordFieldResolver`, plus copy-on-write
  `tools/search.stringifyParams`.
- `58180882a1ff233c9b4deb65fa918e0ad0650bc2` / tree
  `c6b01d939f004e02985d6e9577661ba139451b62`: partial covering index migration
  `1762900000_ruxbase_realtime_hooks_lookup_index.go` for synchronous
  `wakeCaptured` lookups on `public._realtime_events` (`Index Only Scan` in
  PG18 `EXPLAIN ANALYZE`: 0.860 ms / 773 buffer hits / 10,263 scanned rows ->
  0.019 ms / 4 buffer hits / 1 row).
- `6ddc2a872701bf55c1d65d3b5943c4f436fddfc8` / tree
  `6f506ecb760e33a8d6691d7f1155be101bc2fffe`: skip dummy record
  `Clone`/`DBExport`/CTE and `manageRuleQuery` construction in
  `apis/record_crud.go` when `CreateRule` is empty or no auth `ManageRule`
  applies.

Cumulative local loopback PG18 allocation/latency deltas from matched baseline
`05616775` through `4d01a43e` (and `58180882`/`6ddc2a87` for PATCH):

- `ReadList`: 1,873 -> 1,718 allocs/op (-8.3%), 119,475 -> 111,576 B/op (-6.6%), median 2.79 -> 2.22 ms/op.
- `ReadListSkipTotal`: 1,742 -> 1,584 allocs/op (-9.1%), 100,578 -> 93,477 B/op (-7.1%), median 2.00 -> 1.36 ms/op.
- `ReadView`: 689 -> 613 allocs/op (-11.0%), 46,976 -> 40,698 B/op (-13.4%), median 1.31 -> 1.02 ms/op.
- `Patch`: 2,107 -> 2,000 allocs/op (-5.1%), 140,333 -> 143,809 B/op (median 12.36 -> 9.25 ms/op; 9.47 ms at `4d01a43e`, 9.08 ms at `58180882`).

Note: `f53c0dfb` is not reflected in the `tests.NewTestApp()` HTTP benchmark
above because `TestApp` binds a dummy `OnRecordEnrich` handler; its unit test
measures 125 -> 1 allocs for 30 records with no bound enrich hook. All seven
slices passed focused PG18 and ephemeral PG17.12 verification, `go build ./...`,
`go vet -structtag=false ./...`, `./scripts/check-sql-patterns.sh`, and focused
`-race` checks.

## Final implementation disposition (2026-12-19)

The router race in `tools/router/event_test.go` was confirmed by `go test -count=10
-race ./tools/router`, fixed by registering `broken_ignore` during test package
initialization, and committed atomically as `d44de264`. Ten repeated race runs then
passed.

Roadmap dispositions:

- `ALREADY_IMPLEMENTED`: count guard, plain PATCH eager-fetch, top-level RLS settings
  snapshot reuse, Hook/Store/Record/Resolver/Enrich/JWT allocations, realtime partial
  index, and ManageRule fast path.
- `IMPLEMENTED_PENDING_VALIDATION`: the router test-race fix; no production optimization
  is represented by this commit.
- `NOT_APPLICABLE_WITH_EVIDENCE`: speculative list-query `URL.Query().Encode()` removal
  has not shown a DB-independent benefit and must preserve malformed/duplicate query semantics.
- `BLOCKED_WITH_EXPLICIT_REASON`: materialized-auth RLS and RLS policy rewrites require
  independent A11 equivalence review; LAN/SUT, crash/scratch replay, and full final
  qualification remain unavailable.
- `REJECTED_FOR_CORRECTNESS_OR_SAFETY`: catalog lookup caching; unsafe `url.Values.Encode`
  avoidance; relation count suppression; waking realtime capture without clients; removing
  the realtime commit stamp; async durable journal observation; and unverified realtime
  fan-out subscription snapshot reuse.

Continuation ledger remaining balance: 1,619.60 s (144.99 s charged in the prior batch;
all reserves closed). Independent A11 review, LAN/SUT benchmarks, crash recovery tests,
full acceptance, SDK/E2E, and push/merge/deploy remain NOT PERFORMED / BLOCKED.

## Extreme-efficiency closure (2026-12-20, local only)

Verdict: **`EXTREME_PERFORMANCE_PARTIAL_SUCCESS`** (`ranked_ready=false`,
`production_certified=false`). No push, merge, PR, deployment or release.

Retained local slices on `perf/extreme-performance-efficiency` (after `d44de264`):

- `a074d398` `perf(realtime): bound the frontier end-position read per source`
- `19079b66` `perf(realtime): index the pending captures read by the observation stamp`
  (new migration `1763000000`; plain `CREATE INDEX IF NOT EXISTS`, matching the existing
  realtime index migrations. On a large `_realtime_events` this holds a SHARE lock for the
  build, so apply it in a maintenance window or pre-build it.)

Single-host loopback measurements (Apple M4 Pro, PostgreSQL 18.7). Diagnostic only: not LAN,
not ranked, not a claimed target:

- Frontier end-position query, 10,041-row journal: 5.14 ms → 0.033 ms (`EXPLAIN ANALYZE`).
- Observation-stamp pending read, 7,821 pending captures: 2.26 ms → 0.068 ms.
- Go microbench, baseline → after slices: PATCH 12.805 → 3.771 ms/op; ReadList 1.789 →
  1.606 ms/op; ReadListSkipTotal 1.282 → 1.148 ms/op; ReadView 0.916 → 0.787 ms/op.
- Caveat: the PATCH gain is partly from removing O(backlog) background statements (the fixture
  starts with about 9,921 pending captures), so it is not an isolated gain. PATCH allocation
  rose at the same time, from 123,434 to 131,898 B/op and from 1,902 to 1,983 allocs/op. This
  is recorded as an unattributed regression, not resolved.
- Backlog check: after 200 PATCHes, 0 pending remain and all 10,221 captures are stamped
  (none lost). An idle period also drains to 0.

Validation at HEAD `19079b66` (tree `03a505caa2a55d30032a9c2be8802d449768ea81`):

- PASS: `go build ./...`; `go vet -structtag=false ./...`; `gofmt -l` on changed files;
  `./scripts/check-sql-patterns.sh`.
- PASS on PostgreSQL 17.12 and 18.7: `./migrations/...`; `./core/... -run 'Realtime|Capture'`;
  `./apis/... -run TestRealtime`.
- PASS on PostgreSQL 18.7 with `-race`: `./apis/... -run TestRealtime` and
  `./migrations/... -run Realtime`. No data races reported.
- The pre-existing untracked diagnostic files match their recorded SHA-256 hashes.
- NOT RUN: full `make test-accept`, the e2e suite, SDK compatibility, LAN SUT load, and crash or
  scratch recovery tests. `/scratch` is absent.

Dispositions:

- `REJECTED_NO_GAIN`: catalog primary-key probe rewrites (scalar attnum 0.386 ms and OID CTE
  0.433 ms, against 0.386–0.396 ms for the current query). Caching the probe is forbidden.
- `DEFERRED`: batching relation-existence `count(*)` checks on PATCH. It changes validation
  order and the swallowed-error path, and its gain is modest.
- `BLOCKED_NOT_ACTIVATED`: materialized-auth RLS. The uncommitted work is preserved as a patch
  outside the repository and was not activated. It needs owner security decision and
  independent equivalence review.
- Temporary diagnostic `apis/tmp_realtime_explain_diag_test.go` was deleted before closure.

Open blockers: LAN SUT unreachable (ICMP and TCP/22 failed); crash and scratch recovery tests
NOT RUN; independent A11 review NOT PERFORMED (cannot be self-issued); owner authorization for
live load not granted.

Budget: opening 1,619.60 s; 461.0 s charged in this closure (local diagnostic and test runs);
**1,158.60 s remaining**. The evidence ledger is outside the repository.
