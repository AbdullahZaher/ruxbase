# A11 secondary assessment, PR 106

- Candidate commit: 3fc92a625586d8e731adec089723c2b1237091b6
- Candidate tree: 6c89a949d19918a04b0a8aae97af92d1dabe90bb
- Merge-base: ce08d1d54261acb1363bde9fafc5e43b08c34a30
- Role: secondary. Scope: critical (workflows, release configuration, build files, dependency locks, security tooling).
- Agent: A11, claude-sonnet-5-6, session af153a10cad543711. No part in the implementation. No other reviewer's output for this PR was read. No commit, push, comment, setting or workflow run was made.

This replaces my assessment of the earlier candidate 360da9b1f8068517d072f7c261379a048bf33ec4, which asked for changes. Its points were rechecked here against the code and by rerunning the reproductions.

## Scope and method

The candidate changes 273 paths: 91 added, 13 modified, 169 deleted. The nine paths changed since 360da9b1 were read in their diffs; the two added license files were checked against the module cache. The rest is unchanged from the earlier candidate, where I reviewed it, and the set of deleted paths is identical. Work ran in a detached worktree of this candidate with Go 1.27.5: build, vet, tooling tests, govulncheck, a GoReleaser v2.12.7 snapshot with all 15 archives inspected, and scanner probes with random synthetic values using gitleaks 8.30.1. CI was read only.

## Earlier points, rechecked

| Earlier point | Result on this candidate |
|---|---|
| F1: goja ftoa license texts missing | Resolved. LICENSE_LUCENE and LICENSE_V8 are committed and present in all 15 archives. The collector now walks from each linked package up to its module root, over the same ten targets the release builds. A fresh run produced no difference. |
| F2: any private key accepted in one file | Resolved. The exception is gone, the test strings are split, and a generated key placed in that file is now detected. |
| F3: merge commit content not scanned | Resolved. A token added while completing a merge is detected. |
| F4: unreadable range passed | Resolved. A nonexistent base now exits 2. |
| F5: other scanner gaps | Partly resolved; see G2. |
| `*.key` not ignored | Resolved. No tracked file matches the ignore rules. |

## Findings

No mandatory, critical, high or medium finding.

### G1 (low): the Unicode notice for regexp2 data tables is not shipped

The server links github.com/dlclark/regexp2/v2/syntax. Its generated file ecma_unicode_tables.go says it holds Unicode 17.0.0 data and points to internal/unicodegen/UNICODE-LICENSE.txt, and its symbols are present in the built binary. That license asks for its notice to accompany copies of the data or appear in associated documentation. The file is in the generator directory, so the walk from linked packages does not reach it, and it is not in the license tree. I missed this in the earlier round. I rate it low: these are derived lookup tables, the module's own license ships, and golang.org/x/text and the Go standard library carry Unicode-derived tables under their own license in the same way. Recommended before publishing the release: add this one file to the collected texts and NOTICE.md.

Reproduce: `go list -deps ./examples/base | grep regexp2/v2/syntax`, read the header of syntax/ecma_unicode_tables.go, then search THIRD-PARTY-LICENSES for UNICODE.

### G2 (low): the secret scan remains a warning, not a barrier

Still passing with exit 0, each with a synthetic value: any JWT in the allowlisted Go test files, a 50-character `secret` value in tests/data/data.pg.sql, a generic key on a line containing `_pb_users_auth_` in an allowlisted test, a UTF-16 file, and files skipped by the default path exceptions (package-lock.json and .bin among them). The job runs the candidate's own script and configuration and is not a required check.

Detected now: tokens added by a merge commit, hidden behind `gitleaks:allow`, behind a `-diff` attribute or after a NUL byte; also a token added and removed on a merged branch, after a large random binary, with carriage-return line endings, and alongside a Git rename-limit warning.

One side effect of first-parent merge diffs: merging the base branch into a long-lived branch rescans what came in. That can only add findings. A simulated merge of this candidate into its base scanned clean.

### G3 (low): retained records still hold local home paths

Unchanged: 10 files under remediation-evidence and one under certification contain local home directory paths with an account name. They predate this PR.

### G4 (info): limits of the license check

The new test compares committed copies with what the collector selects, so it catches a tree out of step with the dependencies but not a gap in the collector's own selection, nor extra stale files. The superseded modernc-sqlite v1.62.0 notices remain in the tree and the container image; they are not in the archives.

### G5 (info): three local test failures, unrelated

Three tests in scripts/test_audit10_vps_runner.py fail on this macOS host because a Linux tool is missing. The file is not changed and the CI jobs on this candidate passed.

### G6 (info): removed content stays in history

Deleted logs and the redacted hostname remain in Git history, as the PR says. The secret-like matches in the removed logs are one 8-character value, consistent with throwaway test data.

## Other checks

- Deleted files: 115 graphify-out files, .pi/mcp.json and 53 logs. No script, workflow, build input or test names them; remaining mentions are in historical records. The logs are byte-identical at the commit the removal note cites.
- Workflow: unchanged since the earlier candidate; read-only permissions, pinned actions, checksum-verified gitleaks, no injection path found.
- Archives: apart from license files each holds only its binary, LICENSE.md, NOTICE.md and, for the server, CHANGELOG.md. License copies are byte-identical to the tree.
- Binaries (Linux amd64): go1.27.5, golang.org/x/net v0.64.0, trimpath, revision equal to the candidate and unmodified, no local user path found.

## Tests

| Check | Result |
|---|---|
| go mod verify, tidy -diff, build ./..., vet -structtag=false ./..., SQL portability | passed |
| govulncheck on the two release packages | no vulnerabilities |
| unittest discover over scripts/test_*.py | 3 not passed, all G5 |
| secret scan, third-party license and app token tests | passed |
| gitleaks over the tree, the PR range and a simulated merge range | no leaks reported |
| GoReleaser snapshot and archive comparison | passed |
| Synthetic scanner probes | earlier bypasses F2 to F4 closed; remainder in G2 |
| CI on this candidate | every check passed except agent-certification and its gate, expected before evidence is committed |

## Limitations

- Deleted generated files were checked by path listing, grouping and reference search by file name; their contents were not read line by line. Removed logs were compared byte for byte and scanned, not read.
- License completeness was checked by file names in linked modules and by the finding in G1. Notices that exist only in source file headers were not surveyed. Dashboard license texts were not compared with the npm packages.
- PostgreSQL, end-to-end, SDK and dashboard tests were not run locally; this relies on CI.
- Signing and SBOM generation were skipped in the snapshot. The container image was not built. The release workflow was not dispatched. actionlint was not run.
- Git history was not scanned as a whole.
- The session identifier was supplied by the coordinating session.

## Verdict

PASS

The mandatory point and the three scanner defects from the earlier round are corrected and reproduced as corrected. The open items are non-mandatory; G1 is worth closing before the release is published. This assessment is not owner approval or publication authorization.
