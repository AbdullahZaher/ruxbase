# A11 Secondary Certification — PR #92 cron drain fix (teardown-window admission hold)

- Candidate commit: 4831ded99da65c46853913e2dcdaf7f4dd7e9523
- Candidate tree: 91609631a056ecc4f9f60513aa96889028dc247d
- Base (merge-base): 4e8dbb4e718edc2ec54d55ef7ed81450f4ab62d8
- Parent of candidate: f297d96490bfa6daf59f8432c615b1fd5453eb94
- PR: https://github.com/AbdullahZaher/ruxbase/pull/92 (open, head verified equal to the candidate commit above)
- Review worktree: pristine detached worktree at the candidate commit, verified clean (HEAD, tree, parent matched before any test ran)

## Findings

Identity and delta (verified directly, not taken from context):

- Against the base, exactly six files changed: `core/base.go`, `core/base_cron_drain_test.go`, `docs/contracts/reference.json`, `tools/cron/cron.go`, `tools/cron/cron_drain_test.go`, `tools/cron/cron_test.go`. `scripts/check-recovered-panics.sh` is identical to the base. Against predecessor f297d964 only five files changed: `tools/cron/cron.go` (teardown holds), `tools/cron/cron_drain_test.go` (hold test), `core/base.go` (BeginTeardown/deferred EndTeardown), `core/base_cron_drain_test.go` (teardown-window test), and the `core/base.go` pin line in `docs/contracts/reference.json`.
- Pin: all 57 reference evidence blobs recompute to this tree (zero mismatches); the `core/base.go` pin equals the new blob f0fbd1905c895829d5ab518706d9bcb51900edc9. Hosted website `build` passes on this head at cutoff (below).
- Supersession chain: 5aa4f9cb → b60e0952 → 7e5f92a2 → b634a4e1 → cd94ff5a → f297d964 → 4831ded99da65c46853913e2dcdaf7f4dd7e9523 (full hashes in the JSON record). No superseded candidate is certified by this record.

Admission-boundary semantics (scrutinized in source):

- Hold pairing in `BeginTeardown`: under one `mux` section it runs the internal `stop()`, increments `teardownHolds`, and snapshots `idleCh`. On the nil-channel fast path it returns nil with the hold retained — correct, because the caller still has a teardown window to cover even when no job is in flight (the window test exercises exactly this idle path). On the wait path, channel closure returns nil with the hold retained; context expiry decrements the hold itself and returns the error. So every increment is released exactly once: either by `BeginTeardown` itself on timeout, or by the caller's single `EndTeardown` on success. `EndTeardown` decrements only when `teardownHolds > 0` (no underflow; a stray extra call is a no-op rather than a negative count, at the price of masking a double-End bug — the documented contract is exactly-once, and the in-tree caller satisfies it structurally, see below).
- `ClearBootstrap` placement: `BeginTeardown` is the first step of the bootstrap-clear handler; on error it returns the wrapped error immediately — the deferred `EndTeardown` is registered only after the error check, so the abort path never double-releases (Begin already self-released) — and on the success path the deferred `EndTeardown` runs when the handler returns, covering the module-error return (joined `errs`), the success return, and panic unwinding. Admission therefore stays closed from drain start until every teardown step (module shutdown, cluster stop, DB pool release) has completed, closing the window where a `Start` after the last `StopAndDrain` returned but before teardown finished could resurrect scheduling against builders being released.
- Concurrent holders: `teardownHolds` is a refcount under `mux`; one holder's `EndTeardown` cannot reopen admission while another hold remains (`TestCronBeginTeardownHoldsAdmission` proves two-holder behaviour, including idle fast-path retention). `Start` racing `BeginTeardown` entry or the last decrement is linearized by `mux` acquisition: admitted strictly before the hold (then killed by Begin's internal `stop()`) or rejected while any hold/drain ref is active. `SetInterval` restart reaches the same `Start` guard. `Stop()` during a hold remains idempotent cancellation and does not touch either counter.
- `BeginTeardown` from inside a job: the snapshot epoch includes the calling job, so the wait can only end by context expiry; it then self-releases the hold and returns the error with scheduling left stopped (`stopped` is set only by internal `stop()` and cleared only by an admitted `Start`, grep-verified). In `ClearBootstrap` that error aborts teardown with DB builders retained, exactly as the predecessor's external-timeout path. Safe and bounded.
- Retry after abort: a later `ClearBootstrap` re-enters `BeginTeardown`, re-snapshots the then-current epoch, and proceeds; `stopped` persisting across the abort is intended (admission stays closed until an explicit admitted `Start`, which bootstrap/serve normally issues). Standalone `StopAndDrain` semantics are unchanged and transient by design: after it returns, `Start` is admitted again when no teardown hold exists; callers needing protection across a multi-step teardown must use `BeginTeardown`/`EndTeardown`, as `ClearBootstrap` now does.
- PR92-9 disposition (teardown-window admission): RESOLVED. Evidence: executed negative control at f297d964 with only the new core test file copied — `TestClearBootstrapTeardownWindowRejectsStartAdmission` fails behaviourally in 0.14s ("Start resurrects scheduling during teardown window") with the blocking-module parking teardown deterministically after drain completion; on this candidate it passes (0.19s), as do the cron hold test (compile-RED pre-fix: `BeginTeardown undefined`) and all predecessor tests. The concurrent-drain slice of PR92-9 resolved in the predecessor remains resolved (refcount untouched except for the additive hold check in `Start`).
- All other predecessor properties are untouched by this delta (diff-confirmed): generation-guarded ticks, counter-under-mux tracking, non-blocking `Stop`, bounded abort with retained DBs, channel-synchronized tests.

Compatibility: additive exported `BeginTeardown`/`EndTeardown` only; no existing signatures change, no `apis/` or golden changes. One semantic note: `Start` is now also a silent no-op while any teardown hold is active, including the idle fast-path hold until the holder calls `EndTeardown` — intended admission control, documented on the new API.

## Tests

Candidate-directed runs executed by this reviewer in the pristine detached worktree at 4831ded9 (PostgreSQL 18 assigned server, port 55418, `RUXBASE_RLS_STRICT=true` for core/apis runs):

- Pins: 57/57 reference evidence blobs recompute to this tree; `core/base.go` pin matches its blob.
- `gofmt -l` on all five changed Go files: clean. `go build ./tools/cron/ ./core/`: pass. `go vet -structtag=false ./tools/cron/ ./core/`: pass.
- `go test ./tools/cron/ -count=1 -race`: pass (`ok ... 1.480s`), including `TestCronBeginTeardownHoldsAdmission` and all predecessor drain/admission tests.
- All three core drain tests with `-race`: `TestClearBootstrapDrainsInflightCronJobBeforeDBTeardown` pass (2.55s), `TestClearBootstrapDrainTimeoutRetainsDBsAndRetrySucceeds` pass (15.24s), `TestClearBootstrapTeardownWindowRejectsStartAdmission` pass (0.19s).
- Core subset `go test ./core/ -run '^(Test.*Cron.*|Test.*Bootstrap.*|Test.*BaseApp.*)$' -count=1`: pass (`ok ... 28.528s`).
- `go test ./apis/ -run '^TestCollectionUpdate$' -count=1 -json` plus `bash scripts/check-recovered-panics.sh` on the JSON: exit 0, zero fail events, checker exit 0.
- Negative controls at f297d964 (scratch worktree, new test files only): window test fails behaviourally in 0.14s; cron hold test compile-fails (`BeginTeardown undefined`). Both honest pre-fix REDs.

Hosted state at cutoff 2026-12-13T06:14:06Z (`gh pr checks 92`, PR head exactly 4831ded99da65c46853913e2dcdaf7f4dd7e9523): website `build` pass (54s), `dev` ubuntu/macos/windows pass, `compose`, `foundation`, `quickstart`, `sdk`, `trace`, `ui` pass; `test (17)`, `test (18)`, `lint`, `lighthouse`, `release-snapshot`, `starter-integration`, and CI `build` pending at cutoff; Graphify `skipping`. `agent-certification`/`gate` red with "no evidence commits under certification/pr-92/ on top of the candidate" is the expected pre-evidence state, not a code failure.

## Limitations

- qualificationPass=false. This record is a secondary A11 assessment of the frozen candidate only; it does not assert any broader qualification.
- Production status: NO-GO. Nothing in this review authorizes production use.
- No merge, deployment, tag, or release action was performed or is implied; only read-only GitHub queries were made against the PR.
- A11-S92-02 (info, open, unchanged): unbounded/nil-context drain calls from inside the drained set can block by caller choice (a nil context to `BeginTeardown` would panic after incrementing the hold; all in-tree callers pass bounded contexts); `EndTeardown`'s underflow guard masks double-End caller bugs rather than failing loudly, per its documented exactly-once contract.
- `Start` during an active hold/drain is a silent no-op by design and must be re-called after `EndTeardown`/drain completion; manual `Job.Run` remains untracked by design; plain `Drain` does not close admission (teardown uses `BeginTeardown`).
- Hosted checks were still pending at cutoff; this record relies on the locally executed candidate tests for the behaviours it certifies.

## Verdict

PASS

The frozen candidate at the commit and tree named at the top of this report keeps scheduling admission closed across the entire teardown window, pairs every BeginTeardown acquisition with exactly one release, and preserves all predecessor semantics. PR92-9 is resolved with executed behavioural red/green evidence, the full local battery passes on PostgreSQL 18 under the race detector, and hosted checks on this head are passing or pending. qualificationPass=false, production NO-GO, and no merge or deployment was performed by this reviewer.
