# AUDIT10-RSYNC-P1-01 — Stage 18 containment

**Status:** Engineering delta complete pending exact-head hosted verification (see
"Gate 01 closure"). Formal SSE recovery/replay completion is NOT established and
cannot be by this client-side harness. Not A11 certification.
**Frozen parent:** 084458f29bbcdab9262aa6ac5c7c03d198214ca2 / 54856982e7f9194aececb66e8f510262bfdffba0.

## Root cause and containment

At the frozen revision, journeys.go:1616–1618 and 1665–1667 credit
baseline recovery on subscription acknowledgment or application delivery.
Lines 1669–1674 credit replay from timestamp/POST order; verifier.go:1409–1413
trusts those aggregates. The server's replay path (apis/realtime.go:1361 onward)
uses realtimeBuildRecordMessage and client.Send; the inspected record message
does not establish origin. This is a qualification measurement defect, not
proof of server-side loss.

The containment removes all completion and replay increments. A per-subscriber
unresolved generation survives reconnects, increments on each resync control,
and never installs a new cursor after resync. A valid frame is unknown-origin
delivery; it cannot complete recovery. Aggregate requests remain outstanding.
No baseline or replay evidence is synthesized; any recovery request, positive
legacy completion/replay count, or required replay fails closed. Ordinary short
delivery diagnostics without recovery are still evaluated by existing thresholds.
Checkpoint and reconciliation report carry the explicit CONTAINMENT_V1 mode, not a formal evidence schema. Checkpoint, workload samples, metrics and reconciliation report expose the new
unknown/during-recovery/outstanding counters. These are diagnostic observations,
not a proof of consistency or generation identity. No protocol change.

## Remaining work (not accepted)

Fixture SeedIDsByTen and mutation intent/ack ledger with CanonicalRecordChecksum
are useful inputs, not a synchronized full authorized baseline oracle. A complete
authenticated paginated fetch must be reconciled against independent expected
state and a proven consistency boundary; sustained concurrent churn, token
rotation, membership changes, outstanding recovery across process restarts,
stale attempt fencing, failure durations and persisted generation identities
remain unimplemented. No completion transition exists in containment. The
bounded HTTP tests use httptest, not an authenticated two-tenant Ruxbase runtime.
A dedicated exact-head hosted workflow runs formatting, targeted race tests and state tests and preserves JSON logs; results must be checked, not inferred. Actual PG17/18, full CI, raw artifact reconciliation and real recovery
diagnostics must be verified before any re-review. Historical positive counters
cannot establish replay/recovery; no old counters are reinterpreted.

All formal B01–B13 criteria remain outside this containment; refer to the frozen
Stage 15 register for criterion-specific limitations. Restricted Scope A,
AUDIT10-SCOPE-A-BUDGET-V1 and AUDIT10-SCOPE-A-LIFECYCLE-V1 remain unchanged.
Production NO-GO; Stage E HOLD; W11-05 BLOCKED; M07-A retry, dedicated VPS
preflight and extended qualification NOT AUTHORIZED. No merge or independent
approval is requested for this incomplete delta.

## Stage 18 continuation — bounded fixture baseline component

Previous candidate e71bd817 had 16/19 checks pass. Lint and the dedicated
containment check failed on the same gofmt defect in m07a_verifier_test.go;
the latter did not execute the targeted tests. PostgreSQL 18 failed at
core/settings_query_test.go:206 (TestReloadSettingsWithEncryption); PG17
and frozen parent PG18 passed. Cause of the PG18 failure is not established;
do not suppress it or edit frozen application code.

New internal/recovery.FixtureOracle implements an isolated, independently
planned fixture inventory, exact principal/tenant/credential binding,
authenticated unfiltered ID-ordered HTTP pagination, bounded response size,
record count and state reconciliation, and a cancellable fixture mutation
boundary. Ambiguous mutations invalidate the oracle; changed credentials
are rejected. All controlled mutable soak_items fields are compared;
server-generated timestamps/metadata and attachment payload bytes are
outside the projection. A gate is valid ONLY when all fixture mutations
and authorization changes are controlled; it is not a database snapshot
or evidence that external writers are excluded. It does not prove a
continuous event boundary.

The component is intentionally not yet wired into SSEPool or the campaign
verifier: it cannot increment ResyncCompleted or formal replay coverage.
The next increment must bind the component to an explicit recovery
generation and actual two-tenant disposable runtime with real auth and
independently known fixture mutations, including revocation and delayed
frames. This component uses mocked HTTP records; not actual Ruxbase auth.
A local isolated Go 1.23.2 standard-library test run using
GO111MODULE=off go test -race -count=1 -v passed both test functions and
all 13 pagination subtests. The exact local source blob hashes are
0b35966e99993ef60a1a86537f1981373b2f3aa1 and
e68525a4719af4d80dba4f40c3b7f6c16ca5f06b. Hosted Go 1.27 CI remains
required. No release or qualification gate is opened.

## Stage 18 continuation — subscriber generation fencing

Candidate d8fcc1af completed all 19 reported checks successfully, including
PG17/18 and the containment race workflow. The prior PG18 settings test failure
did not recur; its original cause is unproven.

The ordinary subscriber now uses recovery.Machine for session identity,
subscription acknowledgment, resync requests, unknown-frame observation,
credential-scope changes and disconnects. Recovery remains outstanding;
no verified diagnostic baseline is promoted to formal completion. A new
session cannot accept an old session's actions. Changed credentials clear the
previous cursor and duplicate-ID cache. An observed application frame during
an in-flight diagnostic attempt invalidates its boundary, rather than buffering
and claiming losslessness. The optional diagnostic Verify method commits its
result only while the independent fixture oracle's mutation gate is held and
the exact session, generation, attempt, scope and cancellation fence hold.
One diagnostic verification per generation is allowed. The state is bounded,
subscriber-local and not persisted across process restarts. No external writer
or unobserved membership change is fenced by this client-side mechanism.

The ordinary campaign does not invoke Machine.Verify. No completion count,
formal replay count, threshold or release gate changes. The next increment
must verify hosted tests for the controlled two-tenant real Ruxbase runtime
diagnostic, persisted generation evidence and independent reconciliation before
any further acceptance.

## Stage 18 continuation — opt-in signed SSEPool evidence (not accepted)

The current local delta adds an explicitly default-off `--sse-recovery-evidence`
path for `pilot` and `run`. It requires the campaign's frozen candidate,
an unmodified tooling checkout/build identity, a base64 Ed25519 private key
provided through an environment variable, and a new external trust-file path.
The public trust file contains identity plus the public key only; it must be
outside both the campaign evidence directory and tooling checkout. The private
key is removed from the process environment after loading and is never stored
in campaign evidence. Key rotation within a campaign is unsupported.

The SSEPool event ledger is bounded, signed and checkpoint-anchored. Its hard
limits are 16 KiB per record, 256 MiB and 250,000 events, sized for the
documented 168-hour, 12-subscriber run at a 5-8m planned reconnect TTL.
Exceeding either aggregate limit fails only the opt-in diagnostic. A separate
`reconcile` or read-only `audit` invocation may receive the external trust file
and reports validity, verification attempts, unresolved generations and
finalization independently. Recorder failures and incomplete finalization make
only this diagnostic incomplete; ordinary traffic and campaign verdicts do
not change. Even a valid controlled baseline remains diagnostic: formal
recovery/replay counters, thresholds, historical evidence and release gates
remain untouched. The default-off path creates no SSE recovery ledger.

Two boundaries are explicit. First, if the recorder fails before its first
append, no ledger exists, so `reconcile` and `audit` omit the SSE subreport;
the campaign's `sse-recovery-diagnostic-status.json` is the authoritative
record of that failure. Second, absent, incomplete or invalid evidence never
changes the campaign verdict by design; evidence supports acceptance review
only when the external trust file is supplied and the diagnostic subreport is
valid, and it is not itself a verdict input.

The authenticated PostgreSQL runtime regression now drives two tenant-scoped
SSEPool subscribers through genuine expired-cursor resync, controlled paginated
`Machine.Verify`, persisted-ledger reconciliation after reopening the store,
cross-tenant isolation, and an injected incomplete-finalization failure under
ordinary and strict RLS. CI runs that exact test on PostgreSQL 17 and 18 and
retains the signed JSONL, checkpoint and public trust input when available.
Local PostgreSQL 18 ordinary/strict RLS passed; PostgreSQL 17 and full CI on
this exact uncommitted candidate remain NOT RUN. Race checks and exact-head
hosted results remain required before engineering acceptance.

Superseded by "Gate 01 closure" below for status and capacity claims.

## Gate 01 closure — evidence contract, capacity and hosted failures

Candidate parent: 96c5d81c56e440bc4e35439a3bb5d0c8ef42c398 / tree
14c349aacd802fb6ad59dbe61c5ed54e0f6d9a5f. Frozen parent (#81) unchanged.

### Hosted failures on the parent, with evidence

All other jobs passed on 96c5d81c, including `test (17)`, `test (18)`,
`release-snapshot` and the containment workflow.

* `dev (macos-latest)` — `TestDevPostgres` failed with
  `failed to download the Postgres binaries from https://repo.maven.apache.org/...: status 429`.
  Maven Central rate-limited the shared runner on both endpoints.
* `quickstart` — `check-quickstart.py:50` reported `Development binary exited: 1`.
  The script discarded the child's output, so the hosted log held no cause. Locally the
  same command starts and passes liveness; with an unreachable repository the binary
  exits 1 with `failed to download the Postgres binaries`, the same class as the macOS
  failure. The hosted cause of the quickstart exit is therefore NOT proven from the
  parent run; it is consistent with, not demonstrated to be, the same rate limit.
  Five earlier quickstart runs on this branch passed.

Remediation (no test weakened, no digest change, no frozen code modified):
`ensureDevPostgresBinaries` now repeats the whole endpoint list up to 4 rounds with a
linear 5s backoff, only while every endpoint reported 429/5xx. A permanent status or a
transport error is not retried. The pinned SHA-256 is still verified before any byte is
extracted. The quickstart script now writes the child's output to a temporary file and,
on premature exit, prints only filtered non-secret error lines (setup tokens, SQL,
secrets and DSNs are excluded). The next hosted quickstart failure, if any, will name its cause.

### Diagnostic versus mandatory evidence

Signed SSE recovery evidence is verdict-neutral by default and the reports now say so
(`sseRecoveryEvidenceRole: DIAGNOSTIC_VERDICT_NEUTRAL`). A new opt-in
`--require-sse-recovery-evidence` on `reconcile`, `audit` and `freeze` makes it a mandatory
formal-acceptance input (`MANDATORY_FORMAL_ACCEPTANCE`):

* absent, unvalidated, tampered, unsigned-by-trusted-key, incomplete or unfinalized
  evidence adds missing evidence, so the verdict cannot be PASS / `W11-05_VERIFIED`;
* any unresolved generation, even one with a diagnostically verified baseline, adds a
  failure: no formal recovery completion is established, and none is invented;
* the flag without `--sse-recovery-trust-file` is an error before any verdict exists;
* `freeze --pilot-dir` applies the same inputs to the prerequisite pilot;
* the audit reports `dimensions.sse_recovery_evidence` (VERIFIED / NOT_VERIFIED / FAILED)
  only in mandatory mode.

Valid mandatory evidence is therefore possible only for a campaign with no unresolved
recovery generation. The legacy fail-closed checks on resynchronization counters are
unchanged, and no threshold or campaign parameter was changed. The mandatory flag is not
enabled by any existing workflow; the owner decides when an authorized campaign uses it.

### Ledger capacity against the approved 168-hour workload

`TestSSERecoveryEvidenceCapacityCoversApprovedWorkload` derives the demand from the actual
schedule (12 subscribers, 5m base TTL, stagger `idx%4 * TTL/5`): 19,188 connection cycles in
168h. With the worst realistic cycle (every connection resynchronized, verified, timed out,
unresolved, disconnected: 9 events) plus 2 closing events per subscriber, demand is 172,716
events (cap 250,000, 69%) and 197.9 MB at the measured worst signed record of 1,146 bytes
(cap 256 MiB, 74%). The test requires at least 15% headroom on both and fails if the
schedule or record size changes. After that workload, at least 10,000 further resync
generations (4 events each) still fit.

Exhaustion behaviour is tested, not assumed. At either bound the append is rejected without
moving the checkpoint anchor or poisoning the store; the existing prefix stays a valid
signed chain with no finalization, so reconciliation reports it incomplete and mandatory
acceptance treats it as missing evidence. A flood of 200 repeated resync controls against a
25-event recorder stops recording at the bound, leaves ordinary SSE counters unchanged and
marks only the diagnostic failed/unfinalized (failure class `persistence`). Incomplete
finalization is covered by the exhausted-prefix and injected finalization-failure tests.

Limits not claimed: the capacity result is a calculation from the schedule and measured
record sizes, not a 168-hour run. A restart creates new process instances and connections
that add to the same ledger; the 15% headroom is the only allowance for that.

### Verification performed locally (not a substitute for exact-head hosted CI)

* PostgreSQL 17.12 and 18.7 (pgvector 0.8.7), non-superuser `ruxbase_app`, `-race`:
  `TestPostgreSQL_RealtimeRecoveryDiagnostic` passes in ordinary and strict RLS, including
  expired-cursor resync, paginated diagnostic verification, cross-tenant isolation, ledger
  reopen/reconcile and injected incomplete finalization.
* The four retained signed ledgers (PG17/18 x ordinary/strict) were re-verified by a
  separate program using only the public trust file and checkpoint: each valid and
  finalized, 30 events, 2 generations, 2 diagnostic verifications, no formal completion or
  replay claimed; a one-byte-flipped copy of each was rejected.
* Full `./bench/...` and root dev-binary tests with `-race` on both PostgreSQL versions
  (pg_dump/pg_restore from PostgreSQL 18 client tools); `actionlint` v1.7.12 clean;
  golangci-lint v2.14.0 built with Go 1.27: 0 issues.

### Status (unchanged)

No formal baseline/replay completion, B01-B13 acceptance, threshold or protocol change is
made. Restricted Scope A, AUDIT10-SCOPE-A-BUDGET-V1 and AUDIT10-SCOPE-A-LIFECYCLE-V1 are
unchanged. Stage E HOLD; W11-05 BLOCKED; production NO-GO. M07-A retry, dedicated VPS
preflight and extended qualification remain NOT AUTHORIZED. No merge is requested.
