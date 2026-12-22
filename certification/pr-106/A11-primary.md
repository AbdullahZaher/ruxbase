# A11 primary certification: PR 106

- Candidate commit: 3fc92a625586d8e731adec089723c2b1237091b6
- Candidate tree: 6c89a949d19918a04b0a8aae97af92d1dabe90bb
- Merge-base: ce08d1d54261acb1363bde9fafc5e43b08c34a30
- Agent: A11 (claude-sonnet-5-6), session ae2ce2c9867fb82d7, invoked 2026-12-22T20:12:22Z
- Role: primary. Read-only. No part in authoring or fixing the candidate. No other reviewer output was read.
- Scope: critical (workflows, scripts, dependency lock, build and container files).

## Scope

273 changed paths against the merge-base. I reviewed candidate 360da9b1f8068517d072f7c261379a048bf33ec4 earlier in this session and asked for changes.
This record covers the new candidate: the same reviewed content plus two commits that change nine paths (the
ignore rules, the scan configuration and script, the license collector, three test files and two added license texts).
Those nine paths were read as a diff. Go sources, dependencies, workflows, container and release configuration,
documentation and retained evidence are identical between the two candidates (checked with git diff).

## Findings

### A11-106-01 (medium, mandatory, resolved): license texts for linked code

ftoa/LICENSE_LUCENE and ftoa/internal/fast/LICENSE_V8 are now in the tree. The collector walks every directory from a
linked package up to its module root, over the nine release targets, which match .goreleaser.yaml. My own separate walk
of all linked package directories, using a wider list of license file names, found 74 files; every one is committed with
identical bytes, and the only other committed files are the two standard library texts. A fresh collector run leaves the
tree unchanged. The release-snapshot job, which compares archive contents with the tree, passed on this candidate.

### A11-106-02 (medium, not mandatory, resolved): scan passing on an unusable range

The script now resolves the range first. An unknown start, an unknown end, an empty argument and an all-zero start all
exit 2; a valid empty range exits 0. A git warning on standard error did not stop the scan from reporting a token.

### A11-106-03 (low, not mandatory, open, narrowed): the secret scan can still be evaded

Now detected, by probe: a `-diff` attribute, NUL bytes, large binary content under a non-excluded extension, the inline
allow comment and a secret added only in a merge commit. Still not detected: a matching entry in a committed
.gitleaksignore file (the repository has none), UTF-16 text, and paths the default gitleaks allowlist excludes (tried:
package-lock.json, node_modules, .svg, .bin). The configuration and script are still taken from the pull request head.
The workflow is not a required check: it guards against accidents, not against a deliberate author.

### A11-106-04 (low, not mandatory, resolved): license test too weak

The test now compares the bytes of every collected module license file over all nine targets. See A11-106-08 for what
it still does not check.

### A11-106-05 (info, not mandatory, open): removed raw logs are evidence that manifests still name

The checksum manifests and earlier certification records name the removed logs. All 47 entries of the two checksum
manifests verify against history commit d3698deea645acf9d1e43f276f13eff0527bcd05, an ancestor of the candidate, and
remediation-evidence/REMOVED-LOGS.md says so. `sha256sum -c` on the working tree fails for removed names. The evidence
survives only while that history is kept. The owner should confirm that removing raw logs from the tree fits the
instruction not to remove required evidence. The removed graphify-out tree also held tool qualification reports;
nothing tracked refers to them.

### A11-106-06 (info, not mandatory, open): machine paths remain in retained evidence

Ten retained files under remediation-evidence/ still contain local home directory paths. Git history also still holds
everything removed.

### A11-106-07 (info, not mandatory, open): three local test failures on macOS

test_audit10_vps_runner has three failures here because macOS has no `timeout` command. The file and the script it
tests are not changed by this PR, and the Linux CI build job passed.

### A11-106-08 (info, not mandatory, open): leftover and standard library texts are not compared

The license test does not fail on a committed file that the collector would no longer produce, and checks only that the
standard library license exists. Today there is no leftover file.

## Changes since the earlier candidate, no further finding

- The private-key allowlist for one test file is removed and the test splits its marker strings instead. Its tests pass,
  the tree scan reports no leaks, and a generated key written to that path is now detected.
- The added `*.key` ignore rule matches no tracked file.
- Diffing merges against the first parent can scan content brought in from the base branch again. The scan of the PR
  range and of a simulated merge of the candidate into the base reported no leaks.

## Checked on the whole change, no finding

- Deletions (169): 115 generated graphify-out files, the graphify server configuration .pi/mcp.json and 53 raw logs or
  JSON-line streams. No tracked file outside certification records and ignore rules refers to graphify or .pi. Builds and
  documentation checks pass.
- Redaction: the hostname no longer occurs in the tracked tree.
- Dependencies and toolchain: golang.org/x/net 0.63.0 to 0.64.0 only; go mod verify and go mod tidy -diff are clean;
  govulncheck in binary mode reports no vulnerabilities for either release binary. Go 1.27.5 is pinned in CI and release
  steps; the builder image digest matched the registry when checked on the earlier candidate (Dockerfile unchanged).
- Release inputs: both GoReleaser builds use -trimpath, both archive definitions include the license trees, and the
  Dockerfile copies THIRD-PARTY-LICENSES into the image. License directories exist for the embedded dashboard assets.
- NOTICE.md, SECURITY.md and README.md agree with go.mod and the version policy.
- Workflows: the new workflow has contents: read, pins the checkout action, verifies the gitleaks archive checksum, uses
  no secrets and uploads nothing.

## Tests

Go 1.27.5, gitleaks 8.30.1, on macOS, on the candidate.

- Passed: secret scan tests (8), license tests (4), release tests (44), app token tests (6), certification gate tests
  (38), go build ./..., go vet -structtag=false ./..., go mod verify, go mod tidy -diff, govulncheck on both binaries,
  gitleaks over the tree and over the eight PR commits, collector reproducibility, independent license coverage walk,
  invalid range probes, documentation status, reference inputs.
- Failed: full scripts suite (372 tests, 3 failures, A11-106-07); remaining evasion probes (A11-106-03).
- Not run locally: PostgreSQL suites and the GoReleaser snapshot (GoReleaser is not installed here).
- CI on the exact head, read only: all jobs passed, including test (17), test (18), release-snapshot, secret-scan (8
  tests, 8 commits, no leaks) and sdk. agent-certification and gate fail, as expected before evidence exists.

## Limitations

- Deleted generated files were checked by path and file name classification, a reference search and builds. Their
  contents were not read. Removed logs were checked by name and, where a checksum manifest lists them, by hash; their
  contents were not reviewed.
- Go license texts were compared byte for byte with the module sources. Dashboard license texts were checked by their
  opening lines only, not against the npm packages. License headers inside source files were not searched. No legal
  opinion is given.
- This review does not show the absence of secrets in the tree or in Git history; history outside the eight PR commits
  was not scanned.
- No workflow was run by the reviewer. The session id was supplied by the coordinator by message and not verified.
- The reviewer received background text from the coordinating session, including an owner release directive. It held
  no verdict and was treated as context only.
- Agent assessment only; it grants no merge, release or deployment authority.

## Verdict

PASS

No mandatory or high finding is open. The open items are one low and four informational findings.
