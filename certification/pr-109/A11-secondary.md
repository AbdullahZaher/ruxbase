# A11 secondary certification - pull request 109, round 2

- Candidate commit: 2195114262a19120e9596a2bf2084ed6d8721ddc
- Candidate tree: ba488b8caf188a3f2fbf3842fedfae5adb15ba2b
- Base: 8b0de17f7c9a3e40a410df3e7b9bef1120b50663
- Previous candidate: b4f37573e12172ca5c4b7212ea7fe620ed0f7245
- Reviewer: A11, secondary role, model claude-sonnet-5-6, independent of the implementation and of the primary review
- Mode: read-only; all experiments ran in private throwaway copies against disposable databases

## Summary

The four mandatory findings of round 1 are resolved and were re-tested. The
remaining items are of low or informational weight and do not make the gate
accept evidence it should reject in its main cases. No soak is recorded as
passed and production stays NO-GO.

One thing needs attention before a qualification run, although this pull request
did not introduce it: the race detector reports a data race in existing realtime
code, about once in twenty runs of one test (R13).

## Findings

### Round 1

| Id | Severity | Status | How it was checked |
| --- | --- | --- | --- |
| R1 recovery jobs ignore failures | high | resolved | workflow default is "shell: bash" (pipefail), results are read from the JSON log; the race step stopped with a non-zero status on a real failure |
| R2 cross-tenant records on resume missed | high | resolved | same fault (200 ms delay) now turns the test red in the first cycle |
| R3 duplicates missed | medium | resolved | same fault (300 ms) red in the first cycle; a 2 s duplicate red in the next cycle |
| R4 PEM keys not detected | medium | resolved | GNU grep finds LF, CRLF, OpenSSH and binary-embedded keys; a missing directory fails the step; no false positive on rebuilt archives. See R10 |
| R5 checklist front matter | low | resolved | parses as YAML |
| R6 no artifacts on failure | low | resolved | uploads use "if: always()" |
| R7 workload completeness | low | resolved | bad rows (no scenario, zero requests or deliveries, errors, missing) are all rejected; real output passes |
| R8 denied-access coverage | low | resolved | guest subscribers, cross-tenant create, spoofed header and exact guest status added. See R11 |
| R9 soak still called mandatory | info | resolved | banners on the final reports; the two bench READMEs are named as superseded in the decision record |

### New, none mandatory

**R10 (low, open): keys written on one line are not detected.** The new pattern
needs a real newline after the header. A JSON-escaped key (header followed by a
literal backslash-n), as found in service account files, is not reported; the
previous pattern did report a long one. Suggested pattern, tested with no false
positive on the archives:
`-----BEGIN [A-Z ]*PRIVATE KEY-----(\r?\n|(\\r)?\\n)?[A-Za-z0-9+/=]{40}`.

**R11 (low, open): the guest check stops observing after five minutes.** A
realtime connection that receives nothing is closed by the server after five
minutes, and checkExact does not look at the closed flag. In a full 12 minute
run the guest streams were closed from cycle 224 of 547, about 59 percent of the
run. The first five minutes are real observation. Suggested: reopen guest
streams periodically and fail when a checked stream is closed.

**R12 (info, open): the resumed stream is observed for 500 ms.** A replay leak
delayed 800 ms passed. Live streams stay open and are checked again, so this
limit concerns replay only. Keeping the resumed stream until the end of the
cycle would widen the window. The settle pauses also lower the load of the run
from about 2900 to about 550 cycles.

**R13 (low, open, not introduced here): data race in existing realtime delete
delivery.** The first run of the race step failed on it; the step behaved
correctly. Repeating the one affected test 20 times gave one failure on this
candidate and one on the unchanged base. In the failing runs the delivered
event sequence asserted by the test was still correct, and no wider impact was
established, which is the basis for the low rating. It should be fixed or
triaged before a candidate is qualified: with it present, a qualification run
can fail or pass by chance, and a new dispatch is allowed after a failure.

**R14 (info, open): require_tests.py matches test names without the package.**
A skipped, missing or renamed required test is rejected, and the listed names
are unique today, so it cannot currently be satisfied vacuously. A duplicate
name in another package would change that. Exit statuses are covered by
pipefail.

## Tests

Executed locally. PostgreSQL results are from disposable servers.

| Check | Result |
| --- | --- |
| Script unit tests (58) | pass |
| Recovery step text, PostgreSQL 17 and 18, including require_tests.py | pass, 47 tests, 10 required present |
| Race step text, PostgreSQL 18, first run | one data race report (R13) |
| Race step text, PostgreSQL 18, second run, including require_tests.py | pass, 341 tests, 5 required present, no data race |
| Stability, 12 min on 2 processors, PostgreSQL 18, including require_tests.py | pass, 547 cycles |
| Fault A, delayed cross-tenant replay (200 ms) | test red, as required |
| Fault B, delayed duplicate delivery (300 ms) and a 2 s variant | test red, as required |
| Fault A with 800 ms delay | test green (R12) |
| require_tests.py with skipped, missing, failed, build-failed logs | rejected, as required |
| Key and path scan with GNU grep 3.11, variants and rebuilt archives | as in R4 and R10 |
| Benchmark assertion on synthetic bad rows and on a tiny real run | rejects bad rows, accepts the real run; mechanics only |
| Release evidence and documentation status checks | pass |

## Limitations

- No GitHub runner execution; runner-only steps were read, not run.
- goreleaser and syft were not run; archives for the scan were assembled from
  go build output and license files.
- The install smoke test, secret scan and dependency audit were run in round 1;
  their steps are unchanged apart from the shell default and were not repeated.
- The benchmark run used substitute cached images and emulation. It supports no
  performance statement.
- The user-visible impact of R13 was not investigated beyond the existing test.
- No soak was run or is claimed.

## Verdict

PASS

Safe to merge. R10 to R12 and R14 are follow-ups. R13 is in code this pull
request does not change and should be triaged before qualification.
