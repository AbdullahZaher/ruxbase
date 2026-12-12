# Cumulative security and atomic realtime capture — engineering evidence

2026-12-12 (Asia/Riyadh). This is implementation evidence, not an A11 verdict or qualification acceptance. The immutable application candidate is the Git commit containing this report; its exact commit/tree are recorded in the successor PR and independent assessment inputs after commit creation. `qualificationPass=false`. Production remains **NO-GO**. Targeted VPS readiness is **NOT READY** pending the gates below.

## Identity and integration

Protected main remains `73c17a053978cf78bea5bfc7d0ea1c12cb93697b`. The integration checkpoint `a81cdb6c6e1b015d0307f665d72be8685e27c4ad`, tree `457358a5caa077aa96a715ee84cbaf4676a3737d`, has exactly these parents:

- PR #82 application `e117b75eba46ef29b2797dd24d5e2c6f32878329`, application tree `ac9704d2ec9c755ed606c3ef23f1fb9e9eba6e06`.
- PR #89 cumulative `f6e3b8a3b35f43b5535bd6aeb4185a2147723175`, which contains PR #87 `fc02bf5b73e07f92f0b6ff56045e74805f8be832` and PR #88 `269a1e79ce111c84002312101d779b712f14db0c`.

PR #89 was integrated once; #87/#88 were not separately integrated. PR #82 certified evidence head `c528e0df8a78e8f6d0c8c28c5112ec6691afca56` remains historical, not approval of this changed application. Original branches, reports, certification records, failed campaigns and VPS evidence are preserved. No existing certification file is changed by this cumulative candidate. The branch is `fix/cumulative-security-realtime` in an isolated successor checkout.

## Architectural correction and mutation coverage

The forward migration `1762700000_ruxbase_atomic_realtime_capture.go` installs owner-controlled PostgreSQL AFTER row triggers directly into the existing WAL-logged `_realtime_events` journal. Collection INSERT/UPDATE/DELETE and their journal records commit in the same transaction. Capture failure aborts the source statement; transaction/savepoint rollback removes the delivery obligation. Post-commit hooks now discover the already committed row and wake the existing frontier. No separate outbox or delivery worker was introduced. A lost notification, lost COMMIT reply or writer crash cannot erase committed recovery information.

Journal ordering remains `(commit_xid, created, id COLLATE "C")` with the existing xid8/horizon fence. The sequence orders operations within one transaction; it does not establish transaction commit order. Source ID changes capture delete-old/create-new. OLD snapshots protect deletes, NEW snapshots preserve mutation payloads. Persisted snapshots are restored through field database preparation and PostScan, preserving password hashes, JSON numeric precision and persisted-record state. Delivery still performs current authorization. The bounded local cache is an optimization and its repeated registration accounting is tested.

| Existing mutation source | Atomic participation |
| --- | --- |
| Records API | Collection row DML reaches the trigger, including custom models writing those tables |
| Offline sync | Existing outer transaction and mutation savepoints; no committed obligation for rolled-back work |
| Batch/bulk operations | Every affected collection row, in the original transaction |
| SQL table gateway | Direct collection-table DML |
| SQL RPC | Collection DML inside already authorized exposed functions; RPC trust boundary unchanged |
| Go/JavaScript hooks | Model methods and native collection-table DML |
| Direct PostgreSQL writes | Collection DML, including the existing replication-source contract |
| Cascades/relation cleanup | Native and application row operations share the source transaction |

Views, arbitrary tables not exposed as collections, schema/DDL changes and internal non-record metadata are not new row-event sources. Collection-table SQL TRUNCATE is rejected explicitly; row deletes remain available. Trusted database owners must not disable capture or tamper with internal objects. Capture does not change the replication source's existing delivery selection. At-least-once semantics and existing replay bounds remain; no exactly-once promise is made.

Capture lock waits and application discovery queries are bounded to 15 seconds. The per-node frontier observes committed rows in bounded batches, including with no subscribers; polling discovers durable information and is not the durability mechanism. No per-subscriber polling or global write transaction serialization was added. Captures are not pruned until first observation establishes the existing five-minute retention interval. Exact cursors retain the horizon and original journal key, including their existing cursor-age limit.

Legacy timestamp recovery uses first post-commit observation time. All unobserved captures remain eligible within existing result bounds regardless of transaction start time. A late commit therefore cannot disappear behind an advanced baseline while observation is delayed. Repeated results are permitted; clients reconcile idempotently. Overflow, unavailable history and unverifiable authorization still require recovery under the existing contract.

## Conflict reconciliation and F01–F04 disposition

| Area | Cumulative behavior and local disposition |
| --- | --- |
| F01 | Atomic source/journal capture implemented; deterministic RED preserved and GREEN on PG17/18. Independent closure pending; historical S4 record remains open. |
| F02 | PR #87 authentication adopted with PR #82 delivery-time checks, token-bound cross-node presence ownership, current roster authorization and fail-closed stream disposal. Credential removal, token rotation, membership removal, tenant suspension and injected identity lookup errors are covered. A11P-82-01 remains open. |
| F03 | Verified tenant write guard covers non-superuser deletion of unscoped roots, indirect cascades and relation cleanup. Unsafe writes reject and roll back; explicit superuser administration remains allowed. Direct/indirect, concurrent and rollback regressions pass. |
| F04 | Legacy tenant settings alone do not confer authority. Restrictive policies verify membership, and tokenless scope is restricted to the trusted table-owner server session. External/anonymous role and hidden-column grants are restricted. Verified service scopes and revocation remain enforced. Distinct external logins are tested. |
| Offline sync | PR #82 outer transaction, savepoints, locking/cancellation, commit-dependent acknowledgements and delete receipts retained; PR #89 verified tenant scope added and rechecked around waits. F01 only adjusts GET timestamp recovery; POST transaction semantics remain. |
| Realtime/cluster | Ordered frontier, replay fencing, observer evidence, final authorization, publication bounds and authorized delete snapshots retained. Signed cluster messages remain wake-ups, with the journal as inventory. Database read faults retain retry/disposal behavior rather than advancing connected clients over unread batches. |
| SQL Gateway/RPC and tenancy | Guarded CRUD, collection options, relation restrictions, RLS and trusted function boundaries integrated semantically. No broadening of database privileges and no claim that legacy RLS equals membership-verified tenant scope. |

A01 owns integration and evidence. A02 tests, A03 capture/migration review and A05 implementation review were separate implementation streams; they are not certifiers. Their F01 streams used disjoint ownership in the shared integration checkout, rather than isolated worktrees for every stream. This coordination limitation is recorded. Agent usage limits interrupted those streams; A01 completed the bounded work. Fresh A11 sessions must remain read-only and independent.

## RED/GREEN and test reconciliation

The original `TestS4CrashBeforeGapFlushReproducesSilentResumeAcceptance` RED shows journal and gap insertion rejected while the mutation was acknowledged, then unsafe reconnect acceptance after writer-memory loss. Its log is copied unchanged into `raw/` and its original path/hash remains in `manifest.json`.

An additional deterministic RED, `f01-legacy-late-commit-red-pg17-03.log`, shows HTTP 200 with empty records/deletions after a deletion commits across a timestamp baseline. GREEN covers both ordinary and delayed first observation, including cursor advancement while observation is unavailable.

The new atomic tests cover commit before publisher startup, writer socket loss, rejected capture and retry, transaction/savepoint rollback, out-of-order commits held by the horizon, bulk/native cascades, connected/reconnecting SQL delivery with tenant isolation, retention, two immediate PostgreSQL crashes, and an unread COMMIT acknowledgement independently confirmed committed before dropping the writer socket. Further cases cover delayed observation, pending timestamp recovery, a 1,000-row idle backlog, snapshot field fidelity and bounded duplicate registration. The physical crash test is explicitly enabled only against a disposable `/scratch/pgdata` instance.

Existing best-effort journal failure tests now require rejected/rolled-back source writes and no ghost delivery; ordering and retry assertions remain. Blocked journal tests require source commit to wait at the capture barrier. The historical commit-fence rollback test targets that migration without downgrading newer security migrations. The durable replay-gap test still checks cross-node gaps, fresh baselines and expired history after separately verifying capture rollback.

Replication warm-up must observe a replication-source journal entry, not merely a hooks capture. The prepared-role fixture excludes the private capture function from its expected EXECUTE manifest instead of granting extra privileges. A strict-RLS collector defect was corrected: closed discarded-client channels are disabled after draining rather than spinning until timeout. The original 250 ms timeout, expected frames and authorization assertions are unchanged. All earlier failures and reruns are preserved.

## Verification at application freeze

| Verification | PG17 | PG18 |
| --- | --- | --- |
| Full API, ordinary RLS, 205 top-level tests/run | PASS | PASS |
| Full API, strict RLS, 205 top-level tests/run | PASS | PASS |
| Full core, 520 top-level tests/run | PASS | PASS |
| Full e2e, ordinary RLS, 207 top-level tests/run | PASS | PASS |
| Full e2e, strict RLS, 207 top-level tests/run | PASS | PASS |
| Dedicated atomic suite including physical crash, 14 top-level tests/run | PASS | PASS |
| Race subset: queues and non-HTTP atomic recovery/fidelity cases | PASS | PASS |
| Clean/populated capture migration and legacy tenant-policy injected failure/retry | PASS | PASS |

Migration tests compare policies, ACLs, functions, sequence, triggers, expiry column/index and source/journal contents after injected SQLSTATE 22012, then verify retry. Clean installation is also exercised by each fresh fixture. Forward migrations preserve existing history; generic downgrade is rejected. Stop all cluster application nodes before combined migration; use a reviewed backup/recovery plan to revert. No mixed old/new application cluster upgrade is endorsed.

Build all packages, full `go vet -structtag=false ./...`, and SQL-pattern checks pass. Builds use `-buildvcs=false` because the read-only sandbox excludes external worktree Git metadata; source and binary identities are recorded separately. Generated JavaScript hook types are refreshed (the generator also reorders declarations); contract references verify 57 evidence blobs and 57 of 60 static routes, with three MCP methods documented separately. No public route/feature expansion occurred.

Full hosted required CI, the complete HTTP/security/offline race job, SDK/UI/other required workflows and App certification status still require the successor PR; local results are not substitutes. E2e starter execution used the available Linux Node 24 fixture, with the starter-specific tests additionally passed on Node 26; this is not a claim that the complete local e2e package used Node 26.

## Performance

`performance.json` retains all three sequential pairs per major and their paired ratios. Each arm uses the identical authenticated fixture, 2,048 mutations, 16 authorized and 8 forbidden clients, CPU=2, memory=4 GiB and a network-isolated disposable database runner. All twelve arms deliver 32,768 authorized frames with zero missing or unexpected frames. The pinned a81cdb6c control receives the identical measurement instrumentation only.

| Median measurement | PG17 control → candidate | PG18 control → candidate |
| --- | --- | --- |
| Throughput, events/s | 149.525 → 140.286 | 381.271 → 340.689 |
| p95, ms | 10.969 → 12.204 | 3.211 → 3.693 |
| p99, ms | 14.979 → 16.474 | 3.699 → 4.854 |
| Database statement calls including setup | 76,256 → 80,515 | 76,256 → 80,481 |
| Cgroup CPU, seconds including setup | 23.613 → 25.003 | 10.096 → 10.947 |
| Cgroup peak memory, bytes | 201,179,136 → 202,723,328 | 210,489,344 → 213,610,496 |

Median statement calls rise approximately 5.6%; allocation rises approximately 0.3–0.4%. Goroutines are 2 before and 3 after in both arms. Recovery discovery uses the existing 500 ms active-node polling cadence; notification-driven and deterministic idle-backlog recovery are tested. Physical crash recovery is demonstrated, not a production recovery-latency SLA.

This shared Docker Desktop host varies materially between runs; individual paired regressions remain visible in the JSON and raw logs. Cgroup CPU/memory include PostgreSQL/bootstrap, not isolated application RSS. Initial 512-event pairs, the batch overlapping other tests, the failed executable-permission attempt and the sequential rerun are all retained. These measurements are diagnostic, not acceptance of all B01–B13 budgets. The repository's PROPOSED Scope A subset is not substituted for approved full budget verification. Memory, capacity/retention, host time-series and network/SSE budget findings remain open. No threshold was changed or relaxed.

## Remaining gates and stop conditions

1. Fresh independent A11 Primary and Secondary inspection/test verdicts on the exact successor identity; implementers may not issue them. Commit their reports and records unchanged under the successor PR evidence directory.
2. Required hosted CI, including complete race/security/offline coverage and supported toolchain checks; verify the exact-head status from GitHub App 6154532. Do not alter Ruleset 27761929 or the certification gate.
3. Complete applicable approved performance-budget evidence; the bounded local comparison does not close historical memory or qualification findings.

No unproven extra feature or general redesign is proposed. Strict S7, R05-A/B/C, A11P-82-01, historical S4 and memory findings remain open absent independent supporting evidence. Local GREEN is engineering evidence and does not retrospectively qualify historical failures. No PR merge, VPS operation, production deployment, formal 168-hour campaign or retrospective qualification was performed. Separate owner authorization remains required before targeted VPS validation and before any eventual merge. Production remains NO-GO.
