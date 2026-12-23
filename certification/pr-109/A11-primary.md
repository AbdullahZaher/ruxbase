# A11 independent certification: pull request 109 (role: primary, round 2)

- Commit: 2195114262a19120e9596a2bf2084ed6d8721ddc
- Tree: ba488b8caf188a3f2fbf3842fedfae5adb15ba2b
- Base: 8b0de17f7c9a3e40a410df3e7b9bef1120b50663
- Reviewer: A11, read-only, not involved in the implementation. All work was done in separate clones.

## Summary

Round 1 reviewed commit b4f37573e12172ca5c4b7212ea7fe620ed0f7245 and requested changes. The new commit resolves the three mandatory items and the other items I raised. The workflow's test commands, followed by the new evidence check, pass locally. One new low finding: a guest assertion in the stability test stops observing after five minutes. It does not block merge.

## Findings

### Round 1 findings

- A11P-109-01 (critical, mandatory, resolved): the workflow default is now `shell: bash`, which runs with `-eo pipefail`, so a failing `go test` in a pipeline stops the step. `race`, `recovery` and `stability` then pass the JSON log to `scripts/require_tests.py`, which rejects any failed test or package and any required test that did not pass (skipped, renamed or filtered out). A repository test checks the default and the three checks.
- A11P-109-02 (medium, mandatory, resolved): the blockquote is below the front matter, which parses again.
- A11P-109-03 (medium, mandatory, resolved): the checklist rows and paragraph and the three final status documents now carry SUPERSEDED_BY_OWNER_POLICY, with historical text kept and nothing marked passed. `bench/soak/README.md` and `bench/stress/README.md` were not edited; the ADR names them and states that their statements are superseded. I accept this: `benchmark-baseline.yml` does run a load measurement on any pull request that touches `bench/**`, and the governing record is explicit. Add the marker in place at the next change under `bench/`. Older wave audit reports still mention the soak as pending at the time they were written; the ADR covers them.
- A11P-109-04 (medium, resolved): required test names for race, recovery and stability; the benchmark step now requires requests, the three scenarios and delivered events.
- A11P-109-05 (low, resolved): the ADR states the limits of the secret scan, snapshot artifacts, smoke platform, license checks and dashboard verification.
- A11P-109-06 (low, resolved): the ADR states that the benchmarks take minutes and reads the owner's 30 to 45 minutes as an upper bound. That reading is the implementer's; the owner may confirm it.
- A11P-109-07 (low, resolved): the gate requires `run_attempt` 1, with a unit test.
- A11P-109-08 (low, resolved): each cycle now requires every stream to hold exactly the owed events, each once, then clears them; the resumed stream is bounded by a sentinel.

### New findings

#### A11P-109-09 (low, not mandatory, open): the guest stream assertion covers only the first five minutes

The two guest realtime streams receive nothing by design. The server closes a connection that was sent nothing for five minutes, and `checkExact` does not look at the stream's closed state. I confirmed with an instrumented copy of the test: after a six minute run both guest streams were closed, and the test passed. In a twelve minute run the "guest receives no record" check is therefore empty for the last seven minutes. Guest HTTP requests are still checked every cycle, tenant streams that close are detected, and the first five minutes cover hundreds of cycles. Recommended: make `checkExact` reject a closed stream and reopen the guest streams before the idle timeout (or per cycle). Rejecting a closed stream without reopening would make the run stop at five minutes.

#### A11P-109-10 (info, not mandatory, open): local script test failures that predate the change

Running all `scripts/test_*.py` on the review machine gives 3 failures and 1 error, the same at the base. They concern a runner diagnostic script that expects tools this platform does not provide.

### Whole diff

The gate cannot be satisfied by a run of another commit, branch or event, a same named workflow file elsewhere, a re-run, a failed, cancelled, skipped or missing job, an older run than the latest one, or an authorization recorded before the run finished. `release.yaml` loses no control. Permissions stay `contents: read`; actions are pinned by commit; checkouts no longer persist credentials. The new private key pattern, run with GNU grep 3.11, matched synthetic keys with LF and CRLF line ends and did not match binaries built for six targets or the license files; a grep error now stops the job.

## Tests

Run on the candidate commit, on disposable PostgreSQL only.

| Check | Result |
| --- | --- |
| Gate, release and qualification unit tests (`test_release*.py`, 58 tests) | pass |
| `check_release_evidence.py`, `check-documentation-status.mjs`, front matter parse, `git diff --check`, `go vet ./tests/e2e` | pass |
| Race job command and required tests, PostgreSQL 18 | pass, 341 tests |
| Recovery job command and required tests, PostgreSQL 17 and 18 | pass, 47 tests each; 1 opt-in test skipped |
| Stability job command, 12 minutes, PostgreSQL 17 | pass: 545 cycles, goroutines 61 to 49, live heap about 10 MB to 9 MB |
| Guest streams still open at the end of a 6 minute run | no (finding 09) |
| Archive key and path patterns under GNU grep 3.11 | pass |
| Secret scan, commits after d3698dee | pass |
| All `scripts/test_*.py` | 3 failures and 1 error, same as base (finding 10) |

Carried over from round 1 (the code they cover did not change): `ci-postgres.sh` and the install smoke steps passed, and `govulncheck@v1.11.0` with Go 1.27.5 reported no vulnerabilities.

## Limitations

- The workflow has never run on GitHub and I did not dispatch it. Runner behaviour was reviewed statically; the first run may still expose environment problems, which would stop the job and block publication.
- Not run: stability on PostgreSQL 18, the benchmarks and their assertions, the goreleaser snapshot, checksum and SBOM generation, and `npm audit`.
- Local runs were on a different operating system and architecture than the runner, and the stability run shared the machine with other test runs.
- The physical crash tests of realtime capture are skipped by every workflow; this predates the pull request.
- I found no committed record of the repository audit that the secret scan base refers to.
- GitHub repository settings, rulesets and the live pull request were not inspected.
- This review does not certify production readiness or long-duration stability.

## Verdict

PASS

Safe to merge. The one open product finding (A11P-109-09) is low and not mandatory. Production remains NO-GO.
