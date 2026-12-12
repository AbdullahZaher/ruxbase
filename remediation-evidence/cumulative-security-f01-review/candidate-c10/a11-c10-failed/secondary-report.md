# A11 Secondary assessment of PR #90, frozen c10

## Verdict

REQUEST_CHANGES

The candidate has an open F02 continuity defect identified by source inspection and a demonstrated documentation reference integrity failure. The independent regression selections below passed. They do not cover the remaining resolver consumers and do not establish overall qualification or production approval.

## Candidate and provenance

- Candidate commit: `6b7388d221fc9ddd67c418d00437fcecae1b603e`
- Candidate tree: `903f33cb0cfa06823f132253f3efe0d8cc4f5dce`
- Protected main / merge-base: `73c17a053978cf78bea5bfc7d0ea1c12cb93697b` (base tree `397d41f7520d12b57f69eb0ef41c26b5ccc933a6`).
- PR: https://github.com/AbdullahZaher/ruxbase/pull/90, open draft when checked; live head matched c10 at the initial lookup.
- Assessment invoked/first pinned: 2026-12-12T17:11:22Z. Runtime session `/root/a11_secondary_90`; model GPT-6 / Codex, exact runtime alias not exposed. This is a separate c10 request in the same independent review runtime, not a newly spawned session. No implementation participation. No collaboration with the current Primary or access to their new scratch/output.
- Critical scope: true. Base-to-c10 Git diff has **395 changed paths**, no renames. The older requested count343 belongs to c9 and is not the c10 inventory. `path-index.json` binds every path, status, SHA256, per-file diff checksum, and available symbol/heading inventory. The appendix and JSON record enumerate all395.

Only reviewer-owned scratch was written. An exact `git archive` snapshot was used instead of a mutable checkout for builds/tests. After tests, all2,751 tracked blobs were checked against c10 and matched (`full-snapshot-check.json`); all395 changed-path bytes matched Git as well (`snapshot-identity-check.json`). Root source, refs, PR, committed evidence, certification directory, branch rules, and unrelated containers were not changed.

## Findings

### C10-S01 — high, mandatory, open: realtime consumers still erase tenant lookup errors

This finding is **source-traced; unexecuted end-to-end**. It is assessed from current c10 bytes, not inherited from a c9 verdict.

c10 correctly adds an error-preserving `CheckTenantMemberId` guard and a `checkedTenantRestriction` path. `CheckRequestTenantId` errors are returned alongside defensive FALSE, retained as `RecordFieldResolver.tenantRestrictionErr`, and returned by `RecordFieldResolver.UpdateQuery` (core/tenant_scope.go:183; core/record_field_resolver.go:147,642). Current-record `CanAccessRecord` therefore propagates the joined ListRule error. The three new regression cases independently passed on PG17 ordinary and PG18 strict, including collision reservation, HTTP500/no auth record creation, a positive active-member control, retry, and current-record stream discard.

Two realtime consumers still erase the newly preserved error:

1. `realtimeCheckRecordAccess`, after building a subscription filter, calls resolver.UpdateQuery then returns `(false,nil)` for any error (apis/realtime.go:1391).
2. `realtimeSnapshotMatches`, used for deleted-record rule and subscription-filter checks, does the same (apis/realtime_cluster.go:525).

The connected delivery layer records `realtimeAccessFailure`, records recovery state, and discards the client only when `accessErr != nil` (apis/realtime.go:1009 and1827). An ordinary `(false,nil)` is skipped while the connection can continue. The same infrastructure failure that c10 now preserves in the resolver is therefore lost on these two paths. This establishes a real error-contract violation. A silent omitted event followed by a later cursor is the resulting continuity risk; I did not execute an end-to-end reproduction of that sequence and do not claim one. There is no demonstrated cross-tenant disclosure.

The added `TestRealtimeTenantJoinAuthorityFailureStopsConnectedStream` constructs a relation in a **ListRule**, then invokes the current-record test helper. It does not exercise subscription query filters or deleted snapshots. Passing that case does not cover either remaining conversion site. Preserve backend errors through those consumers and add appropriate existing-style coverage before a new candidate is certified.

### C10-S02 — medium, mandatory, open: sealed documentation references are inconsistent

An independent check of57 manifest entries found two stale blob references in `docs/contracts/reference.json`:

| Path | Manifest expected blob | c10 actual blob |
| --- | --- | --- |
| docs/REALTIME.md | c4c69aabce666936e6ac836f17c70a6bad90c644 | d38f7171d1467eb197cc188641f892aa7dd455f6 |
| apis/record_crud.go | f4c25bec8497e25e7437b7b3192375804a4fc6c8 | e5243c915444f079ec45659b58a827a0ca92cf80 |

This is independently demonstrated by `reference-check.json`. Hosted docs-performance run49002154166 / job150721190536 fails “Build sealed development artifact” with `Reference evidence changed: docs/REALTIME.md` (exit1). Its log checks out synthetic PR merge8269036aebf37fb6601cae764297425a4a086f02; it is c10-associated PR CI, not claimed as a direct exact-head checkout. docs-build-candidate49002154181 also reports failure in the exact-SHA workflow lookup, but its separate logs were not inspected. Regenerate the manifest through the repository mechanism and re-run the affected checks without weakening validation.

## Cumulative source and compatibility assessment

F01: `core/realtime_capture.go` installs row triggers into the existing WAL-logged `_realtime_events` journal in the same PostgreSQL transaction as record DML. Capture failure aborts the statement; post-commit publication is a wakeup rather than the sole durable obligation. The function has a fixed search path, restricted ACLs, a15s lock timeout, handles id changes as delete/create, captures native cascades, and rejects TRUNCATE outside the contract. `apis/realtime_frontier.go` uses xid8 horizons so unresolved earlier transactions cannot be skipped. Snapshot preparation/postscan and delayed observation expiry preserve delete fidelity and late commits. `core/base.go`, `core/realtime_retention.go` and `apis/realtime_retention.go` maintain an atomic durable prune position in the existing recovery-gap registry, with fresh subscription baselines, existing-connection resync, exact cursor comparisons and legacy timestamp observation watermarks. This bounds pending capture retention without silently advancing affected streams. The current atomic capture, rollback/savepoint, native bulk/cascade, unhooked SQL, delayed observation, physical immediate crash, lost commit acknowledgement and prune-crash repository tests passed. No exactly-once claim is made; at-least-once recovery/idempotence remains the intended contract.

F02: current credential/token/membership checks are retained for record and ephemeral delivery, token-bound presence ownership, cross-node dispatch and roster filtering. The new identity reservation check no longer returns availability on membership-table errors, and its positive/negative regression passed. Memoized guest access excludes authenticated identities and does not cache errors. However C10-S01 leaves F02 incomplete for relation-dependent subscription filters and deleted snapshots; the new evidence README's broad claim that joined relation failures reach stream discard is only established for the tested ListRule/current-record path.

F03: verified tenant guards remain on direct and indirect API mutations. Unscoped-root deletes use `TenantWriteGuardDenyAll` to cover native cascade and relation cleanup, within rollback/savepoint boundaries; explicit superuser administrative behavior remains. The current cumulative unscoped deletion regression and tenant ownership/scoped collection selections passed. Source inspection covered guard restoration and concurrent transaction isolation. This is not a claim to have independently enumerated every possible foreign key topology or all concurrent schedules.

F04: a client setting is not proof of tenant membership. Restrictive tenant policy verification, legacy/unexposed table grant revocation, anonymous/external-login denial, persisted service scope checks and tokenless trusted owner-session restrictions remain present. `tenantPoliciesSQL` restricts the tokenless path to ruxbase_authenticated where session_user owns the table. Current cumulative external/anonymous/owner-role and SQL Gateway/RPC authorization selections passed. Trusted in-process Go/JS/server SQL remains privileged according to the documented contract; this review does not turn caller-provided principal objects into authenticated external authority.

PR82 compatibility: the outer offline sync transaction, nested savepoints/shared fatal state, lock-before-write/current authority checks, cancellation, commit-dependent responses, durable deletion receipts/idempotent reservations, replay overflow/history detection and deleted snapshots remain in the cumulative source. Ordered frontier delivery, connection fencing, observer provenance, final auth checks, bounded publication and token-bound presence were inspected. Selected sync/API/realtime integration cases passed. C10-S01 is specifically an exception to the intended error/continuity behavior and prevents a blanket preservation claim.

Migrations: historical migrations remain separate from forward durability, verified-tenant-authority, atomic capture and retention-fence migrations. The fresh selected e2e tests exercised absent capture objects, preserved legacy journal IDs, clean/populated rollback after injected late division-by-zero, then retry with retained source rows; the tenant policy test compared policies/functions/ACLs and data before and after rollback, then installed restrictive policy and removed external grants. These ran PG17 strict and PG18 ordinary. Fresh core migration runner up/down, missing-applied cleanup and concurrent-up tests also passed PG17 ordinary/PG18 strict. This is selected clean/populated/injected-retry coverage, not an independently re-executed full historical migration matrix on each strict/ordinary combination.

Capacity/performance: the capacity validator now requires one realtime capture per source row (`l.rows == count`), and its regression rejects missing/duplicate captures; resource thresholds are unchanged. The selected17 validator unit tests passed independently, and hosted capacity smoke reports success. The older first-run failure is retained as historical evidence, not erased or counted as a new c10 product failure. Existing performance medians are diagnostic; no independent B01-B13 acceptance or memory budget closure is asserted.

Generated/reference review: generated JS declarations and public docs were included in the cumulative inventory. No independent type regeneration/build of the complete website was performed. C10-S02 is the demonstrated generated-reference blocker. I did not label a missing generated declaration as a proven JS runtime defect without checking exposure semantics.

Evidence integrity: all38 entries in c10's committed SHA256SUMS match (`c10-evidence-check.json`). Retained failed build/read-only harness runs and later writable/host reruns are distinguishable. Author logs remain author evidence, not my independent execution. The original F01 manifest describes its historical checkpoint; it does not by itself bind current c10 source. Committed c9 reports were inspected as historical reports only; neither their verdicts nor a prior PR82 certification approve c10.

## Tests

Independent builds used Go1.27.5 (go.mod1.27 baseline), offline module cache, GOPROXY=off/GOSUMDB=off, empty environment, sandboxed read-only source and reviewer scratch cache. Existing test binaries ran in disposable pgvector PostgreSQL17/18 containers with network none, read-only root, dropped capabilities, postgres OS user, local Unix socket, restricted non-superuser/NOBYPASSRLS app role, tmpfs writable storage and copied fixtures. The API physical crash environment was enabled so immediate crash/prune crash cases ran. No ambient credentials or unrelated container mutation were used. Exact build/run scripts and logs are checksummed in the JSON record.

| Existing test selection | PG / strict RLS | Actual result |
| --- | --- | --- |
| API: realtime, sync, memoization, identity lookup/create |17 / false |98 pass,3 opt-in diagnostic skips, exit0 |
| Same API selection |18 / true |98 pass,3 opt-in diagnostic skips, exit0 |
| e2e: cumulative tenant, realtime capture, tenant/SQL/negative/session/service/realtime |17 / true |84 pass,0 skips, exit0 |
| Same e2e selection |18 / false |84 pass,0 skips, exit0 |
| core: migration runner, transactional capture/privilege/history/backend termination |17 / false |7 pass,0 skips, exit0 |
| Same core selection |18 / true |7 pass,0 skips, exit0 |
| scripts/test_audit10_runtime_validation.py |local empty-env Python |17 pass, exit0 |

The98/84/7 counts are top-level tests, excluding nested subtest counts. Three API skips are `TestRealtimeConcurrentTenantFanout`, `TestRealtimeMatchedAuthenticatedFanout`, `TestRealtimePerfDiagnostic`. All three package binaries built independently with exit0. The exact selectors/commands appear in secondary.json; independent-run-summary.json binds the results to raw logs.

Hosted evidence was fetched by exact c10 SHA. At the final recorded lookup, capacity/network/visibility/restore/containment/preflight/scope-budget and several documentation jobs succeeded; docs-performance and docs-build-candidate failed; ci remained in progress. The agent-certification commit status was failure, as expected without current PR90 evidence. No green-CI claim is made. See remote-initial.json, remote-final.json and hosted-docs-failure.json. This assessment does not wait for a required check to fix a deterministic source/reference blocker.

## Inspection method and exact paths

I inspected the cumulative changed implementation and adjacent tests across the earlier read-only review and the current c10 invocation, validated all current bytes against Git, and reconsidered the current behavior. 339 paths have unchanged bytes from my prior inspection; four existing paths and52 new paths were separately examined for their delta, symbols or evidence purpose. Inspection depth differs: runtime/auth/transaction/migration code received control-flow tracing, tests received asserted-case review, generated files/reference manifests received source-binding review, and large committed logs received status/failure/rerun/provenance/integrity review rather than line-by-line semantic approval. No395-path deep-read claim is made for every line of every log. Per-file source/diff hashes are in path-index.json and diffs/.

The exact inspected paths follow. There are no rename source paths to add.

- `.github/workflows/audit10-backup-restore.yml`
- `.github/workflows/audit10-capacity.yml`
- `.github/workflows/audit10-network-sse.yml`
- `.github/workflows/audit10-scope-a-budget.yml`
- `.github/workflows/audit10-sse-containment.yml`
- `.github/workflows/audit10-visibility-http.yml`
- `.github/workflows/audit10-vps-preflight.yml`
- `.github/workflows/ci.yml`
- `apis/auth_mail_commit_test.go`
- `apis/batch.go`
- `apis/export_test.go`
- `apis/file.go`
- `apis/middlewares.go`
- `apis/middlewares_test.go`
- `apis/realtime.go`
- `apis/realtime_access_memo.go`
- `apis/realtime_access_memo_internal_test.go`
- `apis/realtime_atomic_cache_test.go`
- `apis/realtime_atomic_capture_test.go`
- `apis/realtime_broadcast_presence.go`
- `apis/realtime_cluster.go`
- `apis/realtime_cluster_shutdown_test.go`
- `apis/realtime_cluster_test.go`
- `apis/realtime_combined_auth_test.go`
- `apis/realtime_concurrent_fanout_test.go`
- `apis/realtime_cursor.go`
- `apis/realtime_cursor_test.go`
- `apis/realtime_durability.go`
- `apis/realtime_ephemeral_authorization_test.go`
- `apis/realtime_frontier.go`
- `apis/realtime_frontier_read_retry_test.go`
- `apis/realtime_frontier_test.go`
- `apis/realtime_horizon_test.go`
- `apis/realtime_m07a_perf_internal_test.go`
- `apis/realtime_m07a_perf_test.go`
- `apis/realtime_m07a_security_test.go`
- `apis/realtime_matched_fanout_test.go`
- `apis/realtime_observer.go`
- `apis/realtime_observer_archive.go`
- `apis/realtime_observer_archive_test.go`
- `apis/realtime_observer_bench_test.go`
- `apis/realtime_observer_test.go`
- `apis/realtime_perf_diag_test.go`
- `apis/realtime_perf_stats_test.go`
- `apis/realtime_r05c_access_failure_test.go`
- `apis/realtime_retention.go`
- `apis/realtime_retention_internal_test.go`
- `apis/realtime_retention_test.go`
- `apis/realtime_single_row_fanout_test.go`
- `apis/realtime_snapshot_access_internal_test.go`
- `apis/realtime_snapshot_access_test.go`
- `apis/realtime_snapshot_tenant_test.go`
- `apis/realtime_stall_test.go`
- `apis/realtime_sync.go`
- `apis/realtime_sync_audit_test.go`
- `apis/realtime_sync_cumulative_test.go`
- `apis/realtime_tenant_join_error_test.go`
- `apis/realtime_test.go`
- `apis/record_auth_otp_request.go`
- `apis/record_auth_otp_request_test.go`
- `apis/record_auth_password_reset_request.go`
- `apis/record_auth_password_reset_request_test.go`
- `apis/record_auth_verification_request.go`
- `apis/record_auth_verification_request_test.go`
- `apis/record_auth_with_oauth2.go`
- `apis/record_auth_with_oauth2_redirect_test.go`
- `apis/record_auth_with_oauth2_test.go`
- `apis/record_crud.go`
- `apis/record_helpers.go`
- `apis/record_tenant.go`
- `apis/record_vector_search.go`
- `apis/sql_rpc.go`
- `apis/sql_table_gateway.go`
- `apis/sync_visibility_recovery_test.go`
- `apis/sync_visibility_transactional_cohort_test.go`
- `apis/sync_visibility_v1.go`
- `apis/sync_visibility_v1_test.go`
- `bench/soak/AUDIT10-SSE-RESYNC-CONTAINMENT.md`
- `bench/soak/FINAL-RECOVERY-CONTRACT-CLOSURE.md`
- `bench/soak/README.md`
- `bench/soak/cmd/faultlab/drive.go`
- `bench/soak/cmd/faultlab/evidence_test.go`
- `bench/soak/cmd/faultlab/lb.go`
- `bench/soak/cmd/faultlab/lb_mutation_test.go`
- `bench/soak/cmd/faultlab/main.go`
- `bench/soak/cmd/faultlab/pgproxy.go`
- `bench/soak/cmd/faultlab/r05a_transport_status_test.go`
- `bench/soak/cmd/faultlab/sse.go`
- `bench/soak/cmd/soak/main.go`
- `bench/soak/cmd/soak/main_test.go`
- `bench/soak/cmd/soak/sse_recovery.go`
- `bench/soak/deploy/docker-compose.staging.yml`
- `bench/soak/internal/formalfixture/formalfixture.go`
- `bench/soak/internal/journeys/export_r03_test.go`
- `bench/soak/internal/journeys/journeys.go`
- `bench/soak/internal/journeys/journeys_test.go`
- `bench/soak/internal/journeys/r03_positive_path_integration_test.go`
- `bench/soak/internal/journeys/sse_crash_reconstruction.go`
- `bench/soak/internal/journeys/sse_crash_reconstruction_test.go`
- `bench/soak/internal/journeys/sse_diagnostic_journal_test.go`
- `bench/soak/internal/journeys/sse_formal.go`
- `bench/soak/internal/journeys/sse_m07a_test.go`
- `bench/soak/internal/journeys/sse_planned_close_resync_test.go`
- `bench/soak/internal/journeys/sse_r03_crash_link_test.go`
- `bench/soak/internal/journeys/sse_recovery_evidence_test.go`
- `bench/soak/internal/journeys/sse_resync_containment_test.go`
- `bench/soak/internal/recovery/boundary.go`
- `bench/soak/internal/recovery/crash_reconstruction.go`
- `bench/soak/internal/recovery/crash_reconstruction_test.go`
- `bench/soak/internal/recovery/delivery.go`
- `bench/soak/internal/recovery/delivery_pending_test.go`
- `bench/soak/internal/recovery/evidence.go`
- `bench/soak/internal/recovery/fixture.go`
- `bench/soak/internal/recovery/fixture_test.go`
- `bench/soak/internal/recovery/machine.go`
- `bench/soak/internal/recovery/machine_test.go`
- `bench/soak/internal/recovery/r03_crash_observation_test.go`
- `bench/soak/internal/sseevidence/source.go`
- `bench/soak/internal/sseevidence/source_test.go`
- `bench/soak/internal/state/profile.go`
- `bench/soak/internal/state/sse_crash_reconstruction_test.go`
- `bench/soak/internal/state/sse_recovery.go`
- `bench/soak/internal/state/sse_recovery_capacity_test.go`
- `bench/soak/internal/state/sse_recovery_state.go`
- `bench/soak/internal/state/sse_recovery_test.go`
- `bench/soak/internal/state/state.go`
- `bench/soak/internal/verifier/boundary_runtime_test.go`
- `bench/soak/internal/verifier/delivery_runtime_test.go`
- `bench/soak/internal/verifier/evidence_e2e_runtime_test.go`
- `bench/soak/internal/verifier/formal_fixture_test.go`
- `bench/soak/internal/verifier/formal_profile_test.go`
- `bench/soak/internal/verifier/m07a_verifier_test.go`
- `bench/soak/internal/verifier/pg_integration_test.go`
- `bench/soak/internal/verifier/pool_evidence_runtime_test.go`
- `bench/soak/internal/verifier/r05a_reconciliation_test.go`
- `bench/soak/internal/verifier/r05b_integrity_lifecycle_test.go`
- `bench/soak/internal/verifier/recovery_runtime_integration_test.go`
- `bench/soak/internal/verifier/sse_crash_reconstruction_test.go`
- `bench/soak/internal/verifier/sse_planned_close_gap_test.go`
- `bench/soak/internal/verifier/sse_recovery_evidence.go`
- `bench/soak/internal/verifier/sse_recovery_evidence_test.go`
- `bench/soak/internal/verifier/sse_recovery_mandatory_test.go`
- `bench/soak/internal/verifier/sse_recovery_v2_test.go`
- `bench/soak/internal/verifier/verifier.go`
- `bench/soak/internal/verifier/verifier_test.go`
- `bench/soak/scripts/run-pilot-and-launch.sh`
- `clients/js/experimental-sync-visibility.mjs`
- `core/background_scope_audit_test.go`
- `core/base.go`
- `core/base_bg_tasks_test.go`
- `core/base_test.go`
- `core/cluster/maintenance.go`
- `core/cluster/replication.go`
- `core/collection_model.go`
- `core/collection_model_base_options.go`
- `core/collection_record_table_sync.go`
- `core/collection_validate.go`
- `core/db_retry_cached_plan_test.go`
- `core/db_retry_test.go`
- `core/db_tx.go`
- `core/db_tx_test.go`
- `core/event_request.go`
- `core/export_test.go`
- `core/jobs.go`
- `core/jobs_test.go`
- `core/log_model.go`
- `core/log_printer_test.go`
- `core/logger_batch_test.go`
- `core/prepared_bootstrap.go`
- `core/presence.go`
- `core/principal.go`
- `core/principal_memo_internal_test.go`
- `core/principal_memo_pg_test.go`
- `core/rbac_abac.go`
- `core/realtime_capture.go`
- `core/realtime_durability_physical_fixture_test.go`
- `core/realtime_retention.go`
- `core/record_field_resolver.go`
- `core/record_field_resolver_runner.go`
- `core/record_field_resolver_test.go`
- `core/record_model.go`
- `core/record_query.go`
- `core/rls.go`
- `core/rls_strict.go`
- `core/rls_sync.go`
- `core/service_accounts.go`
- `core/settings_model.go`
- `core/settings_query_test.go`
- `core/sql_query_gateway.go`
- `core/sql_rpc.go`
- `core/sync_journal_baseline_test.go`
- `core/sync_journal_capture_test.go`
- `core/sync_journal_lifecycle_test.go`
- `core/sync_journal_load_test.go`
- `core/sync_journal_manifest_test.go`
- `core/sync_journal_matched_perf_test.go`
- `core/sync_journal_physical_crash_test.go`
- `core/sync_journal_recovery_test.go`
- `core/sync_journal_retention_test.go`
- `core/sync_journal_standby_promotion_test.go`
- `core/sync_journal_test.go`
- `core/sync_visibility.go`
- `core/sync_visibility_test.go`
- `core/system_tables_ddl_test.go`
- `core/tenant_ownership.go`
- `core/tenant_scope.go`
- `docs/COMPATIBILITY.md`
- `docs/OPERATIONS.md`
- `docs/REALTIME.md`
- `docs/RLS.md`
- `docs/architecture/AUDIT10-SCOPE-A-QUALIFICATION-HARNESS.md`
- `docs/architecture/WAVE02-SQL-RPC.md`
- `docs/architecture/WAVE03-TENANT-RELATIONAL-OWNERSHIP.md`
- `docs/architecture/WAVE04-SQL-API-AND-BULK-OPS.md`
- `docs/architecture/WAVE05-OFFLINE-SYNC-CONTRACT.md`
- `docs/architecture/WAVE05-WEBSOCKET-BROADCAST-PRESENCE.md`
- `docs/contracts/reference.json`
- `examples/base/main.go`
- `internal/realtimedurability/install.go`
- `internal/syncjournal/baseline.go`
- `internal/syncjournal/capture.go`
- `internal/syncjournal/cursor.go`
- `internal/syncjournal/cursor_test.go`
- `internal/syncjournal/journal.go`
- `internal/syncjournal/lifecycle.go`
- `internal/syncjournal/manifest_store.go`
- `internal/syncjournal/retention.go`
- `internal/syncjournal/visibility.go`
- `internal/syncjournal/visibility_test.go`
- `mails/record.go`
- `migrations/1762400000_ruxbase_realtime_durability.go`
- `migrations/1762400000_ruxbase_tenant_boundary.go`
- `migrations/1762500000_ruxbase_realtime_commit_fence.go`
- `migrations/1762500000_ruxbase_tenant_scope.go`
- `migrations/1762600000_ruxbase_verified_tenant_authority.go`
- `migrations/1762700000_ruxbase_atomic_realtime_capture.go`
- `migrations/1762800000_ruxbase_realtime_retention_fence.go`
- `plugins/jsvm/internal/types/generated/types.d.ts`
- `remediation-evidence/cumulative-security-f01-review/candidate-c10/README.md`
- `remediation-evidence/cumulative-security-f01-review/candidate-c10/SHA256SUMS`
- `remediation-evidence/cumulative-security-f01-review/candidate-c10/local-runs/apis-build-missing-test-import.log`
- `remediation-evidence/cumulative-security-f01-review/candidate-c10/local-runs/docs-status.log`
- `remediation-evidence/cumulative-security-f01-review/candidate-c10/local-runs/go-build-all-rerun.log`
- `remediation-evidence/cumulative-security-f01-review/candidate-c10/local-runs/go-build-all.log`
- `remediation-evidence/cumulative-security-f01-review/candidate-c10/local-runs/go-vet-all-rerun.log`
- `remediation-evidence/cumulative-security-f01-review/candidate-c10/local-runs/go-vet-all.log`
- `remediation-evidence/cumulative-security-f01-review/candidate-c10/local-runs/host-pg17-e2e-ordinary-full.log`
- `remediation-evidence/cumulative-security-f01-review/candidate-c10/local-runs/host-pg17-e2e-strict-full.log`
- `remediation-evidence/cumulative-security-f01-review/candidate-c10/local-runs/host-pg17-f02-race.jsonl`
- `remediation-evidence/cumulative-security-f01-review/candidate-c10/local-runs/host-pg17-migration-injected.log`
- `remediation-evidence/cumulative-security-f01-review/candidate-c10/local-runs/host-pg17-race-regression.jsonl`
- `remediation-evidence/cumulative-security-f01-review/candidate-c10/local-runs/host-pg18-e2e-ordinary-full.log`
- `remediation-evidence/cumulative-security-f01-review/candidate-c10/local-runs/host-pg18-e2e-strict-full.log`
- `remediation-evidence/cumulative-security-f01-review/candidate-c10/local-runs/host-pg18-f02-race.jsonl`
- `remediation-evidence/cumulative-security-f01-review/candidate-c10/local-runs/host-pg18-migration-injected.log`
- `remediation-evidence/cumulative-security-f01-review/candidate-c10/local-runs/host-pg18-race-regression.jsonl`
- `remediation-evidence/cumulative-security-f01-review/candidate-c10/local-runs/pg17-api-ordinary-full.log`
- `remediation-evidence/cumulative-security-f01-review/candidate-c10/local-runs/pg17-api-strict-full.log`
- `remediation-evidence/cumulative-security-f01-review/candidate-c10/local-runs/pg17-c9-joined-red.log`
- `remediation-evidence/cumulative-security-f01-review/candidate-c10/local-runs/pg17-core-full-writable-rerun.log`
- `remediation-evidence/cumulative-security-f01-review/candidate-c10/local-runs/pg17-core-full.log`
- `remediation-evidence/cumulative-security-f01-review/candidate-c10/local-runs/pg17-e2e-ordinary-full.log`
- `remediation-evidence/cumulative-security-f01-review/candidate-c10/local-runs/pg17-f02-focused-rerun.log`
- `remediation-evidence/cumulative-security-f01-review/candidate-c10/local-runs/pg17-f02-focused.log`
- `remediation-evidence/cumulative-security-f01-review/candidate-c10/local-runs/pg17-focused-rerun.log`
- `remediation-evidence/cumulative-security-f01-review/candidate-c10/local-runs/pg17-focused-verbose.log`
- `remediation-evidence/cumulative-security-f01-review/candidate-c10/local-runs/pg17-focused.log`
- `remediation-evidence/cumulative-security-f01-review/candidate-c10/local-runs/pg18-api-ordinary-full.log`
- `remediation-evidence/cumulative-security-f01-review/candidate-c10/local-runs/pg18-api-strict-full.log`
- `remediation-evidence/cumulative-security-f01-review/candidate-c10/local-runs/pg18-c9-joined-red.log`
- `remediation-evidence/cumulative-security-f01-review/candidate-c10/local-runs/pg18-core-full.log`
- `remediation-evidence/cumulative-security-f01-review/candidate-c10/local-runs/pg18-e2e-ordinary-full.log`
- `remediation-evidence/cumulative-security-f01-review/candidate-c10/local-runs/pg18-f02-focused-rerun.log`
- `remediation-evidence/cumulative-security-f01-review/candidate-c10/local-runs/pg18-f02-focused.log`
- `remediation-evidence/cumulative-security-f01-review/candidate-c10/local-runs/pg18-focused-rerun.log`
- `remediation-evidence/cumulative-security-f01-review/candidate-c10/local-runs/pg18-focused-verbose.log`
- `remediation-evidence/cumulative-security-f01-review/candidate-c10/local-runs/pg18-focused.log`
- `remediation-evidence/cumulative-security-f01-review/candidate-c10/local-runs/sql-patterns.log`
- `remediation-evidence/cumulative-security-f01-review/candidate-c9/README.md`
- `remediation-evidence/cumulative-security-f01-review/candidate-c9/a01-joined-authority-red-exit.txt`
- `remediation-evidence/cumulative-security-f01-review/candidate-c9/a01-joined-authority-red-pg17.log`
- `remediation-evidence/cumulative-security-f01-review/candidate-c9/a01-joined-authority-red-pg18.log`
- `remediation-evidence/cumulative-security-f01-review/candidate-c9/a01-joined-authority-red-test.go.txt`
- `remediation-evidence/cumulative-security-f01-review/candidate-c9/a11-primary-record.json`
- `remediation-evidence/cumulative-security-f01-review/candidate-c9/a11-primary-report.md`
- `remediation-evidence/cumulative-security-f01-review/candidate-c9/a11-primary-reserved-identity-pg17.log`
- `remediation-evidence/cumulative-security-f01-review/candidate-c9/a11-primary-reserved-identity-pg18.log`
- `remediation-evidence/cumulative-security-f01-review/candidate-c9/a11-secondary-record.json`
- `remediation-evidence/cumulative-security-f01-review/candidate-c9/a11-secondary-report.md`
- `remediation-evidence/cumulative-security-f01-review/checkpoint-8fed/a11-primary-90/primary-report.md`
- `remediation-evidence/cumulative-security-f01-review/checkpoint-8fed/a11-primary-90/primary.json`
- `remediation-evidence/cumulative-security-f01-review/checkpoint-8fed/a11-secondary-90/checkpoint-8fed-secondary-report.md`
- `remediation-evidence/cumulative-security-f01-review/checkpoint-8fed/a11-secondary-90/checkpoint-8fed-secondary.json`
- `remediation-evidence/cumulative-security-f01/REPORT.md`
- `remediation-evidence/cumulative-security-f01/manifest.json`
- `remediation-evidence/cumulative-security-f01/performance.json`
- `remediation-evidence/cumulative-security-f01/raw/f01-legacy-late-commit-red-pg17-03.log.txt`
- `remediation-evidence/cumulative-security-f01/raw/f01-migration-pg17-final.log.txt`
- `remediation-evidence/cumulative-security-f01/raw/f01-migration-pg18-final.log.txt`
- `remediation-evidence/cumulative-security-f01/raw/f01-perf-sequential-pg17-candidate-1.log.txt`
- `remediation-evidence/cumulative-security-f01/raw/f01-perf-sequential-pg17-candidate-2.log.txt`
- `remediation-evidence/cumulative-security-f01/raw/f01-perf-sequential-pg17-candidate-3.log.txt`
- `remediation-evidence/cumulative-security-f01/raw/f01-perf-sequential-pg17-control-1.log.txt`
- `remediation-evidence/cumulative-security-f01/raw/f01-perf-sequential-pg17-control-2.log.txt`
- `remediation-evidence/cumulative-security-f01/raw/f01-perf-sequential-pg17-control-3.log.txt`
- `remediation-evidence/cumulative-security-f01/raw/f01-perf-sequential-pg18-candidate-1.log.txt`
- `remediation-evidence/cumulative-security-f01/raw/f01-perf-sequential-pg18-candidate-2.log.txt`
- `remediation-evidence/cumulative-security-f01/raw/f01-perf-sequential-pg18-candidate-3.log.txt`
- `remediation-evidence/cumulative-security-f01/raw/f01-perf-sequential-pg18-control-1.log.txt`
- `remediation-evidence/cumulative-security-f01/raw/f01-perf-sequential-pg18-control-2.log.txt`
- `remediation-evidence/cumulative-security-f01/raw/f01-perf-sequential-pg18-control-3.log.txt`
- `remediation-evidence/cumulative-security-f01/raw/f01-race-final-pg17-02.log.txt`
- `remediation-evidence/cumulative-security-f01/raw/f01-race-final-pg18-02.log.txt`
- `remediation-evidence/cumulative-security-f01/raw/f01-red-pg17-rerun-02.log.txt`
- `remediation-evidence/cumulative-security-f01/raw/f01-verified-atomic17.log.txt`
- `remediation-evidence/cumulative-security-f01/raw/f01-verified-atomic18.log.txt`
- `remediation-evidence/cumulative-security-f01/raw/realtime_f01_crash_test.go.txt`
- `remediation-evidence/cumulative-security-f01/verification-matrix.json`
- `ruxbase_dev_binaries.go`
- `ruxbase_dev_binaries_test.go`
- `scripts/analyze-audit10-host-telemetry.py`
- `scripts/audit10-fault-lab.sh`
- `scripts/audit10-host-telemetry.py`
- `scripts/audit10-hosted-fault-lab.sh`
- `scripts/audit10-scope-a-budget-v1.json`
- `scripts/audit10-upgrade-check.sh`
- `scripts/audit10-vps-diagnostics.sh`
- `scripts/check-recovered-panics.sh`
- `scripts/ci-test.sh`
- `scripts/compare-audit10-archive-chains.py`
- `scripts/evaluate-audit10-scope-a.py`
- `scripts/finalize-audit10-state-recovery-acceptance.py`
- `scripts/m07a_qualification.py`
- `scripts/run_m07a_qualification.py`
- `scripts/test-check-recovered-panics.sh`
- `scripts/test_audit10_host_telemetry.py`
- `scripts/test_audit10_runtime_bundle.py`
- `scripts/test_audit10_runtime_validation.py`
- `scripts/test_audit10_scope_a_budget.py`
- `scripts/test_audit10_vps_runner.py`
- `scripts/test_compare_audit10_archive_chains.py`
- `scripts/test_compare_audit10_crash_receipts.py`
- `scripts/test_compare_audit10_state_recovery_acceptance.py`
- `scripts/test_m07a_qualification.py`
- `scripts/test_verify_audit10_archive_lifecycle.py`
- `scripts/test_verify_audit10_observer_archive.py`
- `scripts/test_verify_audit10_s2_replay.py`
- `scripts/test_verify_audit10_vps_evidence.py`
- `scripts/testdata/planned-close-controlled/chain-subscriber-0-attempt-b-planned-close-resync-successor.json`
- `scripts/testdata/planned-close-controlled/signed-link.json`
- `scripts/validate-audit10-runtime.py`
- `scripts/verify-audit10-archive-lifecycle.py`
- `scripts/verify-audit10-observer-archive.py`
- `scripts/verify-audit10-runtime-bundle.py`
- `scripts/verify-audit10-s2-replay.py`
- `scripts/verify-audit10-vps-evidence-frozen-v1.py`
- `scripts/verify-audit10-vps-evidence.py`
- `tests/api.go`
- `tests/app.go`
- `tests/e2e/audit10_backup_restore_test.go`
- `tests/e2e/audit10_capacity_test.go`
- `tests/e2e/audit10_network_sse_test.go`
- `tests/e2e/audit10_runtime_monitor_test.go`
- `tests/e2e/audit10_visibility_http_test.go`
- `tests/e2e/cumulative_tenant_security_test.go`
- `tests/e2e/realtime_broadcast_presence_test.go`
- `tests/e2e/realtime_capture_migration_test.go`
- `tests/e2e/realtime_durability_test.go`
- `tests/e2e/realtime_frontier_multinode_test.go`
- `tests/e2e/realtime_reconnect_resync_test.go`
- `tests/e2e/replication_test.go`
- `tests/e2e/ruxbase_api_authorization_test.go`
- `tests/e2e/sql_gateway_authorization_test.go`
- `tests/e2e/sql_query_gateway_test.go`
- `tests/e2e/tenant_isolation_negative_test.go`
- `tests/e2e/tenant_ownership_test.go`
- `tests/e2e/tenant_scoped_collections_test.go`
- `tests/prepared_fixture.go`
- `tests/sdk/js/sync-visibility-client.test.mjs`
- `tools/hook/hook.go`
- `tools/hook/hook_test.go`
- `tools/hook/tagged.go`
- `tools/mailer/mailer.go`
- `tools/mailer/sendmail.go`
- `tools/mailer/sendmail_context_test.go`
- `tools/mailer/smtp.go`
- `tools/mailer/smtp_context.go`
- `tools/mailer/smtp_context_security_test.go`
- `tools/mailer/smtp_context_test.go`
- `tools/mailer/smtp_input_budget.go`
- `tools/subscriptions/broker.go`
- `tools/subscriptions/client.go`
- `tools/subscriptions/client_test.go`
- `tools/subscriptions/message.go`
- `website/scripts/check-quickstart.py`

## Limitations

Current C10-S01 is source-traced. No end-to-end cursor advancement reproduction was executed for subscription-filter or deleted-snapshot joined authority failure; the repository regression covers current-record ListRule and passed.

Only existing repository tests were executed. Selected API/core/e2e subsets were run on PG17 ordinary/strict integration and PG18 strict/ordinary integration as listed; this is not the full Cartesian suite, full SDK compatibility run, independent race suite or full migration matrix.

Three opt-in API diagnostics were skipped on each API run: TestRealtimeConcurrentTenantFanout, TestRealtimeMatchedAuthenticatedFanout, TestRealtimePerfDiagnostic. No independent performance benchmark or B01-B13 budget acceptance was run.

Existing engineering performance medians and capacity smoke remain diagnostic. Strict S7, R05-A/B/C, A11P-82-01, historical S4 and memory findings remain open absent independent acceptance evidence. qualificationPass=false and production NO-GO.

Hosted CI snapshot is exact c10 lookup metadata; workflows can execute a synthetic PR merge. General CI was still in progress at the final recorded query. Hosted failure log checkout was synthetic merge 8269036aebf37fb6601cae764297425a4a086f02, not claimed to be direct c10 checkout.

Actual independent runtime session is /root/a11_secondary_90, reused for a separately invoked c10 assessment after earlier read-only assessments. This is not a newly spawned runtime. No implementation participation and no access to current Primary task/scratch/verdict.

339 candidate paths are byte-identical to this reviewer's prior inspected source/evidence and were revalidated by hashes and current cumulative context; four existing paths were reinspected as changed and 52 new paths inspected. Historical verdicts were not reused as current approval.

No VPS, production, live application endpoints, PR mutations, source/ref/ruleset/evidence-directory mutations, merge, deployment, commit or push were performed. Test fixtures and copied working data were confined to disposable local Docker storage and this reviewer's scratch.
