# Independent A11 Primary assessment of PR 90 — initial frozen candidate

## Candidate and provenance

PR: https://github.com/AbdullahZaher/ruxbase/pull/90 (draft, open when independently read).
Candidate commit: `8fedcca743dfe9ead2570c890d19aab5b37cc438`.
Candidate tree: `62cfab7ef5a73903355c4db75d570e91e0e6f549`.
Protected base and merge-base: `73c17a053978cf78bea5bfc7d0ea1c12cb93697b`.
Base tree supplied: `397d41f7520d12b57f69eb0ef41c26b5ccc933a6`.

Certifier: A11 Primary, independently invoked collaboration session `/root/a11_primary_90`, inherited GPT-6 model (the exact runtime build identifier is not exposed). Recorded UTC invocation observation: 2026-12-12T10:08:04Z. I did not participate in implementation. I made no source, branch, history, gate, ruleset, PR-comment or PR-review changes. Scratch test probes and these artifacts are my own. The implementing sessions supplied in the handoff are /root, /root/a02_f01_tests, /root/a03_capture_review, /root/a05_f01_review, /root/a04_tenancy, /root/a05_realtime and /root/a07_sync. They are not attributed as certifiers.

Local `git status`, commit and tree matched the frozen identity. The independently read live PR metadata also named the same candidate and base, 196 commits and 331 changed files. Local merge-base verified the protected base. The integration checkpoint a81cdb6c6e1b015d0307f665d72be8685e27c4ad has exactly e117b75eba46ef29b2797dd24d5e2c6f32878329 and f6e3b8a3b35f43b5535bd6aeb4185a2147723175 as parents. Historical PR82 evidence remains historical; I neither reused it as my verdict nor modified it.

## Scope and inspection

This is critical cumulative security, integrity, migration and CI scope. I read root AGENTS.md, the solo-maintainer certification policy and gate validation code, branch/contribution/upstream instructions and the relevant roadmap/checklist excerpts. The actual inspected file list is in the JSON. Inspection includes full new capture/durability and tenancy adapters, selected complete security tests, and selected bodies or cumulative diffs of existing code. This is not a claim of complete inspection of all 331 changed files. In particular, I have not completed the much larger formal recovery/verifier harness, all tooling and all generated-type changes. The gate must not treat the subset as whole-PR coverage.

Key inspected symbols are InstallRealtimeCapture, syncRealtimeCapture, realtimeObserveCapturedCommits, realtimeCapturedRecord, Cluster.DeleteExpired, realtimeJournalHorizons, currentEndPosition, frontier.step/prepare/loadRecords, realtimeRecordDeliverer, realtimeDeliveryAuthorized, realtimeRefreshClientAuthForTenant, realtimeDeletedSnapshotDelivery, realtimeSnapshotMatches, realtimeReplayCursorForClient, realtimeDeltaSync, realtimeBatchSync, syncDeleteReceiptIdentity, runInTransactionWithContext, RequestTenantId, RunInTenantScope, RunWithTenantWriteGuard, tenantPoliciesSQL, gatewayTenant, gatewayServiceAccess, QueryExposedTable, BulkInsertExposedTable, matchRPCAccessRule, ephemeralOwnerBinding, scopedPresence, realtimePresence, syncjournal.ReadPage/WithBaselineSnapshot/AttachCapture/ResetCaptureHistory/StageManifest/AcknowledgeManifest and ReadExperimentalSyncVisibility.

## Findings

### A11P-90-01 — HIGH, mandatory, open: deleted-snapshot authorization errors permit silent cursor advance

`apis/realtime_cluster.go` passes the snapshot authorization callback through `realtimeAccessFromBool` in realtimeDeletedSnapshotDelivery. `realtimeCanAccessRecordSnapshot` and `realtimeSnapshotMatches` return booleans; the latter reduces a database failure to `err == nil && exists > 0`. Consequently realtimeRecordDeliverer sees a definite denial with no error, skips that frame, leaves the stream open and accepts a later journal cursor. Atomic durable capture preserves the source event, but this live authorization path can still skip it permanently from the client's subsequently acknowledged cursor. The same boolean snapshot helper is used by replay; replay also adapts boolean create/update access and ignores the message-builder error. Those related replay paths need review under the same no-silent-advance invariant.

I independently reproduced the live deleted-snapshot case on PostgreSQL 17 AND 18 using a scratch-only Go overlay. The probe uses actual source-table INSERT/DELETE and actual captured delete snapshots, the real snapshot deliverer and a real subscription client. A dbx query build/exec hook injects one SQLSTATE-57P01-shaped error only into the snapshot authorization SELECT. It does not modify the candidate implementation. A subsequent real authorized snapshot is then released.

Actual output on both majors: `injected=true received=[second-cursor] discarded=false`; the safety assertion FAILS. A separately executed no-fault positive control on both majors receives `[first-cursor second-cursor]` with the stream open and PASSES. See snapshot-fault-control17.log and snapshot-fault-control18.log, the probe, export shim, control and overlay/command records in this scratch directory. The test demonstrates the failure boundary directly; it is not a claim to have repeated a full network campaign. Required disposition: propagate uncertain authorization as an error and stop/resync the stream before any later cursor can conceal the missing event; independently regress live snapshot and replay paths, including rule/filter and membership database errors. I have authored no fix.

### A11P-90-02 — MEDIUM, mandatory, open: exact-candidate capacity workflow fails stale replay cardinality

The independently read live Actions run 48961324231 is failed for this exact SHA. The supplied downloaded capacity artifact contains a passing Go workload followed by validator output `qualification_pass=false`, `formal_verdict=NOT_EVALUABLE`, `error=unexpected fixture registry/replay inventory`.

Independent source/artifact inspection identifies a stale validator assumption, not evidence that atomic capture itself lost data: scripts/validate-audit10-runtime.py capacity_check requires `_realtime_events.rows == 0` in each growth phase, whereas tests/e2e/audit10_capacity_test.go now performs collection-table inserts that correctly fire the newly mandatory trigger. Observed replay rows grow 0 → 1000 → 2000 and remain 2000 in the later phases. The Go fixture already accounts the journal bytes, but lacks the corresponding exact new capture cardinality assertion. This is an actual mandatory CI failure and cannot be relabeled passing. A bounded correction should validate the expected captured inventory, retain resource thresholds and preserve the original failed evidence. The coordinator has indicated a correction is planned; no corrected descendant is certified here.

### A11P-90-03 — INFO, mandatory, open: cumulative inspection and exact-head CI incomplete

The supplied successor scope is 331 changed files. My inspected_files array is a truthful subset. It cannot satisfy the gate's complete changed-file coverage condition. The main CI workflow was in progress when independently queried; I have not verified completed mandatory CI, SDK/UI, lint or the complete hosted race/security jobs for an accepted final descendant. A second independent agent assessment is separately required for this critical scope. These evidence gaps must remain visible.

## Tests independently executed

All builds used an empty environment, GOPROXY=off/GOSUMDB=off, the reviewed offline module cache and Go 1.27.5, with sandbox network access denied. The sandbox allowed writes only to my scratch directory. I built candidate API test binaries myself; I did not rely on an implementation-built binary. Docker executions used `--network none`, a read-only root filesystem/source mount, dropped capabilities, no-new-privileges, disposable tmpfs PostgreSQL and a non-superuser/NOBYPASSRLS application role. No production/VPS or ambient application credentials were accessed. Runtime files and databases existed only in disposable container tmpfs; exported evidence is in my scratch directory.

1. Candidate API test binary, -test.run `TestRealtimeAtomicCapture|TestRealtimeSyncCumulative`, -test.count=1, PG17: PASS. The actual suite includes writer loss without publisher, rejected capture rollback/retry, savepoint rollback, horizon ordering, bulk/native cascade, SQL connected/reconnect delivery, post-discovery retention, physical immediate PostgreSQL crashes, lost COMMIT acknowledgement, delayed timestamp recovery, idle backlog, cache/value fidelity, explicit tenant selection and outer sync commit/savepoint behavior.
2. Identical independently built binary/suite, PG18: PASS.
3. Additional scratch distinct SQL login horizon probe, PG17: PASS. Held external xid=834; application horizon=834, xmax=836; backend_xid visible=true; captures committed below the earlier horizon=0. This disproved an initial hypothesis that pg_stat_activity could hide the writer in this tested configuration. It is positive evidence, not an open defect.
4. Scratch deleted-snapshot no-fault control, PG17 and PG18: PASS.
5. Scratch deleted-snapshot database-error safety regression, PG17 and PG18: FAIL, linked to A11P-90-01. No failure is waived.
6. The first scratch snapshot probe build failed because my own test assigned one return value from Execute (which returns two); attempting to run the absent binary then exited126. I corrected only the scratch probe, preserved both original logs, rebuilt successfully and obtained the substantive failures above. These probe-setup mistakes are not candidate defects.

After observing that implementation work had resumed in the shared checkout, I exported 8fed into my own source-8fed scratch snapshot with git archive, verified every tracked blob against the frozen Git tree, rebuilt the overlay there and repeated both majors. In each immutable-snapshot run, all 16 stock top-level atomic/cumulative tests and the no-fault control passed, while the injected snapshot safety test failed with the same missing first cursor. The whole mixed run correctly exits1. This removes dependence on the changing implementation checkout for the decisive results. See snapshot-frozen17.log, snapshot-frozen18.log and immutable-snapshot-verification.json.

The raw logs, command argument JSON, runners, sandbox and exact probe/overlay sources are checksum-pinned by evidence-manifest.json. Unit/integration runs have distinct outcomes; an overall failed binary run containing a passing control is not described as wholly passing.

## Positive engineering observations

Collection DML captures NEW/OLD snapshots directly into the existing logged journal in the same PostgreSQL transaction; rejection aborts the source statement. Collection creation/rename synchronizes triggers inside existing schema transactions. ID changes capture delete-old/create-new, TRUNCATE rejects explicitly, and rollback removes the obligation. Post-commit hooks wake discovery; the durable inventory no longer depends only on writer memory. First-observation expiry and conservative unobserved timestamp inclusion address delayed-commit recovery within existing bounds. The selected independent tests support those statements, but do not override the blocking authorization failure.

The inspected sync POST path retains the outer transaction, mutation savepoints, row locks, post-wait authorization, commit-dependent response and durable delete receipts. Restrictive tenant policy and verified membership functions, trusted-owner tokenless service exception, external-login negatives, unscoped cascade write guard and token-bound presence ownership are present in the inspected code/tests. Their complete cumulative certification remains pending.

## Limitations and retained restrictions

This assessment is bound only to the named original candidate. Any new application descendant requires renewed exact-candidate inspection and relevant tests; the original cannot be silently relabeled. I did not run the full application, SDK/UI, all strict RLS, all migration suites, all supported deployment variants, a formal soak or performance acceptance campaign independently. I inspected selected migration definitions and implementation evidence, not a complete independent upgrade/recovery rehearsal.

The diagnostic performance comparison is not approved B01–B13 acceptance. Strict S7, R05-A/B/C, A11P-82-01, historical S4 and memory findings are not closed by this report or selected passing tests. `qualificationPass=false`; production NO-GO; targeted VPS readiness is not established. A separate owner decision remains necessary for acceptance, merge, qualification, release and deployment. No such action is authorized by this assessment.

## Verdict

REQUEST_CHANGES

The independently reproduced high mandatory delete-delivery failure and exact-candidate CI failure block certification. Incomplete cumulative inspection and unfinished exact-head checks are also explicit. This report is not a passing agent-certification record.
