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
