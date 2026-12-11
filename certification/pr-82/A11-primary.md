# A11 primary certification report: PR 82, exact integrated candidate

## 1. Candidate

- Repository: AbdullahZaher/ruxbase, PR 82 (base `main`, draft, open).
- Candidate commit: `e117b75eba46ef29b2797dd24d5e2c6f32878329`
- Candidate tree: `ac9704d2ec9c755ed606c3ef23f1fb9e9eba6e06`
- Merge-base (current main): `73c17a053978cf78bea5bfc7d0ea1c12cb93697b`
- Changed paths against the merge-base: 260 (179 added, 81 modified; `git diff --name-only 73c17a05 e117b75e`).

## 2. Provenance and role separation

- Agent: A11, role `primary`, model `claude-opus-5-5`, session id `claude-code-subagent/A11-primary/pr82/e117b75e`, invoked 2026-12-11T10:51:00Z (UTC).
- I did not take part in implementing the candidate. The implementer sessions are `cse_01U3tTExTeCMhitCRq2THCqh` and `695bdbdc-42a4-4ec5-b276-763e235b21e8`. This review ran as a subagent with its own context; it did not read or reuse any verdict text, and it formed its own conclusions from the code, the artifacts and its own test runs.
- Read-only: I did not modify the checkout, the repository, any branch or any evidence file, and I did not push, comment, approve or merge. GitHub access was limited to read-only `gh api` GET calls. Every probe, test and mutation run used scratch exports (`git archive e117b75e`) under `/private/tmp/claude-501/s/894416296963/scratchpad/a11-primary/`. The isolated checkout `a11-cert-e117b75e-primary` was verified clean (`git status --porcelain` empty) at the end.
- The only side effect outside scratch was one disposable local container (`a11primary_pg17`, image `pgvector/pgvector:0.8.7-pg17-trixie`, id prefix `89947206f52e`, the same image digest the hosted PG17 lab used), which I created for DB-backed tests and removed afterwards. It used the CI test credentials from `.github/workflows/ci.yml` and `scripts/ci-db-setup.sql`.
- The brief (`a11-agent-reports/cert-e117b75e/BRIEF.md`, sha256 `d6ad51e6e27707112b8ff44112bdeb522bbebfa20f016deaa26c7b1843d29af0`) was used for facts and locations only.

## 3. Candidate identity (verified)

- `git rev-parse HEAD` = `e117b75e…`, `HEAD^{tree}` = `ac9704d2…`, matching the brief.
- The commit has two parents: `aab9356b2bc0a59e1b887ab4018bc81356718ab1` (the PR 82 stack tip) and `73c17a05` (main). `git merge-base HEAD 73c17a05` = `73c17a05`.
- No evil merge: `git merge-tree --write-tree aab9356b 73c17a05` yields exactly `ac9704d2…`, so the merge commit's tree is the clean automatic merge.
- Only one merge commit exists in `73c17a05..e117b75e` (186 commits). Main contributed governance documents, certification records for PR 84 and PR 86 and graphify output; none of these appear in the 260-path diff because they are already on the base.
- Stack ancestry: the live heads of PR 78 (`8283d8ef`), PR 80 (`6742ab36`) and PR 81 (`084458f2`), read with `gh api`, are all ancestors of the candidate. So are every earlier reviewed candidate (`58623c75`, `b24b33e2`, `6bcb5966`, `f9b4e525`, `90572392`, `600e6182`, `c59a0099`, `4ef785d7`, `7d509212`, `429ddf2a`, `aab9356b`). No history was rewritten.
- GitHub (`gh api`): PR 82 head = `e117b75e…`, base sha `73c17a05…`. Run 48657787639 (ci) success; 48657787341 (sse containment) success; 48657787750 (disposable preflight / fault lab) failure, with jobs preflight (17) and (18) success and fault-lab (17) and (18) failure at step "Exact-head disposable fault and upgrade diagnostics"; 48657783918 (agent-certification, `pull_request_target`) failure. All have head_sha `e117b75e…` and run_attempt 1. Every other check run on the commit is success.

## 4. Changed-file review

Depth was proportionate to risk. The complete list of 260 paths is in Appendix A and in the JSON record.

### 4.1 Workflows and scripts (gate relaxation check)

- `.github/workflows/ci.yml` (modified): purely additive. New steps run the SSE recovery diagnostic, the observer and V2-evidence race suites, focused race regression, physical crash, standby promotion, matched performance, matched fanout (baseline `80fdc2be` vs candidate, with fixture provenance) and concurrent fanout. Each new step asserts that named tests reached `pass` with `jq -e` (so a silent skip fails) and runs `scripts/check-recovered-panics.sh`. The strict RLS step now also fails on recovered panics. No existing step, matrix entry or assertion was removed or weakened.
- Seven new `audit10-*.yml` workflows: all `on: pull_request`, `permissions: contents: read`, actions pinned by SHA, no secrets and no `continue-on-error`. In `audit10-vps-preflight.yml`, the fault-lab job is restricted to PR 82 from the same repository (info finding A11P-82-09).
- `scripts/ci-test.sh` now also fails on unexpected recovered panics (stricter). `scripts/check-recovered-panics.sh` (new) allows only the known `tools/routine` `TestFireAndForget` recovery.
- `website/scripts/check-quickstart.py` keeps server output in the temp directory and prints only filtered signal lines, excluding secret-like lines.
- The governance gate `scripts/agent_certification_gate.py` and `docs/roadmap/SOLO-MAINTAINER-CERTIFICATION.md` are **not** changed by the candidate.
- Soak thresholds are unchanged: the memory criterion is `HeapDriftPct > 5.0` on both base and candidate (`bench/soak/internal/verifier/verifier.go`). The new SSE coverage evaluation fails closed when the expected client count is not positive. The DEV fault-lab gate (`scripts/audit10-fault-lab.sh` line 478) requires `unexplainedMissing == 0`, `replayCoverageEstablished == true` and no unresolved generations.

### 4.2 Auth, mail and security paths

- `apis/record_auth_otp_request.go`, `record_auth_password_reset_request.go`, `record_auth_verification_request.go`: mail now starts only after the enclosing transaction commits (`execAfterSuccessTx`). It runs in a bounded (`authMailTimeout` 30 s) tracked background task (`runAppBackgroundTask`) on a cloned record. Rejected admission keeps the non-enumerating response; the OTP path returns a random id and deletes the undeliverable OTP. A failed send no longer sets the resend cooldown. No new enumeration oracle was found.
- `mails/record.go`: `Send*Context` variants pass cancellation to the transports. `tools/mailer/*` adds an SMTP context implementation with TLS and auth checks (`smtp_context_security_test.go`).
- `apis/record_auth_with_oauth2.go`: `safeFileFromURL` gained a package-private fixture map (`oauth2AvatarFixtures`) that bypasses `safeHTTPClient` when a URL is registered. Only `apis/export_test.go` writes it, so production code cannot populate it. Recorded as info (A11P-82-06).
- `apis/middlewares.go` (logs settings read once), `apis/batch.go` (internal requests inherit the parent context): no security regression.
- `core/principal.go`, `core/rbac_abac.go`, `core/service_accounts.go`: system-table DDL is serialized with `cluster.XactLock`, and a per-lifecycle readiness memo is set only after a non-transactional commit and reset on `ClearBootstrap`. No authorization semantics changed.
- `core/db_tx.go`: failed savepoint recovery or release now poisons the physical transaction (`ErrSavepointRecovery`) instead of being ignored. This is stricter and protects integrity.
- `core/collection_model.go`: `syncjournal.GuardCollectionChange` blocks destructive DDL on captured collections.

### 4.3 Realtime and tenant isolation (`apis/realtime*`)

- `apis/realtime_access_memo.go`: the access check is tri-state `(bool, error)`. A failed check is never cached for guests.
- `apis/realtime.go` `realtimeRecordDeliverer` (live, ordered release path): an access-check DB error now calls `realtimeAccessFailure` and `client.Discard()` (R05-C fix). `realtimeRefreshClientAuthForTenant` re-reads the auth row with an authoritative membership and tenant-status `EXISTS` predicate, retries a transient DB error up to three times (25/50/75 ms) and then discards the client. Missing IAM relations deny. Tenant-bound sessions are rejected in memory before any DB access for a foreign tenant. `realtimeDeliveryAuthorized` rechecks the session and subscription immediately before queueing.
- **Remaining withhold semantics** (finding A11P-82-01): the replay path (`apis/realtime.go` around lines 1801 and 1829) and the cluster snapshot-delete path (`apis/realtime_cluster.go` `realtimeDeletedSnapshotDelivery`, line 510) still adapt a boolean check through `realtimeAccessFromBool(realtimeCanAccessRecord…)`. A DB error there is logged, counted and recorded as a replay gap (`realtimeRecordReplayGap`), then treated as a denial, and the stream stays open. This is the open R05-C closure criterion 3 in `A11-REMEDIATION-REPORT-PR82.md`. It is not a regression against main, which used the boolean path everywhere.
- Migrations: `1762400000_ruxbase_realtime_durability.go` / `internal/realtimedurability/install.go` set `_realtime_events` LOGGED and create `_realtime_replay_gaps` and `_sync_delete_receipts`, with `REVOKE ALL … FROM PUBLIC, ruxbase_anon, ruxbase_authenticated, ruxbase_api`. The down migration deliberately errors (irreversible by design, documented). `1762500000_ruxbase_realtime_commit_fence.go` adds `commit_xid XID8` with a constant default, then `pg_current_xact_id()`, plus an index, and has a reversible down. `internal/syncjournal/capture.go`: the `SECURITY DEFINER` trigger function pins `search_path = pg_catalog, pg_temp`, has its EXECUTE revoked from the API roles, the table name is formatted by PostgreSQL `format('%I.%I')`, ids are bound, and TRUNCATE is rejected. No tenant-isolation or privilege regression was found.

### 4.4 Soak harness, comparator and finalizer (`bench/soak`, `scripts/*audit10*`)

- `scripts/compare-audit10-archive-chains.py`: inspected `planned_close_handoff`, `archive_admissions`, `journal_position`, `close_gap_digest`, `adjudicate_state_recovery_acceptance`, `_acceptance_failure` (A1 to A6), `finalize_acceptance`, `_finalize_failure` (A7, head binding, manifest binding), `_ledger_failure`, `_tolerated`, `parse_scenario_status`, `TOLERATED_S7_REASONS`, `TOLERATED_S7_MISSING` and `PLANNED_CLOSE_JOURNAL_RESIDUAL_ACCEPTED = False`. Every path initializes `label=None`, `strictS7="FAIL"` and `qualificationPass=False`, and any exception maps to `malformed`. The record passed in is never mutated (asserted by control 10 in the tests). The label is impossible beside a strict S7 PASS (`strict_s7_passed`).
- `scripts/finalize-audit10-state-recovery-acceptance.py`: always exits 0, prints JSON, and is invoked with `|| true` in `scripts/audit10-hosted-fault-lab.sh`, so it never changes job status. The in-lab call runs without `--verify-checksums` because `EXPORT-SHA256SUMS.txt` is produced afterwards. Offline re-adjudication uses `--verify-checksums`.
- `bench/soak/internal/verifier/verifier.go`, `sse_recovery_evidence.go`, `bench/soak/internal/recovery/*`, `bench/soak/internal/journeys/sse_formal.go`, `sse_crash_reconstruction.go`: reviewed for counter and gate changes. Thresholds are unchanged, failures are additive, and `qualificationPass` is never set true in DEV.
- Several runtime negative controls in `bench/soak/internal/verifier/*_runtime_test.go` can `t.Skip` when a nondeterministic run does not exercise their condition (info finding A11P-82-08).

### 4.5 Remaining areas

`core/sync_journal*`, `internal/syncjournal/*`, `apis/sync_visibility_v1.go`, `core/sync_visibility.go`, `tools/subscriptions/*`, `tools/hook/*`, `tests/*`, `docs/*`, `clients/*`, `examples/base/main.go` and `ruxbase_dev_binaries*.go` were scanned at diff level. The full 50,181-line diff was also searched for risky patterns: `InsecureSkipVerify`, `BYPASSRLS`, `SECURITY DEFINER`, `GRANT`, `ROW LEVEL SECURITY` changes, `continue-on-error`, `|| true`, `t.Skip`, embedded keys and passwords, and `exec.Command`. The only hits were test fixtures that use CI-only disposable credentials, cleanup `|| true`, environment-gated `t.Skip` in DB tests (CI asserts the pass of the listed tests), and the pinned-search-path definer function above.

## 5. Hosted results (independently verified)

Run 48657787750 artifacts, read from `hosted-e117b75e/48657787750/`:

- `audit10-faultlab-pg17/EXPORT-SHA256SUMS.txt` (sha256 `8f545a6c0765c6afb7b00c95fdf221281aa36f5d3360c778c7cdbd636cc5c149`): 122 entries, 122 files on disk, `shasum -a 256 -c`: all OK.
- `audit10-faultlab-pg18/EXPORT-SHA256SUMS.txt` (sha256 `e80a628b9a0e64d9f64c93db5bf8d8a8f8fb994023e31a7f2984c7282fc28738`): 125 entries, 125 files, all OK.
- Both preflight `SHA256SUMS.txt` verify. Both preflight `status.txt` show exit 0, DIAGNOSTIC_ONLY, production_authorized=false.
- `identity.txt` on both majors binds head `e117b75e…`, tree `ac9704d2…` and base `73c17a05…`. The deployed `ruxbase`, `faultlab` and `soak` binary hashes are identical across majors (`d6ad51e6…`, `e892393d…`, `5e611994…`). The images are `sha256:89947206…` (PG17 17.12) and `sha256:ab49524d…` (PG18 18.7).
- GitHub artifact metadata (`gh api`): pg17 artifact 16463466191 (digest `sha256:aead6fe2…`), pg18 16463476901 (`sha256:d9f645ed…`), both with head_sha `e117b75e…`, not expired. The zip files themselves were not available offline, so the extracted tree is anchored only by its in-job manifest and identity binding (A11P-82-05).

Scenario status (`scenario-status.tsv`):

| Scenario | PG17 | PG18 |
|---|---|---|
| bootstrap, s1 to s6, s8, s10, n1, s11, upgrade | 0 | 0 |
| s7 | 1 | 1 |
| s9 | 0 | 1 |

Details I read directly from `final-reconciliation.json`:
- **PG17 S7** (sha256 `7121a40b…`): `unexplainedMissing=2`, two `unavailable_observation` links (generations 1 and 3, both `recoveryVerified=true`), `integrityViolations=0`, `crossTenantLeaks=0`, `integrityChecksPassed=15`, `replayCoverageEstablished=false`, `sseCoveragePassed=true`. Its failure reasons are the formal-only items plus the replay-coverage reason, with no memory reason (`heapDriftPct -0.26`).
- **PG18 S7** (sha256 `f9834b65…`): `unexplainedMissing=3`, three `unavailable_observation` links, integrity 0, no memory reason (4.74%).
- **PG18 S9** (sha256 `43e922c9…`): `unexplainedMissing=1`, covered only by a `planned_close_gap` link. The DEV V2 evidence gate is false. The failure reasons include `sustained memory drift (live_heap_post_gc) 8.47% > 5.0% criterion`.
- **PG17 S9** (sha256 `7aeac2ee…`): passes the DEV gate (status 0). However, its reconciliation records `sustained memory drift (live_heap_post_gc) 46.68% > 5.0% criterion` and `sustained goroutine growth 30.27% > 25.0% threshold`. The implementer's `HOSTED-e117b75e-SUMMARY.md` does not mention either (A11P-82-03).

### 5.1 Finalizer rerun (`--verify-checksums`)

`python3 -I scripts/finalize-audit10-state-recovery-acceptance.py <export> --verify-checksums`, run from my scratch export of the candidate:

- **PG17:** `label=DEV_STATE_RECOVERY_ACCEPTED`, `failedPredicate=null`, `coveredLinks={unavailable_observation:2, planned_close_gap:0}`, `strictS7=FAIL`, `unexplainedMissing=2`, `replayCoverageEstablished=false`, `qualificationPass=false`. Exit 0.
- **PG18:** `label=null`, `failedPredicate=A7_other_requirements` (S9 failed), `coveredLinks={unavailable_observation:3, planned_close_gap:0}`, `strictS7=FAIL`, `qualificationPass=false`. Exit 0.
- My outputs are byte-identical to the in-lab `s7-soak-evidence/state-recovery-acceptance.json` files: sha256 `d77a3cf20833e7c2b36f73ef55d119bc1642b734fb164e5c9c6814f9dcd87ee9` (PG17) and `50ce1ca91651b1c1b4d75816fba3a98348145a62d816811b59851434eab9de32` (PG18).
- The finalizer takes the comparator's A1 to A6 result from the in-lab `archive-chain-comparison.json` (PG17 sha256 `5621eef3…`, `failedPredicate=A7_pending_scenario_status`). That file cannot be recomputed offline because the retained server archive is deleted after the lab and is not exported (limitation, A11P-82-05).

## 6. DEV state-recovery acceptance mechanics

- **Fail-closed behaviour:** confirmed by code reading (section 4.4) and by the PG18 result: a failed non-S7 scenario yields `A7_other_requirements` and `label=null`.
- **Guard-removal evidence:** I re-ran the implementer's harness `remediation-evidence/freeze/acceptance/acceptance_guard_removal.py` (sha256 `308c9cae…`) against a separate scratch export of the candidate. Result: `TOTAL 74 ALL_GUARDS_VERIFIED`, with 74 of 74 mutations RED when the guard is removed and GREEN when restored. The restored tree is byte-identical to the original apart from the interpreter cache. My output file is byte-identical to the shipped `acceptance-guard-removal-results.txt` (sha256 `c8fe3b3650682d32fff7ddd0a573416c8b8eef447cdb09e62cfafd2a1172e925`).
- **Local evidence manifest:** `remediation-evidence/freeze/acceptance/SHA256SUMS.txt` (sha256 `d4e68877…`) verifies 12 of 13 entries. `r03-guard-removal-rerun.txt` is now `fbc3f7d8…` but listed as `c887f4cd…`; its mtime (00:51) is after the manifest's (00:50) (A11P-82-02). The replication manifest verifies 100%.

## 7. Dispositions

### 7.1 Strict S7 disposition

Strict S7 is **FAIL** on both majors for the exact candidate: PG17 `unexplainedMissing=2` and PG18 `unexplainedMissing=3`, both with `replayCoverageEstablished=false`. The finalizer reports `strictS7=FAIL` on both. Nothing in the candidate changes a strict S7 counter, reason, gate or exit code. `qualificationPass=false` is preserved, and historical failed campaigns (for example 48572868886) are not requalified.

### 7.2 DEV state-recovery disposition

Kept separate from strict S7.
- **PG17:** `DEV_STATE_RECOVERY_ACCEPTED` is independently reproduced. Its scope is diagnostic only: two `unavailable_observation` links with independent handoffs, integrity counters 0 and every other scenario passed. It is not strict S7 PASS, merge, VPS or production authorization. Note that the label keys A7 on scenario exit codes, so it coexists with formal-only memory and goroutine breaches in the same campaign's S9 (A11P-82-11). It is no evidence about the memory budget.
- **PG18:** `label=null` (`A7_other_requirements`), independently reproduced.
- **Planned-close links:** they remain unresolved by default (`PLANNED_CLOSE_JOURNAL_RESIDUAL_ACCEPTED=False`). On this candidate no planned-close link was needed for the PG17 label.

### 7.3 R05-A, R05-B and R05-C

Reported as they stand. I close none of them; no new causal evidence exists.

- **R05-A** (artifact 16142649299): the remediation is verified and the historical cause is unproven. The tests `bench/soak/cmd/faultlab/r05a_transport_status_test.go` and `bench/soak/internal/verifier/r05a_reconciliation_test.go` pass in my `bench/soak` run. The closure criterion (a retained raw ledger plus an LB event log tying the DELETE to a synthetic status) is not met. **OPEN.**
- **R05-B** (artifact 16176788219): INSUFFICIENT_EVIDENCE. 13 unresolved operations; the run failed closed. `r05b_integrity_lifecycle_test.go` passes. No per-operation ledger exists and no owner acceptance is recorded. **OPEN.**
- **R05-C** (artifact 16180776041): the live-path fix is verified. `TestRealtimeR05CAccessCheckDatabaseFailureStopsTheStream` and `TestRealtimeR05CDefiniteDenialKeepsTheStream` pass in my PG17 race run. The historical cause is unproven (not reproduced locally; no observer archive or server logs). Closure criterion 3 (replay and snapshot-delete paths) is not met (A11P-82-01). **OPEN.**

### 7.4 Memory budget

**UNRESOLVED and breached on DEV evidence; not evaluable for formal qualification on this evidence.** The budget is unchanged (5% `live_heap_post_gc`). On the exact candidate:

| Major | S7 | S9 | S11 |
|---|---|---|---|
| PG17 | -0.26% | 46.68% (also goroutines +30.27% > 25%) | -14.89% |
| PG18 | 4.74% | 8.47% | -2.44% |

These are 150 s DEV campaigns with node kills on a roughly 6 MiB heap. The implementer's classification as a measurement limitation is plausible, but I cannot establish it, and the absence of a defect is not demonstrated. The budget must be evaluated on a formal-duration, isolated-host run.

### 7.5 Replication failover

- **Campaign** (`remediation-evidence/freeze/replication/`): `CAMPAIGN-RESULT.md` sha256 `63b77d63…`, `summary.txt` sha256 `f00fb327…`, manifest verifies. It records 100 of 100 local runs passing (25 each for PG17 and PG18, main and candidate) plus 4 smoke runs, on macOS with Docker (not the GitHub runner). The logs show `ok` with about 3.7 s per run, and the verbose check shows `--- PASS`.
- `loop.sh` defaults `N=20`, while 25 runs were recorded, so it was evidently run with `N=25`. This is not a discrepancy in substance.
- I ran `TestReplicationLeaderFailover` once on PG17 against the candidate: **PASS** (2.27 s). Hosted `test (17)` and `test (18)` on the candidate are success.
- The original failure (CI 48651243686, PG17, 1 of 500 missing) stays **inconclusive and intermittent**.
- **Correlation with R05-C:** they share the symptom class (one authorized event missing at a single subscriber with an intact journal), but no causal link is established in either direction. R05-C stays open, and the failover failure is not explained by it.

## 8. Owner decision 02: journal residual assessment

Residual (from `JOURNAL-RESIDUAL-RECORD.md`, sha256 `09b153ad…`): for a `planned_close_gap` link, "no authorized journal row in (bind, close] was never queued by the server" rests only on the harness's SQL read of `_realtime_events`.

My probes are `probes/probe_residual.py` (sha256 `a5b90375…`), built on the candidate's own fixture and run against the candidate comparator: 72 tests OK, including:
- **P1:** a server skip with an honest journal is detected (`A5_handoff`).
- **P2:** a server skip whose journal read also omits the row is evidence byte-identical to the positive fixture, so A1 to A6 pass (`A7_pending_scenario_status`) when the residual is accepted.
- **P3:** with the shipped default (`False`), the result is `A5_planned_close_unresolved`.
- **P4:** an unqueued authorized row after the cursor, omitted from the dump, is likewise invisible.

| # | Condition | Result | Reasons |
|---|---|---|---|
| 1 | No committed data loss or corruption | **ESTABLISHED** | The residual lies in a read-only diagnostic comparator. It reads exported evidence, writes nothing to the database and changes no counter (asserted by control 10). Committed data is checked independently by the final integrity reconciliation (15 of 15 checks on PG17 S7). |
| 2 | No violation of tenant isolation or authorization | **ESTABLISHED** | The residual concerns completeness only. Every archive-tail frame must be an authorized journal row (`authorized` in `archive_admissions`). The successor must be bound to the same principal and tenant (S31 guard verified). Cross-tenant counters must be 0 (A2). The server's delivery authorization is unaffected. |
| 3 | No unreconciled current-state divergence | **ESTABLISHED** | A planned-close link requires a control-only successor that resumes the cursor and receives `PB_RESYNC_REQUIRED`. It also requires signed `recovery_verified=verified` and `verification_result=ok` per covered generation (A6, finalizer `_ledger_failure`) and a passing final integrity reconciliation. So a missed event is followed by a verified rebaseline, not by divergence. Caveat: the per-generation verification is harness-produced, but signed. |
| 4 | No silent loss of required events under the existing delivery contract | **NOT ESTABLISHED** | This is exactly the blind spot. Probes P2 and P4 show that a server that never queues an authorized row, combined with a journal read that omits it, is accepted. The server archive cannot show a frame it never queued, and no signed or server-retained journal source exists. So it cannot be demonstrated that such a loss would not be silently accepted. |
| 5 | Does not weaken strict S7, replay accounting or formal qualification | **ESTABLISHED** | The finalizer forces `strictS7` from the scenario exit and `qualificationPass=false`. The label is refused beside a strict S7 PASS. `unexplainedMissing` and replay coverage are untouched (A3 requires exact accounting). Formal reasons stay in `failureReasons`. Verified on both hosted exports. |
| 6 | Explicitly disclosed and independently verifiable | **ESTABLISHED** | Disclosed in `FINAL-RECOVERY-CONTRACT-CLOSURE.md`, in the code comment at `PLANNED_CLOSE_JOURNAL_RESIDUAL_ACCEPTED` and in `JOURNAL-RESIDUAL-RECORD.md`. I reproduced it independently (P1 to P4) and reproduced its fail-closed default (P3, guard harness). |

**Conclusion:** condition 4 is not established. Under owner decision 02, the residual **must be retained as an explicit blocker**. The candidate already does this (the default `False` and `A5_planned_close_unresolved`), so no change to the candidate is required. Setting the flag to `True` would not be supported by this review (finding A11P-82-12).

## 9. Readiness

### 9.1 Engineering freeze readiness

**Not yet reached.** From this primary review's technical perspective, the candidate is a coherent, frozen, non-qualifying candidate:
- no gate relaxation;
- security and integrity changes are fail-closed;
- the DEV label is reproducible;
- 74 of 74 guards are verified;
- required CI is green on the exact head.

The freeze still requires:
- the independent secondary A11 record;
- the owner's dispositions on R05-A, R05-B and R05-C, with all three open;
- the owner's acknowledgement that the journal residual stays a blocker (condition 4 not established).

Strict S7 FAIL, the open memory budget and the PG18 S9 failure must be carried as recorded limitations.

### 9.2 Isolated VPS validation readiness

**Not ready for authorization by this review.** VPS validation needs a separate owner decision after both A11 records exist. If it is authorized, the following must be carried explicitly:
- strict S7 FAIL on both majors;
- R05-A, R05-B and R05-C open;
- the journal residual as a blocker;
- `qualificationPass=false`;
- the memory budget evaluated there for the first time, given the DEV breaches above (46.68% PG17 S9, 8.47% PG18 S9);
- no production traffic.

Formal qualification and production remain unauthorized.

## 10. Tests executed

All runs used scratch exports of the exact candidate tree (Go 1.27.0 darwin/arm64, Python 3.13.7, macOS 15 / Darwin 24.6).

| # | Command | Outcome | Detail |
|---|---|---|---|
| T1 | `python3 -m unittest discover -s scripts -p 'test_*.py'` | fail (env) | 346 tests, 343 OK, 3 failures, all in `test_audit10_vps_runner` with `BLOCKED: missing timeout` (macOS lacks coreutils `timeout`, `lscpu`, `free`). Linked to A11P-82-04. Log sha256 `326d4ffa…`. |
| T2 | Same three tests with no-op shims for `timeout`, `lscpu`, `free` appended to PATH | pass | 3 tests OK. This confirms the failures are environmental. |
| T3 | `cd bench/soak && go vet ./...` | pass | exit 0 |
| T4 | `cd bench/soak && go test ./...` | pass | 10 packages ok (verifier 75.1 s); formalfixture has no tests. |
| T5 | `go build ./...` (repo root) | pass | exit 0 |
| T6 | `cd scripts && python3 -m unittest test_agent_certification_gate` | pass | 38 tests OK |
| T7 | `go test -count=1 -run Realtime ./apis` (no database) | not_run | Needs `RUXBASE_TEST_URL`. Without it the run errors with missing-URL failures, then the DB-backed run T8 replaced it. |
| T8 | `RUXBASE_TEST_URL=<local disposable pg17> go test -count=1 -p 1 -json -run Realtime ./apis` | pass | 114 pass, 0 fail, 3 env-gated skips (concurrent fanout, matched fanout, perf diag). `check-recovered-panics.sh` clean. |
| T9 | `RUXBASE_RLS_STRICT=true go test -run '^(TestRealtimeAuthorization.*\|TestRealtimeSyncAudit.*\|TestM07A02_RealtimeSecurityRegressionMatrix\|TestRealtimeAuthorizationCombinedQuery)$' ./apis` (PG17) | pass | 24 pass, 0 fail, no recovered panics |
| T10 | `go test -race -run '^(TestRealtimeAuthorization.*\|TestRealtimeSyncAudit.*\|TestRealtimeClusterLiveDeliveryWithJournalFailure\|TestAuthMail.*\|TestRealtime.*R05C.*\|TestRealtimeAccess.*)$' ./apis` (PG17) | pass | 33 pass, 0 fail, no data race |
| T11 | `go test -run '^TestReplicationLeaderFailover$' -v ./tests/e2e/` (PG17) | pass | PASS 2.27 s |
| T12 | `finalize-audit10-state-recovery-acceptance.py <pg17 export> --verify-checksums` | pass | `DEV_STATE_RECOVERY_ACCEPTED`, strict S7 FAIL; byte-identical to in-lab |
| T13 | `finalize-audit10-state-recovery-acceptance.py <pg18 export> --verify-checksums` | pass | `label=null`, `A7_other_requirements`; byte-identical to in-lab |
| T14 | `shasum -a 256 -c EXPORT-SHA256SUMS.txt` (PG17, PG18) and the preflight manifests | pass | 122/122, 125/125, all OK |
| T15 | `acceptance_guard_removal.py <scratch export>` | pass | `TOTAL 74 ALL_GUARDS_VERIFIED`, output byte-identical to the shipped results |
| T16 | `python3 -I probes/probe_residual.py <scratch scripts>` | pass | 72 OK (P1 to P4 plus the inherited fixture tests) |
| T17 | `go vet ./apis/... ./core/... ./internal/... ./migrations/... ./tools/...` | pass (scope) | Only one diagnostic: `tools/router/unmarshal_request_data_test.go:454` (unexported field with a json tag). That file is not in the candidate diff and is pre-existing on main, so changed packages are clean. |
| T18 | Hosted, read-only via `gh api` | pass | Run conclusions, jobs, artifacts and check runs as in section 3 |
| T19 | Full DB suite, PG18 DB runs, physical crash, standby promotion, hosted reruns | not_run | Out of time budget; hosted CI covers both majors on the exact head. No hosted rerun was permitted or needed. |

## 11. Findings

| ID | Severity | Mandatory | Status | Summary |
|---|---|---|---|---|
| A11P-82-01 | medium | no | open | R05-C closure criterion 3 unmet. On the replay path (`apis/realtime.go` around lines 1801/1829) and the cluster snapshot-delete path (`apis/realtime_cluster.go:510`), an access-check DB error is still withheld through `realtimeAccessFromBool`, with a replay gap recorded and the stream left open. A client that stays connected may move its cursor past the withheld event. Shown by code inspection, not demonstrated at runtime. Not a regression against main. |
| A11P-82-02 | low | no | open | `remediation-evidence/freeze/acceptance/SHA256SUMS.txt` lists `r03-guard-removal-rerun.txt` as `c887f4cd…`. The file is `fbc3f7d8…` and was modified one minute after the manifest. Evidence-integrity hygiene only: the 36-mutation summary line is present. |
| A11P-82-03 | low | no | open | `HOSTED-e117b75e-SUMMARY.md` reports PG17 S9 only as exit 0. It omits that PG17 S9 recorded memory drift of 46.68% and goroutine growth of 30.27% (formal-only reasons). Any memory-budget statement must include them. |
| A11P-82-04 | low | no | open | `scripts/test_audit10_vps_runner.py` fails 3 tests on hosts without coreutils `timeout`. Reproduced and confirmed environmental with shims. Disclosed by the implementer. The suite is not portable to macOS. |
| A11P-82-05 | info | no | open | The integrity of the hosted export rests on its in-job `EXPORT-SHA256SUMS.txt` and identity binding. The artifact zip digests were not compared offline, and the comparator's A1 to A6 output cannot be recomputed offline because the retained server archive is not exported. |
| A11P-82-06 | info | no | open | Test seam `oauth2AvatarFixtures` in production `safeFileFromURL`. Package-private and set only from `export_test.go`, but it is a bypass of `safeHTTPClient` in shipped code. Consider moving it behind a build tag. |
| A11P-82-07 | info | no | open | The PR 82 description still names HEAD `58623c75`, not the exact candidate. |
| A11P-82-08 | info | no | open | Some runtime negative controls in `bench/soak/internal/verifier` (`evidence_e2e_runtime_test.go:124`, `pool_evidence_runtime_test.go:631`, `boundary_runtime_test.go:213,257`) self-skip when a run does not exercise them. |
| A11P-82-09 | info | no | open | The `audit10-vps-preflight.yml` fault-lab job is hard-coded to PR 82, so it will not run for other PRs or after merge. |
| A11P-82-10 | info | no | open | `realtimeRefreshClientAuthForTenant` sleeps up to 150 ms per subscription inside fan-out during DB errors. This is a latency risk under pressure, not a correctness issue. |
| A11P-82-11 | info | no | open | The DEV A7 predicate keys on scenario exit codes, so `DEV_STATE_RECOVERY_ACCEPTED` on PG17 coexists with formal-only memory and goroutine breaches in the same campaign's S9. By design, but the label must not be cited as memory-budget evidence. |
| A11P-82-12 | medium | no | open | Owner decision 02: condition 4 is not established (probes P2/P4). The journal residual stays an explicit blocker for any change to `PLANNED_CLOSE_JOURNAL_RESIDUAL_ACCEPTED`. The candidate's default already honours this. |

No critical or high finding. None of the findings is mandatory for the candidate's stated non-qualifying scope.

Carried status items, which are not new findings of this review: strict S7 FAIL (PG17, PG18); PG18 S9 failure (`unexplainedMissing=1`, planned-close, plus memory 8.47%); R05-A, R05-B and R05-C open; memory budget unresolved; replication failover intermittent and inconclusive; historical fault-lab nondeterminism (c59a0099 PG18 s6 receipt mismatches, PG17 s11) preserved.

## 12. Limitations

- I reviewed 260 files and about 50,000 added lines with depth proportionate to risk. Security, auth, realtime, migrations, workflows and the acceptance scripts were read closely. Soak test files, docs and journal tests were reviewed at diff and pattern-scan level, so subtle defects in those areas may be missed.
- DB-backed tests ran only on a local PG17 container under macOS and only for focused subsets. PG18, the full suite, physical crash and standby promotion were not run locally; I rely on hosted CI success for those.
- The hosted export cannot be tied to the GitHub artifact zip digest offline, and the in-lab comparator result (A1 to A6) cannot be recomputed without the deleted server archive.
- The replication campaign is the implementer's local macOS evidence. I re-ran the test once, not the full campaign.
- The R05-C replay-path concern rests on code inspection without a runtime reproduction.
- The memory-budget classification cannot be resolved on 150 s DEV evidence.
- The `apis` vet run excluded `examples`, `plugins` and the UI; `go build ./...` covered the root module.

## Appendix A: all 260 changed paths inspected (`git diff --name-only 73c17a05 e117b75e`)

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
- `apis/middlewares.go`
- `apis/middlewares_test.go`
- `apis/realtime.go`
- `apis/realtime_access_memo.go`
- `apis/realtime_access_memo_internal_test.go`
- `apis/realtime_broadcast_presence.go`
- `apis/realtime_cluster.go`
- `apis/realtime_cluster_shutdown_test.go`
- `apis/realtime_cluster_test.go`
- `apis/realtime_combined_auth_test.go`
- `apis/realtime_concurrent_fanout_test.go`
- `apis/realtime_cursor.go`
- `apis/realtime_cursor_test.go`
- `apis/realtime_durability.go`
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
- `apis/realtime_single_row_fanout_test.go`
- `apis/realtime_stall_test.go`
- `apis/realtime_sync.go`
- `apis/realtime_sync_audit_test.go`
- `apis/record_auth_otp_request.go`
- `apis/record_auth_otp_request_test.go`
- `apis/record_auth_password_reset_request.go`
- `apis/record_auth_password_reset_request_test.go`
- `apis/record_auth_verification_request.go`
- `apis/record_auth_verification_request_test.go`
- `apis/record_auth_with_oauth2.go`
- `apis/record_auth_with_oauth2_redirect_test.go`
- `apis/record_auth_with_oauth2_test.go`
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
- `core/cluster/replication.go`
- `core/collection_model.go`
- `core/collection_record_table_sync.go`
- `core/db_retry_cached_plan_test.go`
- `core/db_retry_test.go`
- `core/db_tx.go`
- `core/db_tx_test.go`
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
- `core/realtime_durability_physical_fixture_test.go`
- `core/record_field_resolver.go`
- `core/record_field_resolver_runner.go`
- `core/record_field_resolver_test.go`
- `core/record_model.go`
- `core/service_accounts.go`
- `core/settings_model.go`
- `core/settings_query_test.go`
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
- `docs/COMPATIBILITY.md`
- `docs/OPERATIONS.md`
- `docs/REALTIME.md`
- `docs/architecture/AUDIT10-SCOPE-A-QUALIFICATION-HARNESS.md`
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
- `migrations/1762500000_ruxbase_realtime_commit_fence.go`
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
- `tests/e2e/realtime_broadcast_presence_test.go`
- `tests/e2e/realtime_durability_test.go`
- `tests/e2e/realtime_frontier_multinode_test.go`
- `tests/e2e/realtime_reconnect_resync_test.go`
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

## Verdict

PASS

The exact candidate e117b75eba46ef29b2797dd24d5e2c6f32878329 (tree ac9704d2ec9c755ed606c3ef23f1fb9e9eba6e06) is technically certifiable for its stated non-qualifying engineering-freeze scope. There is no critical or high finding and no mandatory finding. This certifies the code and the reproduced evidence only. It is not merge, VPS or production authorization. Strict S7 remains as recorded, qualificationPass stays false, R05-A/R05-B/R05-C remain open, the memory budget remains unresolved, and the owner decision 02 journal residual remains an explicit blocker because condition 4 is not established.
