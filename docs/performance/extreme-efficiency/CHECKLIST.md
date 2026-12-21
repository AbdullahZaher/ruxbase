<!-- Source: owner execution pack revision 1.0 (sanitized). Task IDs and requirements are unchanged. Execution status is recorded in README.md. -->
# RUXBASE — EXTREME PERFORMANCE & RESOURCE EFFICIENCY
## Agent execution checklist — single phase / revision 1.0

**Initial state:** PROPOSED; all boxes intentionally unchecked. Refer to the plan as normative. This file is a new, isolated task list; do not replace existing incomplete repository task files. Work packages are not separate phases or releases.

**How to use:** For each task, append an evidence path, exact source SHA/tree, command and exit, UTC time, decision and reviewer where relevant. Tick only completed obligations with verified evidence. Where an optional task is unnecessary, record `NOT_APPLICABLE` plus reason and approval when material; `NOT_RUN`, `BLOCKED`, `FAILED`, and `REVERTED` are distinct from completed PASS. Do not mark a dependent gate PASS when a mandatory prerequisite is blocked. Do not mark a reverted experiment as an implemented improvement. Use one small commit (or documented no-code result) per causal slice; likely file paths are hints to verify, not mandates.

**Task status line template:** `ID | status | SHA/tree | evidence | command+exit | owner/reviewer | next step`.

## Final implementation closure — 2026-12-19

- Final HEAD after race fix: `d44de264cfa108c59d8e0b84fa0b1f31de5a8509` (tree `6ebe6e23781f62f7168c62eea7837fb6581f8a87`).
- Status: `ALL_ACTIONABLE_OPTIMIZATION_IMPLEMENTATION_COMPLETE`.
- Status: `IMPLEMENTATION_FREEZE_ESTABLISHED`.
- Remaining measurement ledger at that date: `1,619.60 seconds`. Current: `36.6 seconds` (see README.md).
- Router race: `IMPLEMENTED_AND_VALIDATED` (test-only fix in `d44de264`; 10 repeated `go test -count=10 -race ./tools/router` passes at `d44de264`; full PG17/PG18 suites pass at `1403d14f`).
- RLS/auth snapshot: `IMPLEMENTED_AND_VALIDATED` at `9a5c7797` (squash of the A11-accepted candidate `9d2f7793`, tree `f55b6390`); A11 integration equivalence `CONFIRMED_EQUIVALENT`. The earlier materialized-auth design is withdrawn. See README.md, final closure section.
- Durable realtime journal stamp removal: `REJECTED_FOR_CORRECTNESS_OR_SAFETY` because replay/recovery equivalence was not proven.
- Realtime fan-out snapshot reuse: `REJECTED_FOR_CORRECTNESS_OR_SAFETY` pending proof of lock, unsubscribe, and authorization refresh semantics.
- LAN/SUT and crash/scratch: `BLOCKED_WITH_EXPLICIT_REASON` by unavailable admission and `/scratch`; no ranked or production claims.

**Dependency ordering:** ADM -> MEAS -> DB/SEC -> WR/RT -> GO/CA/RES -> VAL. Code-only analysis may parallelize; shared files, SUT workloads and schema changes are serial. Gate G2 is recurring per retained slice rather than a separate phase.

---

## WP00 — Admission and reproducible measurement (before any engine edit)

### ADM01 — Owner approval and execution scope (S; no code)
Dependencies: none. Read plan and project policy.
- [ ] Owner authorizes exact new engine branch, optional benchmark tooling branch, new 1,800 s ceiling and metadata scope; prior budget unchanged.
- [ ] Record prohibited actions and owner-only operations; declare explicit optional competitive/VPS addendum disabled by default.
- [ ] Verification: signed/recorded owner directive and plan hash in ADMISSION, not implied from file creation.

### ADM02 — Verify current repository and policies (S)
Dependencies: ADM01. Touch: worktree metadata only.
- [ ] Resolve actual owner/remote, origin/main SHA/tree, active PRs and AGENTS.md/CI/test conventions for both repos.
- [ ] Confirm current worktrees and prior branch state without changing them.
- [ ] Verification: git status, worktree list, log and remote evidence; no forced update or secret URL in public output.

### ADM03 — Reconcile preceding engine candidate (S)
Dependencies: ADM02. Touch: evidence only.
- [ ] Resolve 8039d91a, 57ebb31d5ae06abf872c12384b88c887dba8f0bf and corresponding full trees; determine whether reviewed count fix is integrated.
- [ ] Resolve per-block baseline/candidate immutable image identity ambiguity (E08); verify prior raw manifests/receipt sources, not tags.
- [ ] Verification: owner-approved base decision and exact Git ancestry/delta, prior evidence confidence declared. If old evidence unavailable, do not inherit performance claim.

### ADM04 — Reconcile previous mutation evidence and review (S)
Dependencies: ADM03.
- [ ] Confirm all prior Mixed warm-up/measured mutation counts, persisted/restored and fixture checks (E07); distinguish backup/restore from fixture restoration.
- [ ] Read prior review and skipped-test matrix, rejected journal design and budget ledger; record missing evidence.
- [ ] Verification: reconciliation report with hashes, immutable historical files, explicit partial/blocked disposition rather than fabricated success.

### ADM05 — Create isolated worktree (S)
Dependencies: ADM03, ADM04.
- [ ] Create or resume verified `perf/extreme-performance-efficiency` on approved exact base. Resolve intended repo docs folder; no overwrite previous tasks.
- [ ] If tooling needs changes, independently branch `feat/extreme-performance-validation` on verified harness base; no engine edits there.
- [ ] Verification: branch/base/head/tree/clean status; main and existing PR branches untouched; no push without permission.

### ADM06 — Resolve lab identity and network (S)
Dependencies: ADM05.
- [ ] Verify dedicated LAN SUT, trusted SSH host key, direct private address, generator source/interface/route; never ambiguous SSH alias or public VPS.
- [ ] Read current listeners, authorized owner firewall read-back, UFW/Docker containment. No secret/public LAN literal committed.
- [ ] Verification: host identity + routing + actual port/containment receipt; no DB/admin/profiler exposure. Any unavailable privileged proof blocks load.

### ADM07 — Verify aggregate resources and toolchain (M)
Dependencies: ADM06. Touch: private config.
- [ ] Confirm actual parent slice cpu.max=500000 100000, memory.max=6442450944, memory.swap.max=0; verify child membership and limits after authorized start, no unrelated workloads.
- [ ] Verify fixed hardware/OS/governor, pinned source/bases/dependencies, PG17/18 matrix and k6 identity; no hidden unapproved downloads or host edits.
- [ ] Verification: kernel-level actual cgroups, full immutable image/architecture/source identities, headroom and no throttling/swap/OOM at admission.

### ADM08 — Validate canonical fixture and rollback path (M)
Dependencies: ADM07.
- [ ] Confirm verified 200,700-row medium seed42 manifest, persisted counts/digests, identity mapping and ordinary/foreign/anonymous controls.
- [ ] Record rollback/switch with compatible schema or separate verified disposable data copies; preserve historical volumes.
- [ ] Verification: pre-verification receipt and clean stop/switch proof without data removal; private credentials 0600.

### MEAS01 — Freeze measurement definitions (S)
Dependencies: ADM08. Touch: private measurement contract.
- [ ] Pin original Read100/Query100/Mixed10 rates and 10s warm-up + 10s measured, 80/20 Mixed, required SLO, pair ordering/tolerances and abort conditions.
- [ ] Declare optional capacity rates, event/connection contract and blocked cells before execution; no post-result threshold changes.
- [ ] Verification: METRIC-CONTRACT hash with all denominators and identity fields, approved budget JSON and ledger initial state.

### MEAS02 — Validate harness and parent counters (M)
Dependencies: MEAS01. Likely: local_lan_runner, parent_cgroup, method_summary, existing tests (bench repo only).
- [ ] Verify PER_METHOD_PARENT_V1 or successor in production call path: per-method count/max, rates/SLO, exact finite offers, raw parent samples/clock bracket, aggregate CPU/memory, limits, OOM/throttle/swap.
- [ ] Negative controls refuse wrong/missing/misaligned samples, wrong host, lost/invalid iterations, missing restore verdict, non-LAN ranking and false exit zero.
- [ ] Verification: focused Linux/host tests, real runner receipts, historical validators still work without rewriting files.

### MEAS03 — Enforce run budget / evidence lifecycle (M)
Dependencies: MEAS01, MEAS02. Likely: trial driver + tests and ledger.
- [ ] Implement/verify atomic reservation of whole planned window + restore reserve, watchdog with actual timeout and safe stop, append-only usage including failed runs.
- [ ] Preserve raw receipt on failure, exact actual exit, unique directory, mode 0700/0600, sealed manifest; stop/cleanup and post-integrity in failure path.
- [ ] Verification: deliberate artificial over-budget, timeout, receipt collision and restore failure controls fail closed; no real workload during validator tests.

### MEAS04 — Real k6 integration rehearsal (S)
Dependencies: MEAS02, MEAS03. Bucket REHEARSAL.
- [ ] Use existing pinned k6; bounded stub and approved real stack rehearsal, per-method output and actual cgroup window. Labels STUB/TUNNEL not LAN.
- [ ] Verify exact write attempts/persist/restore and source identity; shared admission before any LAN publish.
- [ ] Verification: real receipts + manifests; no claim from non-LAN; actual budget charge.

### MEAS05 — Establish fresh matched baseline (M)
Dependencies: MEAS04. Bucket FRESH_BASELINE (3 modes x 3 reps x 20 s).
- [ ] Verify host and generator headroom, same app/DB limits, firmware/OS/governor/settings, fixture and ordinary authorization; build exact approved source.
- [ ] Run prescribed baseline, preserve all failures and raw k6 distributions/per-method + SUT samples, pre/post fixture and mixed restore.
- [ ] Verification: BASELINE-REPORT from raw files with medians/ranges and exact identity; diagnostic label, zero false success.

### MEAS06 — Prioritize causal experiments (S)
Dependencies: MEAS05.
- [ ] Trace record/query/runtime/realtime actual code with file:line and source SHA; separate prior observations, measured causes and hypotheses.
- [ ] Allocate ATTRIBUTION and ISOLATED_FIX buckets before executing, reserve final pairs and safety; risk-first schedule.
- [ ] Verification: attribution experiment table with primary metric, controls, halt conditions, expected change and evidence. No engine edits before G1.

### G1 — Baseline and admission gate
- [ ] G0 approval complete (ADM01–08); branch identity valid, historical discrepancy explicitly reconciled or blocked.
- [ ] MEAS01–06 complete: budget/receipts, real rehearsal, fresh LAN baseline; no safety blockers.
- [ ] Failure path tests demonstrate fail-closed; metric contract and available budget recorded.
- [ ] Gate decision recorded; no routine approval request after owner authorizes unless genuine safety/scope/budget issue.

---

## WP01 — PostgreSQL execution efficiency

### DB01 — Count/page SQL attribution (S/M)
Dependencies: G1, SEC01 for actual role proof. Likely: tools/search/provider.go, apis/record_crud.go, core/record_field_resolver.go. ATTRIBUTION budget.
- [ ] Capture sanitized count/page statements, exact predicate/order/limit and statement counts/waits under actual runtime role.
- [ ] Compare COUNT DISTINCT vs proven-safe COUNT* and skipTotal only in separate diagnostic; identify cost vs RLS.
- [ ] Verification: EXPLAIN ANALYZE BUFFERS (disposable reads), pg stats if available, normalized SQL/span evidence; no workload shortcut.

### DB02 — Preserve previous guarded count optimization (M)
Dependencies: DB01, ADM03.
- [ ] Read actual fast path and fallback; carry prior reviewed delta only if chosen base lacks it and owner approved, no unrelated cherry-pick.
- [ ] Red/green tests for sole PK vs nullable/unkeyed/composite/join/view/inherited/partition, empty/filter/pagination and catalog failures.
- [ ] Verification: PG17+18 correct cardinality and API statuses; same policies, count defaults and response contract; exact regression logs.

### DB03 — Remove confirmed redundant SQL work (M)
Dependencies: DB01, DB02, SEC02 if policy affected.
- [ ] Prove any duplicate page/count/plan/enrichment query is redundant for all supported inputs; no race-sensitive authorization refetch removal.
- [ ] Differential old/new results across ordering/ties, relation/nested predicate, page boundaries and denied scopes.
- [ ] Verification: causal A/B within ISOLATED_FIX bucket, statement/CPU reduction beyond noise, keep/revert recorded.

### DB04 — Targeted index and migration (M)
Dependencies: DB01.
- [ ] Only if plan proves cost, propose minimal index using actual predicates/order and existing schema/migration conventions; do not add benchmark-only index.
- [ ] Evaluate before/after plans and write/WAL overhead, size, lock and migration/rollback/forward-fix. No unsafe DDL on existing data.
- [ ] Verification: PG17/18 migration and fixture integrity, measured query benefit and write regression guard; omit/revert if unjustified.

### DB05 — Query slice review (S)
Dependencies: DB02–04.
- [ ] Record current exact query contract and proof, prior savings preserved.
- [ ] Keep only justified improvements; document alternative rejected.
- [ ] Verification: focused search/api tests and ledger; reviewer/security approval if policy changed (WP02).

### DB gate
- [ ] Exact totals unchanged for valid/security cases; fallback proven.
- [ ] Query CPU savings validated on approved base and no hidden skipTotal/role change.
- [ ] All kept patches have causal evidence and PG17/18 logs.

---

## WP02 — Authorization & RLS efficiency (security-critical)

### SEC01 — Resolve runtime role discrepancy (S/M)
Dependencies: G1. ATTRIBUTION budget.
- [ ] Attest actual per-request DB role/session/transaction, tenant context, policy definitions, RLS/force-RLS/grants, not assumed admin role.
- [ ] Reproduce ~225ms restricted count case with actual context; compare identical plans/counts, record source of discrepancy or unknown.
- [ ] Verification: role/context matrix and safe sanitized diagnostic proof; no security bypass or real credentials. Unexplained critical discrepancy blocks security claim.

### SEC02 — Attribute policy overhead (S)
Dependencies: SEC01.
- [ ] Record SQL plan loops/rows/buffers for correlated predicates and count vs list; compare all equivalent role conditions.
- [ ] Rank candidate improvements; isolate DISTINCT/metadata/actual policy cost.
- [ ] Verification: diagnostic report with proof or unproven flag, no proposed rewrite based solely on guess.

### SEC03 — Semantic equivalence design (M)
Dependencies: SEC02.
- [ ] Define policy invariants for NULL, nested relation, cross-tenant, anonymous/public, ownership, admin and role revocation; compare new/old SQL truth and error semantics.
- [ ] Identify transaction/DDL/TOCTOU risks and pool-reset rules, document no privilege changes or security-definer escalation.
- [ ] Verification: independent read-only security design review or BLOCKED; no change yet.

### SEC04 — Red/green policy differential tests (M)
Dependencies: SEC03. Likely: existing RLS/model/api tests.
- [ ] Test same record visibility, exact totals and denial outcomes across roles, tenant membership revoke, rule/schema changes, malformed filter, concurrent race and rollback.
- [ ] Test pooled session reset on return/error/cancel/rollback and repeated identities; negative control must catch leakage.
- [ ] Verification: observed red on actual introduced defect/guard removal and green baseline/reference, PG17/18; no weakening of tests.

### SEC05 — Safe minimal RLS optimization (M)
Dependencies: SEC04.
- [ ] Implement only proven equivalent set-oriented/query/index improvement; no new grants, no policy removal, no permission cache or stale state.
- [ ] Compare actual runtime role performance and content against reference; keep only if measured benefit.
- [ ] Verification: focused tests PG17/18, race/TOCTOU outcomes, negative auth, no leakage and improvement beyond variance.

### SEC06 — Independent security delta review (S)
Dependencies: SEC05 or documented no-safe-fix.
- [ ] Reviewer independent of implementers examines exact diff and test data; resolve Critical/Important or revert.
- [ ] Record limitations: if actual role equivalence not proven, stop security-contract promotion.
- [ ] Verification: REVIEW record exact SHA/tree plus kept/reverted decision, no owner-silent acceptance.

### SEC gate
- [ ] Runtime role proof, unchanged grants, exact policy semantics and immediate revocation proven.
- [ ] No cross-tenant leak, privilege widening or race regression in every required case.
- [ ] Unsafe/uncertain rewrite reverted; retained candidate safe, outstanding performance target honestly marked.

---

## WP03 — Durable write path (highest-risk, no async shortcut)

### WR01 — Trace actual PATCH path (S)
Dependencies: G1, SEC01. ATTRIBUTION.
- [ ] Map update handler access/refetch, modifiers, relation checks, hooks/app.Save, capture trigger, commit, journal wake/stamp and response.
- [ ] Capture stage latency/SQL counts/commit waits and actual role; verify 2 WAL fsyncs attribution or mark unconfirmed.
- [ ] Verification: source references and sanitized measurements, restore count/digest proof after each probe.

### WR02 — Separate write/storage/spacing cost (S)
Dependencies: WR01.
- [ ] Compare bare committed vs rolled-back UPDATE on disposable data and API PATCH at predeclared matched 2/s and/or 10/s spacing within budget.
- [ ] Account asynchronous logs/jobs and background activity; no idle subtraction if misaligned; no governor/storage config change.
- [ ] Verification: commit/fsync timing and count evidence, not inference of CPU wakeup cause; fixture restored.

### WR03 — Freeze Audit10 watermark contract (M)
Dependencies: WR01.
- [ ] Document record transaction, after-commit observation semantics, time basis and visibility, ack/replay/cleanup ordering, bounded backlog.
- [ ] Reproduce prior removal-of-stamp failure scenario or preserve the documented negative test; assess alternatives A–D in plan.
- [ ] Verification: state/race/crash transition design reviewed independently; unresolved equivalence blocks risky implementation.

### WR04 — Crash/recovery red tests (M)
Dependencies: WR03.
- [ ] Test crash before record commit, after commit before stamp, around stamp commit, after commit before ACK, DB reconnect/restart, rolled-back update.
- [ ] Prove no acknowledged data lost and expected events/records consistent after recovery; exact existing strict watermark semantics.
- [ ] Verification: PG17/18 actual fault harness on disposable environment; owner-only /scratch setup requested if required, no fake pass or generic unit substitute.

### WR05 — Replay/backlog and multi-node red tests (M)
Dependencies: WR03.
- [ ] Fail on unobserved rows exceeding replay bound/resync regression; test cursor, duplicate/retry, ordering, cleanup, multiple writers.
- [ ] Verify owner/foreign subscribers, revocation and disconnect/replay; multi-node when journal/cluster path touched.
- [ ] Verification: observed red on rejected prior design/guard removal, positive controls and bounded stable behavior.

### WR06 — Implement minimal safe write improvement (M)
Dependencies: WR04, WR05, SEC04 if auth path touched.
- [ ] Only if safe, remove redundant transaction/round trip while preserving exact Audit10 durable semantics; otherwise retain stamp and optimize proven non-security waste.
- [ ] Preserve access-checked refetch unless race-safe equivalent proof; modifiers, hooks, validation, response and forbidden outcomes unchanged.
- [ ] Verification: tests PG17/18, crash and cluster regressions, no shorter ACK by durability trade-off. Otherwise revert exact change.

### WR07 — Measure write slice and rollback (M)
Dependencies: WR06.
- [ ] Measure API PATCH p95/p99, fsync/transaction count, mixed GET/PATCH rate and goodput, storage timing; check write persistence/restore.
- [ ] Migration/update compatibility proven; use independent fixture copies when incompatible, not unverified downgrade of live schema.
- [ ] Verification: ISOLATED_FIX evidence beyond noise; no security/recovery regression; retain or revert documented.

### WR08 — Recovery review and disposition (S)
Dependencies: WR07 or WR03 no-safe-change.
- [ ] Independent reviewer verifies exact state machine, tests, old/new recovery behaviors including prior replay limit finding.
- [ ] Resolve all Critical/Important; if unsafe, keep exact previous durable behavior, classify missed Mixed target honestly.
- [ ] Verification: REVIEW entry, no relaxed Audit10 default, preserved benchmark and fixture evidence.

### WR gate
- [ ] Correctly classified two-fsync cause; no claim that earlier timestamp or async stamp is automatically equivalent.
- [ ] Real crash/multi-node proof for changed contract; if unavailable, risky patch absent from retained candidate.
- [ ] Every kept mutation change has security, response, durability and restore evidence.

---

## WP04 — Realtime efficiency

### RT01 — Journal access plan (S)
Dependencies: G1, WR03 for journal changes.
- [ ] Identify actual lookup/ordering predicates and index coverage, profile current and representative synthetic backlog size within budget.
- [ ] Explain scan/loop/cost and candidate minimal index; distinguish small current impact from measured scaling.
- [ ] Verification: sanitized plans and real statement counts; no unapproved new fixture outside budget.

### RT02 — Safe index/lookup optimization (M)
Dependencies: RT01.
- [ ] Minimal existing journal access optimization only if measured; preserve watermark, cursor, cleanup ordering.
- [ ] Test migration/rollback/locking, PG17/18, size/write amplification and cleanup.
- [ ] Verification: plan improvement and mutation overhead acceptable; fixture/replay tests green; revert if neutral/worse.

### RT03 — Profile fan-out/serialization/queues (S)
Dependencies: G1.
- [ ] Separate idle connected sessions from active owed events, measure allocations, serialization, wakeups, locks and queue growth.
- [ ] Trace subscription/permission decisions and payload identity; identify pure duplicate work.
- [ ] Verification: budgeted profile evidence, no claim from empty connections.

### RT04 — Safe realtime runtime change (M)
Dependencies: RT03, SEC04.
- [ ] Optimize only proven redundant fan-out/enrichment/serialization work; preserve per-subscriber authorization and existing backpressure/disconnect behavior.
- [ ] Test owner/foreign, reconnect, revocation, slow consumer, ordering/duplicate/replay, no cached restricted content.
- [ ] Verification: focused and multi-node tests as applicable, measured delivery+resource benefit or revert.

### RT05 — Realtime guard / diagnostic harness (M)
Dependencies: RT04 or no-safe-fix, MEAS02.
- [ ] Verify existing equivalent auth/realtime workload contract, actual connected/subscribed/owed/delivered counts, lag/tail and cleanup.
- [ ] If unsupported, record NOT_RUN_HARNESS_PENDING; no fabricated equivalent.
- [ ] Verification: real bounded smoke only if AUTH_REALTIME bucket allows, zero unauthorized delivery; no capacity claim from an unqualified short window.

### RT gate
- [ ] No journal visibility/recovery semantic regressions, no uncontrolled backlog or cross-tenant fan-out.
- [ ] Journal and realtime changes independently reviewed; no empty-ack/raw PATCH comparisons as equivalence.

---

## WP05 — Go runtime efficiency

### GO01 — Profile representative hot paths (S)
Dependencies: G1. ATTRIBUTION.
- [ ] Inspect existing pprof wrapper/tool and supported Go version; use private diagnostics or offline tests, no public endpoint.
- [ ] Collect prioritized CPU + heap/alloc and lock/trace profiles separately to avoid overhead interaction.
- [ ] Verification: symbol/source attribution and profile conditions; unprofiled runs reserved for acceptance.

### GO02 — Focused performance microbench tests (M)
Dependencies: GO01.
- [ ] Write benchmarks for measured hot code with representative input, ReportAllocs and repeatable command/parameters.
- [ ] Baseline ns/op, B/op, allocs/op, existing behavioral tests; no unrealistic tiny benchmark used as end-to-end claim.
- [ ] Verification: tests and repeated microbench distributions, explicit workload context.

### GO03 — Low-risk allocations / serialization (M)
Dependencies: GO02.
- [ ] Reduce proven repeated conversions/copies or unnecessary allocation; preserve exact output semantics and error paths.
- [ ] Test aliasing, concurrent reuse, secret-buffer leakage, large input and cancellation; reject unbounded pool.
- [ ] Verification: race tests and repeatable microbench plus admitted request-level benefit; keep/revert.

### GO04 — Lock/contention/GC efficiency (M)
Dependencies: GO01, GO02.
- [ ] Optimize measured critical section or unnecessary work; don't change transaction/auth order or silently adjust runtime knobs.
- [ ] Test concurrent workloads, lifecycle, cancels and error cleanup.
- [ ] Verification: profile and isolated A/B evidence, no tail/memory regression; revert if noisy/neutral.

### GO05 — Runtime slice review (S)
Dependencies: GO03, GO04.
- [ ] Heap, goroutine, CPU/op and latency proof with nonprofiled windows; no profiler exposed in release.
- [ ] Record removed alternatives and regression tests.
- [ ] Verification: focused Go race/behavior tests, evidence-linked keep/revert ledger.

---

## WP06 — Bounded immutable metadata reuse

### CA01 — Confirm need and permitted scope (S)
Dependencies: GO01, ADM01.
- [ ] Owner explicitly permits this narrow immutable metadata improvement; profile shows significant repetitive pure work.
- [ ] Inspect current cache/compiled metadata, prefer request-local reduction; no new distributed service/result/permission cache.
- [ ] Verification: benefit hypothesis with target metric and authority; NOT_APPLICABLE if cheap/no justification.

### CA02 — Design keys and invalidation (M)
Dependencies: CA01, SEC03 if policy syntax involved.
- [ ] Document complete structural key, revision/eviction bounds, concurrency/coalescing and invalidation on schema/policy changes/rollback.
- [ ] Prohibit cached allow/deny/tenant result sets; evaluate runtime auth afresh.
- [ ] Verification: design and negative tests for stale revision, collision, change and tenant separation.

### CA03 — Implement minimal bounded reuse (M)
Dependencies: CA02.
- [ ] Use existing immutable compiled structures or minimal equivalent optimization, no stale fallback, bounded entries/bytes.
- [ ] Test concurrent revoke/schema alteration, invalidation, memory eviction, race and failure cleanup.
- [ ] Verification: red-green and focused PG/Go tests, same output and immediate access semantics.

### CA04 — Measure cold/warm cost (S)
Dependencies: CA03.
- [ ] Compare cold-to-cold and warm-to-warm, record key reuse and memory peak.
- [ ] Keep only material repeatable improvement with acceptable memory; otherwise revert.
- [ ] Verification: ledger and independent security/code review, no hidden warm cache comparison.

---

## WP07 — Resource efficiency and overload control

### RES01 — Resource attribution (S)
Dependencies: G1, GO01.
- [ ] Actual app/DB/worker activity, parent CPU/op/memory, wait, WAL/logging and event backlog; separate background overhead.
- [ ] Distinguish mean, sample peak, counter delta and sampling uncertainty; no sum-of-peaks claim.
- [ ] Verification: real counters/role/placement and timestamped probes.

### RES02 — Pool/connection waits (M)
Dependencies: RES01, SEC04.
- [ ] Measure pool waits/occupancy/lifetime/transactions and leaks; only optimize proven waste.
- [ ] Test connection reuse context reset, timeout, cancel and rollback; no blanket increase/max connections.
- [ ] Verification: DB and app A/B, no RLS/role leakage or memory/tail regression.

### RES03 — Background work and cleanup (M)
Dependencies: RES01.
- [ ] Identify avoidable timer/log/worker duplication, optimize without changing audit/job/realtime durability or behavior.
- [ ] Test cancel/stop/error and no lingering goroutines/sockets/transactions/queue growth.
- [ ] Verification: actual metrics, functional regression and durable event proof; no changed audit delivery.

### RES04 — Backpressure and bounded resource regressions (M)
Dependencies: RES02, RES03, RT04 if touched.
- [ ] Preserve existing overload statuses and policy; test bounded resource cleanup and no unbounded growth.
- [ ] Fail closed on invalid evidence, pressure/OOM/swap; no hidden dropped work.
- [ ] Verification: targeted stress unit/regression and bounded admitted capacity data only within budget.

### RES05 — Stable regression controls (S/M)
Dependencies: RES04.
- [ ] Add deterministic correctness/performance guard tests as justified; controlled runner budgets, no flaky arbitrary latency assertions on shared CI.
- [ ] Preserve benchmark driver/config contracts and historical evidence; no changes to official qualification scopes.
- [ ] Verification: negative guard tests, evidence output and actual CI-relevant command results.

### G2 — Retained change gate (repeat after each slice and once collectively)
- [ ] Read exact diff, observed meaningful red/green tests, build/focused regression and causal evidence beyond noise.
- [ ] Review critical auth/recovery changes, no unresolved Important/Critical; revert unsafe/neutral experimental edits, retain raw evidence.
- [ ] Every kept patch has a distinct commit with full source tree/ledger and rollback notes; drop introduced complexity without benefit.
- [ ] Check current budget balance before any additional trial; preserve final pair budget and safety reserve.

---

## WP08 — Final matched validation, capacity, freeze

### VAL01 — Freeze candidate and prepare images (M)

> **Status 2026-12-20: PARTIAL (local).** Candidate `97a43948` is frozen and verified locally (exact SHA and tree, clean tracked worktree). No LAN images were built and no remote source bundle was produced.
Dependencies: G2.
- [ ] Exact final A/B immutable source/image/tree identities, deterministic build inputs, toolchain/config and safe migration/switch strategy verified.
- [ ] Check clean worktree, no secret/public address/interface in commits, no untracked artifacts in build context.
- [ ] Verification: image revision labels + immutable IDs + source bundle/tree checks, no edits after freeze without revalidation.

### VAL02 — Final independent pre-run safety review (S)

> **Status 2026-12-20: PARTIAL.** The owner-appointed independent A11 reviewer accepted `97a43948` with documentation conditions (see README.md). The harness admission review for a LAN campaign is not done.
Dependencies: VAL01.
- [ ] Targeted reviewer verifies high-risk retained auth/realtime/count/migration changes and harness admission against exact SHA/tree.
- [ ] No unresolved Critical/Important, all mandatory crash/contract regressions green or risky change reverted.
- [ ] Verification: review record with independent provenance, not self-review or GitHub approval claim.

### VAL03 — Execute paired 30-trial campaign (L operational; no code)

> **Status 2026-12-20: BLOCKED.** Owner authorization for live LAN load was not granted, and the approved LAN SUT was unreachable earlier (ICMP and TCP/22 failed). No paired trials were run.
Dependencies: VAL02, MEAS03. FINAL_PAIRED bucket 600 s.
- [ ] Reserve entire declared workload/teardown, alternate AB/BA five pairs, 3 modes/side; each 10 s warm-up + 10 s measured.
- [ ] Per block actual image, parent slice limits/membership, generator headroom, authorization, canonical persisted integrity before/after, all mixed writes restored.
- [ ] Verification: 30 measured receipts including failures, raw summaries and manifests; true exit codes and watchdog, exact switch order and budget. Stop and preserve evidence on failed guard.

### VAL04 — Analyze paired evidence (S/M)

> **Status 2026-12-20: NOT RUN.** Depends on VAL03. Local matched evidence (`e9931c3a`, loopback, not ranked) is diagnostic only and is not a paired-trial analysis.
Dependencies: VAL03.
- [ ] Recompute metrics from raw identical definitions: per-pair values, medians, ranges/worst, method tails, SLO goodput, parent CPU/memory and counts.
- [ ] Check all hard guards and targets vs predeclared contract, no missing-pair success, no claim within noise, no percentage without denominator.
- [ ] Verification: A/B comparison table and manifest, explicit unmet/stretch/invalid/not-run labels.

### VAL05 — Short-window capacity ladders (L operational)

> **Status 2026-12-20: BLOCKED.** Depends on VAL04 and LAN access. No capacity ladder was run; no user-count claim is made.
Dependencies: VAL04 with integrity/contract intact. CAPACITY 420 s.
- [ ] Predeclared Read/Query/Mixed ladder; stop mode at first failed cell, shared safety failure aborts. No change of workload/rate after data.
- [ ] At most two extra confirmation windows per mode at highest safe passing rate; no automatic retries.
- [ ] Verification: exact goodput/latency/error/parent limits and integrity, observed/confirmed rate distinction, no user count claim from throughput alone.

### VAL06 — Auth/realtime and optional competitor cohorts (L operational)

> **Status 2026-12-20: NOT RUN.** No LAN cohort was authorized. No competitor addendum was approved. Local realtime fan-out and Audit10 smoke profiles are not substitutes for these cohorts.
Dependencies: VAL04, RT05, explicit optional authority. AUTH_REALTIME 120 s; competitive addendum not included.
- [ ] Run only qualified equivalent existing harness within allocated budget; report blocked/pending/nonequivalent and avoid rankings without matched evidence.
- [ ] Competitors only when owner approves separate bounded addendum, pinned sources and equal resource/operation/security/durability; Appwrite blocked, PocketBase excluded, no retune.
- [ ] Verification: per-cell plan/receipt, delivered SSE/owed and actual connections if applicable, no extrapolated concurrency, honest limitations.

### VAL07 — Full regression matrix and exact final review (M/L)

> **Status 2026-12-20: PARTIAL.** Local matrix passed at `97a43948`: build, vet, gofmt, lint, SQL pattern check, full PG18 and PG17 suites (6800 pass, 16 skip, 0 fail each), `-race` auth and realtime, SDK (28/28), Audit10 smoke profiles and backup restore. A11: `ACCEPT_WITH_CONDITIONS`. Capacity smoke is BLOCKED (no Linux cgroup v2 on the host); crash and WAL streaming checks were not run.
Dependencies: VAL04–06 dispositions.
- [ ] Run repo-required build/vet/lint/SQL/gofmt, PG17/18, relevant auth/RLS/CRUD/migration/crash/realtime/multinode, SDK/e2e/acceptance as applicable; Linux authoritative harness, Mac known failures tagged. Capture skips explicitly, never mark not-run as pass.
- [ ] Independent A11 exact final SHA/tree review including harness, source lock, all raw evidence and budget; resolve Critical/Important or BLOCKED. Changed final candidate requires revalidation or withheld verdict.
- [ ] Verification: TEST-MATRIX + REVIEW, local vs remote CI separate; fully green required remote CI only if run/authorized, otherwise partial not ready.

### VAL08 — Seal evidence, cleanup and final freeze (S/M)

> **Status 2026-12-20: PARTIAL (local).** Local evidence is sealed with SHA-256 sums. Test fixture databases were cleaned on both servers. No LAN or host cleanup applies.
Dependencies: VAL07.
- [ ] Stop owned processes, restore agreed safe stack state/verified image and data, preserve volumes; root-owner rollback only after no public listener. Record host state and owner actions.
- [ ] Seal and verify private artifacts and sanitized report hashes; classify READY / PARTIAL_SUCCESS / BLOCKED and diagnostic/ranked/production flags per plan.
- [ ] Present exact commits/tree, before/after table including failed attempts, improvement/variance, residuals and unresolved targets; owner chooses push/merge (none automatic).
- [ ] Verification: SHA256SUMS proof, clean git state, final independent review/CI state and finite budget; do not start another phase.

---

## G5 final acceptance checklist — do not conflate partial with full

> **Status 2026-12-20: NOT MET.** Paired LAN campaign, capacity and auth/realtime cohorts were not performed. Independent A11 accepted `97a43948` with documentation conditions. The local engineering validation at `97a43948` is complete, and the verdict stays `EXTREME_PERFORMANCE_PARTIAL_SUCCESS`.

- [ ] Approved base/candidate/harness trees and actual runtime identities match every trial.
- [ ] Scoped branch and no secret or unapproved repo/host changes.
- [ ] Exact workload/fixture/auth/restore evidence, 30 paired trials recorded and no mandatory safety failures.
- [ ] Read P95 <=1.20 ms and Query P95 <=2.60 ms at original load; Mixed P95 <=20 ms, P99 <=50 ms; per-window SLO >=99% as frozen.
- [ ] Prior count savings preserved; additional query CPU improvement when justified; no material repeated regression elsewhere.
- [ ] All hard security, durability, recovery, migration and data integrity gates satisfied; required crash/multi-node proof if changed.
- [ ] Approved capacity targets observed AND confirmed under same limits, not merely offered; resource evidence complete.
- [ ] All required tests and independent review of exact final candidate pass; remote CI only asserted if verified.
- [ ] Mandatory budget and wall-clock limits respected, no unauthorized retries or addenda, failed artifacts retained.
- [ ] Optional blocked Auth/Realtime/competitor cells explicit; no comparative claim from diagnostic/historical/non-equivalent evidence.
- [ ] Residuals and owner approval requirements recorded, safe cleanup complete, final verdict honest.
- [ ] No new features, no production certification, no auto push/merge. END.

## Execution progress log (append as work proceeds)
| ID | Status | SHA / tree | Evidence | Exit / time (UTC) | Owner or reviewer | Notes |
|---|---|---|---|---|---|---|
| ADM01 | PROPOSED | — | — | — | Owner | Await kickoff authorization |
| ADM02 | DONE | `57ebb31d` / `ab033786...` | private run root `EXTREME-20261218T201638Z` | 2026-12-18T20:16Z | Owner directive | Pack read; hashes verified; admission saved; base reconciled to `origin/main` + reviewed count carry. |
| WP00 | DONE (docs) | docs-only | `docs/performance/extreme-efficiency/` | 2026-12-18T20:30Z | — | Sanitized plan/checklist/budget/status saved; no public manifest entry. |
| WP02 | BLOCKED | `57ebb31d` | private `baseline/BASELINE-REPORT.md` | 2026-12-18T20:35Z | — | Approved LAN SUT unreachable (ICMP/TCP fail); no fresh baseline. |
| WP01 | PRESERVED / VERIFIED LOCAL | `57ebb31d` | PG17/18 guard + package logs | 2026-12-18T20:33Z | — | Reviewed guarded count path unchanged; local verification passed; verdict still not ranked. |
| WP06 | REJECTED CACHE | `57ebb31d` | `attribution/ATTRIBUTION.md` | 2026-12-18T20:35Z | — | Catalog lookup cache rejected (raw/multi-node DDL invalidation unprovable); no cache added. |
| WP03 | BLOCKED / REJECTED | `57ebb31d` | `contracts/AUDIT10-STATE-MODEL.md` | 2026-12-18T20:34Z | — | No equivalent durable write/realtime stamp patch; prior no-stamp change stays reverted; crash tests NOT_RUN (`/scratch` missing). |
| WP04/05/07 | BLOCKED / NOT APPLICABLE | `57ebb31d` | `changes/CHANGE-LEDGER.md` | 2026-12-18T20:35Z | — | No measured live bottleneck/profile; no speculative code, index, pool or runtime changes. |
| WP08 | CLOSED AS PARTIAL EVIDENCE | `57ebb31d` | sealed private manifest + sanitized derivative | 2026-12-18T20:45Z | Independent A11 NOT PERFORMED | No push/merge/deploy; verdict `EXTREME_PERFORMANCE_PARTIAL_SUCCESS`, `ranked_ready=false`, `production_certified=false`; live budget 0 s charged. |
| WP01/DB03 | RETAINED LOCAL SLICE (CONTINUATION) | `897dec32` / `9df819fb...` | private evidence (outside repository) | 2026-12-19T10:39Z | Independent A11 NOT PERFORMED | Skip `TableIdIsPrimaryKey` on parsed `skipTotal=true`; local PG18 skipTotal median 1.99->1.44 ms (-27.4%), PG17/18 focused + race/build/vet PASS; LAN/SUT and ranked claim blocked; no push. |
| WP01/PATCH | RETAINED LOCAL SLICE (CONTINUATION) | `4c40ebe5` / `cc6f3dca...` | private evidence (outside repository) | 2026-12-19T10:55Z | Independent A11 NOT PERFORMED | Resolve plain JSON PATCH updates without eager stored-record fetch (modifier/autodate/multipart/custom/tenant-check fallback preserved); local PG18 PATCH median 12.62->11.75 ms (-6.9%), 123->113 DB calls per 10 PATCHes, PG17/18 focused + race PASS; LAN/SUT and ranked claim blocked; no push. |
| WP01/RLS | RETAINED LOCAL SLICE (CONTINUATION) | `8df28cfd` / `0181daae...` | private evidence (outside repository) | 2026-12-19T11:08Z | Independent A11 NOT PERFORMED | Skip previous-settings snapshot/restore for top-level `runAsRLSAPIRole` and `RunWithTenantWriteGuard` transactions (nested savepoint restore preserved); local PG18 helper medians -37.5% to -44.1%, 3 -> 1 statements per call, PG17/18 focused + PG18 race + focused e2e/build/vet PASS; LAN/SUT and ranked claim blocked; no push. |
| WP05/HOOK | RETAINED LOCAL SLICE (CONTINUATION) | `b10d8726` / `48133abc...` | private evidence (outside repository) | 2026-12-19T12:05Z | Independent A11 NOT PERFORMED | Copy-on-write handler slice + single cursor closure in `Hook.Trigger` (0 allocs for 0/1 handlers, <=2 allocs for 8+1); PG18 allocs -21 to -50/req across list/view/PATCH; PG17/18 + race/build/vet PASS; no push. |
| WP05/REC | RETAINED LOCAL SLICE (CONTINUATION) | `90f0550c` / `3f4ec82d...` | private evidence (outside repository) | 2026-12-19T12:10Z | Independent A11 NOT PERFORMED | Nil empty `store.Store.Reset`, skip `NewRecord` default-fill in `newRecordFromNullStringMap`, skip empty `customVisibility.GetAll()` and O(fields^2) `GetterFinder` scan in `PublicExport`; PG18 list -40/-64 allocs/op, view -8; PG17/18 + race/build/vet PASS; no push. |
| WP05/ENRICH | RETAINED LOCAL SLICE (CONTINUATION) | `f53c0dfb` / `bbee97d4...` | `apis/record_enrich_fastpath_test.go` | 2026-12-19T12:13Z | Independent A11 NOT PERFORMED | Fast path in `triggerRecordEnrichHooks` when no `OnRecordEnrich` handlers are bound (30 records: 125 -> 1 allocs); PG17/18 + race/build/vet PASS; no push. |
| WP05/JWT | RETAINED LOCAL SLICE (CONTINUATION) | `7fa57957` / `e43e4408...` | private evidence (outside repository) | 2026-12-19T12:17Z | Independent A11 NOT PERFORMED | Single-pass HS256 JWT parse/verify in `FindAuthRecordByToken` via `security.ParseJWTWithKeyFunc` (`alg` + `exp`/`iat`/`nbf` validated before DB lookup); PG18 -40 to -67 allocs/op across list/view/PATCH; PG17/18 + race/build/vet PASS; no push. |
| WP05/RES | RETAINED LOCAL SLICE (CONTINUATION) | `4d01a43e` / `214834a7...` | private evidence (outside repository) | 2026-12-19T12:24Z | Independent A11 NOT PERFORMED | Shared default allowed-fields slice + lazy `staticRequestInfo`/auth export in `NewRecordFieldResolver`, copy-on-write `stringifyParams`; PG18 list/view -1.2 to -5.2 KB/op; PG17/18 + race/build/vet PASS; no push. |
| WP04/RTIDX | RETAINED LOCAL SLICE (CONTINUATION) | `58180882` / `c6b01d93...` | private evidence (outside repository) | 2026-12-19T12:32Z | Independent A11 NOT PERFORMED | Partial covering index `idx__realtime_events_hooks_lookup` migration (`1762900000`) for `wakeCaptured`; PG18 `EXPLAIN ANALYZE` 0.860 ms/773 hits/10,263 rows -> 0.019 ms/4 hits/1 row (`Index Only Scan`); reversible down/up verified on PG17/18 + race/build/vet/SQL check PASS; no push. |
| WP01/CRUD | RETAINED LOCAL SLICE (CONTINUATION) | `6ddc2a87` / `6f506ecb...` | private evidence (outside repository) | 2026-12-19T12:38Z | Independent A11 NOT PERFORMED | Skip dummy record `Clone`/`DBExport`/CTE and `manageRuleQuery` when `CreateRule` is empty or no auth `ManageRule` applies; PG17/18 CRUD + race/build/vet PASS; budget balance 1,619.60 s; LAN/SUT and ranked claim blocked; no push. |
| VAL01 | PARTIAL (local) | `1403d14f` / `1cffa939...` | local freeze evidence (outside repo) | 2026-12-20T09:13Z | — | Clean tracked worktree; exact SHA and tree; no LAN images built |
| VAL02 | BLOCKED | `1403d14f` | `A11-SUBMISSION-PACKAGE` (outside repo) | 2026-12-20 | Owner: reviewer appointment | No owner-appointed independent reviewer available |
| VAL03 | BLOCKED | — | — | — | Owner: LAN authorization | LAN SUT unreachable earlier; live load not authorized |
| VAL04 | NOT RUN | — | — | — | — | Depends on VAL03 |
| VAL05 | BLOCKED | — | — | — | Owner | Depends on VAL04 and LAN access |
| VAL06 | NOT RUN | — | — | — | Owner: optional addendum | Cohorts not authorized |
| VAL07 | PARTIAL | `1403d14f` / `1cffa939...` | local matrix (outside repo) | 2026-12-20T09:13Z to 09:30Z | A11 BLOCKED | PG18 and PG17 6797 pass, 0 fail; race clean; SDK 28/28; capacity smoke BLOCKED |
| VAL08 | PARTIAL (local) | `1403d14f` | SHA-256 sums (outside repo) | 2026-12-20T09:31Z | — | Fixture databases cleaned on both servers; no LAN cleanup applies |
| CLOSURE | DONE (local) | `1403d14f` (code); this docs commit is separate and code-neutral | README closure section | 2026-12-20 | — | `EXTREME_PERFORMANCE_PARTIAL_SUCCESS`; `ranked_ready=false`; `production_certified=false` |
| A11 | DONE (local) | `1403d14f` then `97a43948` / `d11c97c0...` | A11 reports (outside repo) | 2026-12-20 | Independent AI reviewer, owner-appointed | `REQUEST_CHANGES`, then `ACCEPT_WITH_CONDITIONS`; conditions are documentation only |
| VAL07/R | PARTIAL (local) | `97a43948` / `d11c97c0...` | local matrix (outside repo) | 2026-12-20T10:35Z to 10:51Z | — | PG18 and PG17 6800 pass, 0 fail; race clean; SDK 28/28; capacity smoke not run |
| A04 | DONE (local) | `9a5c7797` / `f55b6390...` | A11 reports and integration confirmation in private evidence (outside repository) | 2026-12-20 | A11 ACCEPT; CONFIRMED_EQUIVALENT | PG17/18 ci-test 6828 pass, 0 fail; race and SDK pass; realtime resync failure once, not reproduced |
| REMEDIATION | DONE (local); certification pending | `a246df4e` / `388199d1...` | README "Certification remediation"; logs outside the repository | 2026-12-20 | Reviewers pending | `WP01/RLS` (`8df28cfd`) REVERTED in `74325d45`; PG17/18 ci-test 6836 pass, 0 fail; realtime resync failure reproduced on baseline, classification pending review |
| F1 | DONE (test-only); re-certification pending | this commit | README "Certification remediation"; logs outside the repository | 2026-12-20 | Both reviewers HOLD on `c22d50ee` | Harness made independent of delete timing; fail-closed retention test added; idle-journal verifier limitation remains open and pre-existing |
| F13 | DONE (docs-only); re-certification pending | this commit | `docs/RLS.md` | 2026-12-20 | Primary REQUEST_CHANGES on `854b655b` | Removed a limitation left over from the reverted `8df28cfd`; no code change |

## Superseding engineering closure — 2026-12-21 (documentation only)

- Disposition: `EXTREME_PERFORMANCE_ENGINEERING_CLOSED_WITH_LIMITATIONS`; `ranked_ready=false`; `production_certified=false`; `PRODUCTION_NO_GO`.
- Engineering completion, diagnostic evidence, external qualification and production certification are recorded separately in the README closure section. Earlier verdict lines are historical and are unchanged.
- Qualification items listed in the README closure section remain open. No checklist item is claimed complete beyond the verified evidence cited there.
