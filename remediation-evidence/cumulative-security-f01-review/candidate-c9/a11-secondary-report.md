# Independent A11 Secondary assessment — PR 90, c9 candidate

## Candidate, independence and scope

Application commit: `c9d928aa9600136a86e1563ec60ebb57eae1ff5c`.
Application tree: `f02f426055c7a5c37465c32e4609908f28b4b44c`.
Merge-base/protected main: `73c17a053978cf78bea5bfc7d0ea1c12cb93697b`, tree `397d41f7520d12b57f69eb0ef41c26b5ccc933a6`.
PR: https://github.com/AbdullahZaher/ruxbase/pull/90 (observed open, draft, unmerged, head c9).
Critical scope: security, authorization, tenant boundaries, SQL/RLS, realtime continuity, offline transactions, migrations and CI/evidence integrity.

I am the independently invoked A11 Secondary in runtime session `/root/a11_secondary_90`, Codex/GPT-6; an exact runtime model alias was not exposed. This c9 assessment was separately requested after the earlier checkpoint. Its first observed UTC time is 2026-12-12T15:49:27Z. A follow-up request did not create a new runtime session, and I do not claim that it did. I have never implemented or fixed this candidate. I read no new Primary task, scratch artifact or assessment. Late in my work the coordinator sent an unsolicited high-level notice about a separate reviewer finding. I did not use that notice as evidence; the relation-authorization issue below was independently identified and communicated before it. Historical Primary reports committed inside the candidate were inspected only as historical evidence, as required by complete changed-path coverage.

I verified a clean checkout and the exact commit/tree/base, then materialized c9 with `git archive` into my own scratch. All 343 changed candidate blobs were independently checked against the c9 Git tree with zero mismatches. There are no renamed paths in this base-to-candidate diff; no rename source was omitted. The exact path list is in this report and JSON. `path-index.json` binds each path's content SHA-256, diff SHA-256, size, symbols and document headings. The total snapshot includes generated files and large evidence structures, so inspection depth varied: critical runtime code was traced across callers; tests were examined by their fixture/assertion purpose and exercised where described; generated declarations and evidence were structurally/integrity checked. Full path coverage is not a claim that every possible behavior of each file was tested or that an automatic file scan proves correctness.

All writes were confined to my own scratch, build cache and disposable test filesystems/databases. The archived candidate source was not edited. I did not author a c9 probe or alter any repository test. Only existing repository regressions were executed, consistent with the latest request. I used no ambient application credentials, live Ruxbase endpoints, VPS or production system and made no Git/ref/PR/ruleset/evidence-directory mutation, commit, push, merge or deployment. Read-only GitHub metadata was used to check the requested exact-candidate hosted CI state.

## Findings

### A11S90-C9-F02 — High, mandatory, open: joined tenant authority errors can still become ordinary realtime denials

**Evidence class: concrete source trace; end-to-end cursor-loss reproduction was not executed.** No runtime failure is being attributed to a passing regression.

The new typed path correctly preserves failures when the source record's collection itself is tenant scoped. It does not cover tenant authority needed only by a joined scoped collection. The following current-candidate definitions establish the error-loss path:

1. `core.CheckRequestTenantId` returns a membership/probe database failure. The legacy `core.RequestTenantId` explicitly discards that error and returns an empty tenant.
2. `core.TenantRestriction` still calls the legacy helper and returns SQL `FALSE` for an empty tenant, without an error channel.
3. `RecordFieldResolver.withTenantRestriction` adds that expression to a scoped relation join. This path is used while evaluating rules or subscription filters on an unscoped source collection, including a valid tenant header in subscription options.
4. `BaseApp.CanAccessRecord` performs its new typed tenant check only when the **source** collection is tenant scoped. For an unscoped source, a relation predicate made false by the failed authority lookup can therefore execute successfully and return an ordinary no-row denial with nil error.
5. `realtimeCheckRecordAccess`/`realtimeBuildRecordMessage` retain only the resulting denial. `realtimeRecordDeliverer.prepare` discards the uncertain stream only on a non-nil access error. The failed joined authority decision can consequently withhold an otherwise authorized event while leaving the stream eligible for a later cursor. The snapshot/filter variants also reuse the same resolver restriction path.

This is a remaining F02 error-classification defect: an infrastructure failure is being converted into a completed authorization decision before the realtime failure-handling boundary can see it. It does not demonstrate unauthorized disclosure, and I make no such claim. The concern is silent event omission/cursor continuity under that error, which the c9 correction explicitly intends to prevent.

The existing `TestRealtimeTenantAuthorityTypedFailureAndRequestCache` demonstrates that the legacy helper deliberately drops a typed backend failure and fails closed to an empty tenant. `TestRealtimeTenantAuthorityFailureStopsLiveAndReplay` passes, but its source collection is itself `TenantScoped`; it exercises the earlier typed check rather than an unscoped source's scoped relation. My review did not find an existing end-to-end regression establishing correct stream disposal for this joined-authority path. I did not add or execute one under the constraint to use existing regressions only. Thus the error folding is verified from source; the consequent full SSE sequence is a traced production-path consequence, not an independently observed failure log. A correction and matching independent evidence are required before F02 can be certified complete.

### A11S90-C9-INFRA — Info, non-mandatory, open: optional broad Python run lacked container prerequisites

My extra full Python discovery attempt executed 347 tests in a minimal network-isolated Python image. It finished with three assertion failures because `free` was absent before the runner-safety test's intended mocked rejection point, plus two errors because `git` was absent for upstream-inventory fixtures. These are preserved infrastructure results, not demonstrated candidate defects. The other 342 tests completed successfully. The focused existing runtime/bundle suite subsequently passed all 25 tests under optimized Python. Hosted c9 CI independently reports the complete Python governance/build job successful in its intended environment. I did not install tools, change tests or replace expected results to turn the local attempt green.

## Correctness assessment

**F01 capture and retention.** I traced `InstallRealtimeCapture`, collection DDL attachment, logged-journal installation, post-commit discovery, xid8 horizon ordering, replay/live gates and snapshot reconstruction. Source DML and captured snapshots share the PostgreSQL transaction; capture errors reject the mutation. Sequence allocation is not used as a commit-order proof. The new retention migration extends the existing logged replay-gap registry. The pruning CTE deletes expired rows and writes monotonic position/observation markers in one statement; a marker-write failure rolls the deletion back. The frontier reads its batch before checking the durable prune marker and stops affected old streams before advancing over unavailable history. Fresh subscription baselines and exact-versus-timestamp history conditions have separate bounds. The existing c9 regressions for blocked-frontier pruning, fresh binding, exact resume, rejected fence rollback, concurrent monotonic fences, physical crash and lost acknowledgement passed in my PG17/18 runs. This supplies positive evidence for the correction of my historical retention finding; the old checkpoint report remains historical and is not reused as current approval.

**F02 current identity and error handling.** Current auth rows, token generation, memberships and tenant status are checked through the combined identity predicate and final queue admission. Presence binds ownership to auth collection/record/token generation, checks request ownership on the owning node and filters local roster subjects before publication. Ephemeral lookup failures dispose the affected uncertain stream. Snapshot query, manage-rule, enrichment and direct scoped-tenant failures now propagate through live/replay callers, with positive/denied/failure controls passing. The mandatory joined-authority finding above prevents complete closure. Already queued/transmitted bytes remain outside an atomic revocation guarantee; delayed cross-node roster freshness beyond publication-time checks was not independently proved here.

**F03/F04 tenant and SQL boundaries.** I traced unscoped-delete deny-all guards through the physical transaction and scoped-write trigger, and checked the cumulative direct/indirect cascade and relation-cleanup rollback tests with superuser positive controls. RLS replacement uses restrictive verified tenant predicates; caller-set tenant values alone do not prove membership. External roles receive collection-derived public column grants, not broad owner privileges. The legacy tokenless branch requires the authenticated role and owner session; anonymous/non-owner negatives and valid member-token controls passed. Service scope checks re-read persisted account status/scopes/expiry/tenant authority and remain bounded to the documented supported public-rule service path. Guests/services do not acquire general scoped-collection authority. Membership identity remains record-ID based, a documented limit, not a newly certified cross-auth-collection guarantee.

**Offline sync and PR82 guarantees.** I traced the outer commit-dependent batch response, mutation savepoints, shared transaction failure state, bounded lock/cancellation recovery, locked-row authorization recheck, canonical CRUD reuse, durable delete receipt reservation/fingerprint and post-wait checks. Historical acknowledgements do not authorize deletion of a recreated record. Delta/history/overflow paths reject unavailable or partial windows rather than advance a timestamp. Existing sync authorization, savepoint/outer-commit, reconnect, current-record absence, deletion snapshot, cross-node receipt and transaction regressions passed. The opt-in identifier visibility protocol remains separate from normal routes; fixed snapshots, bounded manifests, authenticated scope, durable local save before ACK and server-side acknowledgement matching are retained. No exactly-once promise was established.

**SQL Gateway/RPC and migrations.** Gateway exposure, operation-specific rules, public-column selection, bind parameters, scoped transactions and persisted service authority were inspected. RPC access-rule evaluation remains inside the documented trusted-function/app-role boundary; capture does not grant function privileges. I checked all seven changed forward migration files, including the explicit downgrade refusals. Fresh fixtures exercised current installation; injected SQLSTATE 22012 tests covered clean/populated capture+retention DDL and legacy policy/grant rollback followed by successful retry on PG17/18 ordinary and strict RLS. No mixed-version deployment, generic downgrade or live migration was attempted or certified.

**Capacity, generated references and evidence integrity.** The corrected validator requires capture rows to equal source rows and its negative tests reject missing/duplicate cardinalities; no budget threshold was raised. All 57 `docs/contracts/reference.json` evidence Git-blob hashes match c9. All 343 archived changed blobs match the candidate tree. The committed engineering manifest is historical: its 25 source hashes match 8fed exactly, and some intentionally differ from c9. I did not mislabel its old verification matrix/performance values as fresh c9 evidence. Its 24 committed evidence hashes and the historical certification report bindings were checked as retained evidence. Generated hook declarations were inspected structurally but not regenerated locally in this assessment. Diagnostic performance/budget scripts retain explicit non-qualification dispositions and the historical failures; neither synthetic evidence nor checksum consistency establishes formal runtime acceptance.

## Tests independently executed

All Go binaries were freshly built from my verified c9 archive with Go 1.27.5, empty environment, offline module cache, denied build network and scratch-only writes. Existing test binaries ran in new local PostgreSQL17/18 pgvector containers with `--network none`, read-only root/source mounts, dropped capabilities, no-new-privileges, non-root postgres user and temporary scratch/socket filesystems. Each database fixture used the explicit disposable `ruxbase_app` NOSUPERUSER/NOBYPASSRLS role. Physical crash tests affected only their own disposable PostgreSQL instance. The selected tests' exact names, skips and logs are in `test-summary.json`; commands/runners are preserved beside the report.

| Existing repository test selection | PG17 | PG18 |
| --- | --- | --- |
| API realtime/sync/access memo, ordinary RLS | 95 top-level passes; 3 opt-in diagnostic skips | 95 passes; 3 skips |
| API realtime/sync/access memo, strict RLS | 95 passes; 3 skips | 103 passes; 3 skips, including additional existing auth-mail and experimental-visibility tests |
| Core transaction/savepoint/IAM/capture subset | 28 passes; 3 opt-in physical/promotion/performance skips | 28 passes; 3 skips |
| Cumulative tenant/SQL/identity/realtime e2e, ordinary RLS | 84 passes, no skips | 84 passes, no skips |
| Same selected broad e2e set, strict RLS | 84 passes, no skips | 84 passes, no skips |

The two initial narrower e2e selections (44 passes each) are retained separately; the later broad selections add the underscore-named cross-node realtime tests that the initial regex omitted. This is coverage expansion, not replacement of failures. The API atomic-capture physical crash and prune-fence crash tests did execute; the core opt-in standalone physical/promotion/performance tests did not. All selected Go runtime suites passed with no unexpected recovered panic observed.

Additional existing tests: recovery package 24 passes; signed state package 16; journeys 40; verifier 57 passes with 10 DB/runtime opt-in skips (these pure harness runs had no database URL). The existing visibility JS client test passed 9 tests in local Node24; this is a bounded local regression observation, not a replacement for the required newer-node SDK gate. Optimized Python runtime/bundle tests passed 25. The full optional Python attempt is reported honestly under the infrastructure finding above. No bespoke c9 regression/probe, full local race build, formal performance acceptance, complete SDK/UI rebuild or 168-hour campaign was run.

## Exact-candidate hosted CI

At the final read-only observation around 2026-12-12T16:00Z, the connector returned 15 pull-request workflows for c9, all completed successfully. Main CI run `48993117316` reported success for build, lint, UI, SDK, release snapshot, all three embedded-dev OS jobs and test(17)/test(18). Capacity smoke `48993117304`, network SSE smoke `48993117436`, visibility HTTP `48993117310`, offline restore `48993117288` and candidate docs `48993117313` also reported success. These are hosted observations, not tests I executed myself. The separate `agent-certification` status was failure with run `48993316428`; no current passing records were present when queried. Green hosted CI does not resolve the source-traced F02 defect or grant owner acceptance. The PR remained draft and unmerged at my metadata read.

Raw connector responses are retained in `remote-initial.json` and `remote-final.json`, checksummed with the local logs. I did not post a review, mutate a check or rely on any new Primary assessment.

## Limitations and retained gates

Inspection and tests establish only the described exact-candidate observations. No unexecuted path was labelled runtime PASS. In particular, joined-authority end-to-end failure/disposal coverage is missing; this report blocks rather than assumes it safe. Full arbitrary custom hooks/RPCs/views, every deployment role manifest, every possible policy and live recovery campaign were not certified. Node24 client testing is below the CI's required toolchain; the current hosted SDK result is recorded separately. The local full-Python environment was incomplete. Source and generated/evidence structures were inspected at varying depths, not exhaustively model checked.

Strict S7, R05-A/B/C, A11P-82-01, historical S4 and memory/performance findings remain open absent independent evidence satisfying their own contracts. The proposed subset and local matched medians do not constitute approved B01–B13 acceptance. `qualificationPass=false`; production remains NO-GO. No VPS readiness, merge, release, deployment or publication authorization is implied. Any source change invalidates this assessment for the changed scope and requires the new exact candidate to be reviewed.

## Verdict

REQUEST_CHANGES

The joined tenant-authority error is lost before realtime can classify the delivery as undecidable. Passing existing regressions and hosted CI do not establish the missing error boundary. This is an independent source-based blocker; no unexecuted end-to-end failure is claimed.

## Complete changed-path inspection list

The following 343 paths are the exact base-to-c9 inventory examined. There were no renames. Details and content/diff digests are retained in `path-index.json`.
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
