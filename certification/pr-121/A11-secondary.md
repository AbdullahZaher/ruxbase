# A11 secondary certification: pull request 121

Candidate commit: 35d01565a57a843fa8f40089d3b9d00add1ddc4f
Candidate tree: 1925f2409a70b448a5e4af32a7f1c059213561bd
Base commit: 95bf32c303bc175d606154566eddc88ea703836a

## Scope

All five changed files: `tests/e2e/release_stability_test.go`, `docs/REALTIME.md`, `docs/REALTIME-MIGRATION.md`, `docs/releases/v0.43.4.md`, `docs/contracts/reference.json`. Treated as critical. Also read: the delete delivery and access check code in `apis/realtime.go`, the test application's hooks in `tests/app.go`, and the workflows that run tests ordinary CI skips. No production code changes.

## Cause and legitimacy

The test application binds a counting enrich hook to every collection. With an enrich hook present, a delete delivered from another node carries identifiers only, as documented. The stability test counts a record whose `tenant_id` differs from the subscriber's tenant as foreign, so a missing field was counted as foreign. The change removes the hooks from both test nodes before they serve. The tenant check, the exact-delivery checks and the denial checks are unchanged. The failure reproduces without the change and disappears with it, so the change corrects the test setup and does not hide a product defect. The identifiers-only behaviour has its own tests in `apis/realtime_delete_enrich_test.go`, in a package ordinary CI runs.

## Other tests that ordinary CI skips

No other instance of the same gap was found. The opt-in network delivery and fan-out tests assert `tenant_id` on create events only. The other audit diagnostics assert no delete event fields. The release race and recovery jobs select tests by name from packages ordinary CI also runs. The runtime smoke test runs a built server, which has no test hook. The only enrich hook bound outside test files is the one in the test application. This conclusion comes from reading and searching the code; the opt-in diagnostics were not run.

## Documentation

"Fields of a delete event, such as `tenant_id`" is accurate. "That subscriber and the remaining ones of that record are disconnected" matches the code: the checks of one deleted record share one context, and the timeout cancels it. All 57 reference hashes match.

## Tests

- TestReleaseStability, 30 seconds, PostgreSQL 18, candidate: passed (23 cycles, 1449 events).
- The same with the test file taken from the base, PostgreSQL 18: failed in the first cycle with "received 1 record(s) of another tenant", as expected for the reverted change.
- Version alignment gate with upstream verification: passed, through the Go module proxy attestation.
- Documentation status check, reference hashes, `git diff --check`, `gofmt` and `go vet` of the e2e package: passed.
- Full 12 minute stability runs and PostgreSQL 17: not run by this reviewer.

## Findings

- F1 (info, resolved): the earlier wording about who is disconnected after a delete check times out is corrected.
- F2 (info, resolved): the documentation now says that delete event fields such as `tenant_id` are absent in the identifiers-only case.
- F3 (info, open, not mandatory): the stability test no longer exercises delete delivery with an enrich hook present; dedicated tests cover that path.

- F4 (info, resolved): the one failed test run is the expected failure with the change reverted in a temporary copy.

No mandatory finding.

## Limitations

- Required CI results for this commit were not checked.
- The full 12 minute stability runs on PostgreSQL 17 and 18 were not run or reviewed by this reviewer.
- The 30 second run used PostgreSQL 18 only.
- The upstream Git endpoint was unavailable; the version gate used the module proxy attestation.

## Verdict

PASS

The change is a legitimate test setup correction with accurate documentation.
