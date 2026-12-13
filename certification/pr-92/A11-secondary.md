# A11 Secondary Certification — PR #92 cron drain fix (refcounted StopAndDrain admission)

- Candidate commit: f297d96490bfa6daf59f8432c615b1fd5453eb94
- Candidate tree: 6bdbb84fbc9bc72851e0d79e107730e06a355443
- Base (merge-base): 4e8dbb4e718edc2ec54d55ef7ed81450f4ab62d8
- Parent of candidate: cd94ff5ac2d385c9fd5e59b5dc10d774a3b2fb33
- PR: https://github.com/AbdullahZaher/ruxbase/pull/92 (open, head verified equal to the candidate commit above)
- Review worktree: pristine detached worktree at the candidate commit, verified clean (HEAD, tree, parent matched before any test ran)

## Findings

Identity and delta (verified directly, not taken from context):

- Against the base, exactly six files changed: `core/base.go`, `core/base_cron_drain_test.go`, `docs/contracts/reference.json`, `tools/cron/cron.go`, `tools/cron/cron_drain_test.go`, `tools/cron/cron_test.go`. Against predecessor cd94ff5a only three files changed: `tools/cron/cron.go` (draining bool → `drainRefs` refcount), `tools/cron/cron_drain_test.go` (new concurrent-admission test), and `core/base_cron_drain_test.go` (one `HasStarted` admission assertion). `core/base.go` and `docs/contracts/reference.json` are byte-identical to cd94ff5a (same blobs), so the pin is unchanged and still valid; independently, all 57 reference evidence pins recompute to this tree with zero mismatches.
- Supersession chain: 5aa4f9cb35cfec8651ae7849bc5c3df334ab3f4a → b60e095243394fc57f6dce4b10ef1e06cf8649d0 → 7e5f92a265ecd99f1c555db114c994104172fd23 → b634a4e1f521854f02bae3ab0612c71538afd852 → cd94ff5ac2d385c9fd5e59b5dc10d774a3b2fb33 → f297d96490bfa6daf59f8432c615b1fd5453eb94. No superseded candidate is certified by this record.

Admission semantics (scrutinized in source):

- Refcount correctness: `StopAndDrain` increments `drainRefs` under `mux` in the same critical section as the internal `stop()` and the `idleCh` snapshot, and decrements exactly once under `mux` on every path — the nil-channel fast path (immediate decrement and return) and the post-wait path (success or context expiry). Increment/decrement pairing is therefore exact under the single lock: no path double-decrements, none leaks (the job-panic path never touches `drainRefs`; decrement lives in the drain caller, and a panicking job still closes the epoch via the deferred `jobFinished`). One API-misuse caveat, unchanged from plain `Drain`: passing a nil context would panic on `ctx.Done()` after the increment and leak the count — callers consistently pass real contexts (`ClearBootstrap` uses a timeout context), so this is a documented limitation, not a reachable defect in-tree.
- Admission closure: `Start` returns as a no-op while `drainRefs > 0` (checked under `mux`), and `SetInterval` on a started cron routes through `Start`, so it is rejected identically while any drain is active (the interval value itself is recorded under `mux` and applies at the next admitted `Start`). `Stop()` during an active `StopAndDrain` is idempotent scheduling cancellation and does not touch the refcount. Plain `Drain` deliberately does not take a reference and does not close admission: it is a snapshot wait whose documented meaning is "jobs in flight when called" (jobs launched into the same still-open epoch are also waited for; jobs of a later epoch after zero are not) — `ClearBootstrap` uses `StopAndDrain`, not plain `Drain`, for the protected boundary, so this interplay does not weaken teardown.
- Stopped-flag discipline (audited by grep over `cron.go`): `stopped` is set true only in the internal `stop()` and set false only in `Start` after the `drainRefs > 0` rejection check. There is no other path that reopens scheduling. After an aborted (timed-out) `StopAndDrain`, `stopped` persists and `HasStarted` is false until an explicit `Start` — now also asserted in the core timeout test.
- Linearization edges: `Start` racing the last decrement is decided by `mux` acquisition order — before the decrement it is rejected (safe direction for teardown), after it, it is admitted as a new generation whose launches are tracked for any subsequent drain; a `StopAndDrain` starting after such an admitted `Start` stops its timer under `mux` and gen/stopped rejection prevents launches. ClearBootstrap retry-after-abort semantics from the predecessor are preserved verbatim (`core/base.go` unchanged): drain first, wrapped-error return with builders retained, later retry completes — re-proven here by both core tests passing.
- PR92-9 disposition (concurrent StopAndDrain callers prematurely reopening admission): RESOLVED. Evidence: at cd94ff5a the boolean guard let the first (timed-out) caller clear admission while a second drainer was still active, and `Start` resurrect­ed scheduling; the refcount keeps admission closed until the last caller decrements. Executed negative control at cd94ff5a: `TestCronConcurrentStopAndDrainKeepsAdmissionClosed` fails in 0.20s ("Start resurrected scheduling while second drain still active"); on this candidate it passes, including the post-drain explicit-`Start` reopening assertions. The sibling core `HasStarted` assertion is a guard that passes on both commits (verified: timeout core test passes at cd94ff5a in 15.7s) and is reported as such, not as RED.
- Everything else from the predecessor design is unchanged by this narrow delta and remains as certified last cycle: generation-guarded stale ticks, counter-under-mux in-flight tracking with panic-safe defer ordering, `Stop` non-blocking from any goroutine, bounded `ClearBootstrap` abort with retained DBs, and the test-synchronization cleanups. The remaining known residuals are unchanged: unbounded-context `Drain` from inside the drained set can self-deadlock by caller choice (info), manual `Job.Run` untracked by design.

Compatibility: no signature changes at all in this delta (only the unexported field and its two use sites); exported surface versus base remains the additive `StopAndDrain`/`Drain` from the redesign. No `apis/` or golden changes.

## Tests

Candidate-directed runs executed by this reviewer in the pristine detached worktree at f297d964 (PostgreSQL 18 assigned server, port 55418, `RUXBASE_RLS_STRICT=true` for core/apis runs):

- `gofmt -l` on all five changed Go files: clean. `go build ./tools/cron/ ./core/`: pass. `go vet -structtag=false ./tools/cron/ ./core/`: pass.
- `go test ./tools/cron/ -count=1 -race`: pass (`ok ... 1.553s`), including `TestCronConcurrentStopAndDrainKeepsAdmissionClosed`, both `StopAndDrain` tests, and the full predecessor suite.
- Both core drain tests with `-race`: pass (`ok ... 19.381s` total; the timeout-retains-DBs test includes the real 15s bound, retained-builder and `HasStarted` assertions, and the successful retry).
- Core subset `go test ./core/ -run '^(Test.*Cron.*|Test.*Bootstrap.*|Test.*BaseApp.*)$' -count=1`: pass (`ok ... 27.169s`).
- `go test ./apis/ -run '^TestCollectionUpdate$' -count=1 -json` plus `bash scripts/check-recovered-panics.sh` on the JSON: exit 0, zero fail events, checker exit 0.
- Pins: 57/57 reference evidence blobs recompute to this tree; `core/base.go` and `reference.json` blobs identical to predecessor cd94ff5a.
- Negative controls at cd94ff5a (scratch worktree, new test files only): admission test fails behaviourally in 0.20s; core `HasStarted` guard passes on both commits (15.7s), as expected for a guard assertion.

Hosted state at cutoff 2026-12-13T05:47:48Z (`gh pr checks 92`, PR head exactly f297d96490bfa6daf59f8432c615b1fd5453eb94): website `build` pass (40s), `dev` ubuntu/macos/windows pass, `compose`, `foundation`, `quickstart`, `sdk`, `trace`, `ui` pass; `test (17)`, `test (18)`, `lint`, `lighthouse`, `release-snapshot`, `starter-integration`, and CI `build` pending at cutoff; Graphify status `skipping`. `agent-certification`/`gate` red with "no evidence commits under certification/pr-92/ on top of the candidate" is the expected pre-evidence state, not a code failure.

## Limitations

- qualificationPass=false. This record is a secondary A11 assessment of the frozen candidate only; it does not assert any broader qualification.
- Production status: NO-GO. Nothing in this review authorizes production use.
- No merge, deployment, tag, or release action was performed or is implied; only read-only GitHub queries were made against the PR.
- A11-S92-02 (info, open, unchanged): `Drain`/`StopAndDrain` with a nil or unbounded context called from inside the drained set can block indefinitely by caller choice; app teardown always supplies a bounded context, and `Start` during any active drain is a silent no-op until the last drainer returns.
- Test residual: the concurrent-admission test relies on the second drainer incrementing within the first drainer's 200ms timeout window (a >200ms scheduler stall before the second goroutine runs could weaken it); observed deterministic red/green here under `-race`. Hosted checks were still pending at cutoff.
- Manual `Job.Run()` remains untracked by design; plain `Drain` does not close admission (by design — teardown uses `StopAndDrain`).

## Verdict

PASS

The frozen candidate at the commit and tree named at the top of this report closes the concurrent-drain admission hole with a correctly paired refcount, preserves the predecessor's bounded-abort teardown semantics, and leaves the rest of the redesign intact. PR92-9 is resolved with executed red/green evidence, the full local battery passes on PostgreSQL 18 under the race detector, and hosted checks on this head are passing or pending with no candidate-caused red. qualificationPass=false, production NO-GO, and no merge or deployment was performed by this reviewer.
