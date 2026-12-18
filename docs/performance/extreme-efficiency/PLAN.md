<!-- Source: owner execution pack revision 1.0 (sanitized of private host aliases). Task IDs and targets are unchanged. -->
# RUXBASE — EXTREME PERFORMANCE & RESOURCE EFFICIENCY
## Single-phase implementation specification / Revision 1.0

**Status:** PROPOSED — planning only; no code, branch, infrastructure change, workload or push authorized by saving this document alone.
**Prepared:** 2026-12-18.
**Repository:** `AbdullahZaher/ruxbase` (verify actual owner/remote; resolve a repository rename or transfer before continuing).
**Proposed engine branch:** `perf/extreme-performance-efficiency`.
**Optional benchmark tooling branch:** `feat/extreme-performance-validation` in `ruxbase/benchmarks`; only if the existing harness needs changes.
**Single phase:** eight bounded engineering work packages plus admission and closure gates. These are work packages inside one phase, not eight separate product releases or an unlimited optimization program.
**Decision authority:** Owner Abdullah (A01). No automatic merge, release, production deploy or qualification.
**Companion files:** RUXBASE-EXTREME-PERFORMANCE-CHECKLIST.md; RUXBASE-EXTREME-PERFORMANCE-AGENT-PROMPT.md; RUXBASE-EXTREME-PERFORMANCE-EVIDENCE-TEMPLATES.md; RUXBASE-EXTREME-PERFORMANCE-BUDGET.json.

---

## 1. Objective and definition of exceptional performance

Make the existing, PostgreSQL-native Ruxbase a demonstrably efficient, reliable open-source BaaS on small self-hosted servers. Preserve its PocketBase-derived simplicity and compatibility. Improve the useful work delivered per CPU core, per GiB of actual stack memory and per durable mutation. Tail latency, correct results, availability under bounded load and recoverability matter more than headline RPS.

The mission is **not** to win an HTTP microbenchmark by doing less work. It is to make the same operation, with the same security and durability contract, use less CPU, memory and latency. A change may ship as an isolated, reviewed improvement even if the ambitious program targets remain unmet; never call the entire program complete in that case.

### 1.1 Non-goals

- No new product features, API surface, edition, runtime framework, engine rewrite, database replacement, plugin program or unrelated upstream sync.
- No Redis, Kafka, Elasticsearch, Kubernetes, microservices or distributed-cache dependencies.
- No disabling RLS, tenant enforcement, authorization, validation, auditing, hooks, fsync, synchronous_commit or existing restore/recovery protections.
- No changing default count/pagination semantics, silently enabling skipTotal, removing fields, switching response bodies to empty acknowledgements, or changing benchmark iteration definitions.
- No capacity claims from a fixed low-rate test, no extrapolated user counts as measurements, no rankings across non-equivalent scenarios.
- No production testing, prolonged soak, migration or tuning of competitor software, no PocketBase competitor benchmark, no reopen of W11/UPSYNC certification. Focused regression tests of existing contracts are permitted.
- No host tuning mixed into engine A/B. Infrastructure experiments are distinct, opt-in and reported separately.
- No modification/overwrite of old task files, evidence directories, existing PRs, previous failed receipts or source locks used to validate historical runs.

## 2. Evidence and starting state

All observations in this section are reported by the prior agent or prior plan, not independently authenticated from live repositories/raw files during creation of this plan. At Gate G0 resolve the exact current source and retrieve local originals from the user's workspace; missing evidence stays missing.

### 2.1 Latest matched LAN engine comparison (reported)

Engine baseline: `8039d91a` (reported tree prefix `25031b04`; resolve full hash).
Engine candidate: `57ebb31d5ae06abf872c12384b88c887dba8f0bf` (reported tree prefix `ab033786`; resolve full tree).
Five AB/BA pairs, three original workload modes, 30 trials, diagnostic-only. No measured invalid or dropped iterations according to report. Fixture checks reportedly passed before and after. Candidate not pushed or merged as last reported.

| Metric (median of five measured windows per side) | A baseline | B candidate | Change | Previous acceptance |
|---|---:|---:|---:|---|
| Read P95 | 1.282 ms | 1.285 ms | +0.23% | 1.20 ms not met |
| Query P95 | 4.483 ms | 2.029 ms | -54.74% | 2.60 ms met |
| Query CPU-ms/valid iteration | 3.517 | 1.658 | -52.86% | 25% reduction met |
| Mixed P95 | 42.4 ms | 43.9 ms | +3.54% | 20 ms not met |
| Mixed P99 | 50.2 ms | 55.4 ms | +10.36% | 50 ms not met |
| Mixed within 50 ms | 99.0% | 98.0% | -1 pp | 99% not met |

Do not infer that the small Read/Mixed changes are causal; run variation was reported. The query optimization replaced COUNT(DISTINCT id) with COUNT(*) only where catalog proof supports cardinality equivalence (sole primary key, no child tables). Inherited-child and nullable-id edge cases matter. The prior realtime change was reverted after recovery/replay risk was found. No safe write optimization has yet been established.

Earlier fresh baseline on 8039d91a: 15 trials, median Read P95 1.305 ms, Query 4.462 ms, Mixed P95 43.607 ms, Mixed P99 72.862 ms, SLO 98%. Keep this separate from the matched A/B baseline.

Prior report paths on owner's Mac (verify existence; no automatic transfer to public repo):
- `~/rb-local/evidence/final-remediation/closure-report.md`
- `~/rb-local/evidence/baseline-8039d91a/checkpoint-a-attribution.md`
- paired-run summaries, raw k6 summaries, receipts, parent-samples and manifests under the final remediation evidence root.
- Previous benchmark closure `3f8ec641a42acec326fdc6d37ef56b122ae27e8c`, tree `97f93f114c198722d5b24dd77bf52cb9bba7a12c`. Later instrumentation branch reported `c8950d9` (PER_METHOD_PARENT_V1), source pin `dc82afa` and firewall `130bfd4`. Actual latest harness head is not established; discover it locally, do not guess.

### 2.2 Confirmed and unresolved observations

| ID | Reported observation | Status | Operational implication |
|---|---|---|---|
| E01 | Default list exact count dominated query latency; skipTotal diagnostic p50 approximately 4.2 -> 1.2 ms | Measured diagnostic | Protect exact-count semantics; preserve safe count improvement. |
| E02 | Two client-backend WAL fsyncs per PATCH vs one per bare committed update; observation stamp after record commit in realtime hook | Reported measured and traced | High-value design target; atomic equivalence is not proven. |
| E03 | PATCH-only 10/s p50 24.6 ms; PATCH-only 2/s p50 42.5 ms and p99 151 ms | Reported measured | Compare spacing separately; CPU governor cause remains hypothesis. |
| E04 | Restricted ruxbase_api count over approximately 1,000 rows took ~225 ms, whereas matched HTTP query P95 was ~2 ms after optimization | Unreconciled discrepancy | Verify actual connection role, policy and transaction context before any RLS change; not evidence of a bypass by itself. |
| E05 | Journal lookup reportedly scanned 1,007 entries and took ~0.53 ms | Reported diagnostic | Validate query/index at multiple sizes; small contribution at current scale. |
| E06 | Original GET had two index probes and asynchronous/batched logs | Reported diagnostic | Do not remove either security-related probe blindly. Profile actual code. |
| E07 | Last closure said restore was not exercised despite mixed scenario requiring writes/restores | Evidence inconsistency | Inspect all mixed receipts, separate backup/restore from fixture mutation restoration. If absent, classify affected cells invalid/unverified. |
| E08 | One previous narrative called running baseline image c2d42e8d while comparison named source 8039d91a | Identity ambiguity | Resolve immutable image IDs, labels, source tree, deployment and per-block records; no identity inference from tags. |
| E09 | PG17/18 focused packages passed, review found no open Critical/Important issues; crash-runner, multi-node and full acceptance weren't run | Reported partial verification | Do not inherit final certification or claim recovery validation. |
| E10 | Contabo migrated affected VPS. Idle post-migration fsync 3-writer p99 54.65 -> 18.56 ms; different loads, no matched network baseline | INCONCLUSIVE infrastructure evidence | Main campaign on dedicated LAN; VPS only a separately approved follow-up cohort. |

### 2.3 Historical contender data (context only)

The earlier LAN campaign (campaign-20261217T143228Z; Ruxbase 45184bc3) reported Read P95 Ruxbase 1.07 ms, Supabase 2.10, TrailBase 1.79; Query 4.17 / 2.56 / 1.91; Mixed 42.16 / 29.88 / 1.96. The historical plan explicitly marked this diagnostic-only; response contracts differ in Mixed (representation vs empty ack + readback). Appwrite was BLOCKED_READINESS. Historical sum-of-child-peaks memory and CPU metrics are not simultaneous whole-stack comparisons. These are not current comparative claims, not the new baseline, and not reasons to tune competitors.

## 3. Branch, access and execution governance

### 3.1 Gate G0: resolve prior work before branching

1. Owner approves this specific plan, new branch and fresh load budget. Saving is not approval to execute.
2. Inspect all relevant AGENTS.md / repository-specific skills, contribution docs, test scripts, release constraints and upstream sync policy. Follow the stricter applicable instruction. Changes in benchmark repo must not edit engine there.
3. Verify actual repository, remotes, working tree, current origin/main, any active PR and the prior candidate. Do not assume that the last reported main is still current. Record git commit and tree identities, branch names and clean status.
4. Reconcile E07/E08, prior candidate's review and tests, source/digest evidence, and prior budget. If confidence unavailable, record PARTIAL/UNVERIFIED. Do not rewrite receipts.
5. If previous count optimization is already on main and reviewed, branch from verified current origin/main. If not, require a single owner decision: (a) branch on approved exact integrated candidate if compatible with current main, or (b) branch from current main and carry the reviewed count fix as an explicitly reviewed delta with regression tests. Never silently cherry-pick, merge speculative realtime code, rebase an evaluated candidate, or relabel old metrics.
6. If main has changed materially, compare delta; a fresh baseline is mandatory regardless. New phase baseline must be exact chosen source, not old image.

Example commands for the execution agent (replace BASE with verified full SHA; check paths/branch existence; no destructive cleanup):

```bash
git remote -v
git status --porcelain=v1
git fetch origin main
git rev-parse origin/main
git rev-parse 'origin/main^{tree}'
git log -1 --format='%H %T %s' origin/main
# BASE=<owner-approved full commit>
git cat-file -e "${BASE}^{commit}"
git worktree list
git show-ref --verify refs/heads/perf/extreme-performance-efficiency
# Only when the branch/path is absent and BASE is approved:
git worktree add -b perf/extreme-performance-efficiency /absolute/path/ruxbase-extreme-performance "$BASE"
```

An absent show-ref returns a nonzero status by design. Do not delete a pre-existing branch/worktree; inspect it and resume only if it belongs to this program. Do not force push or bypass review. Store this plan and checklist in new namespaced project documentation such as `docs/performance/extreme-efficiency/` (check repo conventions first), never overwrite existing tasks/plan.md or tasks/todo.md.

### 3.2 Agent ownership

- A01 engineering lead: scope, dependency ordering, budget, source identity, owner decisions.
- A02/A03 database/query and RLS: plans, cardinality, role, schema/index safety.
- A04/A05 transactional mutation and realtime: recovery invariants, fault tests, replay and cursor behavior.
- A06/A07 runtime, resource measurement, safe metadata caching.
- A08/A09 benchmark harness and CI/security test execution.
- A10 integration and evidence owner.
- A11 independent read-only auditor, not an implementer; review exact final commit/tree and evidence. A reviewer with implementation participation is not independent. Sub-agents can be delegated only if permitted by active environment/project instructions; otherwise obtain independent external review before closure. AI review is not GitHub approval. Parallelize code-only investigations on separate worktrees; serialize SUT workload and schema changes; coordinate overlapping files before edits.

### 3.3 Safety and credentials

Dedicated disposable LAN SUT only after identity and root-owner containment read-back. Historical SUT account/address and Mac are known to owner; use locally supplied direct private IP, verified trusted host key and actual route; never the ambiguous SSH alias or public VPS. Verify network interface and source before starting. Store private endpoints in mode-0600 configs outside repository, no tokens/keys/passwords in command lines/logs/commits. Root-owned reviewed firewall/script operations executed by owner only; do not use docker group as root escalation. No disabling UFW, no exposing database or management/profiling port publicly. No deletion of historical volumes, no unapproved stop of unrelated services, no credential reuse with real data. Treat profiler/SQL output as confidential and scrub synthetic tokens, user identities, host addresses, values and paths before public evidence. Use only synthetic data.

## 4. Architecture and constraints

Keep existing shape: client -> Go HTTP/API handlers -> authenticated/tenant-authorized model/query layer -> PostgreSQL with RLS -> existing durable events/jobs/realtime. Keep one PostgreSQL backend and the existing app process topology for the measured stack; no new external component.

### 4.1 Behavioral invariants (hard gate, zero tolerance)

- Exact serialized content, status codes, type fidelity, pagination, count/default skipTotal, ordering/tie-breakers, filter/modifier semantics, API/SDK compatibility.
- Ordinary, anonymous, foreign-tenant, admin, restricted API role semantics; no broadening of DB grants; no BYPASSRLS or superuser execution for measured requests.
- Immediate effective revocation/role/schema change behavior as existing contract; same tenant enforcement and RLS policy semantics even on pooled connection reuse.
- No stale authorization decisions; no authorization check moved across a race without transactionally equivalent proof; preserve double fetch if needed.
- Durability: same acknowledgement guarantee, fsync/synchronous_commit settings, WAL/recovery contract, transaction atomicity (including failures), hooks/events/audit ordering and side effects.
- Realtime journal observation/replay watermark semantics, overflow/eviction safety, ordering, bounded backlog, authorized visibility, dedup/idempotency and recovery with existing semantics.
- Existing migrations compatible, fail closed, no automatic destructive schema conversion, rollback or reviewed forward fix and tested data verification. PG17 and PG18 unless project support matrix requires more.
- Existing storage/backup/restore/job/SDK acceptance paths remain valid. No reopening unrelated certification; tests are regression controls.
- Same synthetic fixture before/after every platform/candidate block, per-table canonical digests and authorization checks. Mixed operations persisted and restored, full readback proof. Scope failure is not repair by resetting data then claiming pass.

### 4.2 Performance design principles

Measure -> attribute -> write red regression -> implement one change -> verify clean tests and bounded isolated A/B -> keep only justified improvement, otherwise revert and record. Measure normal run without profiling instrumentation, then profile distinct diagnostic windows. No load tuning that visually improves charts after seeing results; predeclare conditions. Treat system configuration, app changes, indexes, workload shape and competitor differences as separate experimental variables.

## 5. Measurement contract and environment (WP00/admission)

### 5.1 Known approved comparison configuration

- Local generator Mac; SUT dedicated Ryzen 7 3800XT (reported 8 cores/16 threads, 15 GiB Linux), verify fresh identity and available hardware.
- Parent cgroup v2 `rbbenchbudget.slice`: `cpu.max = 500000 100000`, `memory.max = 6442450944`, `memory.swap.max = 0`. Runtime child limits historically app 2 CPU/2 GiB and PostgreSQL 3 CPU/4 GiB. Keep fixed for engine comparison. Any resource split experiment is separate, never present as code optimization.
- Use systemd Docker driver and actual `cgroup_parent`; verify kernel membership for all app/DB processes and exclusive parent accounting. Record effective ancestor limits, child limits, OOM, swap, throttling, workload-only CPU and memory. Parent may be inactive before first child; verify after authorized start. No user-scope wrapper as substitute. No unrelated stack runs during measurements.
- Same OS/kernel, CPU governor, disk/filesystem, pinned platform-specific image IDs, PostgreSQL version/settings/extensions, Go toolchain from chosen commit, k6 pinned v2.4.0 if still compatible; verify tool and release archive/hash before use. If owner approves an upgraded dependency, record and rebaseline both sides.
- No server/tunnel/loopback/HTTP route mixing. Measurements use direct LAN endpoint; SSH tunnel or local stub is only rehearsal. Keep UFW active/default-deny and scoped Docker original-destination rules; owner read-back plus actual listener/route proof. Unauthorized-peer test only if a controlled second host is available; otherwise disclose limitation.
- Generator: sample CPU idle, actual memory pressure, swap activity, clock alignment and source address before every block; thresholds predeclare (recommended min 40% idle over precheck, no growing swap-outs, healthy pressure). Abort on sustained deficit per declared contract. Avoid relying on raw Mac free memory or clearing caches; don't quit apps without user instruction.
- Synthetic medium fixture seed 42: 100 tenants, 200 users, 400 categories, 100,000 posts, 100,000 comments = 200,700 records. Verify source manifest (byte-for-byte where supported), each persisted table count and digest with platform-specific canonical mapping, identity association and privileges. Reuse verified fixture; no automatic reseed. If candidate migration mutates canonical semantics, stop. Keep source.lock for historical receipts immutable, create new cohort pin.
- If needed large/stress scenario uses synthetic extra fixture in separate disposable project and consumes explicit budget; no general capacity claim from medium alone.

### 5.2 Measurement receipts

Use PER_METHOD_PARENT_V1 or a reviewed successor, never silently label legacy receipts claim-eligible. Validate exact finite offered load, valid/invalid/dropped/transport 4xx/5xx classifications, SLO goodput, timestamps, p50/p95/p99/max (per method and aggregate; no missing fields zero-filled), scenario/rate/fixture/auth/response contract identity. Track raw event counts and exact scheduling windows. Mixed 80/20 GET/PATCH with separate latency distributions, every write persisted and restored; restoration outside timed load remains mandatory and recorded, never substitute HTTP success. Verify both warm-up and measured windows where applicable.

Whole-stack metrics:
- CPU-ms/valid iteration = delta aggregate parent usage_usec / 1000 / valid iterations; bracket window with clock-mapped samples, monotonic counters, actual sample times, tolerance <=1000ms for bracketing or stricter harness rule. Record uncertainty; no child double count. Compute mean cores and sustained throttling, but do not infer average from summed peaks.
- Memory peak = maximum simultaneous sampled parent memory.current in measured window (charged cache included), report memory.stat split if useful; optionally reset/read memory.peak only in dedicated isolated diagnostic if approved and record scope. Never mix native RSS and cgroup memory.
- OOM kills, swap, throttle delta, resource limits valid every sample, CPU pressure, host contention, per-container placement/process continuity. Native competitor same envelope/cgroup measurement, not process RSS.
- DB: count and page SQL separately, normalized statement hashes and sanitized plans, rows/loops/buffers, query/transaction counts, pool wait, WAL/fsync counts and time, commit/lock wait, I/O, event growth.
- Go: alloc bytes/op, allocs/op, heap/RSS, GC CPU/pause, goroutine count, blocked time, mutex/CPU profiles, method-level traces with safe sampling.
- SLO-goodput = valid iterations within predeclared threshold / exact measured duration; achieved = valid / duration; offered = scheduled / duration. Require reconciliation of all iteration categories. Report p95/p99 from comparable valid samples only, failure counts separately; no ranking by successful samples alone.
- Seal raw parent samples, k6 plan/summary/receipt, source/manifest/script/config hashes, runtime facts, fixture pre/post, logs and review references. No secret content in public repo. Hash manifest itself separately; verify before reporting.

## 6. Targets, pass rules and statistical discipline

### 6.1 Mandatory existing-rate engineering acceptance (not a promise)

Fixed original rates and original workload semantics: Read 100 req/s, Query 100 req/s default exact total, Mixed 10 req/s, 10 s warm-up + 10 s measured. Do not lower rates or change 80/20 composition. For every final measured run: zero invalid/dropped/unexpected HTTP errors, zero auth/integrity/restore failure, valid evidence, correct aggregate envelope, zero swap/OOM; strict original-contract throttling admission where applicable. Preserve failures in raw records.

| Metric | Required existing target | Stretch (aspirational) |
|---|---:|---:|
| Read median of run P95s | <=1.20 ms | <=1.00 ms |
| Query median of run P95s | <=2.60 ms | <=1.50 ms (interim <=2.00) |
| Mixed median of run P95s | <=20 ms | <=10 ms |
| Mixed median of run P99s | <=50 ms | <=25 ms |
| SLO within 50 ms | >=99% each measured Query/Mixed window; preserve stricter historical Read SLO if applicable | >=99.9% only with enough samples; don't round or claim on small N |
| Query CPU-ms/valid op | preserve reviewed count savings, no regression against chosen current baseline; seek >=25% reduction where new avoidable cost is measured | <=1.00 ms/op |
| Read/Mixed CPU and parent memory | no material evidence-backed regression (predeclare tolerance) | >=20% reduction where genuine avoidable cost proved |
| Mutating operations | durable acknowledgement, exactly reconciled writes/persistence/restoration | reduce verified redundant transactions without weakening contracts |

Reported historical targets may use a different aggregation; this plan deliberately sets a per-window SLO guard, subject to owner approval. At 100 measured Mixed iterations one failure makes SLO 99%; tiny tail sample size limits confidence. Do not pretend p99 is an accurate estimate for rare production tails.

Default guard against regression: median ratio <=1.05 for unaffected latency/CPU/memory metrics plus no repeated adverse effect in >=4 of 5 pairs; if raw variability exceeds tolerance, label uncertain and obtain only budgeted confirmation. For a paid-complexity optimization, require a causal target metric improvement beyond measured variation, with directional benefit in >=4/5 final pairs where applicable. Any security/correctness failure is absolute, not averaged. Predeclare actual tolerances at G1, before results. If strict target missed, engineering closure may be PARTIAL_SUCCESS for safe slices; never redefine targets after the run. Distinguish statistical description from confidence/significance; no p-value claims without appropriate analysis.

### 6.2 Competitive stretch/capacity target ladder (not certified)

| Cohort | Target rate | Acceptance SLO | Additional stretch, requires new preauthorization if budget exhausted |
|---|---:|---|---:|
| Point Read | 1000 req/s | >=99% within declared Read SLO; zero errors/drop and admitted resource | 2000 |
| Query exact default total | 500 req/s | >=99% within 50 ms, exact total/rows | 1000 |
| Mixed 80/20 | 100 req/s | >=99% within 50 ms, full persistence/restore | 250 |
| Auth | repeat original valid Auth contract | define equivalent login/token behavior and SLO before run | measured separately |
| Realtime | discover short-window concurrency limit with authorized delivery | bounded queues, no gaps, correct ordering/visibility/cursor and error budget | 5,000–10,000 simultaneous connections only as aspirational, requires longer approved qualified observation if intended for claims |

Highest **confirmed short-window passing rate** only: staircase with stop on first failure per mode and two additional identical confirmation windows at the last safe rate; no interpolation/extrapolation, not long-run capacity. CPU saturation can be expected in a capacity exploration; if original strict envelope/throttling gate disqualifies a window, record failure rather than waive it. User count estimate = validated goodput × mean inter-action seconds / mean requests per action, subject to realistic traffic/burst/write mix/headroom; not a concurrent session test.

## 7. Eight work packages (all in this one phase)

Execution order: G0 -> WP00 -> WP01 attribution -> risk-first WP02–WP04 -> WP05 -> WP06 -> WP07 -> WP08 final. Work packages map to checklist IDs and may be skipped with documented evidence if no worthwhile safe improvement exists. Each kept patch is justified by a recorded isolated comparison; no neutral complexity.

### WP01 — PostgreSQL execution efficiency (DB01–DB05)

**Known seam:** tools/search/provider.go, apis/record_crud.go and core/record_field_resolver.go from prior report; verify symbols and paths against chosen revision. Count optimization is already in the proposed prior candidate, do not implement twice.
1. Read actual default list, count, page and resolver paths. Establish count/cardinality invariants and SQL statements; reproduce exact benchmark's page/filter/order/auth context. Count/page two statements may have existing snapshot semantics; do not claim atomicity or worsen them.
2. Preserve reviewed COUNT(*) fast path only when exact result equivalence established (non-null unique id, sole PK per reported guard, no inheritance/partition duplication, safe join/query shape). Unsupported view/unkeyed/composite/nullable/child/join/uncertain metadata -> existing safe COUNT DISTINCT fallback. Catalog failures must fail closed according to verified API contract; tests include PG17/18, DDL transition and exposure behavior, no hardcoded benchmark collection names.
3. Profile SQL planning/execution and buffers separately under the proven actual runtime role; compare no-count as a diagnostic only. Evaluate metadata catalog lookup overhead, duplicate plan work, count vs page CPU, sorting and enrichment. Do not assume that runtime restricted-role 225 ms result matches this workload until E04 resolved.
4. Index only measured bottleneck: test before/after sanitized EXPLAIN (ANALYZE, BUFFERS) on disposable fixture and same role/filter; consider composite tenant/filter/order/tie-breaker index only if plan and measured result justify, with size/write amplification/maintenance/lock cost. Document migration and rollback/forward-fix plan and PG matrices; never add benchmark-only hidden indexes to production path.
5. Consider exact safe query-shape simplification/N+1 elimination and connection wait only when measured. Regression coverage: empty result, null, duplicates, pagination bounds, totalPages, nested predicate, relation traversal, joins, stable sort, restricted role, forbidden and cross-tenant paths, hostile inputs.
**Acceptance:** proven exact behavior, no authorization change, focused tests PG17/18, count/page plan evidence and causal benefit; retain safe existing query savings. Otherwise revert.

### WP02 — High-performance authorization/RLS (SEC01–SEC06)

**High risk, decision first.** Restricted-role query anomaly is not authorization failure evidence. Reproduce with actual request context:
1. On a dedicated diagnostic build/session, attest current_user/session_user, role attributes, transaction boundaries, row_security setting, policy definitions, applicable tenant context, table owner/force-RLS and grants. Avoid secrets and real data. Compare actual app path with standalone role-specific count; setting a role in an arbitrary admin session may not reproduce application context.
2. Capture sanitized policies/functions and plans under ordinary, foreign, anonymous, admin and restricted role, with canonical inputs. Count loops, rows removed, buffer accesses and query time. Profile subquery/predicate execution and distinguish join/COUNT DISTINCT cost from RLS function cost. Check dynamic policy dependencies and indexes.
3. Optimize only verified equivalent execution: candidate set-oriented predicate rewrite or justified index, never policy removal, broad grant, security-definer escalation or trusting caller-supplied tenant identifiers. Document why SQL three-valued logic, nested relations, visibility and denial remain equivalent. Reject changes in role semantics/owner path.
4. If compiling/caching policy structure, cache immutable syntax/metadata only (no decisions), version keys by schema/policy revision and relevant semantics; verify immediate invalidation and deny behavior. Connection reuse must reset context and prevent tenant/role/GUC leakage on normal return, exception, timeout, cancellation and transaction rollback.
5. Before/after differential matrix against old implementation: positive owner/public cases, foreign tenant, anonymous, forbidden user/role, relation across tenant, tenant membership revocation, token invalidation, concurrent rule/schema change and rollback, multiple tenants sharing same pool, malformed/enumeration/timing-sensitive error behavior per existing contract. Test both PG versions and race/TOCTOU barriers.
6. Independent security-contract review before change advancing beyond diagnostic. If equivalence cannot be proven within scope, keep policies unchanged and record cost/blocked reason.
**Acceptance:** exact visibility and totals match, zero permission regressions, no broader grants, same durability and revocation behavior, confirmed lower DB/CPU cost. An unexplained role discrepancy blocks security-performance endorsement even when latency improves.

### WP03 — Efficient durable write path (WR01–WR08)

**Known reported path:** apis/record_crud.go, forms/record_upsert.go, app.Save and apis/realtime_cluster.go wakeCaptured registered after model update success. Read exact current code. Prior change removing stamp reverted because unobserved capture rows could grow past replay limit and force resync. This is a known rejected candidate, not a fix to reapply.
1. Map normal PATCH and restore latency ledger from HTTP -> auth/access fetch -> refetch -> validation/relations -> hooks -> transaction -> record and capture insert -> durable commit -> synchronous journal observation stamp -> response enrichment/serialization. Separate wait vs execution, WAL flushes per operation, background noise, commit timing, request spacing. Validate 2-fsync report under same role/config; isolate bare UPDATE vs API on disposable records with full restoration.
2. Freeze exact current Audit10 contract in a state-transition table: record committed/uncommitted, capture journal state, observation timestamp/watermark, visible/replayable, ack, cleanup, crash/restart and replay eviction. Identify timestamp source, transaction visibility and ordering, snapshot semantics, cursor/outbox dependencies. Record old behavior and previously failed experiment with negative tests.
3. Evaluate alternatives (design only until equivalence established):
   - A: atomically set necessary journal metadata in record transaction, *only if* pre-commit timestamp/visibility really preserves after-commit observation semantics and replay bounds. An earlier timestamp is not automatically equivalent.
   - B: eliminate unnecessary journal lookup/round trip but preserve existing stamp and ack ordering, e.g. stable already-known event identity and indexed predicate if proven.
   - C: recoverable idempotent observation protocol using existing journal/transaction machinery only if existing recovery semantics and backlog/ordering are bit-for-bit or contract-equivalent. If it requires a new architecture, feature, relaxed recovery policy or independent component, it is out of scope and needs separate owner decision.
   - D: keep current durable stamp; optimize validation/enrichment and queries elsewhere if A–C unsafe. Do not ship neutral changes or reintroduce an async-only stamp.
4. Write red tests for committed/rolled-back writes with capture; failure before record commit, crash after record commit before stamp, before/after stamp commit and before reply; DB restart/reconnection; duplicate/retry/idempotency; concurrent writers/updates, cross-tenant denial, revocation; replay cursor continuity, ordering and bounded unobserved entries at/over replay limit (the prior failure). Include data recovery check, not just HTTP status. Use existing fault injection/crash runner; if access blocked (prior /scratch issue) request owner-reviewed safe dedicated path; not fake or skip as pass.
5. If and only if A/B/C proves equivalent with PG17/18 and reviewer agreement, implement the minimal cohesive patch with explicit transactional ownership and no privilege expansion; no SQL semantics change visible to users. Retain original handler refetch unless race-safe equivalent proof across auth changes and concurrent writers; test relations/hooks/modifiers/response equivalence.
6. Capture fsync count/commit wait and per-method latency before/after at same query mix and rate; isolate PATCH-only 2/s and 10/s (budget permitting), compare storage jitter separately. Do not change CPU governor or allow async commit to win. PostgreSQL commit grouping may already exist; no blanket parameter changes, any diagnostic change separate owner-reviewed cohort.
7. Exercise migration/rollback and old/new compatibility if journal schema/index changes. Verify no lingering process/queue leak, same ACK semantics. In-flight writes during switch must finish or abort safely; isolate DB copies if migration incompatible.
8. If safety proof fails, revert exact patch; leave evidence, do not repeat prior half-solution. Continue other safe optimizations; unresolved Mixed target -> PARTIAL_SUCCESS/BLOCKED as applicable.
**Acceptance:** same durable acknowledgement, recovery/ordering/authorization, all red-green regression gates, zero unverified restore; improvement beyond variance or revert. Desired reduction in redundant durable transactions is conditional, not a required unsafe design.

### WP04 — Realtime efficiency (RT01–RT05)

Scope: optimize existing SSE/replay/cluster machinery; not new protocol, delivery guarantee or feature.
- Inspect journal access plan at current and representative synthetic sizes. Candidate index must cover actual query predicate/order; compare write amplification, size, cleanup and migration locks. Test old/new and PG versions. Do not blindly add index to entire journal.
- Profile delivery fan-out, per-connection allocations, filters, queue depths, wakeups and lock/cursor contention. Separate idle connections vs active eligible events; never report connection capacity without delivered events.
- Optimize repeated pure serialization/filtering only when payload equality and tenant/user subscription visibility proven; no cross-tenant shared payload cache containing restricted fields. Bound queues/respect existing disconnect/resync semantics.
- Regression: owner vs foreign subscribers, reconnect/replay, duplicate/retry, slow consumer, token/user revocation, ordering, backlog ceilings, process/DB restart, multi-node delivery if supported. Independent recovery/security review if touching journal semantics.
- Short gated smoke: controlled authorized connections, cap offered events/conn, measure event lag p50/p95/p99/max, received/owed/dedup/denied, queue/memory delta and disconnects, cleanup; missing/harness-pending remains NOT_RUN, no rank.

### WP05 — Go runtime efficiency (GO01–GO05)

- Locate existing bench/stress/cmd/ruxbase-pprof tool (reported) or current equivalent, existing Go tests and benchmarks. Use diagnostic-only image and private profiling endpoint or offline test profile; do not expose pprof publicly. Snapshot exact toolchain and flags.
- Separate profiles: CPU, heap/allocations, block/mutex, goroutine, trace as budget permits. Record target path and attribution, compare non-profiled windows for acceptance. Profile overhead can distort result; never rank profiled vs nonprofiled.
- Write focused go benchmarks for measured hot functions (rule parsing, query build, record enrichment, JSON encode) with meaningful representative input, ReportAllocs, repeated counts; record ns/op B/op allocs/op. Existing commands discovered, not fabricated. For full app compare aggregate CPU plus method latency; isolated microbench is causal support only.
- Low-risk allocation/copy reduction or buffer reuse only after test: preserve response encoding semantics and concurrent access; pool buffers must not leak secrets, alias across requests or retain unbounded large allocations. Test repeated cancellation/errors and race detector where feasible.
- Lock/pool/GC tuning only if profile supports and no behavior change. Keep default knobs unchanged for matched comparison unless candidate change explicitly a reviewed product optimization; record it. Never change scheduler/OS as hidden parameter.
**Acceptance:** repeatable measurable improvement, no race/leak, no auth/response regression, no heap growth or tail degradation. Neutral -> revert.

### WP06 — Safe immutable metadata/query-plan reuse (CA01–CA04)

Only if profiling proves costly repetitive pure work; previous one-phase plan forbade caches, so this proposal is limited to existing metadata/compiled representation optimization and needs owner approval of this scope. No external cache, no response cache, no permission result cache.
- Identify existing metadata/rule parser/cache and semantics. Prefer removing redundant work within one request; reuse existing immutable compiled structures if available.
- Design cache key from all structural inputs: DB/schema/collection revision, DSL/rule version, dialect, query shape, fields/joins/order/policy structure, any context bearing on compilation. Do not store per-user authorized result sets; runtime bind parameters and role/tenant context must be applied afresh. If complete key/invalidation cannot be proven, leave uncached.
- Bounded entry/byte budget and lifecycle (eviction/version invalidation), successful and failure path invalidation, revocation/schema migration/concurrent reads; no stale permissions or cross-tenant error fallback. Invalidation on rollback/failed mutation correct; coalescing cannot cross identities.
- Test concurrent stress, version changes/revocation, race and poisoning cases, boundary memory. Measure cold and warm separately, same cache state baseline/candidate. Keep only if demonstrably material gain after correctness and memory-cost proof.

### WP07 — Resource efficiency, overload and observability (RES01–RES05)

- Resource attribution per app/DB/worker/logging; CPU/op, actual parent peak/cache, pool waits, event queue growth and workers. Distinguish load (useful work) from background overhead. Use existing instrumentation only, not new production service.
- Tune within existing behavior: bounded allocation/queue/worker lifetimes, request cancellation cleanup, correct error/backpressure responses, resource release on failure. Unsolicited changes to public 429 behavior, ordering or workload semantics out of scope.
- Measure connection pool occupancy, waits, lifetime, prepared statement reuse before proposing change; don't blindly enlarge pool. Check context/reset tests in WP02. Any config-only tuning candidate is separately identified, with matched settings and rollback.
- Regression on high churn/noisy neighbor within approved synthetic fixture: no unbounded RSS, goroutines, sockets, transactions or journal expansion; avoid adding extra timed load beyond bucket. Record cancellation and cleanup.
- Performance regression controls: deterministic unit/contract checks, stable coarse CI budgets on controlled runners only, no noisy hard latency gate masquerading as correctness. Retain exact benchmark driver, tests and contracts. No new infrastructure.
**Acceptance:** less waste without hiding dropped work, valid resource evidence and safety, no unsupported performance claim.

### WP08 — Competitive capacity validation and engineering freeze (VAL01–VAL08)

See sections 8–11. Freeze source before final campaign; candidate changes invalidate final measurement for that head. Obtain exact independent review; fix only in-scope findings within remaining budget or block. No more unbounded loops. Maintain safe query improvement separately if overall phase misses targets.

## 8. Bounded benchmark program and budget (proposal, owner must approve)

New authorization only; does not erase/extend the previous 1,800 s ceiling or bypass prior budget discrepancies. No live load until G0 approval and G1 measurement contract. The following budget is a **hard upper bound for the new phase**. Wall clock, setup, cooldown, fixture checks and warm-up recorded separately; every active scheduled benchmark/profiling/diagnostic load and its warm-up counts. Concurrent workloads on multiple hosts consume sum, not elapsed max. Also account actual excess if termination is delayed; a reserve is not permission to overshoot. Unit tests and ordinary non-load read-only admission commands are not scheduled benchmarking, but any deliberate load-generating diagnostic (including local stub and fsync probes) is charged. No auto-retry/reset ledger.

| Bucket | Scheduled seconds max | Formula / purpose |
|---|---:|---|
| REHEARSAL | 60 | Stub + real-stack rehearsal in 10–20 s bounded windows; tunnel diagnostic-only |
| FRESH_BASELINE | 180 | 3 modes × 3 reps × 20s (10 warm-up + 10 measured) |
| ATTRIBUTION | 180 | SQL/PATCH/Go/realtime targeted probes; prioritized; not ranked |
| ISOLATED_FIX | 180 | Short targeted baseline/candidate microcampaigns; allocate before each |
| FINAL_PAIRED | 600 | 3 modes × 2 versions × 5 pairs × 20s |
| CAPACITY | 420 | 3 modes × 5 staircase steps × 20s = 300; 3 modes × 2 confirmations ×20s =120 |
| AUTH_REALTIME | 120 | Up to six 20s equivalent diagnostic windows; optional, harness and budget permitting |
| SAFETY_RESERVE | 60 | Bounded teardown/restore load or interruption overhead; never launch speculative campaign from this |
| **HARD TOTAL** | **1800** | 1740 planned + 60 reserve |

The tight budget intentionally prioritizes correctness and measured hot paths. If profiling needs more, defer lower-value explorations or stop with PARTIAL/BLOCKED; reallocate only predeclared unused optional bucket capacity with owner approval and updated ledger before execution, never cannibalize final safety or paired validation. A work item not fitting is NOT_RUN or BLOCKED, never a pass. Optional competitive reference campaign is **not authorized by this budget**; if owner explicitly approves after engine candidate validation, a separately capped addendum (e.g., 600 scheduled seconds for 2 platforms × 3 modes × 5 reps × 20s) may run in this same phase. Readiness/rehearsal also require allocation in that addendum, so reduce reference matrix or request explicit additional cap. No hours/days soak. Proposed live-validation wall-clock limit 90 minutes excluding approved setup/review/CI, with deadline and kill-safe cleanup; budget guard must reserve the whole next trial and teardown before launch and use a real watchdog, not merely a shell wrapper echo or inter-trial check. Count failed/dropped/aborted windows and record actual consumed seconds.

### 8.1 Final paired matrix

Pin A, B immutable image IDs, source trees, same base fixture/auth/data and resource split, harness/source pin and build inputs. Source changes -> new exact candidate; do not compare post-edit head to old measurements. If DB schema changes, use separately provisioned data-identical disposable copies with verified digests and equivalent cache state; do not switch incompatible versions onto a shared live schema. No hidden reset/reseed. Preserve originals.

For pair i=1..5, alternate A->B for odd i and B->A for even i. Each side block runs Read, Query, Mixed in same predeclared order (may rotate mode order across pairs before launch; no post-result order selection). Warm-up 10s, measured 10s; every trial own unique receipt and manifest. Check host, headroom, placement, health, fixture + ordinary auth before block, after block and after campaign, restore each mixed mutation per trial. Cooldown fixed/predeclared, record switch times/caches/settings. Keep standard workload separate from instrumented profiling. Verify exact 30 measured trials; retries aren't replacements. Stop on invalid/shared guard; preserve completed and incomplete evidence. Use pair medians and individual per-pair deltas, range and worst observed tail; no averaging percentages with different denominators or comparing pooled p95 with median of p95s. Report all five pair results; medians with missing pairs not a full gate.

### 8.2 Capacity and competitor cohorts

After final paired candidate passes integrity/security, run one platform at a time on same hardware; diagnostic capacity ladder per workload:
- Read: 100, 250, 500, 1000, 2000 req/s.
- Query (default exact total): 100, 250, 500, 750, 1000 req/s.
- Mixed 80/20: 10, 25, 50, 100, 250 req/s.
- First failed admission, SLO, or integrity cell: stop that ladder; no repeated overload, no higher rates. Shared safety failure aborts all. If last passing rate exists, at most two additional identical confirmation windows under budget. Report largest tested and largest confirmed rates separately; if no two confirmations, mark UNCONFIRMED. Do not claim maximum physical capacity.
- Optional auth/realtime separate windows only when equivalent workload/harness is ready; record actual active connections/subscriptions and delivered/owed events, failures and memory. No guessed concurrency; no rank from a short connection-only idle test.
- Optional Supabase/TrailBase comparison: pin source/image manifests and config; same aggregate envelope and comparable operations/tenant security/response/durability contract; exact count vs exact count, same logical result and pagination; write response+verified readback measured separately if acknowledgement differs. Keep old mixed non-equivalence explicit. Auth/realtime/storage only if equivalent and separately authorized. Appwrite remains BLOCKED_READINESS unless owner separately changes disposition; no retuning. PocketBase excluded. If no matched fresh competitor evidence, report engine-only improvement and diagnostic historical references; ranked_ready=false. Rank only equivalent cells with sample adequacy, no drop/invalid, common envelope and reviewer-confirmed methodology.
- Separate VPS follow-up (optional): recent Contabo migration result INCONCLUSIVE; verify host and link admission first, direct verified private endpoint, same cohort conditions. No WAN/private network/loopback mixing. Do not run in this phase without explicit budget/host authorization.

## 9. Test strategy and release hygiene

Before each patch: failing test for real defect/contract (not an import failure alone where feasible), observe red for correct reason, minimal green, refactor and run regression. Preserve red/green logs with exact commits. Add negative/guard-removal control(s) for sensitive checks: wrong role/tenant, unsupported count shape, missing receipt/parent sample, restore failure, missing event. Never weaken existing tests to pass. Updated tests must reflect approved additive contract only.

Discover supported commands from actual repo CI/AGENTS/Makefile rather than inventing flags or assume every package accepts PG env. Example commands when applicable: go build ./..., go vet ./..., go test ./tools/search/..., go test ./apis/..., go test -race <changed packages>, gofmt check, project lint/SQL checks, official PG17/18 matrices, benchmark python3 -m unittest discover -s tests (Linux full and Mac known platform-specific errors documented), node --check for workload plus real k6 rehearsal. Use actual command exit codes (pipefail or capture correctly); shell wrapper exit 0 is not proof. Keep all existing protected checks; run project CI on exact pushed head only when owner authorizes remote push. Local tests do not replace remote CI; report pending/unavailable checks honestly.

Targeted test matrix:
- Count/query: same results and totals for PK/view/nullable/join/inheritance/partition, filter/order, empty/overflow, permissions.
- Auth/RLS: actual restricted roles, tenant isolation, revoked access, pooled session reset, transaction boundaries, concurrent change, parser and injection regressions; no superuser as benchmark user.
- Mutation: denied update, hooks, relation/multi-tenant, old/new values, response IDs, batch/atomic behavior, rollback/cancellation, compare readback.
- Realtime: crash windows, backlog/replay cap, ordering/dedup, reconnect, slow client, authorization, cluster multi-node when touched/required, existing Audit10 strict contract. No waived crash-runner evidence if a journal change depends on it.
- Migration/backup: exact fixture digests, PG17/18, existing backup/restore tests (distinct from per-trial mixed restoration); compatibility/rollback/forward-fix.
- Runtime/cache: race, alias/reuse, invalidation, context reset, bounded memory, no secret/identity leak.
- Harness: exact schedule, method counts/max/restore gate, parent counters/brackets, host identity, budget cap, non-LAN claim exclusion, failed artifacts sealed. Both positive and adverse paths.

## 10. Governance gates, safety stop and decision logic

G0 owner authorization, branch/source, unresolved previous candidate and security/receipt reconciliation, approved new budget.
G1 admitted environment, contract, raw fresh baseline, attribution hypotheses ranked and proven evidence; owner attention only for true blocker/material change. No engine edits until baseline recorded.
G2 per-slice review/test/causal evidence and keep/revert ledger. Risky RLS and realtime changes need explicit independent contract review and exact fault evidence. If contract equivalence cannot be shown, revert that slice.
G3 freeze exact final tree/image; run paired/capacity only within budget; full fixture/auth pre/post, no lost evidence; reverify placement and health after switches. Comparison acceptance conditional on exact integrity and complete pairs.
G4 full required focused/regression tests, authoritative Linux/PG17/18, relevant recovery/multi-node if touched; full project CI when available/authorized. Independent A11 review exact final commit/tree and evidence. No open Critical/Important finding; minor residuals explicitly acknowledged, no silent acceptance.
G5 evidence seal, close in one of the verdicts below, owner decision for push/merge/release; preserve rollback artifact and prior evidence, engineering freeze. No new feature phase and no production certification.

Immediate stop on: wrong host/host-key/route, public exposure/containment unknown, privileged step unapproved, secrets in output, data/authorization/restore/ACK loss, OOM/swap/resource violation, unexpected 429/5xx or >3s request (or stricter existing admission), headroom/probe coverage/counter reset invalid, unexpected active stack, budget insufficient or process timeout, missing raw receipt/hash, regression failure affecting safety. An isolated capacity SLO failure stops the ladder; record as failure not new infrastructure diagnosis. Stop only owned workload, verify process exit; return stack to owner-agreed safe state (loopback or stopped; no data/volume removal) and record restoration. No using sudo/dockerd to bypass root, no auto-restart on unverified state.

Final statuses (exactly one):
- `EXTREME_PERFORMANCE_ENGINEERING_READY`: security/contract/integrity and required tests/review/CI all proven, complete matched original-rate objectives and approved short-window capacity targets attained, no Critical/Important, within budget. Still NOT production certification; competitive claims require separate equivalent evidence.
- `EXTREME_PERFORMANCE_PARTIAL_SUCCESS`: safe reviewed slices proven beneficial, no known Critical/Important in retained candidate, but one or more target/capacity/harness/review/CI prerequisites unmet/unavailable; report precisely and owner decides whether to accept scoped candidate, no full ready.
- `EXTREME_PERFORMANCE_BLOCKED`: unsafe/unverified security contract, missing core evidence/identity, failed integrity/recovery, unresolved Critical/Important, insufficient budget for required proof, or no safe verified candidate. Do not promote; preserve last safe candidate.
- Separate claim flags: diagnostic_only, ranked_ready, production_certified (always false here). Status of optional competitors/auth/realtime per cell PASS/FAIL/BLOCKED/NOT_RUN/NOT_EQUIVALENT with reason. No synthetic readiness.

## 11. Deliverables and PR requirements

At minimum produce within private evidence run root, then sanitized public-ready summary:
1. ADMISSION.json: owner approval/date, full base/candidate/bench commit+tree hashes, actual host/route/keys, fixture digests, tool and image identities, environment, effective resource/envelope, generator, security read-back reference.
2. METRIC-CONTRACT.json: immutable matrix, profiles, definitions, rates, schedule, SLO/tolerances, pair switch and fallback rules. Actual profile/hash recorded before measuring.
3. BUDGET-LEDGER.jsonl (append-only; reserved, started, actual, exit, failure, balance) and watchdog evidence.
4. BASELINE-REPORT.md and ATTRIBUTION.md: raw receipts, observations vs inference, confirmed/unconfirmed, E07/E08 reconciliation.
5. CHANGE-LEDGER.md: each patch hypothesis->red->green->before/after->decision and reason; discarded experiments included. Include migration/rollback/security contract notes.
6. Raw cohort manifests + reports, per-pair statistics, per-method tails, CPU/memory/goodput, capacity ladders, auth/realtime evidence if performed, non-equivalence and failed attempts.
7. TEST-MATRIX.md: command, full revision, PG/environment, status/exit/time, skips/reasons, logs, negative controls.
8. REVIEW.md: independent reviewer provenance, scope, exact commit/tree, findings with severity, remediation and repeat review, dissent.
9. CLOSURE-REPORT.md: verdict, exact commit/tree of engine and tooling, integrity/auth/recovery evidence, budget, success/unmet goals, rejected approaches, residuals, confidence limitations, cleanup/restore, owner actions.
10. SHA256SUMS.txt for all retained artifacts except manifest itself; verify count/hash; record manifest digest externally. Sanitize before sealing public derivative, never edit sealed raw.
11. Local commits separated by causal slice, conventional messages per repo, test evidence and no real IP/interface/secret paths. No push unless owner approves; if approved, open draft PR only with exact review evidence, never merge. Branch document and checklist update on each completion. If current remote main changes after freeze, do not silently rebase final evidence; assess delta and revalidate if needed.

## 12. Risk register

| Risk | Severity | Control / response |
|---|---|---|
| Count optimization overcounts nonunique/null/inherited IDs | High | Safe fallback, real DB differential tests/DDL transitions |
| RLS rewrite exposes other tenants or stale privileges | Critical | Contract equivalence, actual role/tenant context, negative/concurrent tests, independent review, revert |
| Journal stamp moved earlier/later loses recovery semantics | Critical | Explicit state model, crash/replay/backlog tests PG17/18, preserve safe old path if unresolved |
| Faster response before durable commit | Critical | Preserve durability settings and tests of acknowledgement/DB restart |
| Cache key/invalidation leaks payloads or permissions | Critical | No permission/result cache, bounded immutable metadata only, version/race tests or omit |
| Index slows writes or locks migrations | High | Plan + size/write/locking evidence, safe migration/rollback |
| Pool reuse leaks context across requests | Critical | Reset/reuse negative tests, no broader DB role |
| Timing noise, host power/storage variation | High | Matched AB/BA, settings lock, headroom sampling, no claim within variance |
| Parent counter mismatch or cgroup bypass | High | Actual placement/ancestor evidence, bracketing and fail closed |
| Skipped restoration or loose wrapper exit | High | Record/verify raw receipts, fail closed, negative tests and real exit |
| Exceed budget or accidental public/private endpoint confusion | High | Direct verified host, explicit guard + watchdog, owner-only firewall, ledger |
| Appwrite/non-equivalent comparisons misleading | High | Preserve blocked and non-equivalent rows, no ranked claim |
| Prior candidate not integrated or branch changed | High | G0 resolve exact state and owner-selected base, fresh baseline |
| Optimization neutral after accounting for variance | Medium | Revert and log; no maintainability debt |
| Missing crash test environment | High for journal mutation | Owner-run safe setup or preserve old journal, report not run; no waived proof |

## 13. Reference notes

Prior plan at existing workspace tasks/plan.md and tasks/todo.md (one-phase remediation revision 2): read as historical governance; not overwritten. Historical report and latest agent-pasted results are planning inputs, not verified raw evidence.

Official references for implementation agent to consult for the chosen versions:
- Go Diagnostics: https://go.dev/doc/diagnostics (profiles and tracing; isolate diagnostic overhead).
- PostgreSQL documentation: https://www.postgresql.org/docs/ (consult exact 17/18 sections for EXPLAIN, pg_stat_statements, pg_stat_io, RLS, WAL, asynchronous commit, index creation/concurrency). Do not copy commands or behavior from newer releases blindly. In particular, keep acknowledged commits durable; disabling synchronous commit can lose recently acknowledged transactions after a crash.

**Owner decision at kickoff:** approve base resolution, branch/worktree, new bounded budget, immutable metadata reuse scope, no-merge policy, resource envelope and diagnostic-only claim boundaries. Optional competitor/VPS addenda require separate explicit approval. The agent should proceed autonomously through already-authorized routine steps, not prompt at every subtask. Stop only genuine material changes/security/privilege/budget/identity blockers.
