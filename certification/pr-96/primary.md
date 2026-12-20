# A11 primary review: PR 96

Candidate commit: 99ffd627e0a47e5f142b9aede703fd4f350a1630
Candidate tree: 40439998f30b11ccce829af68f41fe99f33e7c7b
Merge-base: 8039d91a541a6ab12f137faba121420e360b11b1
Role: primary. Read-only on the repository.

## Scope and method

- Verified the commit and tree hashes against the request. Since c22d50ee only two test files and two closure documents changed; product code is unchanged, so earlier product results are carried over and marked not re-run.
- Ran the F1 harness variants (bare and real retention, with and without a 3000 ms delay) on the candidate and on the merge-base with the same new harness, and the new retention test, on PostgreSQL 18.
- Read the new test and the changed documentation in full; read the other inspected paths in excerpts only.

## Tests executed

- PASS: 99ffd627 (code identical to 854b655b): go test ./core -run DeferredTrigger|SettingsLifecycle (PG18) (6 PASS, 0 FAIL)
- PASS: scratch restore of a post-upgrade backup into a migrated empty database, then restart, key and policy checks (PG18) (key equal, 2 of 2 rows match the oracle)
- PASS: scratch restore of a post-upgrade backup into a bare empty database, then restart, key and policy checks (PG18) (key equal, 2 of 2 rows match the oracle)
- PASS: candidate 854b655b, committed harness with post-delete writes, no delay (PG18)
- PASS: candidate, bare delete, 3000 ms injected delay, two runs (PG18) (resyncs=1 verified=1 unresolved=0)
- PASS: candidate, real retention job, no delay and 3000 ms, three runs (PG18)
- PASS: merge-base with the same new harness, bare and real retention, 3000 ms and no delay (PG18)
- PASS: new retention test TestPostgreSQL_SSEVerifierFailsClosedAfterRetentionPrunesTheJournal, candidate and merge-base (PG18)
- PASS: go build ./... and go vet -structtag=false ./bench/soak/internal/verifier (scratch copy with env-gated injection)
- FAIL: old harness, candidate c22d50ee, 3000-3500 ms delay (historical, not this commit) (resyncs=2 verified=0 unresolved=2, same on merge-base)
- NOT_RUN: tools, core, apis and e2e targeted tests on c22d50ee (PG18) [product code unchanged since c22d50ee; not re-run on this commit by A11]
- NOT_RUN: PostgreSQL 17 suites [assigned to the other reviewer; this review ran PostgreSQL 18 only]
- NOT_RUN: full PostgreSQL suites (ci-test, make test-accept, SDK) [not executed in this pass]
- NOT_RUN: certification gate evaluation [owner pipeline]

## Findings

- F1 (medium, mandatory=false, resolved): The PG18 resync test failure is harness-induced. Under the pre-fix harness (bare delete of the whole journal during a planned reconnect, delay 3000-3500 ms), the candidate and the merge-base both fail with resyncs=2 verified=0 unresolved=2, and the real retention job gives the same result. The product fails closed (replay_unavailable; ambiguous, never verified). With the new harness (one write per tenant after the delete) the test passes on both trees, with and without delay, bare and real retention. No candidate-specific difference was found.
- F2 (medium, mandatory=false, resolved): Top-level RLS and tenant-guard transactions: core/rls_strict.go and core/tenant_scope.go are byte-identical to the merge-base (same blob hashes; unchanged since c22d50ee). Deferred-trigger tests pass on PostgreSQL 18 in the earlier run on c22d50ee; product code is unchanged on this commit.
- F3 (medium, mandatory=false, resolved): Owner decision (received 2026-12-20, from the coordinating session): inclusion of ruxbase_rls.snapshot_key in authorized, protected backups is accepted, provided that backup confidentiality, access restrictions, restoration integrity and documented key-handling requirements are preserved, and the key is not exposed in logs, public artifacts, certification records or application-accessible paths. A11 verification at 854b655b: (1) access: the table is created with REVOKE ALL FROM PUBLIC and the restricted roles and has RLS enabled (core/rls_sync.go); the signing MAC is inlined in the owner-security functions, so no role can call a signing function (rls_sync.go rlsSnapshotMACSQL); TestRLSSnapshotSigningIsPrivate and TestRLSBlanketFunctionGrantDoesNotAllowForgery cover the denials. (2) documentation: docs/OPERATIONS.md states that dumps and clones contain the key, requires protection like a credential, deletion of unneeded clones, and that restore keeps the key; docs/RLS.md links to it. (3) restore: the restore path keeps the key (INSERT ... ON CONFLICT DO NOTHING), and TestRLSRestoreBackupTakenBeforeSnapshotObjects restores over a database with the objects. Restore onto an empty database, previously untested, is now tested by A11 on PostgreSQL 18 (scratch copy of the same code): a post-upgrade dump restored into a migrated empty database and into a bare empty database. In both, the restored snapshot_key equals the source key (boolean comparison only; no value recorded) and, after the restart that the operations guide requires, join-rule policy results match the oracle. Before the restart the restored role is denied (permission denied on the table, because the restore runs with --no-privileges): fail closed, but the operator must restart the app before use. (4) logs: no Go code reads snapshot_key (grep); the only log path, the development query log in core/base.go, prints SQL text, and the SQL text contains only gen_random_bytes(32), not a value. A11 did not query the table and wrote no key value anywhere. (5) application paths: /api/sql requires superuser auth; no native-table expose path was found that reaches ruxbase_rls (grep only, not exhaustive). Conclusion: the four conditions hold as implemented and documented, with the expose-path check was not exhaustive. The acceptance covers this residual only; the other findings and the verdict are A11's own.
- F4 (low, mandatory=false, resolved): A missing record with a malformed JSON body returns 400 in the candidate; the merge-base returns the same status (its test passes on the merge-base tree). Not a regression.
- F5 (low, mandatory=false, open): Migrations 1762900000 and 1763000000 use plain CREATE INDEX IF NOT EXISTS, which takes a SHARE lock during upgrade; the operations guide gives a CONCURRENTLY pre-build. Not measured.
- F6 (low, mandatory=false, open): Migration 1763100000 has no down migration; rollback means the previous binary (documented). Not exercised here.
- F7 (low, mandatory=false, open): hook.Trigger copy-on-write rewrite. Merge-base hook tests pass against the candidate implementation (earlier run on c22d50ee; hook code unchanged). Re-entrancy and concurrent Bind or Unbind during Trigger are not covered; no -race run here.
- F8 (high, mandatory=false, resolved): Coverage: all 73 changed files are now listed in inspected_files. Production code was read as diffs and in full for the paths named in the review; tests were read as diffs, with the long repeated assertion blocks of core/rls_settings_restore_test.go checked by grep of their structure and assertions. No changed file is listed without having been read.
- F9 (low, mandatory=false, resolved): Historical: the failing injected-delay runs were on c22d50ee with the pre-fix harness. The same variants pass on this commit with the new harness (see tests executed).
- F10 (low, mandatory=false, open): Idle retention prunes the journal and records gap markers that currentEndPosition reports as bind positions. A client resuming from a pruned position gets PB_RESYNC_REQUIRED (candidate PG18 re-run on c22d50ee; the merge-base is the same). Fail-closed; a forced-resync cost for idle clients, not silent loss.
- F11 (low, mandatory=false, open): Terminal-chain ambiguity is logged (journal anchor missing) but not gated: the test counts resync generations only. The new harness removes the failing generation from the gated count, so the residual ambiguity is no longer asserted by any test.
- F13 (low, mandatory=false, resolved): Verified at 99ffd627. The new docs/RLS.md sentence says deferred constraint triggers run at commit after a top-level RLS or tenant scoped transaction has reset its role and settings, and that PostgreSQL 18 runs such a trigger as the queuing role (ruxbase_api). Code: runAsRLSAPIRole (core/rls_strict.go) and RunWithTenantWriteGuard (core/tenant_scope.go, setGuard(previous)) both restore their previous values before returning. Tests on PostgreSQL 18: all six deferred-trigger and settings-lifecycle tests pass; the trigger role assertion is deferredRLSInsertRole, which returns ruxbase_api for PostgreSQL 18 and the caller role for earlier versions. The PostgreSQL 17 half of the sentence rests on that test expectation; A11 did not run PostgreSQL 17.
- F15 (low, mandatory=false, open): docs/OPERATIONS.md still says 'A restore into a completely empty database was not tested'. A11 tested it on PostgreSQL 18 with the same code (see F3). Update the sentence, and state the restart requirement: after restore, the restored database denies the restricted roles until the app starts again (grants are not restored with --no-privileges).
- F14 (info, mandatory=false, open): tools/router/event_test.go contains an empty func init() {} with no purpose; remove it in a later cleanup.
- F12 (low, mandatory=false, open): The new harness changes the scenario: the candidate now sees resyncs=1 instead of resyncs=2 (the second resync no longer occurs). The old two-resync scenario is no longer exercised by the committed test.

## Limitations

- Read-only review: scratch exports of the candidate and merge-base, plus one scratch test file in the scratch export for the restore checks (deleted afterwards); no repository writes, commits, pushes or branch changes.
- A11 did not read the other reviewer's output and did not use PostgreSQL 17.
- All 73 changed files are listed in inspected_files. The long assertion blocks of core/rls_settings_restore_test.go were checked by structure and grep, not line by line.
- The F1 variants with an injected delay were built in scratch copies (env-gated; the default path is the committed DELETE or writes); the implementer's patch file was not used.
- The real-retention variant exercises Cluster DeleteExpired over aged rows; it was not run under PostgreSQL 17 by A11.
- Not tested: whether the verifier reads a pruned bind position correctly beyond the fail-closed retention test.
- The owner accepted the signing-key residual under four conditions (F3); A11 verified them as implemented and documented, and did not write any key value.
- A11 did not run scripts/upgrade_restore.py or any PostgreSQL 17 suite; the other reviewer covered PostgreSQL 17.
- Evidence logs are held privately by the owner and are referenced by name and SHA-256 only.
- The delta from 854b655b is docs-only (three files); the code was verified identical by git diff, and the test runs used the 854b655b scratch export, which has the same code.

## Verdict

PASS

Reasons: the only change since 854b655b is docs/RLS.md (plus its pin and one checklist row), and the F13 sentence is accurate for the code and for PostgreSQL 18. No open critical or high finding. The owner's signing-key residual (F3) is judged here under its four conditions: access, documentation, restore integrity and no exposure; restore onto an empty database, which was the open gap, is now tested on PostgreSQL 18 with the key and the policy checked after a restart. Open low items: F5, F6, F7, F10, F11, F12, F14 and F15 (OPERATIONS.md sentence now out of date). Not run by A11: scripts/upgrade_restore.py and PostgreSQL 17 suites. This PASS covers the code at 99ffd627 as reviewed; it does not replace the owner's certification pipeline.