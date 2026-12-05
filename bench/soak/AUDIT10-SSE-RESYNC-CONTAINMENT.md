# AUDIT10-RSYNC-P1-01 — Stage 18 containment (incomplete)

**Status:** PARTIALLY_REMEDIATED_REQUIRES_FURTHER_WORK. Not A11 certification.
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

This is an incomplete engineering delta, not A11 certification or qualification.
No push or A11 request is authorized; Stage E remains HOLD, W11-05 remains
BLOCKED, and production remains NO-GO.
