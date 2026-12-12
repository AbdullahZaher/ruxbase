# AUDIT-10 Scope A qualification harness — instrumentation stage 1

**Proposed budget only. No approval or execution authorization.**

This separate tooling branch is based on frozen candidate 8283d8efc5bd34673616a92b9ab5699aa5304d24.
It must not be merged into the candidate under review or used to substitute
a new application build. The owner approved Scope A, not the numeric budget,
formal runtime execution, production, or AUDIT-10 closure. See
[budget proposal](https://github.com/AbdullahZaher/ruxbase/pull/78#issuecomment-7423924434).

The JSON budget is a machine-readable subset of the proposed B02–B06 and
B10–B11 limits. B01 correctness checks already enforced by the diagnostic
runner are necessary but not the complete independent inventory. B07, B08,
B09, B12 and B13 remain unmeasured. The evaluator is read-only with respect to
source evidence. It requires six distinct extended-run manifests, checks
their complete file inventory and SHA-256, verifies exact test/package passes
and candidate/base/image/profile identity, regenerates observations from raw
logs, then compares the available metrics. A matching checksum is not proof
of authentic provenance or independent execution. Independent evidence
review remains mandatory. No claim of approval or formal pass is possible.

After an actual authorized diagnostic campaign, run this separately reviewed
tool against the six evidence directories in any order:

    python3 -I scripts/evaluate-audit10-scope-a.py DIR1 DIR2 DIR3 DIR4 DIR5 DIR6

Exit 0 means **within proposed limits on measured diagnostic metrics only**.
Exit 1 means outside proposed limits. Exit 2 means invalid/incomplete evidence.
Every report has qualification_pass=false and formal_verdict=NOT_EVALUABLE.
A shell exit 0 is not a qualification verdict.

Next instrumentation increments: B09 host time series and resource attribution;
B07 real socket SSE with offered-load and independent event inventory;
B08 HTTP pull/ACK under ordinary and strict RLS; B12 bounded backup/restore;
B13 per-phase memory/RSS, relation sizes, locks and retention/capacity.
No automatic provisioning, host execution, approval or merge.

Run unit tests on synthetic evidence only:

    python3 -m unittest discover -s scripts -p 'test_audit10_scope_a_budget.py'

The synthetic fixtures demonstrate evaluator behavior, not real performance.

## Stage 02 — host telemetry (diagnostic only)

Read-only Linux sampling records CPU ticks (busy excludes idle, I/O wait and
steal), MemAvailable, swap I/O, OOM kills, available filesystem space, raw
per-device diskstats and available PSI cumulative counters, with both wall
and monotonic timestamps. Device counters are deliberately not summed because
partition and device mapper accounting may overlap. PSI/device counters are
preserved for separate analysis, not evaluated as acceptance thresholds.

After all execution gates are satisfied, a dedicated operator can start
the collector separately from the frozen runner, with the output in an
independent evidence directory outside the checkout:

    python3 -I scripts/audit10-host-telemetry.py --disk /approved/evidence --output /approved/evidence/host.jsonl --duration 3600 --interval 1

Example only; choose duration to cover the entire authorized window,
including before/after test boundaries. Do not write into the frozen runner's
sealed directory. Stop cleanly with SIGTERM, preserve the exit status and
seal the sidecar independently. No automatic launch or VPS authorization.

Analyze an exact Go test's run/pass timestamp window:

    python3 -I scripts/analyze-audit10-host-telemetry.py HOST_JSONL GO_JSONL --package github.com/AbdullahZaher/ruxbase/apis --test TestRealtimeConcurrentTenantFanout

The analyzer rejects incomplete streams, wrong boot identity, missing/reordered
samples, counter regressions, clock jumps, gaps, missing test/package success,
uncovered windows and windows shorter than 30 seconds / 30 intervals.
It reports host-wide P95 CPU busy/steal/iowait, minimum available memory/disk,
swap activity and OOMs. Overlapping boundary intervals are included
conservatively. Exit 0 only means the sampled window is within proposed
host limits; formal_verdict remains NOT_EVALUABLE. This does not prove
exclusive host use, 30-minute sustained B07/B08 coverage, phase-specific
container/RSS attribution, thermal behavior or evidence authenticity.
Host budget B09 is partial until those workloads and independent provenance
are available. Do not infer per-phase peaks from host samples.

## Stage 03 — segmented real-network SSE diagnostic

TestAudit10NetworkSSE uses actual loopback HTTP sockets, two independent
cluster app instances sharing an isolated fixture database, sixteen distinct
authenticated authorized users, four distinct foreign tenant users, four
guest streams and four model-write workers distributed across the two
nodes. No broker is directly registered by the test, no application timeout
is changed and no default route is added. Each stream must perform the
PB_CONNECT handshake and submit subscriptions through the actual HTTP API.

The offered schedule is an absolute monotonic 20 events/s schedule, never a
ticker that silently discards missed ticks. Queueing and commit time are
included in offered-to-parsed-SSE-frame latency. Record identities are
chosen before the offer, source rows are independently compared to that
inventory and each authorized client must observe every expected ID exactly
once; forbidden, duplicate, malformed, wrong-tenant and unexpected frames
fail the test. Any write error or premature stream closure fails the test.
A finite three-second drain follows each completed write window. Reported
P95/P99 use exact in-memory delivery samples, not averaged phase percentiles.
The current implementation records aggregate metrics, not raw latency
samples or an independently replayable histogram.

Smoke: two 40-event windows (4 seconds of active offered load, 1,280 expected
authorized deliveries); explicit passing test and package on PG17 and PG18
under the race detector. The extended diagnostic is eight 4,500-event windows
(225 seconds each, 36,000 committed events, 576,000 expected deliveries,
1,800 seconds of active offered load). All 24 streams are deliberately closed
and reopened between windows after a drain, when no writes are offered:
the candidate closes inactive SSE streams after five minutes, and the
maximum stream lifetime is 30 minutes. This is **segmented**, not a
continuous 30-minute open-loop qualification or an unplanned reconnect test.
It does not exercise writes across reconnect, Last-Event-ID replay,
resync, proxy/TLS/network latency, independently attested delivery
inventory, or a distributed deployment on separate hosts. The test uses
trusted model writers, not measured HTTP write admission. B07 remains
partial and formal_verdict remains NOT_EVALUABLE.

The opt-in test only accepts an explicitly declared disposable loopback
fixture database using the ruxbase_app role and ruxbase_test database.
This is a defensive guard, not proof of host isolation. The tooling
checkout is distinct from the frozen application commit; independently
verify its source delta is test/tooling-only and record both revisions.
Do not point it at a forwarded/live database or run on production.

Conditional command reference, not authorized to execute on VPS:

    AUDIT10_DISPOSABLE_HOST=YES RUXBASE_AUDIT10_NETWORK_SSE_PROFILE=extended go test -count=1 -timeout 45m -json -run '^TestAudit10NetworkSSE$' ./tests/e2e

Provide the separately provisioned loopback fixture URL, capture raw JSONL,
test/package PASS, all window observations, exact revisions and telemetry.
No automatic startup, approval, merge, budget acceptance or VPS operation.

## Stage 04 — scoped real HTTP visibility/ACK diagnostic

TestAudit10VisibilityHTTP creates an explicitly provisioned capture fixture
with two tenants, two human principals per tenant, two independent app
instances/pools and 5,000 visible identifiers per principal (10,000 source
rows). Both nodes register the existing experimental router only for this
test. Two tenant drivers offer one pull/ACK cycle per second each, offset
by 500 ms. Before each cycle a deterministic primary-key replacement
changes the visible inventory without changing its cardinality. Each
pull must exactly match the expected sorted IDs and removals since that
principal's previous ACK; ACK is sent to the opposite node. The final
two cycles per tenant/window repeat ACK on the original node. All planned
cycles, source inventory and capture row count must reconcile. Samples
record HTTP latency and completion from the original scheduled offer
including churn and queueing. Drivers do not silently skip overdue cycles.

Smoke: two four-second windows, 16 cycles total, both PG17/18 and
ordinary/strict RLS explicitly verified by the app, race detector enabled.
Extended: three 600-second windows, 3,600 cycles and 1,800 seconds of
scheduled load per RLS mode/major. Streams reopen at each window boundary
because the fixed server lifetime is 15 minutes; no expiry or capacity
policy is modified during measured traffic. After measurement, negative
checks demonstrate cross-principal pull/ACK conflict, foreign-tenant
denial, simulated expiry rejection and quota saturation; expiry is forced
only in the disposable fixture after the measured workload.

This is a segmented loopback diagnostic, not formal B08. Same-tenant
churn occurs between requests rather than during pull/ACK, drivers are
serial per tenant, there is no uncontrolled network fault injection,
stream rollover is planned, and no independently attested run provenance
or full raw response inventory is provided. Actual sustained throughput,
latency budgets, capacity, host telemetry and continuous churn/retry
coverage remain subject to review. No claim of atomic revocation-to-wire
fencing, full-record sync or production readiness.

Conditional command reference only after execution gates:

    AUDIT10_DISPOSABLE_HOST=YES RUXBASE_AUDIT10_VISIBILITY_PROFILE=extended RUXBASE_RLS_STRICT=true go test -count=1 -timeout 45m -json -run '^TestAudit10VisibilityHTTP$' ./tests/e2e

Run the other RLS mode separately and supply only a verified disposable
loopback test database. Record exact application/tooling revisions,
raw samples, test/package pass, image/config and host telemetry.

## Stage 05 — bounded offline logical backup/restore diagnostic

TestAudit10ScopeABackupRestore uses the actual application CreateBackup and
RestoreBackupArchive entry points with pg_dump/pg_restore 18 against an
isolated PostgreSQL 17 or 18 fixture, 512 captured rows across two tenants,
one pending and one acknowledged manifest. A quiescent backup cut is
fingerprinted independently from source rows, journal rows and complete
manifest state before backup. A source write and ACK advancement after
backup are explicitly outside that cut. Restore targets a separate
disposable database and directory; exact restored state is checked before
repair, never treating post-cut writes as unexpected loss within the cut.

The test explicitly repairs only its known fixture while offline:
validate restored trigger identity; revoke default/role access to capture
objects (including function and sequence); rebind the exact old relation
OID to its restored relation; reset old transaction history and rotate
capture generation using the existing maintenance primitive. Bootstrap
in strict RLS, check restricted role privileges, rotate the external
epoch, reject prior stream/ACK, verify fresh visibility and ACK, and
verify capture after recovery. The test records archive size, backup
duration, time since backup completion and restore-to-reconciliation.
It never reuses a pre-restore MVCC snapshot or serves the unrepaired
database.

This is fixture-specific repair code, not a deployable restore
or automated fencing tool. The test deliberately has no production
deployment, live writes during dump, server failure or separate-host
restore. It does not establish an independent RPO/RTO budget, full
storage/receipt/legacy replay inventory, operator runbook for arbitrary
collections, or a formal B12 PASS. No claim of zero loss outside the
backup cut. Existing pg_dump omits privileges; manual repair must be
reviewed independently and cannot be assumed safe for a different
schema. Any mismatch fails; no automatic fallback or ACL weakening.

The short HTTP and SSE diagnostics are unchanged in scope. A prior
Strict RLS run received a delayed cluster live create after the expected
PB_RESYNC_REQUIRED frame. The replay regression now probes the same
persisted gap on a non-cluster reader; separate live fallback tests
remain. This is a test-isolation change, not evidence that a live
notification can never arrive after resync. Independent review must
consider the client contract before declaring this finding resolved.

## Stage 06 — storage and capacity fixture diagnostic

TestAudit10CapacityAccounting measures actual row counts, pg_table_size,
pg_indexes_size and pg_total_relation_size of seven fixed fixture relations
before growth, after each round, at manifest capacity and after cleanup.
The table component includes TOAST and auxiliary forks. WAL is the cluster-wide
insert LSN difference over the growth workload, including the synthetic
receipt inserts; it is not per-table WAL attribution or a durable byte-rate.
RSS is the Linux test process's sampled VmRSS maximum at nominal 10 ms
intervals with endpoint samples; it is neither an exact peak nor database
RSS nor a cgroup allocation measurement.

The smoke profile inserts 2,000 source rows and 2,000 synthetic receipts;
extended inserts 100,000 of each in ten rounds. Source capture uses actual
triggers. Synthetic receipt rows measure storage only; no delete receipt
retention or eviction is introduced. Synthetic internal visibility scopes
exercise 64 streams and two 5,000-ID payloads per stream. These ID sets
are synthetic (not an authorized source inventory or HTTP benchmark).
The 65th stream must be rejected. Expire two streams in the fixture,
verify cleanup limit enforcement, SKIP LOCKED behavior and exact removal
after release. Observe an actual blocking backend using pg_blocking_pids.
Rotate capture generation and remove exactly 1,000 journal rows with
the existing bounded owner maintenance API; reject an oversized request.
Verify source and receipt counts do not change. No vacuum/reclaim promise:
allocated relation sizes can remain high after DELETE.

The lock metric includes transaction setup and polling, not an exact
server-side lock-wait duration. No lifecycle policy is approved by this
test: receipts remain unbounded pending an owner-approved retry horizon
and safe idempotency policy; journal reset invalidates old generations;
manifest expiry is fixed at 15 minutes and cleanup is explicit. No
production retention, scheduled deletion, capacity SLO, or formal B13
acceptance. Actual sustained workload growth, PostgreSQL process/cgroup
memory, lock distributions, disk capacity under long-running load and
independent evidence review remain outstanding.

Conditional extended command after applicable execution gates:

    AUDIT10_DISPOSABLE_HOST=YES RUXBASE_AUDIT10_CAPACITY_PROFILE=extended go test -count=1 -timeout 5m -json -run '^TestAudit10CapacityAccounting$' ./tests/e2e

Only use the independently verified disposable loopback fixture database
and retain the complete raw output. The synthetic smoke CI matrix is
PG17/18 on hosted runners with the race detector.

## Stage 07 — integrated engineering audit, independent review pending

The application candidate remains frozen at 8283d8efc5bd34673616a92b9ab5699aa5304d24.
This tooling-only branch has separate identity. Do not merge the stacked
PR into the frozen candidate while independent review is pending.

Evidence audit findings and remediation in this increment:
- A distinct SHA256SUMS manifest alone did not prove distinct executions.
  Reject reuse of any exact raw test log (within or across invocations),
  overlapping invocation windows, and out-of-order test lifecycle events.
- The diagnostic rate was accepted as a positive number without checking its
  relationship to count and elapsed time. Cross-check each capture TPS and
  fanout throughput against count / elapsed, with a fixed tolerance for
  the recorded microsecond duration and three-decimal rate.
- Bind recognized diagnostic metric markers to output of the exact active
  root test, not merely to a package or arbitrary subtest's text. Reject
  unknown event actions, metrics outside the run/pass interval, missing
  package start and completion before the root test passes.
- Add negative tests for copied raw data in a newly sealed directory,
  inconsistent rate, misplaced metrics and invalid test completion order.

These are integrity checks, not cryptographic proof of independent
execution. Anyone able to rewrite raw logs and timestamps and reseal
files can fabricate internally consistent evidence. Trusted operator
provenance, independent reviewer verification and immutable artifact
retention remain mandatory. The comparator never returns formal PASS.

### Integrated evidence matrix (historical diagnostic results)

| Component | Evidence | Remaining prerequisite |
| --- | --- | --- |
| B02–B06 diagnostic comparator | Synthetic tests, optimized Python; application fixture diagnostic observations | Actual six extended invocations, approved budgets and independent provenance |
| B07 network SSE | [PG17/18 smoke](https://github.com/AbdullahZaher/ruxbase/actions/runs/47424719902) | Continuous offered-load/reconnect contract, raw delivery inventory and 30-minute workload; segmented extended fixture not executed |
| B08 visibility HTTP | [Four ordinary/strict smoke jobs](https://github.com/AbdullahZaher/ruxbase/actions/runs/47425641780) | Sustained workload, overlap/churn and fault recovery, independently replayable response inventory |
| B09 host resources | Synthetic and Linux smoke | Dedicated host time series, resource attribution and complete workload windows |
| B10/B11 recovery | Frozen candidate disposable CI | Approved runtime environment and formal trials |
| B12 logical restore | [PG17/18 fixture](https://github.com/AbdullahZaher/ruxbase/actions/runs/47427949994) | Reviewed offline repair procedure for arbitrary approved schemas, fixture size approval and real recovery drills |
| B13 capacity | [PG17/18 smoke](https://github.com/AbdullahZaher/ruxbase/actions/runs/47428956490) | Retention and capacity budgets, per-phase database memory, lock distributions, sustained growth and receipt policy |

This table links prior exact-run evidence, not a certification of the
current tooling revision. Recheck all exact-head workflows. The observed
post-resync live-frame ambiguity on PR #78 remains open for independent
review; test isolation on this branch does not change production behavior.

**Review gate:** independent reviewer must establish independence, verify
the complete tool-only delta and exact application/tooling identities,
classify outstanding findings, confirm the scope of each diagnostic, and
review negative fixtures and the candidate CI. A green job or synthetic
comparator exit 0 does not authorize a VPS campaign or formal qualification.
Budget approval, environment authorization and all remaining evidence
requirements still apply. No merge, M07-A retry, Stage E closure, W11-05
closure or production authorization follows from Stage 07.

## Stage 12 — owner lifecycle policy instrumentation (separate stacked delta)

Owner decision: [AUDIT10-SCOPE-A-LIFECYCLE-V1](https://github.com/AbdullahZaher/ruxbase/pull/78#issuecomment-7425167373);
complete policy [B12/B13 addendum](https://github.com/AbdullahZaher/ruxbase/pull/78#issuecomment-7425137735).
Frozen app and preceding harness remain unchanged. This delta is test-only;
no runtime quotas, automatic retention, receipt deletion, or authorization.

The existing restore test now has two explicit profiles: "1" (512-row hosted
smoke) and "lifecycle" (8,192 source/journal rows, 4,096 per tenant).
Both seed 128-byte titles, four distinct principals/two tenants, two pending
and two acknowledged streams, and synthetic legacy event/gap/receipt
sentinels. Compare all six table fingerprints before offline repair, verify
unchanged source/legacy/receipt inventory after repair and reject old
streams/ACKs and reconcile new manifests for every principal. Limit the
source database to 1 GiB and archive to 256 MiB; lock/statement timeouts
apply in the repair transaction. No actual production restore recipe is
established. The opt-in lifecycle profile has not been executed; the test
currently has a stricter four-minute overall context than the approved
15-minute restore ceiling, so timeout is diagnostic failure, not proof
of budget violation. Formal runs need separately reviewed timing controls.

Capacity checks apply the approved 100,000-row journal/receipt cap before
each growth batch; allocated relation/aggregate/database and logical payload
caps at measured phase boundaries; incremental cluster WAL cap at growth
rounds and after manifest/cleanup phases; warnings at policy thresholds.
Check exact fingerprints of source, receipts, active manifests and retained
journal after cleanup. No receipt is deleted. Cleanup has a 30-second
context, with two actual cleanup batches; journal reset uses transaction
local lock/statement timeouts. This does not yet implement SQL lock_timeout
on the separate manifest cleanup connection or per-stream byte projections;
the fixture limits are observed at phase boundaries, not continuously
enforced server quotas. Existing synthetic ID/receipt limitations remain.

Hosted CI runs only the small diagnostic profiles, plus row-cap boundary
tests; no extended profile or dedicated host execution authorized. Still
required: database/cgroup per-phase memory, retained WAL/slots and disk
time series, lock distributions and queues, full raw provenance and
independent review; B12/B13 formal acceptance remains NOT_EVALUABLE.

## Stage 13 — runtime instrumentation and capacity workflow repair

The capacity workflow is rebuilt from the previously passing workflow
because the Stage 12 YAML contained duplicated/truncated shell content
and did not launch a dedicated capacity job. Do not claim a Stage 12
capacity PASS. The new workflow runs the row-cap and counter parser unit
tests and checks the exact smoke observations, raw samples and inventory.

Only in the explicit disposable fixture, the runner resolves the pinned
database container PID to its host cgroup v2 directory. The test reads
memory.current, memory.peak, cpu.stat and memory.events without resetting
counters; separate read-only database connections sample own-database
backend activity, ungranted locks and oldest observed wait age, plus
cluster replication-slot counts and maximum restart-LSN lag. It records
raw observations with timestamps and phase summaries with endpoint
samples and nominal 100 ms sampling. A changed cgroup inode, missing
sample, counter regression, OOM increment or long sample gap fails.
The monitor is scoped to the database container, not an individual query.
The lifetime peak is not a phase-specific peak; the sampled maximum is
a lower bound, not a kernel-measured exact peak. The database snapshots
are not atomic with cgroup reads. Sampling itself adds overhead.

The workflow independently captures pg_ls_waldir() file lengths and
slot inventory before and after the test using the disposable container's
local administrative connection; no new production grants or role changes.
It verifies the same container/image/PID. These are WAL file lengths,
not filesystem allocated blocks or per-phase retained-WAL measurements;
LSN deltas and slot lag are distinct metrics. The deliberately contended
lock probe also records actual server wait age, not only host elapsed
time. A separate cleanup connection requests lock_timeout=2s and
statement_timeout=30s, while the existing reset retains its local
timeouts. No receipt deletion.

Remaining: independently validated identity and time series on the
authorized isolated host, sampled database/application memory for other
workloads, actual lock-duration distributions and application queue
depth, retained WAL and disk allocation time series, full B07/B08
evidence, and extended B12/B13 execution. Hosted diagnostic results
do not constitute formal qualification. No VPS or merge permission.

## Stage 14 — integrated runtime evidence validation

The Stage 13 capacity jobs on PG17/18 both failed in the cleanup
connection startup: URL-encoded spaces in the options parameter were
interpreted as literal plus signs (unrecognized "+lock_timeout").
Use separate PostgreSQL startup parameters and verify the effective
session values before maintenance. The earlier restore jobs passed;
do not count the failed capacity runs as successful.

Add monotonic per-phase offsets to raw runtime observations, preserve
wall timestamps and require zero OOM counters on the fresh container.
The separate Python validator consumes exact Go test JSONL; it verifies
test/package lifecycle, phase and relation coverage, unique fields,
sample order, clock agreement, memory and CPU counter consistency,
OOM, sampled lock/connection/slot cardinalities, and recomputes every
runtime phase summary. It recomputes the internal allocation sum and
warning/limit predicates, checks exact expected fixture row counts and
WAL ordering/limits, and cross-checks the terminal observation and
cleanup/inventory markers. It rejects manipulated summary values,
duplicate/missing samples or phases, OOM, clock jumps, incorrect
aggregates, excessive WAL and metrics outside the exact running test.
The negative fixtures run under normal and optimized Python in CI.

The hosted workflow compares before/after container identity, checks
WAL sidecars and seals raw JSONL, derived result and sidecars on success.
Failure artifacts are retained by the always-upload step. Sealing is
integrity only, not authenticated execution provenance; the Python
validator is an independently implemented algorithm, not an independent
A11 reviewer. It does not independently reconstruct row contents from
PostgreSQL, raw WAL file lists, or application queue depth; database
fingerprints and timeout observations are test assertions. Runtime
statistics are sampled, not exact wait-duration distributions or
phase-specific kernel peaks. No formal verdict can be returned by
this validator, even on successful extended fixtures. Keep B12/B13
formal qualification, VPS admission, A11 and production gates closed.

## Stage 15 — bounded evidence security audit

The preceding exact-head capacity jobs passed on PG17/18, including 11
synthetic validator tests in both Python modes and six checksum checks.
Full CI failed solely at gofmt in the restore principal struct. Correct
the formatting without changing its behavior.

This delta closes specific evidence-integrity gaps, not application
security findings. The raw validator now checks Go event timestamps,
phase order, process RSS phase coverage against monotonic sample windows,
the actual observed lock probe and release duration, exact registry and
empty legacy replay inventory for this fixture, database/relation size
consistency and logical payload inventory. Add negative tests for these
conditions. The sealed bundle verifier rejects extra/missing files,
symlinks, nonregular and oversized files, duplicate/invalid manifest
entries, checksum mismatch, wrong expected run/attempt/head/major/profile,
changed container identity, inconsistent WAL sidecars and a derived
report that differs from recomputation. Re-read bytes at the end.
The expected identity must come from trusted CI metadata or a separate
review record; supplying it from the bundle itself provides no proof
of origin. The workflow records Git HEAD, pinned image and run identity,
and uploads an isolated flat sealed directory plus the verification
report. SHA256 and internal consistency are not an authenticated
attestation. No verifier can prove that fabricated but internally
consistent raw telemetry originated from PostgreSQL.

Remaining formal gaps by criterion:
B01: independently replayable exact response and mutation inventories;
B02–B06: six authorized matched extended invocations and adjudication;
B07–B08: sustained network/HTTP workload, unexpected reconnect and
overlapping churn/fault recovery with exact inventory;
B09: dedicated host telemetry and application/DB resource attribution;
B10–B11: approved host recovery trials with explicit barriers;
B12: expanded restore profile, six trials, complete provenance and
review of fixture-specific repair; B13: extended capacity and continuous
disk/retained-WAL/queue metrics, exact database phase peaks not established.
The new checks do not change the owner-approved budgets or lifecycle
policy. All three independent application/harness/lifecycle verdicts and
independent budget review remain pending. No merge, VPS, receipt deletion,
production authorization or formal qualification.
