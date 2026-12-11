# A11 secondary certification report: PR 82 exact integrated candidate

## Candidate

- Repository AbdullahZaher/ruxbase, PR 82 (base `main`, draft, open).
- Commit `e117b75eba46ef29b2797dd24d5e2c6f32878329`, tree `ac9704d2ec9c755ed606c3ef23f1fb9e9eba6e06`, merge-base `73c17a053978cf78bea5bfc7d0ea1c12cb93697b`.
- Confirmed in the isolated checkout `/Users/abdullahzaher/ruxbase-a11-offline-evidence-99d12ce/a11-cert-e117b75e-secondary`: `git rev-parse HEAD` and `HEAD^{tree}` equal the values above, `git status --porcelain --ignored` was empty before and after my work, and `git diff --name-only 73c17a05 e117b75e` lists 260 files (179 added, 81 modified; none under `certification/`).
- `gh api` GET confirmed that PR 82 head is that commit and that runs ci 48657787639 (success), sse containment 48657787341 (success), fault lab 48657787750 (fault-lab 17 and 18 failure, preflight 17 and 18 success) and agent-certification 48657783918 (failure) all carry `head_sha` equal to the candidate.

## Provenance and role separation

- Role: secondary A11 certification agent, model `claude-sonnet-5-5`, session `claude-code-subagent/A11-secondary/pr82/e117b75e`.
- I did not take part in implementing the candidate. The implementer sessions named in the brief are `cse_01U3tTExTeCMhitCRq2THCqh` and `695bdbdc-42a4-4ec5-b276-763e235b21e8`; neither is mine.
- Read-only: I changed nothing in the checkout, the evidence, any branch or GitHub. All writes (probe copies, scratch `git archive` trees, downloaded artifact zips, test logs, scratch shims) are under `/private/tmp/claude-501/s/894416296963/scratchpad/a11-secondary/`.
- I did not read the primary report or primary record (the primary report file appeared in the report directory during my work; I did not open it). Of the earlier design reviews I opened only the first 60 lines of `A11-DESIGN-REREVIEW-7d50921.md`, a design review of an earlier commit and not a certification of this candidate; every conclusion below comes from my own probes and reads.
- Downloads: read-only `gh api` GET of the two fault-lab artifact zips (ids 16463466191 and 16463476901) into scratch, to compare them with the local export. No other download.

## What I inspected (with SHA-256)

Code and contract in the candidate (paths relative to the checkout):

- `scripts/compare-audit10-archive-chains.py` 02b33b407fe927b95f3413869633dab346f670646419ce8e8d4e56b9abce238e (symbols: `state_history_handoff`, `adjudicate_state_only`, `adjudicate_crash_receipts`, `archive_admissions`, `planned_close_handoff`, `journal_position`, `close_gap_digest`, `adjudicate_state_recovery_acceptance`, `_acceptance_failure`, `parse_scenario_status`, `_tolerated`, `_ledger_failure`, `finalize_acceptance`, `_finalize_failure`, `compare`, constants `PLANNED_CLOSE_JOURNAL_RESIDUAL_ACCEPTED`, `TOLERATED_S7_REASONS`, `TOLERATED_S7_MISSING`, `EXPECTED_SCENARIOS`)
- `scripts/finalize-audit10-state-recovery-acceptance.py` f6cbf168363fa00dc0a9a9dbf06c717ec5f597bc5e556aa1fd401f418be5ac51
- `scripts/agent_certification_gate.py` f1ee96d7ad3522e03b324d48cfd4242bc00cd88a86c775698ab066956b16f1d4 (unchanged by the candidate)
- `scripts/audit10-hosted-fault-lab.sh` 13c33d9eb67efca3540ddabb47a4c2ff4d557e0ebfbb8100b0177d40d3733699 and `scripts/audit10-fault-lab.sh` 19c9052b56ae298f71d442609409470478f3539674033062ac2f6a0560ae1f8b (export, finalizer call at line 120, scenario gates, `soak_campaign`)
- `scripts/test_compare_audit10_state_recovery_acceptance.py` 436a6aeb9f60f179a486ad36ddcc15fb6b35a6f766022619dfc717150f1bcb9f
- `bench/soak/FINAL-RECOVERY-CONTRACT-CLOSURE.md` 9dae84c1c0b83b52f98d9a3eaca759a87fd94cddcdceb4c08f66c71e2be982b2 (section "DEV-only state-recovery acceptance")
- `bench/soak/internal/verifier/verifier.go` 40939c725d40a22e5d926392be317c76f95ad1d38e0e73f3b2d8eed698cf290c (thresholds at lines 2015-2031; reconciliation and ledger reconstruction diff)
- `bench/soak/internal/state/sse_recovery.go` (signed ledger reader, `ReadSSERecoveryEvidence`)
- `.github/workflows/ci.yml`, `scripts/ci-test.sh`, `bench/soak/scripts/run-pilot-and-launch.sh`, `bench/soak/deploy/docker-compose.staging.yml`, `docs/contracts/reference.json`, `apis/middlewares.go`, `apis/record_auth_{otp,password_reset,verification}_request.go`, `apis/record_auth_with_oauth2.go`, `apis/batch.go`, `core/principal.go`, `core/rbac_abac.go`, `core/service_accounts.go`, `core/record_field_resolver*.go`, `migrations/1762500000_ruxbase_realtime_commit_fence.go`

Hosted evidence (`/Users/abdullahzaher/ruxbase-a11-offline-evidence-99d12ce/hosted-e117b75e/48657787750/`):

- `audit10-faultlab-pg17/EXPORT-SHA256SUMS.txt` 8f545a6c0765c6afb7b00c95fdf221281aa36f5d3360c778c7cdbd636cc5c149 (122 entries)
- `audit10-faultlab-pg18/EXPORT-SHA256SUMS.txt` e80a628b9a0e64d9f64c93db5bf8d8a8f8fb994023e31a7f2984c7282fc28738 (125 entries)
- PG17 `s7-soak-evidence/state-recovery-acceptance.json` d77a3cf20833e7c2b36f73ef55d119bc1642b734fb164e5c9c6814f9dcd87ee9; PG18 same path 50ce1ca91651b1c1b4d75816fba3a98348145a62d816811b59851434eab9de32
- PG17 `s7-soak-evidence/final-reconciliation.json` 7121a40bd6e383861c26cff3ed9fa822fb30c38c61f1b8ece0e1ae4fe818bced, `sse-recovery.jsonl` e692c9e182fc47abd615c97b22ac323a1ef2fff29ecd9f77099ee780c7febd49, `archive-chain-comparison.json` 5621eef3fb6f480127691cc173aef67934d8acbf84c53dc19ad57def28a7c3d7
- `scenario-status.tsv` PG17 3e07be5c32490becc828c15f4b2ebf521993f6a3801b5ca07cc73e3f0c18a21a, PG18 2861dbf0e6a06755622d6056feb6090d20526d94314ebf1e567c03a00b172a09; `identity.txt` PG17 742775a1b277bac3a99c65b3cd8d5cf1c373b4fa08a5f262c71283b876d6646c
- GitHub artifact zips (downloaded to scratch): pg17 aead6fe20c64844d1f8cd00f25c5d333c934bec874803880008b4b10b7dc2daa, pg18 d9f645ed3f29ed467fddf4fa2dcf6c7ec750bad0029f0fb57ede8220a9196a4b, both equal to the `digest` field the Actions API reports.
- Preflight exports (`audit10-preflight-pg17`, `audit10-preflight-pg18`).

Implementer evidence (under `/Users/abdullahzaher/ruxbase-a11-offline-evidence-99d12ce/`):

- `remediation-evidence/freeze/JOURNAL-RESIDUAL-RECORD.md` 09b153ad056f075cd77817e206f1732908e1c7f57ec3ff3d017ed626be1e38f4
- `remediation-evidence/freeze/replication/CAMPAIGN-RESULT.md` 63b77d63347f30f3f480fa144e176e5041671b46c2afed4eb814003e4e973900 (plus `summary.txt`, `logs/`, `loop.sh`, `trees.txt`)
- `remediation-evidence/freeze/acceptance/acceptance_guard_removal.py` 308c9cae6ebba2bb352e61aa65728fa98674ce03e17c2401a59299e1026828af and `acceptance-guard-removal-results.txt` c8fe3b3650682d32fff7ddd0a573416c8b8eef447cdb09e62cfafd2a1172e925
- `remediation-evidence/freeze/RUXBASE-FINAL-ENGINEERING-FREEZE-REPORT.md` a832987675a46b13a38a38fc4f13abf281fa0573e0fb6e2cb4397a8aaa0a0dc5; `remediation-evidence/A11-REMEDIATION-REPORT-PR82.md` 75a8624fde2b743b937b9aeff84be5f97f2baabdf89d6d71958c69ba3e5af311
- `a11-agent-reports/cert-e117b75e/BRIEF.md` d6ad51e6e27707112b8ff44112bdeb522bbebfa20f016deaa26c7b1843d29af0

My probe scripts and logs (scratch, `.../a11-secondary/`): `tools/run_probes.py` feed352ef8fec86aa408d7850839fe513dc3ea4e35f6b050dc6839b1ca39eeef, `tools/comparator_probe.py` 623762dd3a79fa56e4507693d9558c6e2773b84d77190438179e5ad947159c6d, `tools/planned.py` d52b93aa107d280deb2d35e6c70a13d75de87bb2cdf4736dee6d033477a4c8bb, `tools/rederive.py` a2f773630f1fb893d183efa84b66ea5fc2447123667accd2d7e34318d3dfd7ad, `tools/indep.py` 752b9a58f34b7f5457ea64d172212838adf0b4bdfaebfd16da7a106a8fcf6376, `probe-results.txt` 64e15a8f781dbb1663f1a9c382ca8e32a28ae7440f93ae97b097642f980b248e.

## Tests executed

| Command | Outcome |
|---|---|
| `python3 -m unittest discover -s scripts -p 'test_*.py'` in the checkout, as asked | 346 tests, 3 failures, exit 1. The three are `test_audit10_vps_runner.RunnerSafetyTest.{test_busy_docker_blocks,test_failed_docker_inspection_blocks,test_failed_git_inspection_blocks}`; the runner prints `BLOCKED: missing timeout` because this macOS host has no GNU `timeout`, `lscpu` or `free`. Log sha256 778ceb25f2c84b68ce04550f8ba1b463eb0d2eacdf5a83c901a909e93e2cebaa. |
| same command with scratch PATH shims for `timeout`, `lscpu`, `free` (no repository change) | 346 tests, OK, exit 0 (log 092beed05e83b4f4f7eec8a70b0b532830ff76687edf3b39383749234c8b85a3). The three failures are therefore host-environment only; hosted ci run 48657787639 (ubuntu) succeeded. |
| `cd bench/soak && go test ./...` | all packages ok (verifier 72.2 s, journeys 6.9 s, recovery, safety, schedule, sseevidence, state, telemetry, cmd/faultlab, cmd/soak); exit 0 (log 848b3fffeec67c3ef04ffcf788ae1005aff87a074ce092cd5a76313f79d3a752). A `-v` rerun shows 11 PostgreSQL-backed tests SKIP locally because `RUXBASE_TEST_URL` is unset; they ran in hosted CI. |
| `acceptance_guard_removal.py` on a scratch `git archive` of e117b75e | `TOTAL 74 ALL_GUARDS_VERIFIED`, exit 0; output byte-identical to the implementer's `acceptance-guard-removal-results.txt` (sha256 c8fe3b36...925). |
| variant of the same harness (scratch copy) recording the failure class of each mutated run | 73 of 74 mutated runs fail with `AssertionError`, the 74th (G01, Go) with a Go test FAIL; no NameError, TypeError or syntax breakage, so each RED is a real assertion on the removed guard. |
| `r03-impl/guard_removal.py` on a second scratch `git archive` | `RESULT ALL_GUARDS_VERIFIED (36 mutations)`, exit 0 (sha256 1ee6a28f1057396fb731da7db4acc86722a1c0ec463fd25e8f5f4e6db04cb710). |
| `shasum -a 256 -c EXPORT-SHA256SUMS.txt` PG17 and PG18 | 122/122 and 125/125 OK; no unlisted file in either export. |
| per-scenario `SHA256SUMS.txt` checks | only 2 of 11 listed files are exported per scenario; the 2 (`final-reconciliation.json`, `sse-recovery.jsonl`) match (see F-03). |
| `diff -r` of both GitHub artifact zips (extracted) against the local export | identical. |
| Go `ReadSSERecoveryEvidence` (candidate's own verifier code, scratch test file) on PG17 (278 events) and PG18 (279 events) ledgers using the exported trust files | hash chain and Ed25519 signatures verify on both; an outcome flipped from `verified` rejects at sequence 57; a ledger with the last 3 events removed still verifies (see F-02). |
| adversarial probes (below): 43 finalizer cases (including baselines) and 20 comparator cases | results in the next sections |
| `git status --porcelain --ignored` in the checkout after all runs | empty (the checkout stayed clean) |

## Hosted evidence integrity

- Identity: `identity.txt` of both fault-lab exports names head `e117b75e...`, tree `ac9704d2...`, base `73c17a05...`; preflight `status.txt` names candidate and candidate_tree identically. The archive lifecycle `head` and all 278 (PG17) and 279 (PG18) signed ledger events carry `appRevision` and `toolRevision` equal to the head. Run metadata via `gh api` binds run 48657787750 to the head.
- Manifests: EXPORT manifests verify completely (122 and 125 entries, no omission or extra file). The preflight `SHA256SUMS.txt` files verify (13/13 each).
- Export equals the GitHub artifact: zip digests equal the API `digest`, and extracted trees are identical to the local copy.
- Both exports state `classification=DIAGNOSTIC_ONLY`, `production_authorized=false`, and all 76 `qualificationPass` occurrences across both exports are `false`.
- Per-scenario manifests are partial by design (F-03). The label file itself is covered by EXPORT-SHA256SUMS.

## Fail-closed acceptance probes

Baseline (my own re-run of the shipped finalizer on both real exports): PG17 gives `DEV_STATE_RECOVERY_ACCEPTED`, failedPredicate null; PG18 gives label null, `A7_other_requirements`. Both with and without `--verify-checksums`. strictS7 `FAIL` and `qualificationPass` false in both.

Finalizer probes (`finalize_acceptance`, scratch copies of the PG17 export; "rehash" means I recomputed the producer's per-scenario manifest; the full list with outcomes is in `probe-results.txt`):

| Probe | Result without checksum verification | With `--verify-checksums` |
|---|---|---|
| flip one ledger byte | label null, `A1_evidence` | null, malformed |
| ledger outcome `verified` to `failed`, s7 manifest rehashed | null, `A6_current_state` | null |
| same plus EXPORT manifest rehashed | null, `A6_current_state` | null, `A6_current_state` |
| drop the `history_invalidated` events, rehash | null, `A7_ledger_summary` | null |
| ledger events with another `appRevision`, rehash | null, `A1_evidence` | null |
| ledger truncated by 3 final events, s7 manifest rehashed | label GRANTED | null (checksum) |
| remove s11 or upgrade from scenario status | null, `A7_other_requirements` | null |
| duplicate scenario row; extra unknown scenario; empty file; deleted file | null (`malformed` or `A7_other_requirements`) | null |
| s9 set to 1 on PG17 | null, `A7_other_requirements` | null |
| s7 forged to 0 | null, `strict_s7_passed`, strictS7 reported `PASS` only because the forged file says so | null |
| wrong `head=` in `identity.txt`; missing head; wrong lifecycle head | null, `A1_evidence` | null |
| extra failure reason (plain, memory drift text, extra missingEvidence), rehash | null, `A7_other_requirements` | null |
| `failureReasons` not a list; `sseCoveragePassed` false | null, `A7_other_requirements` | null |
| tolerated-prefix spoof "mandatory staging host isolation not satisfied (cross tenant leak)" | label GRANTED | null (checksum) |
| `missing-mutation-evidence.json` or `missing-integrity-checks.json` non-empty | null, `A2_integrity` | null |
| unlinked missing row simulated by `unexplainedMissing` 3 in the reconciliation, s7 rehashed | label GRANTED | null (checksum) |
| drop one link from the reconciliation, rehash | null, `A7_ledger_summary` | null |
| link `recoveryVerified` false, rehash | label GRANTED | null (checksum) |
| `integrityViolations` 1, `crossTenantLeaks` 1, `httpCrossTenantLeaks` 1, rehash | label GRANTED | null (checksum) |
| comparison file edited (`failedPredicate` or `stateRecoveryAcceptance` removed) | null, `A4_verified_state` / `missing_acceptance` | null |
| `runner.exit` 1; `verification.exit` changed | null, `A7_other_requirements` | null |
| lifecycle file replaced by a symlink | null, malformed | null |
| PG18 with s9 forged to 0 (status file only) | label GRANTED | null (checksum); with the EXPORT manifest also rehashed, GRANTED |

Reading of these results: every semantic predicate the finalizer evaluates itself is fail-closed. The cases that reach the label without a checksum check are exactly the ones that edit inputs the finalizer does not re-derive (the A1-A6 verdict is read from the unmanifested `archive-chain-comparison.json`, counters in the reconciliation are not re-evaluated, the ledger tail and event count are not cross-checked) after also rewriting the producer's own manifest. They are all stopped by `--verify-checksums`, and in a real export by the EXPORT manifest and the GitHub artifact digest, which I verified. See F-02.

Comparator probes (`adjudicate_state_recovery_acceptance` on the real PG17 reconciliation with the real handoffs rebuilt from the exported chain files and comparison items): unlinked missing row (`unexplainedMissing` +1), a dropped signed link, a dropped or duplicated independent handoff, an unverified-handoff counter, crash candidates 1, link kind `ambiguous`, link not verified, unresolved generation, verified generations short, a planned-close link with no planned handoff, mode not dev, candidate not frozen, binary not verified, no integrity pass, HTTP or SSE cross-tenant leak, and verification attempts different from diagnostic verifications all give a non-null failed predicate (`A3_accounting`, `A4_verified_state`, `A5_handoff`, `A1_evidence`, `A2_integrity`, `A6_current_state`) and no label.

Planned-close link with the default residual setting (probe `planned.py`, real PG18 s9 reconciliation with the campaign id adapted so A1 holds, matching planned handoff supplied): `PLANNED_CLOSE_JOURNAL_RESIDUAL_ACCEPTED` is `False`; result `failedPredicate A5_planned_close_unresolved`, label null, `coveredLinks planned_close_gap 1`, `qualificationPass` false, `strictS7` `FAIL`. Setting the constant to True in memory only (scratch) moves the same case to `A7_pending_scenario_status`, which shows the constant is the single gate. The constant is referenced nowhere else in the repository except the tests; there is no environment or flag override.

Finalizer side effects: it only reads files; the hosted script writes its stdout to `state-recovery-acceptance.json` with `|| true` and no exit change, and the label does not feed any workflow condition. In the PG17 export, `final-reconciliation.json` and `sse-recovery.jsonl` still match the verifier's own campaign manifest, so the finalizer altered no counter.

## PG17 label: independent re-derivation

From raw files, without the project's finalizer (`tools/indep.py`) and then with the project's own predicate functions (`tools/rederive.py`):

- Scenario matrix is exactly bootstrap, s1-s6, s8, s10, n1, s7, s9, s11, upgrade, each once; every status is 0 except `s7 1`. So strict S7 is FAIL (`verdict FAIL`, `verifierVersion w11-05-verifier-v2.2.0`).
- S7 failure reasons are only the four tolerated ones (duration, development status, host isolation with its `(` detail, replay coverage not established). Missing evidence is only duration, heartbeat, backups and the three drills. `sseCoverageChecked` and `sseCoveragePassed` true; `runner.exit` 0; `verification.exit` `reconcile=1 audit=1`.
- Counters: `integrityViolations`, `integrityChecksFailed`, `crossTenantLeaks`, `httpCrossTenantLeaks`, `sseCrossTenantLeaks`, `ledgerPersistErrors`, `disqualifyingInterruptions` all 0; `integrityChecksPassed` 15; both missing-evidence files are `[]`.
- `unexplainedMissing` 2 equals two `unavailable_observation` links (subscriber-0 generation 1 and 3), both `recoveryVerified` true, no planned-close link, `replayCoverageEstablished` false, `generationCount` 8 equals `verifiedGenerations` 8, no unresolved generation.
- Ledger: 278 events, one campaign id and one head revision; 2 `history_invalidated` events equal the two links field for field; `recovery_verified` is 8 `verified` plus 1 `unresolved` (subscriber-3 generation 1, a retry that the next event verifies); `replay_reconciled` is 28 complete and 2 ambiguous (the two links); the Ed25519 chain verifies with the exported trust file.
- Handoffs: re-running the candidate's `state_history_handoff` over the five exported chain files with the exported comparison items yields 2 handoffs, 0 unverified, `adjudicate_state_only` matched 2, and A1-A6 produces `A7_pending_scenario_status`, as recorded.
- So the label (`label DEV_STATE_RECOVERY_ACCEPTED`, `strictS7 FAIL`, 2 `unavailable_observation` links, 0 planned-close) is reproduced. It does not change strict S7 (the scenario exit stays 1 and the job fails), any counter, replay coverage (`false`) or `qualificationPass` (`false`, 76 of 76 occurrences). PG18 reproduces as label null for a different reason (s9 exit 1).
- Not re-derivable here: the archive-level accounting behind the comparison items (see F-03).

## Guard-removal evidence

The harness removes one guard per entry by exact string replacement (each anchor must occur once), runs the named test, requires it to fail, restores the file byte for byte (checked by hash) and requires the test to pass again. I read the script first, then ran it unmodified on a scratch `git archive` of the candidate. All 74 entries VERIFIED and the output file is byte-identical to the archived one. The class-recording variant shows genuine assertion failures. The mutation that removes the planned-close gate (S60) is among them. I judge the guard-removal evidence genuine. The R03 harness likewise reports 36 of 36. One bookkeeping defect: see F-09.

## Owner decision 02: the journal residual

Facts used: `PLANNED_CLOSE_JOURNAL_RESIDUAL_ACCEPTED = False` in the candidate; the residual is that an authorized journal row which the server never queued to the client, in the planned-close interval, is detected only through the harness's own SQL read of `_realtime_events` (producer-attested, unsigned); the archive proves what was queued and cannot show an unqueued frame (code in `planned_close_handoff` and `archive_admissions`; `JOURNAL-RESIDUAL-RECORD.md`). A server-only skip with an honest journal read is detected (existing tests `test_unclaimed_journal_row_after_cursor`, `test_claimed_gap_never_queued_by_archive`, both passing).

### Condition 1: no committed data loss or corruption

ESTABLISHED. The residual sits in an offline diagnostic comparator that only reads exported files; it writes no application data. Committed data is verified separately by the integrity reconciliation, which reports `integrityChecksPassed` 15, `integrityChecksFailed` 0, `integrityViolations` 0 and empty missing-row files in every S7 export of this run on both majors; the label requires those (A2, A6, finalizer A2).

### Condition 2: no tenant isolation or authorization violation

ESTABLISHED. The residual concerns completeness of what was queued, not who received it. Cross-tenant counters (`crossTenantLeaks`, `httpCrossTenantLeaks`, `sseCrossTenantLeaks`) are 0 in all S7, S9 and S11 reconciliations I read, and A2 makes any nonzero value withhold the label (probes above). The comparator treats an authorization fact that is unknown or denied conservatively (unknown row after the cursor gives no handoff). The authorization facts themselves are producer-attested, which can only hide a missing authorized row, never cause a delivery to the wrong tenant.

### Condition 3: no unreconciled current-state divergence

ESTABLISHED, with scope stated. Current state is verified by a separate signed mechanism: each covered generation needs a signed `recovery_verified` outcome `verified` and every `verification_result` `ok` (finalizer A6), and a final integrity reconciliation must pass. The residual does not touch it. The only planned-close exemplar in this candidate's hosted evidence is PG18 s9 (one `planned_close_gap` link, `invalidatedCloseGapsStateVerified` 1, 17 of 17 generations verified, integrity 0 failed); that run is otherwise a gate failure, so it is a single corroborating sample, not a campaign.

### Condition 4: no silent loss of required events under the existing delivery contract

NOT ESTABLISHED. Reasons: (a) the residual is by definition the class "authorized row never queued by the server, and the harness read omits it too"; by construction no evidence in the approved contract can demonstrate that this does not happen, and I confirmed the construction in code (the claimed-gap set is derived from the dump, and archive admissions list queued frames only). (b) The product's resync control after a planned close (the successor receives `PB_RESYNC_REQUIRED`, the contract in `docs/REALTIME.md`) makes loss non-silent for state, but it does not prove that interior authorized rows were delivered before the cursor. (c) An unexplained observation of the same symptom class remains open: R05-C and the single missing event in CI run 48651243686 attempt 1 (see replication disposition), with no causal exclusion. Under decision 02 the residual therefore stays an explicit blocker for acceptance, which is exactly what the candidate's default does. This does not condemn the candidate, which never accepts the residual.

### Condition 5: no weakening of strict S7, replay accounting or formal qualification

ESTABLISHED. Strict S7 is the scenario exit and the verifier verdict; both stay FAIL and the finalizer refuses any label next to an S7 pass (`strict_s7_passed`). Counters and `unexplainedMissing` are not touched (the unit control asserts the reconciliation is unchanged; the hosted manifest shows the verifier's files unmodified). `replayCoverageEstablished` stays false. The candidate's diff keeps every formal threshold (memory drift 5.0 percent, goroutine growth 25.0 percent, telemetry 95 percent and 300 s, duration, isolation, heartbeat, backup, drills) and adds mandatory-evidence checks. With the residual default, planned-close links cannot add to even the diagnostic label.

### Condition 6: explicitly disclosed and independently verifiable

ESTABLISHED. It is disclosed in `JOURNAL-RESIDUAL-RECORD.md`, in the closure contract (bold paragraph) and in the code comment above the constant. I verified independently: the constant's value and its single use; the real-data probe that planned-close links stay unresolved by default; the guard-removal entry S60 that fails when the gate is removed; and the shape of the residual from the code. I could not run an end-to-end residual reproduction against a live database, and I did not need to.

## Other dispositions as they stand

### Strict S7

FAIL on both majors in this run (`s7 1`, verdicts FAIL, PG17 `unexplainedMissing` 2, PG18 3, `replayCoverageEstablished` false). Historical failed campaigns (b24b33e2 PG17 run 48572868886 strict S7 FAIL, c8a16644, c59a0099) are preserved and none is retroactively qualified; the closure contract says run 48572868886 cannot receive the label retroactively.

### DEV state recovery

PG17 `DEV_STATE_RECOVERY_ACCEPTED` (2 links, one sample); PG18 label null (`A7_other_requirements`, s9 failed). It is a diagnostic label only; `qualificationPass` false. It is single-sample and not shown on both majors (F-07).

### R05-A, R05-B, R05-C

As stated in the freeze report section 5 and the remediation report: R05-A remediation verified, historical cause unproven (no raw ledger); R05-B 13 unresolved operations, insufficient evidence, no acceptance by the owner recorded; R05-C remediation verified, historical cause unproven, S10 symptom class still open. Nothing in this run closes any of them and no gate was waived. I report them open and unaccepted.

### Memory budget

Unresolved for formal qualification. This run: PG17 s7 heap drift -0.26 percent, PG18 s7 4.74 percent; PG17 s9 46.68 percent with goroutine growth 30.27 percent (both over threshold), PG18 s9 8.47 percent, PG17 s11 -14.89 percent, PG18 s11 -2.44 percent. Thresholds are unchanged. No budget was relaxed. See F-06.

### Replication failover campaign (owner decision 04)

Re-read: `summary.txt` has 100 `rc=0` lines (25 each for PG17/18 on main and on the candidate), `logs/` has 100 logs, each with an `ok` line and no skip, `trees.txt` names the two exact commits, and `replication/SHA256SUMS.txt` verifies. Disposition as stated: 0 reproductions, original failure inconclusive and intermittent, no defect evidence, R05-C stays open. This is local macOS evidence, not the hosted runner. Hosted `test (17)` and `test (18)` on the candidate succeeded (ci run 48657787639).

## Changed-file sweep (260 files)

Method: file-class inventory; reading the full diff of every integrity-relevant file (CI workflow, `ci-test.sh`, soak launch script and compose, verifier, finalizer and comparator, lab scripts, contracts reference, auth mail handlers, IAM, RBAC, service accounts, field resolver, batch, migration `commit_fence`); and a pattern search over the whole diff (+50,181/-1,534 lines) for skips, `|| true`, `continue-on-error`, bypass, insecure-TLS and allow-unisolated tokens, plus a search of removed lines in verifier, state, soak main and journeys for gate or threshold changes.

Result: no gate, threshold or qualification relaxation found. `scripts/agent_certification_gate.py`, the certification policy, `.github/workflows/agent-certification.yml` and `certification/` are untouched. The CI workflow gains stricter steps (recovered-panic check, explicit pass assertions per test through `jq`, race regressions, crash and standby campaigns). The soak launch script now requires the trust file and key. Verifier thresholds 5.0, 25.0, 95.0 and 300 s are identical to the base. `|| true` appears only in the tolerated finalizer call, a `git worktree remove` cleanup and log scraping. Test skips are opt-in diagnostics or missing database (CI asserts those tests pass). `--allow-unisolated` is used only in the DEV lab freeze and in a unit test. Limits: I did not read line by line the roughly 40 production files under `apis/realtime*.go`, `core/base.go`, `internal/syncjournal`, `tools/*` and the 100+ test files; those are covered by hosted CI (success) and I did not assess them beyond the patterns above.

## Findings

| Id | Severity | Mandatory | Status | Summary |
|---|---|---|---|---|
| A11-S-1 | medium | no | open | Decision 02 condition 4 is not established; the residual stays an explicit blocker for acceptance. The candidate keeps it unresolved by default (`A5_planned_close_unresolved`), so this does not block the candidate. Reproduce: `tools/planned.py`, residual section above. |
| A11-S-2 | low | no | open | The finalizer applies no checksum check at label time (the hosted script runs it before the manifest exists), takes the A1-A6 verdict from the unmanifested `archive-chain-comparison.json`, does not re-evaluate reconciliation counters, and does not cross-check the ledger event count (278) against the reconciliation. Probes `ledger_truncated_rehash_s7`, `rec_integrityViolations1_rehash_s7`, `rec_unexplainedMissing_plus1_rehash_s7`, `failureReasons_prefix_spoof_rehash_s7`, `pg18_forge_s9_zero` in `probe-results.txt` grant the label unless `--verify-checksums` is used. Mitigated: needs write access to the artifact plus a rewritten producer manifest; `--verify-checksums` rejects all; EXPORT manifest and GitHub digests verified. Suggest: bind event count and verify the EXPORT manifest in the offline procedure. |
| A11-S-3 | low | no | open | Per-scenario `SHA256SUMS.txt` lists 11 files but the bounded export carries only 2; raw archive logs (`fl-*-g*.jsonl`) are deleted by the lab, so the archive-derived comparison items behind the two PG17 handoffs are not re-derivable from the retained evidence. I re-ran the predicates over the exported items and chains, and verified the signed ledger, but not the archive accounting itself. |
| A11-S-4 | low | no | open | Tolerated failure reasons ending in `(` or a space match by prefix, so any suffix is accepted (probe `failureReasons_prefix_spoof`). By design (guard F08) and covered by the other checks, but weaker than an exact allowlist. |
| A11-S-5 | info | no | open | PG18 s9 exited 1: `replayCoverageEstablished` false and `unexplainedMissing` 1 (a state-verified planned-close gap) fail the s9 evidence gate, plus 8.47 percent heap drift. PG18 label is null. s9 passed on PG17 here and on both majors on b24b33e2, so this looks like run variance; I cannot establish regression or flake. Hosted runs were single-shot, no reruns. |
| A11-S-6 | info | no | open | PG17 s9 breaches both memory (46.68 percent) and goroutine growth (30.27 percent over the 25.0 percent threshold) yet exits 0, because the s9 scenario gate does not evaluate drift and the label inspects S7 reasons only. The freeze report section 6 lists heap drift but not this goroutine breach. The contract sentence "any other reason, such as a memory-budget breach, blocks the label" is true only for S7. Memory budget stays unresolved. |
| A11-S-7 | info | no | open | The label is a single sample (PG17 granted, PG18 withheld). Reproducibility across majors is not shown. |
| A11-S-8 | info | no | open | Three `test_audit10_vps_runner` tests fail on macOS for lack of GNU `timeout`, `lscpu` and `free`; all 346 pass with PATH shims and on ubuntu CI. 11 PostgreSQL-backed Go tests skip locally. |
| A11-S-9 | low | no | open | Evidence bookkeeping: `remediation-evidence/freeze/acceptance/SHA256SUMS.txt` fails for `r03-guard-removal-rerun.txt` (listed c887f4cd...506, actual fbc3f7d8...75e; file written one minute after the manifest). The content is a valid 36 of 36 result and my own rerun agrees; the other manifest entries verify. Not part of the candidate tree. |
| A11-S-10 | info | no | open | Production code in `apis/record_auth_with_oauth2.go` carries a test-only avatar fixture map that replaces the SSRF-safe HTTP client when a URL is registered; it is populated only from `apis/export_test.go` (no runtime setter). Also `@request.auth.tenant_id` joins the plain auth fields (`core/record_field_resolver_runner.go`). Neither is a defect I could demonstrate. |

No critical or high finding. No mandatory finding is open.

## Limitations

- I verified neither that the hosted binaries (`ruxbase` d6a1bfea...48fd05 and the tooling binaries) were built from the candidate source, nor the GitHub-hosted runner. `deployedBinaryVerified` is producer-attested.
- The signing trust file is shipped inside the same export, so the Ed25519 verification shows internal consistency of the ledger, not an external trust anchor. The anchor is the GitHub artifact digest, which I verified for both zips.
- The archive-level accounting for A5 (archive logs) is not re-derivable (F-03). I re-ran the predicates over exported chain files and comparison items.
- The probes on the finalizer and comparator are mine; I did not exhaust all inputs. The decision 02 residual was assessed from code and fixtures; I did not run a live-database reproduction.
- The 260-file sweep is partial for product code (see sweep section); I relied on hosted CI for those files.
- 11 PostgreSQL integration tests did not run locally; the replication failover campaign is the implementer's local macOS evidence, which I checked structurally (counts, logs, manifest) but did not rerun.
- The hosted evidence is DIAGNOSTIC_ONLY on a shared runner with an isolation warning and a 150 s duration; nothing here speaks to the formal 168-hour qualification, which is not attempted.
- Independence is role-based: the same model family as the implementers cannot be excluded.
- Live GitHub state was read at about 11:0x UTC on 2026-12-11 and may change. This record certifies only the exact commit and tree above; any later change invalidates it.

## Verdict

PASS

The candidate keeps the label, strict S7 and qualification apart and rejects unverified acceptance in every case I probed. This PASS is not merge, VPS or production authorization, and it does not accept the journal residual.
