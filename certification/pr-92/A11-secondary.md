# A11 Secondary Certification — PR #92 cron drain fix

- Candidate commit: 7e5f92a265ecd99f1c555db114c994104172fd23
- Candidate tree: d439ef1d023e44f9e2a86f516c946eebbe3cb16b
- Base (merge-base): 4e8dbb4e718edc2ec54d55ef7ed81450f4ab62d8
- Parent of candidate: b60e095243394fc57f6dce4b10ef1e06cf8649d0
- PR: https://github.com/AbdullahZaher/ruxbase/pull/92 (draft, open, head verified equal to the candidate commit above)
- Review worktree: pristine detached worktree at the candidate commit, verified clean (HEAD, tree, parent all matched before any test ran)

## Findings

Identity and delta (verified directly, not taken from context):

- `git diff --name-status` against the base shows exactly six files: `core/base.go`, `core/base_cron_drain_test.go`, `docs/contracts/reference.json`, `tools/cron/cron.go`, `tools/cron/cron_drain_test.go`, `tools/cron/cron_test.go`. No `apis/`, golden, migration, or workflow changes. `scripts/check-recovered-panics.sh` is byte-identical to the base (empty diff).
- Against b60e0952 only `tools/cron/cron.go` and `tools/cron/cron_drain_test.go` changed. `core/base.go` is unchanged (same blob 44d3cee452b1fdc2b31f71492a480e2b2d8b83c6), so the reference pin stays valid; I recomputed all 57 `evidence` pins in `docs/contracts/reference.json` against the new tree: 57 of 57 match, zero mismatches. `tools/cron/cron.go` is not one of the pinned evidence sources.

Supersession chain (explicit):

- 5aa4f9cb35cfec8651ae7849bc5c3df334ab3f4a → b60e095243394fc57f6dce4b10ef1e06cf8649d0 → 7e5f92a265ecd99f1c555db114c994104172fd23. Neither earlier candidate is certified by this record.
- 5aa4f9cb was superseded after hosted website `build`/`lighthouse` failed fast with "Reference evidence changed: core/base.go" (stale pin); b60e0952 fixed only that pin.
- b60e0952 was superseded because a job invoking `Stop`/`Start` while an external `Stop` was draining could deadlock on `lifecycleMux` (the self-goroutine check sat after lifecycle-mutex acquisition in `Stop`, and `Start` had no guard). This was the residual recorded as low severity in my earlier secondary draft for b60e0952; the new candidate addresses it (below) and neither earlier draft is relied on.

Design soundness of the cron drain (`tools/cron/cron.go`, `core/base.go`):

- WaitGroup race: `runTracked` is called only from `runDue`, which holds `mux.RLock` for the whole launch loop and checks the `stopped` flag under that lock before any `jobsWG.Add(1)` (the Add itself happens synchronously in `runDue` before the goroutine spawns). External `Stop()` serializes on `lifecycleMux`, then takes `mux.Lock()` — impossible while any `runDue` holds `RLock` — sets `stopped=true` via the internal `stop()`, releases `mux`, and only then waits on `jobsWG`. Every Add preceding a given Wait has therefore completed before that Wait begins, and no Add can occur after `stopped=true` is visible, closing the Add-concurrent-with-Wait window for scheduled launches. `Start()` holds `lifecycleMux` plus `mux.Lock()` while clearing `stopped`, so a restart cannot interleave an Add into a concurrent drain.
- Self-wait guard: in `runTracked`, the goroutine id is registered in `jobGIDs` as the first step of the spawned goroutine, before the job function or claim wrapper executes, and removed in a deferred block immediately before `jobsWG.Done()`. A job cannot invoke lifecycle methods before its id is registered. The deferred Done also runs during panic unwind, before `routine.FireAndForget` recovers, so a panicking job cannot wedge the counter.
- Job-lifecycle-during-drain deadlock (the b60e0952 residual, re-examined against the new ordering): `Stop()` now checks `isJobGoroutine` before touching `lifecycleMux`; on the job path it takes only `mux` (held by a draining external Stop only briefly, never during its Wait), runs the idempotent internal `stop()`, and returns. A draining external Stop waits on `jobsWG`, not on `mux`, so the job's early return lets it finish and lets the drain complete. `Start()` on the job path uses `lifecycleMux.TryLock()`: if a drain (or a concurrent restart) holds the mutex, the job's Start is skipped and returns immediately instead of blocking while the drain waits for that job; if the mutex is free, the job's Start proceeds through the internal stop/restart as before. External (non-job) Start still takes the blocking `Lock()`, preserving queueing semantics for ordinary callers, and the concurrent Start/Stop stress test passes under `-race`. `SetInterval` from a job during a drain reaches the same TryLock guard via `Start` and cannot deadlock; the interval value is still recorded under `mux` for the next external Start. I find no remaining path where a job callback blocks on `lifecycleMux` while a drain waits for that job.
- Restart path: `Start()`/`SetInterval` restart uses the internal `stop()` only, which cancels scheduling without draining. Restart therefore neither deadlocks against in-flight jobs nor unexpectedly drains them; jobs from the previous generation remain tracked by the same WaitGroup and are still drained by a later external Stop.
- Claim path: with a `ClaimFunc`, the claim check and job body both run inside the tracked wrapper, so claim execution is covered by the drain count and by the job-goroutine guard.
- Manual `Job.Run()`: unchanged and untracked. It executes synchronously in the caller's goroutine, so the caller is the waiter; the incident mechanism was the untracked scheduled (`runDue`) path, which is now tracked. Manual runs racing a concurrent teardown remain a pre-existing caller responsibility.
- `ClearBootstrap` ordering: the explicit `app.Cron().Stop()` sits in the bootstrap-clear handler immediately before cluster stop and before `dataDB`/builder nil-ing and pool close, after `WaitBackgroundTasks`. The inherited `__pbCronStop__` hook (priority 999) also calls `Cron().Stop()`. Either relative order is safe: whichever runs first drains and stops scheduling; the second is an idempotent wait on a zero (or newly drained) counter; and the explicit call guarantees draining before pool teardown regardless of hook position.
- Unbounded drain disposition: if a job wedges forever, external `Stop()`/`ClearBootstrap` wait forever — there is no timeout. This is unchanged from b60e0952 and is the accepted trade-off of the drain requirement: hanging at shutdown is the safe failure direction compared with tearing down database builders under a live job. Recorded as an open info-level item (A11-S92-02), not a blocker. Likewise, calling `ClearBootstrap` from inside a job no longer deadlocks on the cron lifecycle mutex, but tearing down the app from within its own job remains unsupported usage outside this fix's scope.

Compatibility:

- No exported signature changed in the diff (only new unexported helpers `runTracked`, `isJobGoroutine`, `currentGoroutineID`); `Stop`/`Start`/`Add`/`SetInterval`/`Job.Run` keep their signatures, with `Stop` gaining the intended drain behaviour and job-originated `Start` during a drain becoming a no-op skip as analysed above. No `apis/` or golden changes, so the REST/SDK surface is untouched.
- The updated `TestCronStopDuringJobExecution` expectation is correct and not a weakening: it now requires `Stop()` to stay blocked during a bounded 200ms negative wait while the job is provably blocked, then return promptly after release, and verifies the job finished — strictly stronger for the drain property while still guarding against deadlock.

RED/GREEN genuineness:

- Determinism: the new tests synchronize on channels (`started`, request/returned signals, `release`) with bounded waits; the two deadlock tests use a 150ms grace sleep to let the external Stop enter its drain before signalling the job, then a 5s deadlock bound. There is no hour-boundary dependence.
- Negative controls executed by this reviewer in scratch worktrees (frozen candidate worktrees never modified): at base 4e8dbb4e with only the original two drain test files copied in, `TestCronStopDrainsInflightJob` and `TestClearBootstrapDrainsInflightCronJobBeforeDBTeardown` fail (Stop/ClearBootstrap return while the job is in flight). At b60e0952 with the new `cron_drain_test.go` copied in, both `TestCronJobStopDuringExternalDrainDoesNotDeadlock` and `TestCronJobStartDuringExternalDrainDoesNotDeadlock` fail by deadlock at their 5s bounds (5.15s each), confirming the new tests are red on the exact predecessor that lacked the ordering fix. On this candidate both pass in ~0.15s.
- Earlier findings disposition: A11-S92-01 (job-lifecycle deadlock during drain, recorded against b60e0952) is resolved in this candidate — see the ordering analysis and RED/GREEN evidence above.

## Tests

Candidate-directed runs executed by this reviewer in the pristine detached worktree at 7e5f92a2 (PostgreSQL 18 assigned server, port 55418, `RUXBASE_RLS_STRICT=true` where applicable):

- `gofmt -l` on all five changed Go files: no files listed (clean).
- `go build ./tools/cron/ ./core/`: pass.
- `go vet -structtag=false ./tools/cron/ ./core/`: pass.
- `go test ./tools/cron/ -count=1 -race -v`: pass (`ok ... 1.443s`); the full verbose list shows every test passing, including both new deadlock regression tests, the drain test, the self-stop test, claim-func, synctest cycles, and concurrent Start/Stop.
- `RUXBASE_TEST_URL=postgres://ruxbase_app:c10testapp@localhost:55418/ruxbase_test?sslmode=disable RUXBASE_RLS_STRICT=true go test ./core/ -run '^TestClearBootstrapDrainsInflightCronJobBeforeDBTeardown$' -count=1 -race -v`: pass (0.57s).
- Same environment, `go test ./apis/ -run '^TestCollectionUpdate$' -count=1 -json` plus `bash scripts/check-recovered-panics.sh` on that JSON output: go test exit 0, zero fail events, checker exit 0 (no unexpected recovered panics).
- Same environment, `go test ./apis/ -run '^TestCron' -count=1`: pass (extra regression beyond the required set).

Hosted state at cutoff 2026-12-13T03:25:30Z (`gh pr checks 92`, PR head exactly 7e5f92a265ecd99f1c555db114c994104172fd23, draft, mergeable): website `build` pass (50s, confirming the pin remains valid on this head), `dev` ubuntu/macos pass, `foundation`, `quickstart`, `sdk`, `trace`, `ui` pass; `test (17)`, `test (18)`, `lint`, `lighthouse`, `compose`, `release-snapshot`, `starter-integration`, and windows `dev` still pending at cutoff. `agent-certification`/`gate` show red with "no evidence commits under certification/pr-92/ on top of the candidate", the expected state before evidence commits land and not a code defect. Earlier red website results belonged to superseded candidates and their stale pins.

## Limitations

- qualificationPass=false. This record is a secondary A11 assessment of the frozen candidate only; it does not assert any broader qualification.
- Production status: NO-GO. Nothing in this review authorizes production use.
- No merge, deployment, tag, or release action was performed or is implied by this record; only read-only GitHub queries were made against the PR.
- A11-S92-02 remains open at info level: a wedged in-flight job makes Stop/ClearBootstrap wait without a timeout (accepted safe direction of the drain requirement), and calling ClearBootstrap from inside a job remains unsupported usage.
- Manual `Job.Run()` executions remain untracked by design (see Findings); a caller that runs a job manually while concurrently tearing down the app remains responsible for that synchronization, as before this change.
- The goroutine-id guard depends on parsing the `runtime.Stack` header; the -1 parse-failure sentinel is theoretical at the current buffer size and was not reproduced. The two deadlock tests rely on a 150ms grace sleep for the external Stop to reach its drain; they were observed red at b60e0952 and green here, but extremely slow schedulers could in principle weaken the red signal.
- Hosted code checks were still pending at the cutoff recorded above; this record relies on the locally executed candidate tests for the behaviours it certifies and on hosted results only as corroboration.

## Verdict

PASS

The frozen candidate at the commit and tree named at the top of this report drains scheduled cron jobs on Stop before database teardown, resolves the job-lifecycle-during-drain deadlock present in its predecessor, keeps public signatures and the REST/SDK surface unchanged, and keeps the website reference pin valid. The new regression tests were confirmed red on the predecessor commit and green on this candidate, and the full local battery passes under the race detector on PostgreSQL 18. qualificationPass=false, production NO-GO, and no merge or deployment was performed by this reviewer.
