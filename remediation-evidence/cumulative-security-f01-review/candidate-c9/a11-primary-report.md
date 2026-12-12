# Independent A11 Primary assessment — PR 90, c9 candidate

## Identity, provenance and independence

PR: https://github.com/AbdullahZaher/ruxbase/pull/90
Candidate commit: `c9d928aa9600136a86e1563ec60ebb57eae1ff5c`
Candidate tree: `f02f426055c7a5c37465c32e4609908f28b4b44c`
Protected base/merge-base: `73c17a053978cf78bea5bfc7d0ea1c12cb93697b`
Protected base tree: `397d41f7520d12b57f69eb0ef41c26b5ccc933a6`

A11 Primary was freshly invoked for this candidate at 2026-12-12T15:49:35Z in the existing collaboration session `/root/a11_primary_90`. Assessment identifier: `a11-primary-c9-20261212T154935Z`. Model: inherited GPT-6; the exact runtime build identifier is not exposed. This is a fresh assessment invocation, not a fabricated new runtime session. I did not participate in implementation of this candidate or its predecessors. I changed no repository file, ref, PR, gate, ruleset or historical record and sent no GitHub review/comment. My probes, generated review inventories, logs and report were written only to my own scratch directory.

I independently verified the Git commit/tree and merge-base, then exported the candidate with git archive into my own source-c9 snapshot. Every one of its 2,699 tracked blobs matched the frozen Git objects; zero mismatches. Builds and runtime source mounts used that immutable snapshot. Live PR metadata independently showed the same head, protected base, open draft status, 198 commits and 343 changed paths. Earlier candidate identities and checkpoint reports were not treated as current certification.

The coordinator's implementing sessions remain separate: /root, /root/a02_f01_tests, /root/a03_capture_review, /root/a05_f01_review, /root/a04_tenancy, /root/a05_realtime and /root/a07_sync. No implementing session is attributed as A11. I did not seek or use the Secondary's current assessment or historical findings. The two committed historical Secondary artifacts received structural/digest inspection only so that their integrity could be included in the path inventory without importing their conclusions.

## Concrete scope and inspection

Critical scope is true: this is the full cumulative protected-base-to-candidate PR, including security, authorization, tenant authority, SQL Gateway/RPC, realtime, sync, migrations, CI, generated references and committed evidence. I re-read the certification policy and executable gate and inspected the applicable repository instructions. The JSON `inspected_files` array contains all 343 changed paths, including the complete changed-file inventory obtained locally from Git rather than a capped API listing. Inspection-index.json records a SHA-256 and the inspection method for each path.

Coverage is targeted, with deep semantic review of critical runtime code and changes, adjacent assertions and regression fixtures. Every path received content/structure inspection; this does not mean that every line of every generated declaration, historical log or large test corpus was read. Generated declarations were inspected as an API surface; evidence JSON was parsed as schema/inventory and checked against pinned hashes; test files were inspected through symbols and selected safety assertions. Historical Secondary evidence was deliberately not read for assessment content. These distinctions are explicit in the index and are not claims of comprehensive formal verification.

The critical symbols inspected include core.InstallRealtimeCapture/syncRealtimeCapture/InstallRealtimeRetentionFence, cluster.DeleteExpired, realtimeObserveCapturedCommits/realtimeCapturedRecord, the frontier step/prepare/currentEndPosition/horizon logic, checkPrunedHistory/realtimePruneBaseline, realtimeHistoryAvailable and exact/timestamp replay conditions, realtimeCheckRecordSnapshotAccess/realtimeSnapshotMatches/realtimeRecordDeliverer/realtimeDeliveryAuthorized, realtimeReplayCursorForClient, CheckRequestTenantId/IsTenantMemberId, CanAccessRecord, RunInTenantScope/RunWithTenantWriteGuard, tenantPoliciesSQL/UpgradeTenantRLSPolicies, the SQL Gateway service/tenant guards and RPC access-rule evaluator, realtimeDeltaSync/realtimeBatchSync and delete receipts, transaction savepoint failure propagation, presence ownership binding, experimental visibility/manifests, observer/archive boundaries and qualification-evidence classifications.

## Findings

### A11P-C9-01 — HIGH, mandatory, open: reserved-identity guard treats metadata-read failure as absence

Source: `core/tenant_scope.go` lines 99–108 and 140–151; consumer: `apis/record_crud.go` lines 343–348.

IsTenantMemberId is the guard used during non-superuser auth-record creation to reject an identifier already reserved by tenant membership. Its membership-count query fails conservatively, but its preceding table-existence check does not: hasTenantTables discards a database error and returns false, causing IsTenantMemberId to return false before checking the membership. The guard therefore cannot distinguish confirmed absence of the optional tables from an interrupted metadata read. This weakens the reserved-identity protection precisely under infrastructure failure. The API consumer interprets false as no reservation and continues; this is a security boundary, not only an availability discrepancy.

I independently demonstrated the predicate failure on both PostgreSQL 17 and 18 using a real disposable membership fixture and one narrowly injected metadata-read infrastructure error. The ordinary positive control recognizes the real reservation. Under the injected interruption the predicate reports no reservation. Actual output on both majors is `existing membership positive control=true; metadata read interrupted=true; reserved under uncertainty=false`; the conservative-safety assertion fails. Logs reserved17.log and reserved18.log, with checksums in the evidence inventory, preserve the result. The test checks the predicate only; I did not execute or claim a complete end-to-end abuse flow.

Required remediation is to preserve database uncertainty across this metadata check and reject or otherwise fail closed at the auth-creation guard. Confirmed absence of optional tenant tables can remain a distinct supported state. Cover metadata-probe failure, membership-count failure and ordinary absent/present states independently. No source fix was authored by A11. The independently executed failing security regression is not waived.

### A11P-C9-02 — LOW, nonmandatory, open: realtime documentation mixes historical and current capture statements

`docs/REALTIME.md` around lines 760–812 retains present-tense descriptions of post-commit best-effort journal insertion and a non-atomic journal, while the later proposal says not to claim the atomic alternative is implemented. `docs/COMPATIBILITY.md` correctly describes the current default collection triggers and retention fence. The REALTIME headings give architectural/historical context, and I found no runtime behavior changed by this wording. Treat this as a nonblocking editorial follow-up to make the current contract and historical proposal boundaries clearer; it does not justify changing this frozen candidate during certification.

## Independently verified engineering behavior

F01: collection INSERT/UPDATE/DELETE and NEW/OLD journal snapshots participate in the same physical database transaction. Capture failure rejects the source mutation; transaction/savepoint rollback removes the obligation. The production migration makes the existing journal logged and installs collection triggers, including collection DDL lifecycle synchronization. SQL TRUNCATE rejects explicitly. Post-commit discovery and notifications are wake-ups over durable inventory, rather than the sole recovery record. The selected tests cover writer loss, lost commit acknowledgment, physical database crashes, delayed observation, pending timestamp recovery, out-of-order commit horizons, bulk/cascade writes and cache/value fidelity.

The retention correction deletes expired capture rows and persists the monotonic highest-pruned position in one SQL statement. A fence-write failure rolls back deletion. Connected streams check pruning after loading their batch and resync/discard before accepting a later cursor over missing history. Fresh bindings establish collection baselines; exact replay compares journal positions, while legacy timestamp recovery checks observation time. I reviewed the concurrency, baseline and history conditions and independently ran the blocked-frontier, failure-rollback and concurrent-prune regressions on both majors. Delivery remains at least once and bounded by the documented replay contract.

F02: current snapshot-rule/filter and current-record replay paths carry typed query errors; manage-rule and enrichment errors no longer become silent denial. Tenant-authority metadata/count errors in CheckRequestTenantId are not cached as completed denials. Delivery stops the uncertain stream before a later cursor or gated live delivery can conceal a skipped event. Current identity/token generation, membership and tenant state are rechecked at delivery, with token-bound presence ownership. My separately authored deleted-snapshot fault probe now passes on both majors: the error case is discarded before any application cursor, while the no-fault control receives both frames. This positive result does not erase A11P-C9-01 in the separate reserved-identity predicate or close a full formal R05 campaign.

F03/F04: inspected write guards cover unscoped non-superuser deletion, indirect cascades and relation cleanup inside the enclosing transaction. Restrictive tenant policies verify authority and do not trust a caller-controlled tenant setting alone. The trusted-owner tokenless service exception is bounded by service scope/status and table-owner session identity; external/anonymous login negatives and hidden-column grants are tested. Selected strict-RLS e2e cases independently pass on both majors, including external login denial, service revocation/scope, same-tenant positive controls and cross-tenant cleanup rollback.

Sync retains the outer transaction, mutation savepoints, row-lock/cancellation boundaries, post-wait authority checks, commit-dependent acknowledgments, hashed delete receipts and recreated-record protection. Gateway/RPC values remain bound, exposed columns/rules are checked and trusted function execution remains an explicit existing boundary. Migrations preserve data on injected late SQL failure, recover on retry and reject unsafe automatic downgrade. Coordinated cluster-stop/backup recovery requirements remain documented; no live upgrade or deployment was performed.

The capacity validator now requires the capture cardinality generated by its fixture, while the Go fixture validates exact source/capture identity and snapshot inventory. Resource thresholds were not relaxed. All 17 independent Python validator tests pass, including missing/duplicate capture negatives. All 57 current contract-reference Git blob pins and all 24 historical committed-evidence SHA-256 entries independently match. Historical diagnostics were checked for integrity and classification only, not reused as current test execution or a performance-acceptance verdict.

## Tests and evidence

I independently built the current candidate API and e2e binaries using Go 1.27.5, an empty environment, offline module cache, GOPROXY=off/GOSUMDB=off and a network-denying build sandbox with writes confined to my scratch directory. Runtime tests used no-network Docker containers with read-only source/root filesystem, dropped capabilities, no-new-privileges, disposable PostgreSQL tmpfs and a non-superuser/NOBYPASSRLS application identity. No production/VPS, customer data, ambient application credentials or external service target was used.

- Current candidate API security/atomic/retention/snapshot/tenant/sync subset: 25 top-level tests pass, zero skips/failures, separately on PG17 and PG18.
- Current candidate strict-RLS e2e tenant/SQL Gateway/migration subset: 17 top-level tests pass, zero skips/failures, separately on PG17 and PG18.
- Independently authored deleted-snapshot safety regression and no-fault control: both pass separately on PG17 and PG18.
- Independently authored reserved-identity uncertainty regression: fails separately on PG17 and PG18, linked to A11P-C9-01; its real-membership positive control succeeds.
- Current capacity runtime-validator suite: 17 Python tests pass in no-network Docker. An earlier local interpreter launch was blocked by the build sandbox's Xcode library access; no test executed in that attempt. The blocked attempt is retained separately and is not a candidate failure or a passing test.

The full API suite was also freshly executed on both PostgreSQL 17 and 18, separately in ordinary and strict RLS modes: each of all four runs exits0 with 215 top-level tests passing, zero failing and three opt-in diagnostic campaigns skipped. Those skips are listed explicitly in the JSON and full-api-summary.json; they are not claimed as executed performance acceptance. Commands, runner scripts, original probe source/overlay, binary hashes and raw log SHA-256 values are recorded in the evidence inventory. Passing selected regressions do not override a failed mandatory predicate test.

Exact-current hosted CI was independently queried through the GitHub connector. Run 48993117316 completed all ten jobs successfully, including PostgreSQL 17/18, lint/build/vet, SDK, UI, embedded-platform tests and release snapshot. Candidate docs, capacity and other diagnostic workflows also reported success. These are separate hosted observations, not tests claimed to have been executed by A11. The hosted green result does not cover the additional independently discovered predicate regression and cannot supersede it.

## Limitations

This assessment certifies no other application commit/tree, and any later application change requires renewed review. Coverage is the targeted 343-path inspection described above, not a line-by-line proof of the entire inherited application or all generated output. I independently executed the listed tests only. I did not independently perform a complete platform soak, multi-host fault campaign, all supported deployment upgrades, standby promotion or all resource/performance acceptance gates. Hosted job status does not constitute independent reexecution of every hosted command.

Strict S7, formal R05-A/B/C, A11P-82-01, historical S4, full B01–B13 and memory-budget findings remain open unless separately closed by independent evidence. Nothing here retroactively relabels historical campaigns or approves budgets. `qualificationPass=false`; production NO-GO. The selected engineering successes do not establish targeted VPS readiness. Owner acceptance, merge, qualification, release and deployment remain distinct decisions. No such action was taken or authorized by this report.

## Verdict

REQUEST_CHANGES

A11P-C9-01 is a demonstrated open mandatory security finding on the exact current candidate. The correction of other inspected regressions and green hosted CI do not justify passing this candidate while that finding remains open.
