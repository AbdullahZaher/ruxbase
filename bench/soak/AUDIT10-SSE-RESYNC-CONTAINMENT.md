# AUDIT10-RSYNC-P1-01 — SSE recovery and cursor consistency

**Current blocker register (PR #82):** Gate 01 OPEN · Gate 02 NOT READY · Stage E HOLD · W11-05 BLOCKED · production NO-GO. No merge or VPS qualification is authorized.

| Required engineering package | Disposition |
| --- | --- |
| Delivery integrity / durable resume frontier | **Implemented, not yet independently accepted.** Journal rows have a commit-safe total order, one ordered release loop per node delivers them, and a reconnect is fenced so a cursor cannot advance past an unresolved applicable row (section "Resume frontier"). Both deterministic regressions, a commit-inversion regression, a two-node interrupted-recovery regression and serial PG18 churn are recorded below. |
| Live formal evidence | Independent reconciliation checks exact journal identities and complete data frames in the new journal order. The actual SSEPool still does **not** call the observer or the independent inventory and does not emit `replay_reconciled`/`recovery_verified`; V2 production and restart verification remain open. |
| Deployment | A disposable application container and a native runner exercised reduced-duration signed V1 lifecycle evidence against PG17 at the previous head, with external public trust and an owner-only key file. It is not an end-to-end V2 deployment, not a run of the formal staging Compose runner, and has not been repeated on the frontier candidate. |
| Multi-node recovery | Real nodes agree on journal cursors. New regressions: authenticated tenant-scoped HTTP handoff to another node, and concurrent writers on two cluster nodes with journal inserts that finish out of order while one client is interrupted twice and moves between the nodes, each row delivered exactly once in journal order. Crash/partition, restart and campaign-scale interruption are not covered. |
| Full-record recovery | Existing independent fixture boundary checks pass in the new journal order (PG17/18). Production campaign baseline/window/final-state recovery is not integrated. |

Independent A11 acceptance is not requested until an exact candidate meets the engineering gates.

On `1cd024fc868732d76b425c01eb2ce2ada0513218`, the serial PG18 race-enabled
80-run diagnostic finished: 61 complete and 19 gap verdicts, of which 15 had
16 unexplained missing rows in total. The test's PASS validates verdict accuracy,
not lossless delivery. Unlike the previous parallel attempt, all 80 reached a
verdict. Two deterministic SSE regressions exercised both orderings: an earlier
committed row stalled at record enrichment, and an earlier journal tuple stalled
before commit. In each case a later frame reached the client, and a reconnect
using its exact cursor skipped the earlier applicable row. Both still fail after
queue admission and receipt hardening. This does not attribute every historical
gap to one mechanism. The failing assertions and logs are preserved separately
from the passing regression suite; the continuity blocker remains open.

Queue saturation also reproduced a false admission report. Default clients now
close atomically on a full buffer, the failed reservation is released, and an
aborted replay cannot be reported as a complete window. The observer separates a
producer attempt from actual queue admission and SSE writer output. SSEPool
also waits for a terminating blank line before advancing its last observed ID.
Neither change makes a scalar journal event identity a durable continuity position.

The reported settings stack included a direct test-app assignment to
`Logs.MaxDays` during a cluster reload. Test setup now applies its in-memory log
retention override through the same mutex as reload, with a concurrent reload
regression. This addresses the confirmed test initialization race, not every
possible unsynchronized settings field access by application extensions.

The serial PG18 race workload at `78519c1cf8c50fc1a27e8379171abb906d2404b4`
completed all 80 runs: 63 complete and 17 gap verdicts, including 16 runs with
18 unexplained missing rows. Queue and parser fixes do not close continuity.
Hosted PG17 and PG18 checks initially failed on this revision because the queue
fast path called `TrySend` on wrappers that inherited it but overrode `Send`.
The follow-up confines the fast path to the concrete default client. It also
rejects evidence where the client's parsed record ID or operation disagrees with
the observed write, even if the cursor and topic match.

The same `78519c1c` app and runner binaries were built from a clean checkout and
exercised with disposable PostgreSQL 17. The non-root application container's
binary hash matched the frozen app hash. At a configured capacity of 40 requests/s,
two real SSEPool subscribers parsed 270 frames in a 20-second non-qualifying run.
The independent verifier accepted and finalized 12 signed V1 lifecycle events
using only the external public trust file. Replay coverage and formal recovery
were both false. An earlier run stopped at the disk safety floor; the completed
run used a dedicated disposable filesystem without changing that floor. No
performance threshold or V2 qualification result is implied.

## Resume frontier — durable continuity (engineering increment on `b6b8bc9e`)

**What was demonstrated.** On `b6b8bc9e` both deterministic regressions failed on
PostgreSQL 17 and 18, ordinary and strict RLS: a later frame reached the client
while an earlier applicable journal row was (A) committed but its live delivery
was stalled, or (B) not yet visible because its journal transaction was stalled
before commit, and a reconnect from the later frame's exact cursor never
delivered the earlier row. Source reading shows why neither identity nor a
scalar position can be a safe resume point: journal visibility follows commit
order, fan-out ran in the writers' threads, so neither is ordered by `created`
or by the identifier.

**Design (no public protocol change; cursors keep the `<ms>_j.<id>` format).**

1. *Commit-safe order.* `_realtime_events.commit_xid` (`xid8`, default
   `pg_current_xact_id()`, migration `1762500000`, catalog-only for existing
   rows which keep `0`) gives the total order `(commit_xid, created, id)` with
   byte-order ids. Release is allowed only below the journal horizon: the lowest
   transaction id of an in-flight backend holding a `RowExclusiveLock` on the
   journal (journal inserts are single-statement autocommit transactions, so the
   lock precedes the id), bounded by the next unassigned id, read in its own
   statement before the rows. The first version used the global snapshot
   `xmin`; under a shared busy cluster that held delivery behind unrelated
   transactions and made four existing 250 ms realtime tests fail only under
   load, so it is only the fallback now.
2. *One ordered release path per node.* A loop reads the journal past its
   released position, fans each batch out (clients in parallel, each client in
   journal order) and advances. NOTIFY and local writes only wake it; a lost
   notification delays but cannot skip a row. Local writers wait up to two
   seconds for their own row (not while the loop is held), which keeps the
   event queued before the API call returns. Without a cluster a node delivers
   only its own rows.
3. *Fenced replay-to-live transition.* A reconnecting client gets a gate before
   its subscription; after the subscription is visible the fence (greatest
   resolved row) is read; replay covers `(cursor, fence]` from the journal;
   live frames are held (bounded, ten seconds) and flushed in order with
   authorization rechecked; live frames at or before the fence are dropped for
   the rest of the connection. The observer boundary for such a connection is
   the fence, otherwise the released position.

Failure to read the fence, an expired or missing anchor, retention and
recorded gaps, replay overflow, an overflowing gate and an unloadable record
each end in an explicit `PB_RESYNC_REQUIRED` or a client reconnect from its last
parsed cursor; none is converted to a blanket resync.

**Defects found while building it (all fixed, all with regressions).** The
fence was first read before the subscription (a row released in between was in
neither the replay nor the gate; two 80-run attempts each lost rows in 3 runs, 3 and 4 rows); the global horizon above; a node that lagged behind another delivered
rows the client already had, out of order; a data race between fence write and
reader; a data race between loop shutdown and database clear; the replay
query merged two parameter sets; and a cluster-disabled node delivering other
processes' rows.

**Evidence (PostgreSQL 17.12 / 18.7; raw logs and SHA-256 manifests under
`~/.local/state/ruxbase/pr82-frontier`).**

| Check | Result |
| --- | --- |
| Deterministic A and B (`TestRealtimeResumeDoesNotSkipEarlierLiveDelivery`) | fail on `b6b8bc9e` (4/4 environments), pass on the candidate (race, PG17/18 × ordinary/strict) |
| Commit inversion (`...FromAnyFrameLosesNothing...`): 6 writers, random journal commit delays, resume from every fifth frame | passes (race); every row exactly once |
| Two nodes, 6 writers, inverted journal commits, client interrupted twice and moved between nodes (`...ConcurrentWritersAndNodeInterruptions...`) | 40/40 with `-race`; per-connection journal order and exactly-once asserted. Before the persistent fence 4 of 40 runs failed (out-of-order repeat of rows the client already had), and the next build failed 2 of 40 on a data race in the fence write; both logs are retained |
| Gate unit tests (hold/order, authorization recheck at release, bound + close, abandoned replay, fence filter) | pass |
| Serial PG18 `-race` churn, 80 runs, 3 writers ≈ 1000 ev/s attempted, 4 connections/run | `1cd024fc` 61/80 complete, 15 runs with 16 unexplained rows; `78519c1c` 63/80, 16 runs with 18 rows; first frontier build 76/80 with 3 unexplained rows (3 runs); build with the subscription-then-fence order **77 complete + 3 gap, 0 unexplained rows, 0 undelivered rows**; all 3 gaps are the verifier's "frame enqueued but never written" at a client-initiated close |
| Matrix: `./apis` (`TestRealtime*`, race), `./tests/e2e` (Realtime, race), verifier subset (race) | 12/12 pass: PG17/18 × ordinary/strict |
| `go vet -structtag=false`, `make lint`, SQL check, SDK 28/28 | see PR for the exact head |

The 80-run churn is a bounded diagnostic of one workload shape on one host. It
is not B07 evidence, not seven-day reliability and not a formal qualification.
"Enqueued but never written" is a teardown artifact of how the verifier treats
a frame the server queued when the client left; it was already present at
`78519c1c` (3/80). Whether such a frame at a *planned* reconnect should be
covered by the next connection's replay instead of being a gap is a verifier
acceptance question that is not changed here.

**Cost and limits, stated plainly.**

* Saturated write throughput on the local host with 8 unthrottled writers and 4
  subscribers fell from about 614 to about 278 writes/s (mean save
  13 ms to 29 ms) because the writer now waits for its row to be
  released and fan-out is a batch per loop turn; every written row was
  delivered to every subscriber in both builds. No approved B01–B13 threshold
  was measured against it.
* A stalled journal insert holds live delivery for every client until it ends
  (logged after 5 s). Bypassing it would reintroduce the loss window.
* `pg_locks` is scanned twice per loop turn per node; the loop turn rate is
  bounded by the write rate and a 20 ms blocked / 500 ms idle poll.
* Exactly-once is not promised; the replay/live fence and duplicate
  suppression are bounded. The replication source is unchanged.

**Still open (not claimed).** Actual SSEPool signed V2 production
(`replay_reconciled`, `recovery_verified`) and its restart verification; an
end-to-end disposable V2 deployment on this candidate with external trust and
protected key custody; campaign-scale multi-node interruption and restart;
production full-record recovery; approved-rate resource measurements;
independent A11 review and Gate 01/02 dispositions. No VPS preflight package is
issued.

Historical records follow.

**Status:** Gate 01 containment delta complete at ce4198ca. The "Formal realtime closure"
delta at the end of this document is NOT independently reviewed. Formal SSE recovery/replay
completion is NOT established for any campaign; a demonstrated application defect blocks it.
Not A11 certification.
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

## Formal realtime closure — Packages 1–4 (owner-authorized, restricted qualification scope)

Starting candidate `ce4198ca` (tree `4d470ec6`, review 6204253584 approved that revision only). This delta
is incremental on the same branch; the approval does not transfer to it. No public SSE wire change, no
change to restart eligibility, thresholds, workloads or durations. Stage E HOLD, W11-05 BLOCKED, production NO-GO.

### Package 1 — authoritative replay provenance (no wire change)

`apis/realtime_observer.go` (disabled unless `BindRealtimeQualificationObserver` is called; the export route
`GET /api/realtime/qualification/connections/{clientId}` is superuser-only and absent by default). A non-serialized
`Provenance` field on `subscriptions.Message` carries origin from the producer to the SSE writer; `WriteSSE`
is unchanged, so the stream bytes are unchanged (`TestRealtimeObserver_DisabledByDefaultAndWireInvariant`
compares the normalized stream with and without the observer). Per connection the observer records the
authenticated bind and the journal position after subscription registration, every replay window decision
and candidate disposition, queue admission and the writer's flush with its real write order (`WriteSeq`).
A flush proves a server write, never client receipt. `recovery.ReconcileChain` joins that with the stream the
client actually parsed and an independently read `_realtime_events` inventory and an independent authorizer;
anything not uniquely attributable is `ambiguous`, an unauthorized delivery is a `violation`, missing rows are a
`gap` split into server-declared (resync) and **unexplained**. Origin never comes from time, POST order or mutation timing.

### Package 2 — authorized baseline-to-stream boundary

`recovery.VerifyBoundary`: the baseline must be read after the bind response; the post-bind stream must be complete;
baseline overlaid with the client-confirmed stream (last-writer-wins on the record version) must equal an
independently read final authorized state, except records the journal shows changed after the connection closed;
authorization must still hold at the end. Equal-version conflicting states are `ambiguous` (the version has
millisecond precision). Runtime tests cover a multi-page baseline under concurrent create/update/delete, a pagination
skip caused by a pre-bind delete (detected, not credited), reordered/duplicated frames, membership revocation and
credential rotation (no delivery afterwards; credit withdrawn). This is **not** a gapless, exactly-once or atomic
revoke-to-wire guarantee, and the identifier-only visibility cohort is not represented as full-record recovery.

### Package 3 — mandatory formal evidence binding

`state.FormalRealtimeProfile()` (`W11-05-FORMAL-REALTIME-V1`) is compiled into the tool and is the only source of the
requirements. It is bound into the candidate manifest at `freeze` and into the checkpoint at start; a qualifying
campaign refuses to start without `--sse-recovery-evidence` and a trust file; `reconcile`/`audit` force SSE
coverage and the mandatory evidence path for every qualifying campaign regardless of flags, checkpoint edits or
trust inputs, require schema V2, cross-check the evidence identity against the frozen candidate and the ledger's
restarts against the checkpoint, and require all four dimensions (SSE coverage, replay evidence, recovery
evidence, signed ledger) to be evaluated. `TestFormalProfileCannotBeDowngraded` runs 14 attacks (profile removed or
replaced, relabelled development, shortened duration, coverage disabled, counters rewritten, candidate replaced,
trust removed, unrelated or V1 evidence) against a passing control. Positive replay/recovery credit exists only in
schema V2 from signed reconciled outcomes; legacy aggregate counters still earn nothing.

### Package 4 — interruption and restart continuity

Schema V2 adds `process_started`, which binds a successor to its predecessor's exact ledger tail, and a durable,
digest-protected `sse-recovery-state.json` accepted only if its anchor is an ancestor of the verified ledger. A restart
restores replay cursors (only for the same principal and tenant). A missing, corrupt, foreign, rewound or future state,
a torn ledger write, a stale checkpoint, a duplicate or zombie process, or a forged tail makes the evidence invalid.
An interrupted process is reported, its outstanding generations stay unresolved, and nothing is ever finalized on its
behalf; eligibility of the interruption remains governed by the existing 300 s rule.

### Demonstrated application finding (mandatory blocker for formal replay qualification)

Historical baseline: `0ddcb9e4e2eecd13d3a3f589f8224082e94f24f2`, tree
`e9eb961eb647a325f2b040f787fe53747337b6ed`. The reference blobs before the
owner-authorized journal publication change were `54652cc90bbe0caf78f827ab4a555f8690063ab2`
(`docs/REALTIME.md`) and `9929549bc1ca224c78b317a04b85738986de11ca`
(`apis/realtime.go`). The following observations describe that baseline.

`bindRealtimeEvents` (live fan-out) is registered before `bindRealtimeClusterEvents` (journal insert), both at hook
priority -99, so a record is broadcast before its journal row exists. A client that subscribes in that window receives
neither the live frame (it was not subscribed) nor the row in its replay query. Runtime evidence (temporary tracing,
removed): the lost row's broadcast reached the connected client with `no_matched_prefix`. The independent reconciler
reproduces it under concurrent churn (3 writers, ~1000 events/s, 4 connections per run): of the final soak
(PostgreSQL 18, `-race`, 80 runs, 320 connections, 240 replay windows, 6,700 replayed and 22,363 live frames): 44 runs
complete; 34 runs (42.5%) contained 1-2 unexplained lost rows (25 with one, 9 with two); 2 runs had only
server-declared (explained) gaps; 0 ambiguous, 0 authorization violations, 0 data races, 0 test failures. The verdict
agreed with independently computed ground truth in every run. That is about 14% of connections under ~1000 events/s.
If the loss rate scales linearly with event rate (an assumption, not a measurement), the approved ~20 events/s
implies about 0.3% per reconnect, i.e. on the order of 50 unexplained gaps over ~19,000 planned reconnects in 168 h. B07 requires zero unexplained gaps, so formal replay qualification cannot pass until the application
ordering is corrected. A local experiment that only swapped the hook priorities did not remove the gaps and is not
committed; a durable fix (journal visibility before fan-out and a cursor that follows journal order) changes realtime
delivery semantics and needs separate owner authorization. Larger gaps in the same runs are the server's own
`replay_window_exceeded` resync decisions (100-event cap) and are reported as explained.

In the follow-up, `TestRealtimeJournalPublicationDuringSubscription` held a
PostgreSQL lock that blocked the post-commit insert but allowed replay reads.
It failed at the baseline (zero frames for the committed record) and passed
when the same hook attempted journal publication before fan-out. The public
SSE frame format and the best-effort live fallback on a known journal failure
are unchanged. A subsequent PG18 churn run still reported an unexplained
missing create even though the test process passed: that test checks verdict
accuracy, not absence of gaps. Live IDs and replay positions are still
independent; journal-before-fan-out alone does not close the ordering finding.

At the next baseline, `9c096061d1101f6d4e9df3b52cd2b81b94d2035e` (tree
`47ef9456571d408d512388cf2a9e01974623a283`), the pinned blobs were
`337eedd8532aa462dc3e1644175a53fc26f52800` (`docs/REALTIME.md`) and
`3b254d80c3fd704ed4a03eb1edf1ed512d5e36b2` (`apis/realtime.go`).
`TestRealtimeCursorUsesJournalPositionAfterDelayedPublication` held one
journal insert, let an independent writer commit another record, then
released the first insert and reconnected using the first record's live ID.
On that baseline, the live timestamp was newer than the second journal row
and replay silently skipped it. Resolving the cursor by persisted identity
instead of send time passes that regression. Missing anchors require resync;
legacy cursor input and legacy replay IDs are covered by the existing wire tests.

A follow-up PG18 churn diagnostic with exact cursors and bounded duplicate
suppression reported five complete reconciliations and three runs with one
unexplained missing create each, out of eight. The diagnostic exit status is
not a readiness result. A later journal position can still reach a client
before an earlier row is visible or delivered; a scalar row ID is not a
continuity checkpoint. No approved-rate or soak result is implied.

A separate parallel attempt on `e25ba272` scheduled 80 churn runs against a
single disposable PG18. Of 51 verdicts, 33 were complete and 18 indicated gaps;
17 of those gap verdicts contained 25 unexplained rows. All four batches failed,
and 29 attempts did not reach a verdict. PostgreSQL connection EOFs and some
cleanup failures make this unsuitable for comparison with the historical rate.
The serial 8-run result above remains independently actionable.

Hosted PG17 and PG18 verifier jobs on `e25ba272` initially failed because the
recovery-boundary fixture manufactured a new ID to duplicate a frame. The
fixture now models two topics carrying the same journal identity, and separately
checks that a fabricated cursor cannot earn recovery credit. A local expanded
PG18 race run also reported a settings reload racing test-app initialization
(`core/notify_watcher.go`, `tests/app.go`); the focused boundary rerun passed,
but the race remains open. See PR #82 for exact-head hosted status.

### Defects found and fixed

* Inherited `DefaultClient.Send` sent outside the lock under which `Discard` closes the channel (data race, caught by
  `-race` under disconnect-during-broadcast). Send now holds the read lock across its non-blocking send
  (`tools/subscriptions/client.go`, marked `// ruxbase:`; regression `TestDefaultClientConcurrentSendAndDiscardIsRaceFree`
  fails on the old code).
* The observer first indexed frames by enqueue order; concurrent producers can flush in a different order. It now
  records the real write order, found by the soak (one `ambiguous` verdict).
* Reconciler and test defects found by the runtime suite itself and corrected without relaxing any assertion
  (written-but-unparsed frames counted as delivered, explained vs unexplained gaps, equal-version ties,
  millisecond cursor rows, paginated-baseline page counts, fixtures without a version field).

### Resource bounds (V2 schema; no limit raised)

Ledger caps unchanged (16 KiB/record, 250,000 events, 256 MiB). Measured signed sizes (1,062–1,362 B) over the
actual reconnect schedule (19,188 cycles in 168 h): clean reconnect 38% of both caps; every connection resynchronized
and verified 69%/70%; every connection resynchronized and left unresolved 77%/77%. Exhaustion still fails closed with a
valid unfinalized prefix. Observer: ~222 ns and 687 B allocated per frame, retained memory bounded at about 46 MiB
(64 connections x 4096 frames; the bounds are enforced and a truncated or evicted connection is `ambiguous`). The
persisted state is bounded by the subscriber count.

### Verification performed

PostgreSQL 17.12 and 18.7 (pgvector 0.8.7, non-superuser `ruxbase_app`), ordinary and strict RLS, `-race`: observer,
delivery reconciliation, boundary and end-to-end evidence tests; existing `Realtime` tests of `apis` and `tests/e2e`
in both RLS modes; official JS SDK suite 28/28 against a server built from this tree; golangci-lint v2.14.0 0 issues;
actionlint clean. The SSE wire is unchanged (normalized stream comparison); no golden file was modified.

### Remaining blockers (not implemented or not verified here)

Mandatory before formal qualification: (1) the application ordering defect above (owner authorization to change
realtime delivery semantics); (2) campaign wiring: the live SSEPool does not yet fetch observations, run the journal
and boundary reconciliation and sign `replay_reconciled`/`recovery_verified` (producers and converters exist and are
tested end to end in-process; the staging server must also bind the observer); (3) deployment wiring (key custody,
clean tooling checkout inside the soak container, external trust path) — the launcher now fails closed without it;
(4) multi-node (cluster) recovery tests were not written; (5) full-record recovery against its own authorized state
contract; (6) independent A11 review of this exact revision and the Gate 02 combined assessment.
Optional: tightening observer defaults, a monotonic record version token, richer fault injection for the ledger writer.
