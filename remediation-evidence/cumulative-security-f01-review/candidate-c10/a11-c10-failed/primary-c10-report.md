# Independent A11 Primary assessment — PR 90, c10

## Identity and independence

Candidate commit: `6b7388d221fc9ddd67c418d00437fcecae1b603e`
Candidate tree: `903f33cb0cfa06823f132253f3efe0d8cc4f5dce`
Protected base and merge-base: `73c17a053978cf78bea5bfc7d0ea1c12cb93697b`
PR: https://github.com/AbdullahZaher/ruxbase/pull/90

This assessment was freshly invoked at 2026-12-12T17:11:27Z in collaboration session `/root/a11_primary_90`, assessment ID `a11-primary-c10-20261212T171127Z`. The model is inherited GPT-6; its exact runtime build identifier is not exposed. This is a new read-only invocation in the same genuine session, not a fabricated new runtime. I have not participated in authoring or fixing the candidate. No source, ref, PR, historical evidence, gate, ruleset or certification directory was modified. No GitHub review/comment, merge, VPS action, deployment or production operation was performed.

I independently verified commit/tree/merge-base and exported an immutable source-c10 snapshot into my scratch directory. All 2,751 tracked blobs matched their frozen Git objects, with zero mismatches. My builds and runtime source mounts used that snapshot. Earlier candidate verdicts were not reused as the current decision. Historical Secondary artifacts were inspected only structurally and by digest; I did not seek or use their findings or current assessment.

## Scope and inspected paths

Critical scope is true. The complete protected-base diff contains 395 changed paths. The JSON inspected_files list includes every one, including committed evidence. Inspection-index.json records a SHA-256 and inspection method per path. For 339 paths I revalidated exact identity with blobs already inspected in this independent session; the other 56 paths received fresh delta/content/schema/outcome inspection. The semantic source delta, new regression assertions and current documentation were inspected directly. Evidence logs were classified by actual pass/fail and setup/rerun markers, not treated as a prewritten verdict. All 38 entries in the c10 raw-evidence SHA256SUMS independently match.

This coverage is targeted rather than a claim to have read every line of all generated declarations, historical records or long test logs. Critical runtime assurance covers atomic capture and pruning fences, delivery/replay authorization, joined-tenant resolver errors, reserved identity lookup, CRUD and SQL boundaries, sync transaction/savepoints/receipts, migration compatibility, generated references and performance/qualification claims. Repository policy and the existing certification-gate schema govern this record. Neither was changed.

## Findings

### A11P-C10-01 — HIGH, mandatory, open: joined-tenant uncertainty is still lost in snapshot delivery

Source: `apis/realtime_cluster.go`, realtimeSnapshotMatches, around lines 525–527; related error producer: `core/record_field_resolver.go`, RecordFieldResolver.UpdateQuery and withTenantRestriction.

The resolver now retains a failed tenant-authority lookup and returns it from UpdateQuery. However, realtimeSnapshotMatches still converts an UpdateQuery error to `(false, nil)`. A deleted-record snapshot whose rule reaches a tenant-scoped relation therefore receives a completed-denial result when authorization is actually undecided. The surrounding delivery path does not discard the stream and can accept a subsequent cursor, concealing the missing authorized event.

I independently reproduced this on PostgreSQL 17 and 18 using real disposable collection mutations and captured delete snapshots. Positive authorization was established normally. A narrowly injected infrastructure failure in the joined membership lookup then caused the first snapshot to be withheld while the second cursor was accepted on the still-open stream. Actual output on both majors: `positive authorization=true; joined lookup interrupted=true; received=[second-cursor]; discarded=false`. The safety assertion fails.

The independent no-fault control passes on both majors and receives `[first-cursor second-cursor]` on an open stream. This distinguishes the error-handling defect from an invalid authorization fixture. Logs independent17.log and independent18.log preserve both controls and the failing assertion. The first version of my scratch fixture used invalid short model IDs and failed before the behavior under review; those initial logs and fixture are retained separately. I corrected only the scratch fixture and reached the substantive result above. No source fix was authored.

Required disposition: retain infrastructure errors through the snapshot resolver boundary so uncertain delivery stops before a later cursor can hide an event. The analogous UpdateQuery handling in the current-record subscription-filter path also deserves review; I inspected that similar error-folding branch but did not independently execute a distinct current-filter regression. This report does not provide an abuse workflow or claim an end-to-end exploitation test.

### A11P-C10-02 — MEDIUM, mandatory, open: contract reference pins do not match the frozen candidate

`docs/contracts/reference.json` contains two independently verified mismatches:

- `docs/REALTIME.md`: pinned Git blob c4c69aabce666936e6ac836f17c70a6bad90c644; actual d38f7171d1467eb197cc188641f892aa7dd455f6.
- `apis/record_crud.go`: pinned Git blob f4c25bec8497e25e7437b7b3192375804a4fc6c8; actual e5243c915444f079ec45659b58a827a0ca92cf80.

The other 55 pins match. This is current-candidate evidence inconsistency, not an earlier candidate's failure. Exact-current hosted docs-build-candidate run 49002154181 and docs-performance run 49002154166 both fail; independently retrieved logs explicitly report `Reference evidence changed: docs/REALTIME.md`. Both the static inventory and hosted errors are retained in this scratch evidence. Existing green docs-status output does not establish that the sealed reference build passed.

### A11P-C10-03 — LOW, nonmandatory, open: generated declarations omit the new typed identity helper

The new exported core.CheckTenantMemberId is absent as checkTenantMemberId from the committed generated types.d.ts. The generator configuration includes all core package functions. This is a source/generated-artifact alignment observation; I did not regenerate candidate source or demonstrate a runtime JavaScript failure. Refresh/reconcile generated declarations in the bounded correction. It does not by itself establish a security bypass.

## Fresh tests actually executed

I independently built the API and e2e test binaries from source-c10 using Go 1.27.5, an empty environment and the reviewed offline module cache, with GOPROXY=off/GOSUMDB=off and network-denying build sandbox. Writes were confined to my scratch directory. Database runs used isolated no-network Docker containers with read-only root/source mounts, dropped capabilities, no-new-privileges, disposable PostgreSQL tmpfs and a non-superuser/NOBYPASSRLS application role. No ambient application credentials, production/VPS data or external service target was used.

- PG17 and PG18: 28 top-level API tests per major passed, zero skips/failures. The subset includes atomic capture, retention/prune fencing, snapshot/current authorization errors, tenant authority, cumulative sync and the three new c10 membership/endpoint/joined-current regressions.
- PG17 and PG18: 17 top-level strict-RLS e2e tenant, SQL Gateway and migration tests per major passed, zero skips/failures.
- PG17 and PG18: my original independent reserved-identity uncertainty regression now passes; the real reservation remains reserved when its metadata read is interrupted. The candidate's typed helper and endpoint tests also pass. This is positive evidence for that bounded correction, not reuse of a previous verdict.
- PG17 and PG18: independently authored joined-snapshot no-fault controls pass; the joined-snapshot infrastructure-error safety regression fails, linked to A11P-C10-01. Each mixed independent run correctly exits1. Neither failure is waived.
- Independent contract-pin verification fails with exactly the two mismatches in A11P-C10-02. Independent verification of 38 c10 raw-log checksum entries passes.

The JSON and test-summary.json distinguish individual passing controls from overall failing mixed runs. Raw logs, commands, sandbox/runners, probe source and overlay, binary identities and SHA-256 evidence are retained. Earlier fixture/setup failures in implementation evidence and in my own scratch probe remain visible, distinct from substantive failures and successful reruns.

## F01–F04, integration and migration assessment

F01 implementation and its retention correction are unchanged in this delta and remain present in the exact current blobs. PostgreSQL row triggers capture supported collection mutations and NEW/OLD snapshots in the same source transaction; capture rejection aborts the mutation, and transaction/savepoint rollback removes the obligation. Source ID changes, bulk writes, native cascades, direct SQL and collection DDL lifecycle use the existing logged journal. Post-commit hooks only wake the bounded frontier. Pruning and its durable highest-pruned-position fence are one SQL transaction/statement; a fence failure rolls back deletion. Connected streams and exact/timestamp replay reject unverifiable pruned history, while fresh bindings establish a baseline. Fresh selected regressions on both majors pass, including writer/acknowledgment loss, physical database crash, delayed timestamp observation, unresolved-transaction horizons and concurrent prune fencing. Delivery remains at least once within the existing bounds.

F02 has improved reserved-identity and joined-current authorization handling. CheckTenantMemberId now distinguishes confirmed table absence from errors; IsTenantMemberId conservatively reserves uncertain identities, and auth creation stops on lookup failure. The resolver records joined authority errors for authorization callers. Those inspected corrections and their fresh tests pass. The snapshot consumer still drops the new resolver error, so F02 cannot be certified complete on this candidate.

F03/F04 remain supported by inspected unchanged write guards, restrictive RLS and fresh strict-RLS tests: non-superuser unscoped/cross-tenant cascades and relation cleanup reject and roll back; external/anonymous tenant settings alone do not confer authority; trusted tokenless service scope remains bounded by persisted service permissions/status and session ownership. Token-bound presence and delivery-time identity/member checks remain in the inspected source.

Offline sync retains its outer transaction, per-mutation savepoints, row-lock and cancellation boundaries, post-wait authorization, commit-dependent acknowledgments, durable delete receipts and recreated-record protection. SQL Gateway/RPC keep bound values, exposure/rule/column checks and the existing trusted-function boundary. Fresh migration regressions pass for clean/populated capture and legacy policy installation, injected late SQL failure, rollback and retry. Generic downgrades remain rejected; coordinated cluster-stop and reviewed backup/recovery requirements remain. No deployment or live upgrade was rehearsed.

The c10 documentation resolves the earlier current-versus-historical atomic-capture wording, but its reference hashes were not refreshed. Integration ancestry and protected base remain fixed; historical evidence is retained rather than overwritten. The added raw logs include both failures and reruns and their checksum manifest matches; this integrity check does not independently establish every implementation claim as passing.

## Performance, hosted status and limitations

Performance evidence remains explicitly diagnostic. No approved full B01–B13 or memory-budget acceptance is established by the retained comparisons. I did not independently run a full performance, multi-host fault or formal soak campaign. The c10 README's retained comparison is historical diagnostic evidence, not a new accepted benchmark or current production qualification. No threshold was relaxed in this assessment.

At my exact-current hosted observation, capacity and several diagnostic/documentation workflows pass, docs-build-candidate and docs-performance fail as described, and main CI remains in progress. Earlier green jobs and another SHA's results are not substituted. There is no complete current passing mandatory hosted matrix at this report freeze. Hosted statuses/logs are independently observed evidence, not commands claimed as executed by A11.

Coverage is the transparent 395-path targeted inspection and exact-blob revalidation described above; it is not formal proof or line-by-line review of all generated/historical material. Only the listed tests were freshly executed independently. A second critical-scope assessment and owner decisions remain separate. Strict S7, formal R05-A/B/C, A11P-82-01, historical S4, full budgets and memory findings remain open unless independently closed elsewhere. `qualificationPass=false`; production NO-GO; targeted VPS readiness is not established. No merge, acceptance, release or deployment is authorized by this report.

## Verdict

REQUEST_CHANGES

The independently reproduced open mandatory snapshot-authorization defect and exact-candidate reference/hosted-build failures block certification. Passing bounded corrections and selected tests do not override those findings.
