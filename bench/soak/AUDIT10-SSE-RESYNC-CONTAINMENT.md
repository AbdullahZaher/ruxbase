# AUDIT10-RSYNC-P1-01 — SSE recovery and cursor consistency

**Current blocker register (PR #82):** Gate 01 OPEN · Gate 02 NOT READY · Stage E HOLD · W11-05 BLOCKED · production NO-GO. No merge or VPS qualification is authorized.

| Required engineering package | Disposition |
| --- | --- |
| Delivery integrity / durable resume frontier | **Implemented, not yet independently accepted.** Commit-safe journal order, one ordered release loop per node, fenced reconnect (section "Resume frontier"); serial PG18 `-race` churn 80/80 complete on the final candidate. |
| Package 01 — actual SSEPool signed V2 evidence | **Implemented and exercised on a real disposable deployment.** The SSEPool reconciles every subscribed connection from the server's qualification observation and an independently read journal, authorization facts and end state, records signed `replay_reconciled` / `recovery_verified`, preserves and resolves connection-close gaps, and fails closed on every uncertain input (section "Closure of Packages 01 and 02"). |
| Package 02 — full-record campaign recovery | **Implemented through the campaign runtime for the single-process, single-database case.** Baseline after bind, pagination checks, concurrent mutation ordering, retained-window loss, token rotation, membership revocation and final-state reconciliation; DB interruption and node-failure multi-node scenarios. A network partition, host crash and a mixed-version cluster were not exercised. |
| Performance protection | **Investigated; not a formal B02/B03 measurement.** The reported 613 to 278 writes/s was mostly a four-connection test pool; matched A/B at a production-sized pool is within budget, a four-connection pool sits on the B02 floor (details below). |
| Deployment | Disposable container + real runner on the exact candidate produced independently reconcilable **V2** evidence with replay coverage established, and a second run with a forced retained-window loss that produced a verified generation and honest ambiguous outcomes. Not the formal staging Compose runner and not a VPS. |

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

## Closure of Packages 01 and 02, and performance protection (owner decisions applied)

**Owner decisions.** (1) A frame queued but never written at a planned reconnect may be resolved by the next
connection's replay, only with independently verified client receipt of the exact authorized journal event
(identity, record, action, subscriber scope, recovery generation); the original gap is preserved with its disposition
and is never converted retrospectively; missing, ambiguous, unauthorized or unresolved delivery cannot pass.
(2) AUDIT10-SCOPE-A-BUDGET-V1 is unchanged: no threshold, durability, resource or correctness limit was touched.

**Connection-close gaps.** `ReconcileChain` preserves the gap and credits only the immediate successor's complete
replay of the exact independently authorized journal event (collection, record and action), confirmed by the client on
the same topic, principal, tenant and recovery generation. The report distinguishes an admitted but unwritten frame
from a server-written frame the client did not parse. Both can remain `pending_successor` at a planned close; a failed,
fresh, resync or missing successor leaves them unresolved. Live delivery, a later connection or a different
generation cannot settle the gap. The signed event carries `connectionCloseGaps` and `connectionCloseGapsResolved`;
the verifier withholds replay credit unless they are equal and rejects an event that resolves more than it records.
None of the historical gaps (3/80 at `78519c1c`, 3/80 on the first frontier build) gained credit from this change.

**Package 01 — the SSEPool produces the evidence.** `SSEPool.ConfigureSSEFormalEvidence` (always on for a formal
campaign; `--sse-formal-evidence` selects the V2 schema for a disposable diagnostic) captures every frame the client
parses and, after each subscribed connection, obtains: the server's observation (`/api/realtime/qualification/connections`,
superuser, observer enabled only on isolated qualification servers); the journal rows and the authorization facts of
each row read directly from PostgreSQL (`--db`); and, for a recovery, the paginated baseline, the independent authorized
end state and whether the membership is active and the credential unrotated. It records `replay_reconciled` for the chain
of the previous and the current connection (or the connection alone after a restart) and `recovery_verified` for a
resync generation on a fresh connection. The baseline read is retried up to five times because a list page and its reported total are separate queries:
a record created or deleted while it is read makes them disagree ("baseline record count differs from the reported
total", about one in five runs of the single-page runtime test before the retry), and a clean repeat after the bind is as
valid as the first; if none is consistent the generation stays unresolved. A resync abandons the connection; the subscriber then stays on fresh connections
for the rest of the process (no replay cursor), which is conservative and reduces replay coverage after a resync.
Non-complete chains are dumped credential-free to `<campaign>/sse-nonconforming-chains` (or
`RUXBASE_SOAK_FORMAL_DUMP_DIR`).

Runtime tests drive the real pool against a real application: signed V2 replay evidence is credited by the production
verifier; evidence omission, unauthorized and unknown authorization facts, a queued frame that the next connection never
delivers and a truncated observation all produce a recorded non-complete outcome and no credit; a forged revision
identity and an edited ledger are rejected; a resync after journal removal produces a verified generation for a
single-page baseline with creates, updates and deletes and for a three-page baseline with concurrent updates; a rotated
credential or a revoked membership leaves the generation unresolved; a process restart is recorded as verified
continuity and the successor's replay stands on its own outcomes.

**Package 02 — multi-node and recovery scenarios added.** Stalled journal insert ended by backend termination and by
rollback (later rows are held, then released; the failed writer records a gap and its unbacked cursor requires a resync);
database interruption (every idle backend of both nodes terminated while writers on both nodes run: no committed row
lost); node failure (the writer node stops right after its last commit: the surviving node delivers every row exactly
once); restored-backup foreign transaction ids; and a client that subscribes while a delete is between its commit and its
release.

**Defects found by the real-traffic evidence and fixed (each has a regression or a retained failing log).**
1. A delete was lost to a client that connected or subscribed after the delete was authorized and before its journal row
   was released (reproduced on `22366b55`; it follows from the point-in-time pre-authorization of deletes, so it also applies to the earlier inline release): such clients are now served from the delete
   snapshot, while clients that existed at authorization keep only their pre-authorized messages.
2. The qualification observer read a connection's close boundary after it had been unregistered, so rows the node released
   after the client left were counted as owed (it surfaced as a missing last row of a connection in several of 40 real pool runs); the boundary is now read
   before the client stops receiving (`Broker.SetUnregisterHook`).
3. A database failure while authorizing a delivery was a silent denial the cursor advanced past: the connection is now
   closed so the client replays from its last parsed cursor; a failed access check withholds the event and records a gap.
4. A failed prepare in the batched fan-out was swallowed; it is now counted, logged and recorded as a gap.
Also: foreign-cluster transaction ids ignored, the journal insert bounded (15 s), migration `1762500000` made reversible
(rollback drops only the ordering column and index and preserves every row), an independent-oracle read that retries
briefly for a just-deleted record, and the pool's resync reason logged.

**Silent-loss window found by a harsher interruption test and fixed.** Terminating every other backend of the database
repeatedly while writers on two nodes run (the `DatabaseInterruption` e2e test) lost one record in about 20% of runs
with neither a journal row nor a recorded replay gap: the interrupted journal insert and the write of its gap record
failed together and the gap was only logged. Gaps are now retried (three times, then kept in memory with the failure's
time and flushed by the release loop until persisted; the node treats the collection as having a gap meanwhile). In 12
of 12 later runs every record was either delivered or accounted for by a recorded gap (1-2 unjournaled records in
about half of them, never an unaccounted one). The residual limitation is structural: the journal row is written after
the record commits, so a write whose journal insert is interrupted is delivered best-effort on the writing node only and
is a recorded replay gap for the others (transactional capture is not enabled).

**Environmental confound found and measured.** Several pool runtime runs recorded unexpected server-required resyncs
(`cursor_expired` for both subscribers at the same instant with cursors that were seconds old; the test's own accounting
`events=2 checkpoint=0`). A cursor's timestamp prefix is the database clock and is compared with the application clock,
so this follows from a database VM clock that disagrees with the host clock by more than the five-minute retention
window. A monitor that compared the database container's clock with the host's every five seconds recorded exactly such
episodes on the development host (the container lagged by 5,289 s from 12:46 UTC and by 654 s at 14:10 UTC; 14 of 550
samples exceeded 20 s, otherwise 0-1 s) and one pool test skipped itself on its new clock guard (5,288 s). The clock was
reset (`date -s` inside the Docker VM) and runs affected by an episode are not counted as passes or failures of the
product; `docs/REALTIME.md` states the requirement that the two clocks agree. This is an environmental, not a protocol,
finding; hosted CI is the arbiter for it.

**Hosted failure of the first Package 01 head and its disposition.** Hosted CI on `602e57c4` failed `test (17)` and
`test (18)` (and the two reference-pin jobs, fixed by re-pinning) in the new pool runtime tests only; the logs of those
jobs list failing tests but not the pool's reasons. The failure reproduced locally under the same parallel load
(`go test -p 4` over all packages, or the pool tests next to a second test binary). Causes found with chain dumps:
the independent journal head (global `xmin`) lagged behind rows the stream had already delivered while unrelated
transactions were open, so the recovery inventory missed a delivered row and the chain was ambiguous (the inventory now
reaches at least the connection's own close position); the recovery connection of a slowed run had not finished before
the test ended (the tests now run longer and quiet the churn before the recovery connection ends); and the retries of the
baseline read described above. Preserved failures: `~/.local/state/ruxbase/pr82-closure/m-*.log`, `m2-*.log`, `m3-*.log`,
`full2-*.log`, `hosted-test-*.log`.

**Known limitation: connection close with frames in flight.** When a connection ends while a frame is in flight the
server's write accounting and the client's parse can disagree for that last frame ("client parsed N frames but the server
wrote N-1", observed in several of the matrix runs under `-race`). The chain is then recorded as ambiguous or gap, never
credited, and the frame is not re-delivered (the client's cursor already names it). A recovery whose connection closes
under steady traffic is therefore likely to stay unresolved; the runtime recovery tests stop the churn shortly before the
recovery connection ends so they judge the verification and not this race, and the real campaign diagnostic verified its
generation only because its stream was quiet at that moment. A graceful close handshake or a verifier rule that accepts a
client-confirmed frame whose server bookkeeping lost the race would be needed to remove this; neither is implemented
(the second would change acceptance semantics and needs owner approval).

**Migration 1762500000 review.** The column is added with a constant default (catalog-only, no rewrite); the index build
briefly blocks journal writes (rows are retained five minutes). Rows from before the migration keep `0` and are ordered by
`(created, id)`; their cursors still resolve. `pg_locks` and the database catalogs are readable by an ordinary role (the
CI suites run as the non-superuser application role, ordinary and strict RLS). Rolling back the binary leaves the column
harmless; rolling back the migration is covered by a test that applies it, rolls back, re-applies and checks every row.
Nodes must still be stopped together for an upgrade (`docs/CLUSTER.md`); mixed-version delivery was not exercised.
A backup restored into another cluster brings rows with foreign transaction ids, which are now ignored (test).

**Performance (local diagnostic, not B02/B03).** `apis/realtime_perf_diag_test.go` (`RUXBASE_PERF_DIAG=1`) measures
writes/s, save latency and write-to-frame latency at matched workloads. The earlier saturated figure (613 to 278
writes/s, 13 to 29 ms) was taken with the test harness default of **four** database connections; both builds execute
about 16 statements per write and a four-connection pool serializes them, and the ordered release added parallel prepares
that starved it. Changes: no empty re-poll after a release, prepares share half of the pool (at least two), and the
prepares of one client's rows run concurrently while the authorization recheck and queueing stay sequential and in
order (no weakening of the per-delivery check). Medians of three alternating runs, PG17 local, baseline `b6b8bc9e`:

| Pool | Workload | writes/s base → cand | save p99 ms base → cand |
| --- | --- | --- | --- |
| 20 (default) | 1 writer saturated | 175 → 331 | 7.4 → 4.5 |
| 20 | 8 writers saturated | 795 → 687 (0.86) | 13.0 → 14.9 (1.15x) |
| 20 | 8 writers paced 200/s | 200 → 200 | 8.1 → 5.3 |
| 4 (test default) | 1 writer saturated | 174 → 248 | 7.8 → 6.1 |
| 4 | 8 writers saturated | 339 → 254 (0.75) | 64.7 → 77.1 (1.19x) |
| 4 | 8 writers paced 200/s | 198 → 196 | 47.7 → 27.4 |

Against the budget limits (B02 ratio at least 0.75, B03 p99 ratio at most 2) these local figures pass, with the four-
connection saturated case on the B02 floor; the formal measurement on the VPS-class host remains a separately authorized
activity. A stalled journal insert still holds delivery for every client until it ends; it is never bypassed.

**Evidence (raw logs and SHA-256 manifests in `~/.local/state/ruxbase/pr82-perf`, `pr82-closure`, `pr82-cc6916e9`).**
Historical serial PG18 `-race` churn, 80 runs: 80 complete, 0 gaps, 0 unexplained rows. Real disposable
campaign (deployed non-root read-only container, restricted role, external trust, owner-only key file, `soak` built from
the exact commit, four subscribers, ten-second planned reconnects, 60 s): schema V2, 98 signed events, 26 replay windows,
87 replayed frames, replay coverage established, formal recovery complete, 0 integrity violations. The same campaign with
the journal deleted at 40 s: one resync generation verified through the runtime, six chains recorded as ambiguous (the
independent inventory lost the rows) so replay coverage correctly was not established.

## Historical verification and resolution of the hosted XID-order failure

The table records earlier engineering runs, not certification of the current PR head.

| Check | Result |
| --- | --- |
| Hosted CI, `6364b700` attempt 1 | 21/21 success |
| Hosted CI, `6364b700` attempt 2 (same commit, re-run) | **failed** `test (17)` and `test (18)`: `TestPostgreSQL_SSEPoolProducesSignedV2ReplayEvidence` only |
| Hosted history of that test | passed on `39c4c22b` and `6364b700`/1; failed on `602e57c4`, `efac573e`, `f6a3b53f`, `db8ce404`, `6364b700`/2 (about half of the hosted jobs); `TestRealtime_DatabaseInterruptionLosesNoCommittedRow` failed on `db8a87aa` (strict) and `db8ce404` before its accounting and the gap-write fix |
| Local reproduction | none in about 100 runs of the same test (race, strict, `GOMAXPROCS=2`, next to a second test binary, `go test -p 4 ./...`); the full local suites pass except the `pg_dump` backup tests |
| Serial PG18 `-race` churn, 80 runs, head binary | 80 complete, 0 gap, 0 unexplained or undelivered rows (earlier builds 61/80, 63/80, 76/80, 77/80, 79/80; the 15/80 and 16/80 failing-run counts of `1cd024fc`/`78519c1c` are preserved) |
| Local matrix, race, PG17/18 x ordinary/strict RLS: `./apis` (`TestRealtime*`), `./tools/subscriptions`, `./tests/e2e` Realtime | pass (12/12 on the frontier build, repeated on later builds for `./apis` and e2e) |
| Local matrix, race: verifier and pool runtime tests | final code 3 of 4 cells; the fourth failed in the restart-continuity test (one create row without a delivered frame; 16 consecutive reruns with chain dumps passed) |
| SDK compatibility | 28/28 |
| Static | `make lint`, `go vet -structtag=false`, `go build ./...`, SQL pattern check, gofmt, sealed website checks |
| Real disposable campaign on the exact commit `39c4c22b` | schema V2, 98 signed events, 26 replay windows, 57 replayed frames, replay coverage established, formal recovery complete, 0 integrity violations; two forced journal-removal runs recorded 8 ambiguous chains (no coverage) and, on `cc6916e9`, one verified resync generation |

**Hosted root cause.** The PG18 job on `25cf0b91` failed twice, including a failed-job rerun, without any reported
frontier stalls. `b5f6540c` exposed the boundary precisely: PG17 chose XID `9999` as the replay fence after releasing
rows with XIDs above `10000`. PostgreSQL resolved an unqualified `ORDER BY commit_xid` to the text output alias
rather than the `xid8` column. The deterministic regression reproduced fence `99` instead of `101`. The frontier,
replay, and independent inventory head now order the native `xid8` value, not the displayed text. This is a correctness
fix; it does not relax any evidence threshold. Separately, the pool now waits for the subscribe POST acknowledgment
before adopting a parsed frame as its checkpoint cursor. Both regressions have preserved red evidence. Exact-head
results cannot be inferred from the table above.

Open and not claimed: exact-head hosted and disposable verification; formal B01-B13 measurement and the formal staging Compose runner on the
VPS-class host; a network partition, host crash and mixed-version cluster; the rare unexplained restart-test gap; the
closing race described above; independent A11 review and Gate 01 / Gate 02 dispositions (not requested: the candidate is
not stable); the VPS preflight package (not prepared).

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

## Engineering hardening checkpoint — 2026-12-07

This section supersedes earlier **current-status** descriptions, not the historical
diagnostic observations. Starting revision: `b8cf51a2436d525d73c1b325de1d9dc781cbbba1`,
tree `6046a30d68b64b72fedd127a6b9e6b1c30887d29` (21/21 hosted checks).
See PR #82 comment 7464420518 for the preceding exact-head V2 diagnostic results.
The newer fault-lab and upgrade scripts are implementation evidence, not a complete
exact-revision execution record.

- The batch read retry deadline is no longer restarted by a successful intermediate
  collection lookup. Collection read errors are tracked per collection (including
  delete rows); each collection is looked up at most once per batch. On expiry the
  existing gap path is retained, and live connections on the affected node are
  discarded before later cursors can be sent. No timeout or acceptance threshold
  was relaxed.
- The disposable fault lab rejects incomplete PostgreSQL result streams and
  unadjudicated duplicate journal deliveries. A duplicate without sufficient
  reconciliation evidence withholds a clean diagnostic verdict; this is not a
  public exactly-once guarantee. Latency reports use nearest-rank percentiles.
- The upgrade check requires the exact created record in replay, or an explicit
  resync followed by a complete REST fixture inventory matching PostgreSQL.
  The compatibility probe accepts only terminated SSE frames and a successful
  subscription POST; it no longer truncates record payloads.
- Regression tests are wired into the exact-head containment workflow. The
  editing environment cannot run the required Go 1.27 / Docker / PostgreSQL
  matrix; the new candidate's hosted results must be checked separately.

Still open: complete deployed fault-lab and upgrade runs (both PostgreSQL majors),
faulted V2 campaign close-gap and restart accounting, performance measurements
against the approved budget (including long transactions and horizon stalls),
independent A11 review of the final candidate, and combined Gate 02 acceptance.
Do not equate the older throughput diagnostic or a green workflow with formal
qualification. Feature freeze; no new public API or protocol. Stage E HOLD,
W11-05 BLOCKED, production NO-GO. No VPS execution, merge, release or formal
campaign authorized by this checkpoint.

### Hosted diagnostic checkpoint — 2026-12-07

Revision `801c7f1d772d39947fc2f3f3c5b6fc3a1125ec21`, tree `77deb4fe9287853dba9341727128227ea7227b28`: 21 of 23 hosted checks passed. Both extended fault-lab jobs (run 47802107510, jobs 146570521967 and 146570522141) exited before setup completed and produced no artifact. The logs do not identify the exact failed admission predicate. These are not executed fault scenarios. The launcher now reports each admission failure, preserves a checksummed failure artifact, uses standard grep instead of optional ripgrep, and has a hosted negative test for the external-Docker guard. No admission safety guard is removed.

The same revision's two ordinary disposable preflight jobs passed. Their 64-event matched authenticated fan-out diagnostics (16 authorized, 8 forbidden clients, 1,024 expected deliveries per arm) reported zero missing/unexpected deliveries. Candidate PG17: 60.056 and 54.250 events/s, p95 35.713 and 67.574 ms, p99 135.252 and 181.688 ms. Candidate PG18: 56.632 and 58.035 events/s, p95 38.148 and 43.370 ms, p99 118.463 and 118.770 ms. The historical control arms were substantially faster; the candidate's latency measurements exceed the approved B06 target values, but this short shared-runner preflight is not formal B06 qualification. Preserve all budgets and investigate measured bottlenecks without weakening the journal horizon. No claim of production performance, A11 acceptance or VPS readiness.

### Hosted startup remediation checkpoint — 2026-12-07

Revision `adaccffa5f917f01c9d1d6c9cd7d03b8b7a09598`: 21/23 checks passed. Both extended jobs in run 47805975740 passed the external-Docker negative test and actual environment admission, built the binaries and reached the scenario loop. They failed without campaign reports; the exported artifacts are only about 1.2 KiB each. The exact runtime exit cause is not established by those logs. A local isolated Go build under umask 077 produced mode 0700, confirming a launcher defect: the bound app executable is inaccessible to UID 10001. Set only the two application binaries to 0555 and require an actual non-root container version probe before starting the scenarios. Preserve private scratch/signing inputs. Add bounded readiness and fixed-format launch/exit status evidence, including upgrade startup. No product code, threshold or public feature changed. Hosted rerun required; Gate 01 OPEN, Gate 02 NOT READY, production NO-GO.

### Hosted RLS bootstrap correction — 2026-12-07

Revision `ad7585443ffd138aa66d6c40a393dc857eaea181` passed 21/23 checks, including ordinary PG17/18 preflight. Both extended jobs in run 47813549092 (jobs 146609816350 and 146609815963) passed environment admission and the non-root binary probe, but every fault scenario and old-binary upgrade startup exited with code 1 before readiness. The 4 KiB artifacts contain startup statuses, not fault results. Source review found a concrete missing prerequisite: the disposable bootstrap account has NOCREATEROLE but the three external RLS roles are not provisioned. `core/rls_sync.go` requires these roles and SET membership. This is a fixture configuration defect; the exact error message from the previous process is unavailable, so sole causation is not asserted. Provision roles through the existing disposable administrator with INHERIT FALSE, SET TRUE, no admin option, verify privileges as the app account, and install pgcrypto for the upgrade database as well. Add an actual two-node bootstrap gate before fault execution, retaining only fixed startup error categories and SQLSTATEs in exported diagnostics. Do not grant CREATEROLE, superuser or bypass privileges. This remains the ordinary owner-capable fixture, not qualification of the distinct prepared restricted-runtime deployment model. No product source or budget changes. Exact-head rerun pending; Gate 01 OPEN, Gate 02 NOT READY, production NO-GO.

### First deployed fault-matrix results — 2026-12-07

Exact revision `d8d09a9100a27af6b3293fb9da70419432e142be`, tree `0dd3be6cf34db4bed63fdd06c4948b87caf165d5`, run 47824462001: 21/23 checks passed. Both two-node bootstrap gates and both upgrade/rollback scenarios passed. PG17 passed 10/13 scenarios, PG18 11/13 (bootstrap is separate). The downloaded export ZIPs 16061729711 and 16062989667 passed all 61/61 and 63/63 manifest checks respectively; the exported subset is not the entire campaign.

- s1, s3, s4, s5, s6, s8, s10, n1, s11 and upgrade passed on both. n1 deliberately detected unjournaled writes.
- s2 failed on both: 34 PG17 and 17 PG18 unadjudicated duplicate journal receipts. No duplicate credit or retroactive reclassification. The reports did not retain per-attempt receipt identity or binding outcome.
- s7 failed on both: PG17 4 ambiguous replay outcomes, PG18 5; PG18 also emergency-stopped at 96s with one storage checksum violation. The identical unavailable-observation inventory hash occurs in all nine ambiguous outcomes. Recovery generations were verified 4/4 and 2/2, not continuous replay proof.
- s9 PG17: 4/4 recovery generations, one unresolved close gap, no replay credit. PG18 passed with 4/4 and replay coverage. Signed ledgers are retained; formal qualification remains prohibited.

Source review: the fault proxy could turn a truncated chunked upstream body into a normal EOF; the diagnostic subscriber did not join the previous connection's bind goroutine. Fix those test-harness defects, retain raw duplicate receipt/attempt metadata (still reject all unadjudicated duplicates), and export the typed nonconforming chains rather than dropping them during packaging. New deterministic regressions are added to containment CI. These defects are not proven to account for every historical failure. The laboratory's placeholder S3 endpoint is not a real storage service; a verified isolated S3 fixture and interrupted-upload/download evidence are required before claiming storage recovery. Hard-crash observer unavailability and the unresolved terminal close gap remain blockers; do not waive missing independent evidence. No product source, protocol or acceptance threshold changes. No VPS, merge or A11 certification.

### Candidate-only profiling instrumentation — 2026-12-07

On parent `14bc9d3552d884fc64bdea25cbd005cbab7b441e`, retain the original matched historical ABBA fixture and the concurrent fixture's writer count, pacing, cardinality and integrity assertions. The existing concurrent test now emits a separate diagnostic JSON observation with nearest-rank queue-to-save, save, save-to-last-broker-receipt and post-save drain timings; database pool wait deltas; existing frontier phase-counter deltas; and before/after batch high-water marks. Missing/regressing counters and unexpected channel closure are rejected. No timing is substituted for wire receipt; cumulative phases are not necessarily additive and the batch high-water mark is not a per-window maximum. No new production instrumentation or threshold changes. The profiler is not an optimization result, formal B06/B07 acceptance, or VPS authorization. Runtime validation and remaining S2/S7/S9 dispositions are open.

### Profiling evidence contract

The candidate-only profiling observation added at `3b9bd28d30c84159a51a10057a2adc1e2e22ae98` was initially emitted in Go test output but not required by the diagnostic evidence verifier. The verifier now requires exactly one profile from the intended test, checks typed nonnegative counters, workload cardinality, percentile order and cumulative batch marks, rejects duplicate JSON keys and missing/reset evidence, and includes the profile in observations.json. Existing matched fixtures, workload sizes, B01–B13 thresholds and diagnostic-only classification are unchanged. Nonzero phase errors are preserved as observations, not excused or treated as formal acceptance. Synthetic negative tests exercise the new evidence contract. Actual performance attribution and S2/S7/S9 remain subject to exact-head runtime evidence.

### Profiling compilation correction

Both ordinary preflight jobs on `3b9bd28d30c84159a51a10057a2adc1e2e22ae98` (run 47831392288) failed at fanout-candidate-1 before the concurrent profile. Source inspection identified an invalid method call introduced by the diagnostic: ConcurrentDB returns dbx.Builder, not *dbx.DB. Follow the existing concrete-pool assertion in apis/health.go and require stable pool identity across measurement. Counters describe the concurrent pool only, not the entire PostgreSQL server. The source defect is definite; the terse preflight logs do not establish that it was the sole cause of those failures. No product code or workload/budget changes. Exact-head hosted verification remains required.

### Parallel stability and performance closure — 2026-12-07

The 14 Build failures on `1b70ae0b233978b37533b6818c1b65fc643d9814` were traced to the historical Scope A evaluator reusing the new mandatory concurrent-profile verifier. Its pinned candidate predates that profile. Preserve the historical verifier byte-for-byte (blob `d512bdd6d3281c02499887feb67abafcee3dd671` from frozen PR #80), check its identity before use, and leave current diagnostics strict. The frozen candidate, thresholds and classification are unchanged.

The first valid profiles on the same parent showed 378/355 ms in fanout versus 33/27 ms in horizon and 20/16 ms in journal query (PG17/18, 40 events, maximum batch 1). Single-row fanout previously distributed clients into CPU-sized chunks, then ran per-client prepare/commit sequentially in each chunk. The bounded single-row path now schedules independent clients using the existing DB-based budget and waits for all before advancing the journal; authorization refresh and final admission checks remain unchanged. A failed worker closes the affected stream rather than allowing a later cursor to conceal its gap. No cross-client authorization cache, wire change or new API. New tests check bounded concurrency, completion, revocation/token/unsubscribe between prepare and admission, and isolated worker failure. Expected performance improvement is a hypothesis pending exact-head measurements, not a result. Multi-row and non-fine paths unchanged. S2/S7/S9 and extended fault-lab outcomes are still open; no independent certification or VPS authorization.

### Post-optimization evidence checkpoint — 2026-12-07

On `8bfb7a99a2d0f205e4a5f2a8733f9243c8854bda` both ordinary PG17/18 preflights, application tests, lint, containment, synthetic-evidence and main Build passed. The two website checks failed solely at the reference-evidence comparison for apis/realtime.go (jobs 146685472907, 146685472110). Refresh the exact code/document blobs after checking the existing contract. No new documented feature or public API change.

Short diagnostic serial fanout (64 events/arm): PG17 before 38.531/72.605, after 147.418/148.912 events/s; PG18 before 79.018/74.545, after 265.567/266.764. All arms received 1024 expected deliveries, zero missing/unexpected. After p95 7.683/7.525 ms (PG17), 4.457/4.517 ms (PG18); p99 7.844/7.788 and 4.691/4.655 ms. Paced concurrent fixture 40 events per major: fanout 378→121 ms / 355→72 ms, all-recipient p99 21.965→8.655 / 23.542→5.680 ms; 320/320 receipts each, zero missing/unexpected, zero pool waits. Different shared runners, not controlled causal attribution, sustained load or formal budget acceptance.

Downloaded exact previous-head `1b70ae0b` fault-lab exports (PG17 artifact 16067931186, PG18 artifact 16068715469, run 47832477245). Verified every listed SHA256 (all listed entries in each export); both scenario matrices 11/13 pass including S9 and upgrade, S2/S7 fail. S2 has 27/30 repeated journal receipt pairs respectively; each pair spans adjacent connection attempts, the first received before bind acknowledgement that never succeeded, the second before bind acknowledgement that ultimately succeeded. No isolation violation was reported; these patterns are consistent with resume from the last confirmed cursor, but not sufficient to prove each repetition authorized and harmless. Do not waive duplicate checks. S7: each major has four nonconforming chain reports with verdict ambiguous and reason independent inputs unavailable: observation; 4 unexplainedMissing in the aggregate, three verified recovery generations, zero cross-tenant leaks, replayCoverageEstablished false. These are unresolved evidence gaps, not four proven lost records per major. Preserve fail-closed behavior. Latest optimized fault labs remain pending at inspection. No A11, formal acceptance, VPS or merge.

### Ordered multi-row failure containment

Source review on `37bf0ba8c1b0d36b67878c56805e4e4a1e1d6cf8` found a distinct continuity defect in the existing fine/multi-row fanout path: recovered preparation panics were logged and a collection gap recorded, but the client could still receive subsequent rows in the same batch, and commit panics escaped the chunk loop without closing the affected stream. Preserve the existing gap recording and close an affected client before committing an incompletely prepared batch, or before any later commit after a commit panic. Other clients continue independently. Return an error to the existing caller. The regression uses deterministic synthetic prepare/commit failures and is covered by the existing TestRealtimeAuthorization.* race selector. This is a source-confirmed failure containment correction, not proof of the cause or closure of S2/S7. S2 raw receipts across an unacknowledged bind remain unadjudicated; S7 hard crash destroys node-local observation, so no missing observation may be synthesized or accepted as complete. Latest optimized fault runs pending. No change to wire format, qualification thresholds, or approved scope.

### Remaining S2/S7 evidence boundaries — 2026-12-07

On `280885887e6220f7c8b554473067bfdcd0d69c7e`, all 22 ordinary checks passed; PG18 extended lab again passed 11/13 scenarios (PG17 not complete at inspection). Artifact 16071421558 from run 47839583632 was downloaded and every listed export checksum verified. S2 retained 32 unadjudicated repeated receipts, with zero reported isolation violations. S7 finalized 241 signed events, 34 replay windows, 181 replay frames and three verified recovery generations, but had three ambiguous chains due to unavailable independent observation; replayCoverageEstablished=false. S9 and upgrade passed. These are diagnostic observations, not formal acceptance.

The drive client now rejects malformed or out-of-scope messages before advancing its cursor, records such failures, and checks all retained receipts against independent journal identity/action/tenant. Duplicate checks remain mandatory; no credit from failed binding or ambiguous origin. The independent source now requires observation identity/version, refuses redirects, and verifies exact retained lower and upper anchors in the same read-only repeatable-read snapshot as its inventory. The retained prefix is bounded by the existing row limit, not a timestamp approximation. Tests cover invalid cursor transitions and observation identity/redirect handling. PostgreSQL execution of the changed query and the new runtime tests require exact-head CI.

S2 still requires actual provenance to adjudicate repeat delivery after an interrupted bind. S7 still requires a crash-surviving independent observation contract (or an explicitly authorized different qualification contract). A process killed before closed observation is collected cannot be assigned a successful close or reconstructed solely from the client stream. These changes do not close either scenario or relax any budget. No public feature, wire change, VPS operation, merge, or formal qualification authorized. Gate 01 OPEN, Gate 02 NOT READY, production NO-GO.

### Replay proof tightening and crash-observation design boundary — 2026-12-07

On `825a27665b92968fbf924666140e225b41add936`, independent source and invalid-cursor corrections are under hosted verification. Source review found that duplicate replay windows/candidate identities could overwrite prior evidence, candidate identity was not uniformly matched to the independent journal, and a parsed replay frame incremented replay count before its complete-window disposition and authorization were checked. Validate unique identities, exact journal provenance and independently known authorization, and count replay receipts only inside their complete, matching window. Add synthetic negative tests for duplicate identities, mismatches, out-of-window receipt, unknown authorization and missing closed observation. The existing recovery race suite includes these tests. No product code or budgets changed.

S7 architecture constraint: the current observer retains state in process memory and the reconciler explicitly requires a closed observation and (for close-gap credit) a planned reconnect. A SIGKILL cannot produce either proof. A durable qualification-only observer must preserve authenticated bind, exact journal anchor, replay window/candidate decisions and frame admission/write transitions in a bounded external append-only inventory, outside the killed process. Persist intent before a frame can become visible; preserve crash-uncertain writes as uncertain, never synthesize a flush or a normal close. A trusted external process must separately attest the exact process/connection identity and termination boundary, then the successor must independently prove authorization, retained cursor, exact receipt and complete journal coverage. Crash, collector loss, overflow, interrupted append and missing anchors remain incomplete. This is a proposed implementation contract requiring independent review, not an implemented crash-observation mechanism or a modification of the current acceptance policy. S2 remains unadjudicated until its raw repeated receipts can be matched to this kind of independent provenance. Do not substitute a weaker diagnostic for S7, reduce faults, or relabel unplanned termination as planned. No new public feature, production write overhead, merge or VPS operation.

### S2 provisional client state — 2026-12-07

Both extended jobs on `280885887e6220f7c8b554473067bfdcd0d69c7e` completed 11/13 scenarios. PG17 artifact 16073297879 SHA-256 `314cc513cb761fc5d2c8eed3940e3a308dba5758d667cec6cd3b5774b65a3cc5` matched GitHub metadata and every listed export entry verified. Its 48 repeated S2 receipts span adjacent connections, first without acknowledgment, second eventually acknowledged. S7: 238 signed events, 36 replay windows, 236 replay frames, three verified generations, four unexplained missing, replay coverage false. No production data loss claim.

The drive client previously applied pre-ack mutations immediately while retaining its prior cursor. Stage bounded parsed mutations per connection and apply them together with the cursor only after HTTP 204. Keep every raw receipt and the strict duplicate check; unacknowledged receipts cannot satisfy owed-row coverage. Do not retry an ambiguous POST (transport interruption or server error) on the same connection. A deterministic HTTP regression covers successful and failed binds. This is a diagnostic client correction, not S2 closure. S7 still requires the independently reviewed crash-surviving observation contract described above; no synthetic terminal close, acceptance changes, product API change, VPS or merge. Exact-head tests remain required.

### S7 durable observation foundation (not a completed crash proof)

An explicit qualification observer ArchiveDirectory opt-in now creates a unique private append file outside the process, with sequential SHA-256-linked records and a fixed 64 MiB cap per archive / 2 MiB record cap. Successful appends are synced before returning. Records include bind metadata, queue/write intent, admission, write result, replay candidate/disposition transitions, truncation, eviction, leaving and actual close. No message payload or credential is intentionally archived; topic options are redacted. Any append/capacity failure is sticky and makes subsequent live observations truncated. The stock server remains memory-only; this step is programmatic opt-in only, not enabled by an environment variable or lab mount. No production wire format or default I/O change. An abrupt child-process exit regression verifies that persisted intent survives without a fabricated close; a capacity regression verifies fail-closed exhaustion. This is only the producer-side archive foundation, not a trusted external collector or S7 closure. The file hash chain is not an external signature or proof against tail truncation; the next step must independently validate and bind the archive to a campaign/node/process, enforce aggregate storage/lifecycle bounds, witness actual termination, and reconcile uncertain writes with successor evidence. Existing qualification acceptance remains unchanged; do not treat an archive prefix, even a valid one, as a completed connection. No VPS or merge.

### S7 hosted external archive prefix and termination witness

On parent `c8055e6a7047b805589c144d816f070edaf4290a`, retain the original S7 workload and acceptance gate. The existing qualification observer opt-in may now explicitly set an absolute archive directory. Only hosted disposable S7 mounts private node-specific external directories (UID 10001); stock defaults and other scenarios remain unchanged. After each original SIGKILL the host checks container identity, same process start, stopped PID, exit 137 and non-OOM state, then reads the first process's sole stopped archive. The independent Python verifier validates raw record hashes, sequence, links, schema, bounded record/total size, lifecycle ordering and duplicate JSON keys. Export only the bounded digest/count summary and the host witness, never raw archives or secrets. Prefix and witness do not establish final tail completeness, individual delivery, or crash recovery credit. The existing V2 evidence gate is unchanged, and a missing archive diagnostic cannot turn failure into success. New tests cover nine valid/negative prefix cases. This is the first-process diagnostic, not complete aggregate lifecycle/restart archive collection or independent successor reconciliation. The private raw files are temporary and cleaned on the disposable runner; formal preservation/attestation remains open. The 64 MiB per process limit is unchanged; the two nodes each restart once in the existing S7 scenario, nominal four archives / 256 MiB. No formal long-run budget approval, VPS, merge, or production authorization.

The parent lint job 146743437952 reported QF1001 (De Morgan simplification) in the observer cursor alphabet predicate. Corrected without changing the accepted character set. Host witness excludes the full container configuration.

### S7 process lifecycle inventory

On parent `6218bbcba70ec9e3e3b05efe0eb2b70082ce48e0`, containment and lint passed. Preserve original S7 faults and V2 acceptance. Record host-observed readiness identity for both initial and restarted process generations, verify stop against that exact identity, and move each stopped process's archive outside the writable mounts before any restart. The host retains raw files privately until diagnostic cleanup. After the existing runner and reconciliation complete, stop both replacement nodes and collect their archives, never injecting another in-campaign fault. Independently verify exactly four summary/witness/start triples, campaign/head/node identity, restart chronology, killed versus normal exit distinction, digest uniqueness and per-process/aggregate bounds (64/256 MiB). Missing, truncated, evicted or incomplete evidence remains failure. Export only structured summaries; no formal raw-evidence retention or external signing added. The lifecycle validator never establishes tail completeness, individual delivery, successor reconciliation or positive recovery credit. Ten synthetic regressions are wired into containment. No application engine change, budget change, merge or VPS. S2/S7 remain open until actual complete independent proof.

Both PostgreSQL runtime jobs on parent `6218bbcba70ec9e3e3b05efe0eb2b70082ce48e0` (146747709982/146747709889) failed the same two negative replay-candidate cases under ordinary and strict RLS: evidence was correctly rejected without replay credit, but a definite in-window candidate contradiction had been labeled ambiguous rather than gap. Preserve the established gap classification for a known in-window row without matching sent disposition; outside-window evidence remains ambiguous. New focused test requires the gap verdict, zero credited frames and no replay credit. Existing PostgreSQL integration assertions unchanged.

### Archived receipt correlation — diagnostic only

Preserve the PB_CONNECT client ID as a lookup hint in nonconforming chain bundles even when the live observer is unavailable; never use it as an independent server identity. For missing recovery observations also retain the existing client capture in a nonconforming dump. After stopped-process inventory validation, re-read each private archive against its witnessed digest, match a unique process and principal/tenant binding, and compare captured application receipts to exact queue intent and successful write results. When a matching independently collected journal/authorization fact is available in the chain, report that match separately; otherwise report missing or mismatched journal evidence. Duplicate receipts, duplicate writes, unknown binding, or ambiguous process identity do not get match credit. Intent without a recorded write stays intent-only, and absence of close remains absence of close. Summaries are diagnostic only and never change V2 signed outcomes, acceptance, or production behavior. Private archives are read as the host user after moving out of the node mount. Seven synthetic tests added. Aggregate chain/target input capped at 32 MiB each; a second-pass digest detects changed archive bytes. Failed writes or truncated captures remain unmatched. This is correlation of retained evidence, not full successor reconciliation or a change to the crash-close contract. S2/S7 and VPS qualification remain open.

### Actual archive evidence and independent retained-prefix diagnostics

Exact-head 88ba2bf6: 21/24 checks succeeded, two fault matrices failed, macOS canceled. Downloaded four exports (16079055600/16078837126 exact head, 16078766255/16078597160 prior head), verified all listed SHA256. Exact head PG17 10/13, PG18 11/13: S2/S7 fail both; PG17 S6 fails with three receipt mismatches each on subscribers 1,2,3 (nine total), no cause inferred without per-row reasons. S2 retains 31/35 duplicate pairs PG17/18, first unacknowledged bind then adjacent acknowledged bind; do not waive. Both S7 lifecycle inventories verified all four processes (2,924,747 / 2,858,078 bytes; 7,328 / 7,150 records); 212/263 parsed application receipts in nonconforming chain dumps matched recorded writes, zero intent-only/unmatched; all lacked independent journal facts. This is not a global delivery proof. The missing-observation path previously skipped independent SQL entirely. Capture a separately labeled retained-prefix inventory at an independent resolved head, using existing exact-anchor repeatable-read source, with a fresh bounded 5-second diagnostic context; never substitute that head for the missing connection close or feed these facts to a positive reconciliation decision. Distinguish receipt mismatch reasons in the fault lab, with 32 bounded sample IDs per subscriber; all remain failures. Three focused tests wired into containment. No production code change, no S2/S6/S7 waiver, no crash-close acceptance change. Need actual successor proof and independent review before credit. No VPS or merge.

### S7 exact-head journal correlation correction

On `acede7b771a227feea2c38d907eeab6e7687fc23`, CI finished 21/24 PASS, both extended fault labs failed, macOS canceled. Verified 189/189 exported SHA256 entries (PG17 artifact 16080963169: 97, PG18 16082127270: 92). Both matrices 11/13: S6 passed both, S2 failed (72/32 unadjudicated duplicate deliveries), S7 failed (4/3 unexplained missing in signed report; replay coverage false). All 596/190 captured receipts matched archived writes. Archive comparator counted only 75/13 authorized journal matches. Independently inspecting actual chain dumps and decoding the SSE cursor yielded 596/190 of 596/190 with known allowed tenant fact and matching record/action; live observer frames intentionally omit explicit journalId (463/135 observed live frames without it; replay frames 65/6 all have it). The Python comparator erroneously required explicit journalId for live frames, unlike Go frameJournalID. Resolve only native journal cursors, require explicit replay identity and reject any conflict; compare archived intent/write provenance as well. Add categorized journal mismatches and five regressions. Diagnostic-only, no synthesized close, no positive recovery or qualification credit, no S2 waiver, no engine change. The historical chain-only check does not prove all archive collection identities or complete delivery; exact new runtime proof remains required. Independent design review remains outstanding. No merge or VPS.

### S7 immediate successor evidence and confirmed deletion boundary

On `0669aaaffcb75efcc640871a303487c4084bb4c0`, 22/24 checks passed, both fault matrices 11/13 (S2/S7 fail; S6 passes). Verified 191/191 listed SHA256 entries in artifacts 16083359203 and 16084052683. S7 archive comparator matched 419/419 and 603/603 captured application receipts to recorded writes and independently allowed journal facts, zero mismatches. Signed V2 replay coverage remains false (6/4 unexplained missing). S2 retained 18/43 unadjudicated duplicate receipts. PG18 chain subscriber-3-0a377d39602d8b8eb3a83d920cd851cd records one additional definite close-gap evidence conflict: create rt.z0qkiv0ralzcy77joomo81hn was written but not confirmed; immediate successor requested the last client-confirmed cursor, replay candidate was skipped_no_record, exact later delete rt.dmls7gsa71ebns6mzsack2t7 was received, independent create fact Allowed=true and RecordGone=true. This explains why the create is not replayed, but the current close-gap contract requires its exact replay and remains unsatisfied. No waiver or state-convergence substitution. Missing-observation chains formerly omitted the actual next connection because the positive reconciliation state must discard unavailable observations. Retain one separate diagnostic predecessor, clear it on scope change, failed connection or resync, and dump the exact immediate same-generation/scope successor pair only when the requested cursor equals the predecessor's committed cursor. Preserve client-side connection IDs and both cursors, not independent server close facts. Existing signed outcome and acceptance unchanged. Two focused regression tests added, including eight negative handoff cases. Counts across dumps may repeat receipts; never interpret them as distinct total deliveries. Not a full successor proof; explicit independent review and owner approval remain necessary for any changed acceptance semantics. No production engine change, merge or VPS.

### Owner-authorized FINAL RECOVERY CONTRACT CLOSURE

See [restricted closure contract](FINAL-RECOVERY-CONTRACT-CLOSURE.md). Initial R02 implementation requests existing replay_unavailable before emitting application replay if a subscribed topic contains an unreconstructable create/update. No historical payload or record identity is exposed in the control. The remaining positive adjudication and crash proof contract requires independent review and actual evidence. Do not waive any current gate.
