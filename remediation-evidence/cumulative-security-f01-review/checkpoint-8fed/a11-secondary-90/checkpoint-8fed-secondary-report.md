# A11 independent Secondary assessment — PR 90 checkpoint

## Identity and provenance

Frozen application commit: `8fedcca743dfe9ead2570c890d19aab5b37cc438`.
Frozen tree: `62cfab7ef5a73903355c4db75d570e91e0e6f549`.
Protected base: `73c17a053978cf78bea5bfc7d0ea1c12cb93697b`, tree `397d41f7520d12b57f69eb0ef41c26b5ccc933a6`.

This report is my own independently invoked Secondary work in session `/root/a11_secondary_90`, Codex/GPT-6 (exact runtime model alias was not exposed). I did not implement or fix the candidate. I received requirements and implementation evidence as claims and did not consult the Primary's assessment or verdict. The first durable session artifact was created at 2026-12-12T10:08:31Z; this is an observed provenance anchor, not a claim to know the runtime's unexposed session-start instant. Implementing sessions disclosed by the coordinator: `/root`, `/root/a02_f01_tests`, `/root/a03_capture_review`, `/root/a05_f01_review`, earlier `/root/a04_tenancy`, `/root/a05_realtime`, `/root/a07_sync`.

I verified the clean checkout's commit/tree before inspecting or building. The cumulative diff contains 331 files, 77,233 insertions and 9,056 deletions. The integration checkpoint `a81cdb6c6e1b015d0307f665d72be8685e27c4ad` has the disclosed PR82 and PR89 parents. Historical PR82 certification is not approval of this candidate. During this assessment the coordinator began a narrow validator-test correction in the same source checkout; my API/e2e candidate binaries had already been built, and all original-candidate results below refer to those binaries. No result certifies the forthcoming descendant. I modified only my own scratch artifacts and disposable databases, used no ambient credentials, made no source edits, posted no PR reviews/messages, and performed no merge, production or VPS action.

## Findings

### A11S90-F01 — High, mandatory, open: retention can silently erase an unreleased committed event

Relevant production symbols are `realtimeObserveCapturedCommits` in `apis/realtime_durability.go`, `realtimeFrontier.step`/`run` in `apis/realtime_frontier.go`, and `Cluster.DeleteExpired` in `core/cluster/maintenance.go`.

An unresolved earlier transaction correctly holds the release horizon. A later committed capture is nevertheless marked first-observed and given a five-minute expiry while it remains unreleased. Maintenance deletes expired capture rows without proving they were released, recording a replay gap, or closing the affected connected stream. Once the earlier transaction ends, the stream can receive a later cursor after the omitted event.

I independently reproduced this on both PostgreSQL 17 and 18 using the exact candidate test code plus my own additional regression test provided only through Go's read-only source overlay. The probe opens an authenticated tenant SSE subscription, holds an earlier assigned XID, commits a victim record, verifies one durable and observed capture while the stream still contains only PB_CONNECT, then advances that capture's expiry to simulate passage of the five-minute retention interval. It calls the real `Cluster.DeleteExpired`, releases the held transaction, and commits another record. Both runs receive the later record with its journal cursor, never the victim, never PB_RESYNC_REQUIRED.

PG17 log: held XID 844; `foundVictim=false foundLater=true resync=false`. PG18: held XID 858; the same result. Both regressions fail with `committed capture silently pruned while frontier was blocked; stream advanced past loss without resync`. This is a data-integrity failure within F01's safe unresolved-transaction horizon and bounded retention contract, not a failure of atomic source/journal commit. The test injects expiry time; it does not run five minutes of wall time. Production code explicitly imposes no five-minute bound on transaction duration, and the release path warns about stalls without ending this connection. A corrected candidate needs independently demonstrated preservation or explicit recoverable failure across this boundary; simply passing the existing short-stall tests does not close it.

### A11S90-CI01 — Medium, mandatory, open at this frozen checkpoint: capacity validator contradicts capture inventory

The coordinator supplied the exact-head capacity(17) failure artifact. I inspected `tests/e2e/audit10_capacity_test.go`, `scripts/validate-audit10-runtime.py:104` and the ZIP's JSONL/validation output. The Go workload passes; the validator requires `_realtime_events.rows == 0` at every phase and exits with `unexpected fixture registry/replay inventory`. Raw source/capture cardinalities are exactly 0/0, 1000/1000, 2000/2000, 2000/2000 and 2000/2000 for before, growth_0, growth_1, full and after_cleanup. These observations are consistent with atomic capture, not evidence of a retention leak. The validator must assert the exact intended capture inventory while preserving bounds and negative tests; removing the assertion would weaken coverage. The coordinator indicated a correction is being prepared. I have not approved or tested its future identity in this checkpoint report.

## Tests independently executed

I reviewed the supplied runner scripts before using their structure to create my own runners. Candidate binaries were independently compiled with Go 1.27.5 using an empty environment, offline module cache, denied network, source read-only permissions and scratch-only writes. Docker runs used local pgvector PostgreSQL17/18 images, `--network none`, read-only root and source mounts, dropped capabilities, no-new-privileges, postgres user, temporary scratch/socket filesystems, two CPUs and 4 GiB memory. Each run initializes its own disposable database with `ruxbase_app NOSUPERUSER NOBYPASSRLS`; no existing container was altered.

- `bash .../a11-secondary-90/build.sh apis`: PASS. Builds exact-candidate `apis.test`.
- First e2e build: BLOCKED by the unavailable cobra module in the initially chosen read-only cache; log preserved. Using the supplied complete offline read-only cache, `build-e2e.sh tests/e2e`: PASS.
- `run-tests.sh 17` and `run-tests.sh 18`: PASS, 16 top-level tests per major, no skips. The regex includes atomic capture/cache/snapshot tests, rollback and savepoints, out-of-order commits, native bulk/cascade, unhooked SQL connected/reconnect, physical PostgreSQL immediate crash, lost COMMIT acknowledgement, legacy late commit and pending timestamp recovery, idle backlog, ephemeral current authorization, and combined current auth/membership predicates.
- `run-e2e.sh 17` and `18`: PASS with strict RLS, six top-level tests per major, no skips: unscoped cascade/relation cleanup denial, anonymous/external/tokenless-owner tenant denial, service scope requirements, capture migration injected failure and retry on clean/populated tables, and legacy-policy migration failure/retry.
- `run-ordinary-e2e.sh 17` and `18`: PASS, the same six tests per major under ordinary RLS, no skips.
- `run-retention-probe.sh 17` and `18`: FAIL, reviewer-authored regression `TestA11RetentionCannotSkipAnUnreleasedCommittedCapture`, evidence for mandatory A11S90-F01.
- Preliminary restricted-role SQL horizon probe: PASS as a negative investigation; another role's backend_xid remains visible and the horizon did not cross it in this small probe. It establishes no high-load or cross-database guarantee.
- Manifest digest comparison: PASS for all 25 declared source-file and 24 committed-evidence digests. I did not rehash every external scratch artifact listed by the manifest or rerun its entire verification matrix.

All reviewer logs, scripts, overlay and probe source are retained under `/Users/abdullahzaher/.codex/worktrees/cumulative-evidence/scratch/a11-secondary-90/`; `evidence-sha256.json` binds them. The first probe compile error (fixture interface lacks DatabaseURL) and its corrected rerun are both retained. Build/setup attempts are not reported as application test failures or discarded.

## Inspection scope and limitations

Directly inspected production implementation and/or focused diffs include `core/realtime_capture.go`, `internal/realtimedurability/install.go`, `apis/realtime_durability.go`, `apis/realtime_frontier.go`, `apis/realtime_cluster.go`, the authorization/delivery blocks of `apis/realtime.go`, `apis/realtime_broadcast_presence.go`, `apis/realtime_access_memo.go`, `core/presence.go`, `core/tenant_scope.go`, `core/tenant_ownership.go`, `core/rls.go`, `core/rls_sync.go`, the principal definitions in `core/principal.go`, `apis/record_tenant.go`, the tenant guard integration in `apis/record_crud.go`, `core/db_tx.go`, `core/cluster/maintenance.go`, and the forward atomic-capture/verified-authority/tenant-scope migration files. Tests directly read include atomic capture, horizon, stall, observer fixture/stream helpers, ephemeral authorization, capture/policy migration and capacity accounting. I also read AGENTS, certification policy/gate/schema/example record, upstream reference/ancestry policy, roadmap/checklist/protocol context and the engineering report/manifest/verification/performance structures.

The record deliberately lists actual inspection coverage. I stopped short of claiming exhaustive inspection of all 331 changed files after establishing a mandatory reproducible defect. Gate completeness therefore cannot be asserted for this checkpoint. Full offline-sync transaction/receipt/history, SQL gateway/RPC, generated-reference, CI-script and performance-harness cumulative coverage remains to be completed before any passing certification. Passing the focused fixture tests does not independently prove every cascade/concurrency case or F02 cross-node delayed roster revalidation. The remote live PR, ruleset and all required CI statuses were not independently fetched; the supplied capacity artifact was read directly and bound by digest. No formal B01–B13 acceptance, SDK/UI/full race run, deployment, VPS or 168-hour qualification occurred.

The supplied performance data are diagnostic only: three sequential pairs per major, shared host, PostgreSQL/bootstrap included in cgroup figures. I do not close strict S7, R05-A/B/C, A11P-82-01, historical S4, memory or production findings. `qualificationPass=false`; production remains NO-GO. A later code change requires an exact new-candidate review.

## Verdict

REQUEST_CHANGES

Mandatory A11S90-F01 is independently reproduced on both supported PostgreSQL majors. This checkpoint is not certification approval and is not permission to merge, qualify, deploy or publish.
