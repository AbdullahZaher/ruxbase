# Ruxbase — Extreme Performance & Resource Efficiency (execution record)

Phase branch: `perf/extreme-performance-efficiency`.
Governing package: `PLAN.md`, `CHECKLIST.md`, `BUDGET.json` in this directory (sanitized copy of
owner execution pack revision 1.0; task IDs and targets unchanged). This phase is one bounded
engagement with work packages WP00–WP08, not separate releases.

## Outcome

> **Current state:** see [Independent review and final disposition](#independent-review-and-final-disposition-2026-12-20-local-only)
> at the end. Earlier sections are history. Their benchmark wall-time and CPU
> figures are withdrawn as claims (A11 finding N1).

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
  `production_certified=false`, independent A11 review NOT PERFORMED at that time (A04 superseded by the final closure section), LAN/SUT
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
- Local diagnostic only: independent A11 review NOT PERFORMED at that time (A04 superseded by the final closure section), LAN/SUT and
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
- Local diagnostic only: independent A11 review NOT PERFORMED at that time (A04 superseded by the final closure section), LAN/SUT and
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
NOT RUN; independent A11 review NOT PERFORMED at that time (A04 superseded by the final closure section) (cannot be self-issued); owner authorization for
live load not granted.

Budget: opening 1,619.60 s; 461.0 s charged in this closure (local diagnostic and test runs);
**1,158.60 s remaining**. The evidence ledger is outside the repository.

## Final validation and engineering closure (2026-12-20, local only)

Verdict: **`EXTREME_PERFORMANCE_PARTIAL_SUCCESS`** (`ranked_ready=false`, `production_certified=false`). This closes local engineering validation. It does not close independent certification (A11), LAN qualification, or production authorization. No push, merge, PR, deployment or release.

Distinctions:

- Optimization implementation: complete for the retained slices. Materialized-auth RLS is `BLOCKED_WITH_EXPLICIT_REASON` and not activated.
- Local engineering validation: complete at `1403d14f` for the matrix below.
- Independent certification (A11): BLOCKED. No owner-appointed independent reviewer is available in this environment.
- External LAN/SUT qualification: NOT PERFORMED. The SUT was unreachable earlier, and live load was not authorized.
- Production authorization: NOT GRANTED.

Identities:

- Baseline: `57ebb31d` (tree `ab033786db6a0e5b655b555ff1c8e3ffb796aec5`).
- Validated code candidate: `1403d14f19294a9198c680cfeba0146ae077edc6` (tree `1cffa939e09046137ad88d5918952175f7255cdd`). Range `57ebb31d..1403d14f`: 35 commits (28 code and test, 7 docs), 50 files, +4022 / −207.
- This closure is a documentation-only commit after `1403d14f`. It changes no code.
- Superseded candidates: `e9931c3a` (auth precedence not yet restored) and `400f0282` (precedence restored; an inherited test-code race was fixed in `1403d14f`).
- Review-record corrections: the message of `cf4dd16f` overstated JWT precedence. It was corrected in `4256aea2`; history was not rewritten. A precedence defect found in `e9931c3a` was fixed in `400f0282`.

Validation at `1403d14f` (PostgreSQL 18.7 and 17.12):

- PASS: `go build ./...`, `go vet -structtag=false ./...`, `gofmt` on changed files, `make lint`, `./scripts/check-sql-patterns.sh`.
- PASS: full `scripts/ci-test.sh` on PostgreSQL 18 (6797 pass, 16 skip, 0 fail, parity 0 missing) and PostgreSQL 17 (same counts).
- PASS: `-race` on the auth token tests and on `./apis -run TestRealtime` (no data race reported).
- PASS: SDK compatibility suite (28 of 28).
- PASS: Audit10 visibility smoke (strict true and false), network SSE smoke, concurrent fan-out preflight (`DIAGNOSTIC_ONLY`), scope-A backup and restore.
- BLOCKED: Audit10 capacity smoke (requires a Linux cgroup v2 path). NOT RUN: Audit10 atomic crash runner (no isolated harness in this checkout), WAL streaming (replication role not provisioned), dedicated sync-journal campaigns, realtime performance diagnostic (diagnostic only), embedded PostgreSQL (not full-feature parity).

Failures found and classified:

- Backup tests failed when no PostgreSQL client tools were on PATH. Infrastructure; the local runner now exports the tool paths.
- Connection-slot errors under full-suite load on the shared local server. Infrastructure: the corrected candidate peaked at 62 (PG18) and 67 (PG17) of 100 connections, with no errors on rerun. No product connection leak identified. The `Makefile` already limits package parallelism for this reason.
- A data race in `TestRealtimeRecordHiddenFields` and `TestRealtimeRecordResolve`: a test-code defect inherited from `57ebb31d`, reproduced there under `-race`. Fixed in `1403d14f`.
- Two realtime non-race assertions failed in one full run and did not reproduce when rerun alone or in the next full runs. Cause not established; tracked as residual.

Benchmarks (PostgreSQL 18.7 on loopback, Apple M4 Pro; not LAN, not ranked):

- Matched `e9931c3a` vs `57ebb31d`, medians of two reps unless noted: ReadListSkipTotal −32.4%; ReadList −4.5%; ReadView inconclusive (+2.6%, overlapping ranges over six reps); Create −64.7%, Delete −62.6%, PATCH −64.9% (wall). These write-path deltas are dominated by background realtime backlog work. Request-path SQL is identical per request, so they are not attributed to the write path. AuthPassword −5.8% (bcrypt-bound; CPU unchanged; not attributed). AuthzDenied −0.6%; Search −3.4%; ParallelReadView −5.2%.
- Realtime fan-out (env-gated; 1024 events; 16 authorized and 8 forbidden clients): candidate ≈ baseline. Every run delivered 16,384 with 0 missing and 0 unexpected. Not rerun at `1403d14f`; realtime code is identical to `e9931c3a`.
- Spot-check at `1403d14f` (two reps): ReadSingle wall flat; allocations −12%; bytes −9%. ReadList allocations −9%; bytes −5%.
- Token-authenticated lookup (`FindAuthRecordByToken`, including one record read): allocations 220 → 182 (−17%) and bytes −15%, reproduced in two batches. Wall time and CPU per op are 2–9% above baseline, with overlapping ranges. Unresolved; not claimed as a gain.

Roadmap disposition (A01–A12):

| Item | Disposition | Commits | Evidence and caveats |
| --- | --- | --- | --- |
| A01 Read path | IMPLEMENTED_AND_VALIDATED. Catalog primary-key probe rewrites: INVESTIGATED_NO_ACTIONABLE_GAIN | `897dec32`, `4d01a43e` | ReadListSkipTotal −32.4%, ReadList −4.5%, ReadView inconclusive. Probe rewrites: scalar 0.386 ms and OID CTE 0.433 ms against 0.386–0.396 ms current; caching forbidden |
| A02 Write path | IMPLEMENTED_AND_VALIDATED. Relation-existence batching on PATCH: REJECTED_FOR_CORRECTNESS_OR_SAFETY (changes validation order and the swallowed-error path; modest gain) | `4c40ebe5`, `6ddc2a87` | Write-path wall deltas carry the backlog caveat above; allocations reduced |
| A03 PostgreSQL execution | IMPLEMENTED_AND_VALIDATED | `897dec32`, `a074d398`, `19079b66`, `58180882` (migrations `1762900000`, `1763000000`) | Frontier end-position query 5.14 → 0.033 ms and observation-stamp read 2.26 → 0.068 ms (loopback diagnostic). Plain `CREATE INDEX` holds a SHARE lock during the build; operator pre-build is documented. Write amplification of the new index not measured in isolation |
| A04 RLS and authorization | IMPLEMENTED_AND_VALIDATED. Signed auth snapshot for join-rule policy functions, integrated as `9a5c7797` (candidate `9d2f7793`, tree `f55b6390`). Materialized-auth design of `8df28cfd`: superseded and withdrawn | `9a5c7797`, `29dbf036` (docs) | A11 ACCEPT and integration equivalence CONFIRMED_EQUIVALENT. PG17 and PG18 full suites pass (one intermittent PG18 realtime failure, not reproduced, not counted as a pass); race, SDK 28/28 pass. Local count diagnostic only (see final section) |
| A05 Authentication | IMPLEMENTED_AND_VALIDATED | `7fa57957`, `4256aea2`, `400f0282` (`cf4dd16f` superseded) | Contract checklist of 16 items: claims before lookup, error precedence, HS256 restriction after lookup, signature order, TokenKey revocation. Token path allocations −17%; wall and CPU not improved (unresolved) |
| A06 Memory and allocation | IMPLEMENTED_AND_VALIDATED | `90f0550c`, `4d01a43e`, `18fee5e7` | Allocations per op, matched: ReadList 1,922 → 1,734; ReadSingle 750 → 662; Create 1,534 → 1,437; PATCH 2,260 → 1,992 |
| A07 Serialization | IMPLEMENTED_AND_VALIDATED | `90f0550c`, `3e2fd26f` | Golden API contract files unchanged in the range (0 files); full suites pass |
| A08 Hooks and internal events | IMPLEMENTED_AND_VALIDATED | `b10d8726`, `f53c0dfb` | Hook tests in `tools/hook`; full suites pass. Race reports that touched hooks were in test code, fixed in `1403d14f` |
| A09 Realtime | IMPLEMENTED_AND_VALIDATED | `a074d398`, `19079b66`, `58180882`, `fbbddbd7`, `454c7138`, `cff1ab69`, `5e9dc4a0`, `e9931c3a` | Fan-out measured: candidate ≈ baseline, no gain claimed. Audit10 smoke profiles PASS. Realtime `-race` clean at `1403d14f`. Empty-prefix guard verified |
| A10 HTTP, router, middleware | IMPLEMENTED_AND_VALIDATED | `3e2fd26f`, `01548d0c`, `30f01343`, `16a0875b`, `d812610d`, `18fee5e7`, `d44de264` (test-only router race fix) | Full suites pass. Router package passed 10 repeated `-race` runs at `d44de264` |
| A11 Concurrency and resource | INVESTIGATED_NO_ACTIONABLE_GAIN | none (profiles only) | PATCH mutex profile from an earlier candidate: about 8 ms of unlock in total. Block profile dominated by idle waits. Fan-out `dbPoolWaitCount` 0; goroutines 2 → 3 |
| A12 Final cross-cutting | IMPLEMENTED_AND_VALIDATED | `400f0282` (removed the redundant `lookupErr` side channel and the method-restricted parser) | `make lint` (including `unused` and `staticcheck`) passes at `1403d14f`. Request-path SQL per request unchanged from baseline |

Residuals and blockers:

- A11 independent review: BLOCKED. The submission package is outside the repository, prepared for an owner-appointed reviewer.
- LAN SUT qualification and paired live load: NOT PERFORMED.
- Token-authenticated wall and CPU: 2–9% above baseline in two batches, unresolved. A longer paired run on the LAN SUT is the right test.
- Migration `1763000000`: SHARE lock during the build. Operator pre-build with `CREATE INDEX CONCURRENTLY` is documented, not verified on a large journal.
- Test fixture databases: test cleanup does not drop every `ruxbase_t_*` fixture; they accumulate and were cleaned by hand. A test-infrastructure fix is recommended.
- Pre-existing and residual review findings: `Hook.Trigger` nil one-off handler panics (same as baseline); create-path error status for a skipped export may differ (not compared by test); the enrich-skip path with a nil record is unreachable from current callers.
- Materialized-auth RLS: remains outside the repository.

Budget: opening 1,619.60 s; 1,348.00 s charged in total per the evidence ledger; **271.60 s remaining**. The "1,158.60 s remaining" figure above is superseded by the ledger.

## Independent review and final disposition (2026-12-20, local only)

Verdict: **`EXTREME_PERFORMANCE_PARTIAL_SUCCESS`** (`ranked_ready=false`,
`production_certified=false`). This section supersedes the A11, candidate,
performance and budget statements above. No push, merge, deployment or release.

- Validated candidate: `97a43948d518cad77edf72cf462e8766a0217d15` (tree
  `d11c97c0fa6f72265db806adb543896e03bc0a5c`). Baseline `57ebb31d`.
- Independent review (A11), appointed by the owner: an AI reviewer with a fresh
  context that did not implement the change. `1403d14f`: `REQUEST_CHANGES`.
  `97a43948`: **`ACCEPT_WITH_CONDITIONS`**, documentation conditions only,
  addressed by this section. An acceptance does not authorize publication,
  merge or deployment.

| Finding | Disposition |
| --- | --- |
| F1 Medium: record create with an unexportable record changed its response and ran request hooks | Fixed in `97a43948`, with a regression test |
| F2 Medium: the large-journal pre-build covered one of the two new indexes | Fixed in `b2702779` (`docs/OPERATIONS.md`) |
| F3 Low: benchmark harnesses not preserved | Archived in the private evidence |
| F4 Low: two unexplained realtime test failures were a test design defect | Fixed in `47aeef8f` |
| F5 Info: RLS transactions commit with their role and settings set | Documented in `docs/RLS.md` |
| F6 Low: one claimed race run executed no tests | Rerun; the packages ran, no race |
| F7 Info: advisory notes | Open, no change needed |
| N1 Low: benchmarks ran while the fixture's realtime backlog was draining | Claims restated below |
| N2 Info: documents behind the candidate | This update |
| N3 Info: the new export uses the real record; an extension field rejecting an empty id would now be refused | Open, advisory |

Local validation at `97a43948` (PostgreSQL 18.7 and 17.12): build, vet, gofmt,
lint and SQL pattern check pass; `scripts/ci-test.sh` 6800 pass, 16 skip, 0 fail
on each, parity 0 missing; `-race` (auth, realtime, CRUD, batch and six `tools`
packages) clean; SDK 28/28; Audit10 visibility, network SSE and fan-out
preflight smoke profiles and scope-A backup restore pass. Skips are not passes.

Performance claims that remain (loopback diagnostics, not ranked):

- Allocation reductions on the read and token paths; token-authenticated lookup
  about 17% fewer allocations.
- `EXPLAIN ANALYZE` timings of the frontier end-position and observation-stamp
  queries.
- `skipTotal` removes a query; its percentage was measured under background load.

Not claimed: any wall-time or CPU gain or regression from the `BenchmarkFinal*`
runs, including the earlier Create, Delete and PATCH −63% to −65% and the
ReadList, ReadView, Search, AuthPassword and ParallelReadView deltas. The
fixture leaves about 10,000 unstamped captures that drain during measurement in
both trees.

Token authentication: the reviewer's pre-set rule returned "material"
(+17.4% CPU, 8 of 8 pairs). Its premise was confounded: a `SELECT 1` control
showed a larger gap, and restoring the baseline lookup inside the candidate did
not lower CPU. A settled run (3 of 4 planned pairs) showed no token-path gap but
is weak. No regression is shown and the changed code is not the cause of the
measured gap; that the backlog explains its whole size is not proven.

External qualification, NOT PERFORMED: LAN/SUT paired load, Linux cgroup v2
capacity, atomic crash runner, WAL streaming, sync-journal campaigns,
large-journal migration, and write amplification of the new indexes.
Materialized-auth RLS stays outside this scope and is not activated.
Production authorization: NOT GRANTED.

Budget: **36.6 s remaining** of the measurement ledger.

## Final closure: integrated RLS snapshot (2026-12-20, local only)

This section supersedes the earlier statements that materialized-auth RLS is
blocked or not activated, and the 7.4x RLS figure. No push, merge into main,
deployment, release or production verdict.

Identities:

- Target `perf/extreme-performance-efficiency`: squash integration `9a5c77974904402c914a225ce907731c855e181f` (parent `44ee176e`, tree `f55b6390dd8fed280760d77a02359f4d51f3addc`), then docs commit `29dbf0365cad37381cfc5c0e6caf35d545c91bb2` (docs only, tree `8a8b1333`).
- Fallback: `backup/extreme-accepted-44ee176e` at `44ee176e` (accepted EXTREME baseline).
- Source: `perf/rls-auth-snapshot-candidate` at `9d2f7793` (intermediate commits `8f7a9fd1` and `8e574ccd` are not in the target history).

Independent review: A11 rejected the first design (`8f7a9fd1`: caller-supplied identity argument), requested changes on the second (`8e574ccd`: restore and a signing oracle in a repository script), and accepted `9d2f7793` (ACCEPT, with the performance ruling below). A11 confirmed the squash is tree-identical (`CONFIRMED_EQUIVALENT`). The independent A11 documentation review at `000d8c4c` returned `DOCS_CHANGES_REQUIRED`; its corrections are applied in `313e3fc4`, and an independent re-review of that commit returned `DOCS_ACCEPT`.

Validation of the integrated tree (clean worktree at `9a5c7797`):

| Check | PG17 | PG18 |
| --- | --- | --- |
| `scripts/ci-test.sh` | 6828 pass, 16 skip, 0 fail; parity 0 missing | 6828 pass, 16 skip, 0 fail; parity 0 missing |
| Race (core, e2e, migrations, apis; RLS, tenant, migration, backup, realtime, CRUD, batch) | clean | clean |
| SDK, strict mode | 28/28 | 28/28 |
| Historical zz_cont diagnostics (behaviour-only copies) | 6/6 | 6/6 |

Build, vet, `make lint`, the SQL pattern check and gofmt pass.

Realtime resync failure: `bench/soak/internal/verifier` `TestPostgreSQL_SSEPoolFormalRecoveryAfterResyncThroughTheCampaignRuntime` (and one subtest) failed once in the candidate-tree validation on PG18. It passed 5 of 5 alone on the candidate and 5 of 5 on the baseline, and it passed in the full PG18 run of the integrated tree. Its cause is not identified. It is recorded as an intermittent failure, not as a clean pass.

Operational documentation (`docs/OPERATIONS.md`, "RLS policy functions"): upgrade checks, rollback with the previous binary, restoring backups from before and after the upgrade, the destructive `DROP SCHEMA ruxbase_rls CASCADE` as an operator procedure with a verified fallback backup, backup verification prerequisites, and the unverified limits: rolling multi-node upgrade, connection poolers, signing-key rotation and performance.

Performance (local loopback diagnostics only, one join rule, list policy, all rows visible): counting 1,002 rows fell from about 155 ms (PG17) and 158 ms (PG18) to about 44 ms on both (about 3.5x; faster in 4 of 4 pairs per version). One row by id: 1.03 to 0.81 ms (PG17) and 0.56 to 0.50 ms (PG18). Budget: 26.9 s charged in this round, 9.7 s remaining of the 36.6 s that were available. Retained claims: the RLS count improvement and the single-row diagnostics above, the earlier allocation reductions, and the verified query-plan improvements. Withdrawn: the 7.4x RLS figure (first design, forgeable) and all earlier system-wide wall-time and CPU claims. None of these is an API, throughput, capacity or production result.

A01-A12 reconciled against `9a5c7797`:

| Item | Disposition |
| --- | --- |
| A01 Read path | IMPLEMENTED_AND_VALIDATED; probe rewrites INVESTIGATED_NO_ACTIONABLE_GAIN |
| A02 Write path | IMPLEMENTED_AND_VALIDATED; relation batching REJECTED_FOR_CORRECTNESS_OR_SAFETY |
| A03 PostgreSQL execution | IMPLEMENTED_AND_VALIDATED; large-journal index pre-build is documented, not verified on a large journal |
| A04 RLS and authorization | IMPLEMENTED_AND_VALIDATED (signed snapshot, integrated); the earlier materialized-auth design is withdrawn |
| A05 Authentication | IMPLEMENTED_AND_VALIDATED; token-path wall and CPU not improved (unresolved) |
| A06 Memory and allocation | IMPLEMENTED_AND_VALIDATED (allocation reductions only) |
| A07 Serialization | IMPLEMENTED_AND_VALIDATED |
| A08 Hooks and internal events | IMPLEMENTED_AND_VALIDATED |
| A09 Realtime | IMPLEMENTED_AND_VALIDATED; fan-out candidate ~ baseline, no gain claimed |
| A10 HTTP, router, middleware | IMPLEMENTED_AND_VALIDATED |
| A11 Concurrency and resource | INVESTIGATED_NO_ACTIONABLE_GAIN |
| A12 Final cross-cutting | IMPLEMENTED_AND_VALIDATED on the integrated tree |

Distinctions:

- Optimization implementation completion: complete for the retained scope, including A04.
- Local engineering validation: complete on PG17 and PG18 for `9a5c7797` (one intermittent realtime failure above, not reproduced).
- Independent A11 acceptance: accepted for the RLS candidate; integration equivalence confirmed; the extreme-efficiency program's A11 verdict is unchanged (`ACCEPT_WITH_CONDITIONS` at `97a43948`).
- External performance qualification: NOT PERFORMED (LAN/SUT paired load, Linux cgroup v2 capacity, atomic crash runner, WAL streaming, dedicated sync-journal campaigns, large-journal migration, rolling multi-node upgrade, connection-pooler qualification, backup-verify script end to end on a container).
- Ranked readiness: `ranked_ready=false`.
- Production readiness: `production_certified=false`; production authorization NOT GRANTED.
- Verdict: `EXTREME_PERFORMANCE_PARTIAL_SUCCESS`, unchanged. Production verdict: `PRODUCTION_NO_GO`.

## Certification remediation (2026-12-20)

This section supersedes the earlier statements about the top-level RLS
settings optimization (`8df28cfd`) and about the realtime resync failure.

Changes after the integrated tree:

- **Deferred constraint triggers.** `8df28cfd` skipped restoring the role and
  settings in top-level RLS and tenant-guard transactions, so deferred triggers
  saw the RLS role, rule and tenant guard at commit. It is reverted (`74325d45`):
  `core/rls_strict.go` and `core/tenant_scope.go` are identical to the
  `8039d91a` baseline. The row `WP01/RLS` in the checklist is therefore
  REVERTED, not retained. Regression tests pin the commit-time state; the role a
  deferred trigger sees differs by server version (PostgreSQL 18 uses the role
  that queued the row, 17 the role current at commit), as on the baseline.
- **Update status precedence and hooks.** Compared with the baseline on the same
  inputs: the status codes for a missing record (six body variants) and the
  `Trigger` call order (ten scenarios) are identical. A test pins the statuses.
- **Signing key.** `OPERATIONS.md` states that every dump, backup, replica and
  clone contains `ruxbase_rls.snapshot_key` and that rotation is unsupported.
- **Diagnostics.** The soak verifier now logs why a journal read failed.

Validation of `a246df4e` (clean worktree, local PostgreSQL 17 and 18):

| Check | Result on each version |
| --- | --- |
| `scripts/ci-test.sh`, including E2E and parity | 6836 pass, 16 skip, 0 fail; E2E 303 pass, 5 skip |
| Race: CI focused list, realtime evidence, RLS, hooks | 473 pass, 0 fail, 0 data races |
| RLS strict mode (`apis`, `tests`) | 1529 pass, 0 fail |
| SDK, default and strict | exit 0 (28/28 in the checked log) |
| Upgrade, binary rollback, backup and restore with real binaries | 64 checks pass, 0 fail |

Build, vet, `make lint` and the SQL pattern check pass. Migration
`1763100000` has no down migration: rollback means running the previous binary.

Not run locally: the 16 skipped tests (dedicated WAL, crash, standby, embedded
PostgreSQL and performance fixtures), the Linux container jobs that run only in
CI, and the full `backup-verify.sh` (it needs the soak staging dataset).

Realtime resync failure (`...SSEPoolFormalRecoveryAfterResyncThroughTheCampaignRuntime`,
the earlier PG18 failure is preserved as a failure):

- The test deletes the whole retained journal from a goroutine that polls every
  5 ms. Delaying that delete by 3.0 to 3.5 s in a scratch copy reproduces the
  original signature (`resyncs=2 verified=0 unresolved=2`, "the journal
  inventory is unavailable") in 4 of 4 baseline runs on PG17 and PG18, and once
  on the candidate. Other delays pass or force no resync.
- Logged cause: the delete removes the newest journal row after writes stopped,
  later connections still report that row as their bind position, and the
  independent verifier rejects the missing anchor (fail closed).
- A held cluster snapshot horizon did not reproduce it.
- The same outcome is reachable with the product's own retention job: replacing
  the bare `DELETE` with `Cluster().DeleteExpired()` over aged rows gives
  `verified=0 unresolved=2` with the delay on PG17 and PG18 (candidate and
  baseline), and `verified=1` without it. So the failure is not only a harness
  artifact. It needs the whole journal pruned with no later write, which real
  retention (5 minutes) does only after an idle period.
- Effect of that state: clients resuming from a pruned position are told to
  resynchronize (nothing is silently lost), and the independent verifier reports
  the recovery unresolved, never verified. The behavior predates this branch.
  The verifier limitation itself is not changed here.
- Test change: the harness now writes one row per tenant after its delete, so
  the state it verifies from always exists (passes with and without the 3 s
  delay on PG17 and PG18).
  `TestPostgreSQL_SSEVerifierFailsClosedAfterRetentionPrunesTheJournal` pins
  the fail-closed outcome with real retention. No product code changed.

Certification verdicts are not recorded here; see `certification/pr-96/`.
No performance campaign was run; the measurement budget is unchanged (9.7 s).
`ranked_ready=false`, `production_certified=false`, `PRODUCTION_NO_GO`.

## Superseding engineering closure (2026-12-21)

This section supersedes the program-level disposition recorded above. The earlier verdict lines (`EXTREME_PERFORMANCE_PARTIAL_SUCCESS`, 2026-12-19 and 2026-12-20) are historical records and are not edited.

**Final engineering disposition (owner-accepted):** `EXTREME_PERFORMANCE_ENGINEERING_CLOSED_WITH_LIMITATIONS`. The program remains `ranked_ready=false`, `production_certified=false`, with production verdict `PRODUCTION_NO_GO`.

The subsections below are kept separate.

### 1. Engineering completion

Work-package dispositions (A01–A12), as recorded in the work-package table:

| Item | Disposition |
|---|---|
| A01 Read path | Implemented and validated; probe rewrites investigated, no actionable gain |
| A02 Write path | Implemented and validated; relation batching rejected for correctness or safety |
| A03 PostgreSQL execution | Implemented and validated; large-journal index pre-build documented, not verified on a large journal |
| A04 RLS and authorization | Implemented and validated (signed auth snapshot); materialized-auth design withdrawn |
| A05 Authentication | Implemented and validated for allocations (−17%) and bytes (−15%). Token-path wall time and CPU per operation are 2–9% above baseline, with overlapping ranges. Not claimed as a gain |
| A06 Memory and allocation | Implemented and validated (allocation reductions only) |
| A07 Serialization | Implemented and validated |
| A08 Hooks and internal events | Implemented and validated |
| A09 Realtime | Implemented and validated. Fan-out about equal to baseline; no gain claimed |
| A10 HTTP, router, middleware | Implemented and validated |
| A11 Concurrency and resource | Investigated, no actionable gain. Independent A11 acceptance for the RLS candidate `9d2f7793` is cited from the earlier sections; its record is held outside this repository (see section 6); the program-level A11 verdict is `ACCEPT_WITH_CONDITIONS` at `97a43948`, as recorded in the README |
| A12 Final cross-cutting | Implemented and validated on the integrated tree |

Rejected for correctness or safety: removal of the realtime commit stamp; realtime fan-out snapshot reuse; A02 relation batching.

### 2. Final measured engine identity

- Measured candidate: `181b8e483d6c8ca0fda30e272bb8a0e9f97cf1cf` (merge of PR #97; parents `a32bb6c4`, `dd045c44`), tree `9e952e688b4da8a03b2168045eb3c73879298b5c`. This commit is the current `main` head.
- Baseline: `8039d91a541a6ab12f137faba121420e360b11b1`, tree `25031b047706e6cb19bbd5167429d55dcd8f2ba4`.
- The integrated RLS candidate `9a5c77974904402c914a225ce907731c855e181f` is an ancestor of the measured candidate. Commits between them are recorded in the program history.

### 3. PostgreSQL 17 and 18 CI validation (verifiable references)

GitHub Actions run `50683255957` (`ci`, push to `181b8e483d6c8ca0fda30e272bb8a0e9f97cf1cf`, 2026-12-20) completed with every check successful:

- `test (17)`, job `156393422628`: successful.
- `test (18)`, job `156393422443`: successful.

Each job ran the whole suite through `scripts/ci-test.sh` against its PostgreSQL version: `go test -json ./...`, the recovered-panic check, and the parity verifier. Each job also ran the RLS strict-mode run, the focused race regression, the isolated physical crash-recovery and standby-promotion checks, the matched realtime diagnostics, and the concurrent fan-out preflight. The other jobs in the same run (`lint`, `build`, `dev` on Ubuntu, Windows and macOS, `sdk`, `ui`, `release-snapshot`) were also successful. This run does not contain lighthouse, compose or starter-integration jobs, so this README does not cite them as passing.

### 4. LAN confirmation methodology (diagnostic scope)

Every figure in this section (environment, workload, design, descriptive results and the statistical statement) comes from the private LAN accounting ledger and the owner-held campaign records. None is verifiable from this repository.

- Environment: one system under test on a LAN; application limited to 2 CPU and 2 GiB; PostgreSQL 18 limited to 3 CPU and 4 GiB; mechanical HDD root filesystem; load generator on a separate machine over Wi-Fi 5 GHz; wall-clock offset bounded from repeated probes.
- Workload: Query at 250 requests per second, 10 seconds measured per trial, one fixture (medium profile, 200,700 rows).
- Design: five predeclared matched pairs (ten trials, baseline and candidate alternated, first position fixed in advance). Each trial was bracketed by EX-02 pre- and post-fixture verification bound to trial, deployment, container, image revision, manifest and observation time, with a post-window observation. All ten trials passed EX-02, all 2,500 requests per trial were valid, and resource sampling covered each window.
- Source of the figures below: the private LAN accounting ledger held by the program owner (not stored in this repository). The owner has confirmed the accounting figures and this ledger as the source. This provenance statement is not verifiable from this repository.
- Descriptive results (ratio of medians; median of pair differences in brackets): P50 −61.2% (−61.4%); P95 −61.8% (−62.2%); P99 −50.0% (−49.0%, pair range −60.0% to −45.1%); PostgreSQL CPU −80.3%; application CPU +3.5% (about 0.005 cores; higher in every pair); CPU per successful request −62.3%.
- Statistical limit: with five pairs an exact two-sided sign test cannot go below p = 0.0625. These results are descriptive and are supported only within the tested scope.

### 5. Final measurement ledger

- The figures in this section (the 59 measured windows, the 1,790.3 s and 9.7 s program figures, and the 590 s and 10 s LAN figures) rest on the private LAN accounting ledger held by the program owner. They are not verifiable from this repository.
- Measured windows: 59 in total (campaign 1: 1; campaign 2: 42; pilot runs: 6; confirmation 1: 10). Pilot trial 13 aborted before its window and is not charged.
- Budgets are independent and neither replaces or supersedes the other. Original EXTREME Performance Program: allocated 1,800 s, consumed 1,790.3 s, remaining 9.7 s (the 9.7 s figures earlier in this README refer to this program). Separate LAN Diagnostic Benchmark Campaign: allocated 600 s, consumed 590 s, remaining 10 s.
- Warm-up windows are recorded separately in the private ledger and are not charged against the measured budget. This README does not state a warm-up count.

### 6. Remaining qualification limitations (not performed, not claimed)

- Production certification was not performed: `production_certified=false` and the production verdict `PRODUCTION_NO_GO` stand.
- High-rate Mixed workload; maximum sustainable throughput.
- SSD/NVMe and wired-Ethernet comparisons.
- Contabo VPS comparison; Contabo networking remains unresolved. (Owner-supplied limitation from the closure directive; not previously recorded in this README; not verifiable from this repository.)
- Detailed memory attribution.
- RLS and realtime ablation where justified.
- Remaining capacity and production recovery gates.
- The RLS candidate `9d2f7793`, cited in the earlier sections above for A11 acceptance, does not resolve as a git object in this repository clone. It appears in the commit message of the integrated RLS snapshot `9a5c77974904402c914a225ce907731c855e181f`. The acceptance record is held outside this repository, so this README does not verify that acceptance from git objects. The owner should confirm the SHA is resolvable before relying on it.
- Two realtime non-race assertions failed in one full run and did not reproduce when rerun alone or in later full runs; cause not established.
- The Mixed EX-02 prerequisite assumes a read-only workload and must be extended before any write-containing result is accepted. (Owner-supplied limitation from the closure directive; not previously recorded in this README; not verifiable from this repository.)

`ranked_ready=false`, `production_certified=false`, `PRODUCTION_NO_GO`.
