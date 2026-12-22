# A11 primary certification: PR 106

- Candidate commit: 2171625192b2e7774d690d3dc1bbdb4c816ea859
- Candidate tree: 6c3ad5ccc7e473fcf682586f5cf547ce294078e4
- Merge-base: ce08d1d54261acb1363bde9fafc5e43b08c34a30
- Agent: A11 (claude-sonnet-5-6), session ae2ce2c9867fb82d7, invoked 2026-12-22T20:31:57Z
- Role: primary. Read-only. No part in authoring or fixing the candidate. No other reviewer output was read.
- Scope: critical (workflows, scripts, dependency locks, build and container files).

## Scope

275 changed paths against the merge-base. I certified candidate 3fc92a625586d8e731adec089723c2b1237091b6 earlier in this session. The net difference to this
candidate is two files, website/package.json and website/package-lock.json (checked with git diff). Two commits lie
between them: one adds the records of the earlier candidate under certification/pr-106/, the next removes them and
changes the website files. This candidate tree holds no certification/pr-106/ directory. The review of the other 273
paths carries over from the earlier candidate because their content is identical.

## The new change

website/package.json adds an override of domutils to ^4.1.2. In the lock file only domutils (3.2.2 to 4.1.2),
dom-serializer (2.0.0 to 3.2.0) and the domhandler, domelementtype and entities copies they need change version; the rest
of the lock diff removes `peer` flags. All resolve to registry.npmjs.org, the checked integrity values match the
registry, and the new packages are MIT or BSD-2-Clause. `npm audit --omit=dev --audit-level=high` reports two high
entries on the earlier lock, including the domutils advisories, and none on this one. The website is not part of the
release archives.

## Findings

### A11-106-01 (medium, mandatory, resolved), A11-106-02 (medium, resolved), A11-106-04 (low, resolved)

Missing nested license texts, a secret scan that passed on an unusable range, and a weak license test. Fixed and
verified on the earlier candidate; the files concerned are unchanged.

### A11-106-03 (low, not mandatory, open): the secret scan can still be evaded

A committed .gitleaksignore entry, UTF-16 text and paths the default allowlist excludes are not detected, and the
configuration comes from the pull request head. It is not a required check.

### A11-106-05 (info, not mandatory, open): removed raw logs are evidence that manifests still name

They verify only against Git history (47 of 47 manifest entries at commit d3698deea645acf9d1e43f276f13eff0527bcd05).
The owner should confirm this disposition.

### A11-106-06 (info, not mandatory, open): machine paths remain in retained evidence

Ten retained files under remediation-evidence/ contain local home directory paths.

### A11-106-07 (info, not mandatory, open): three local test failures on macOS

test_audit10_vps_runner fails three tests for lack of a `timeout` command. Seen on the earlier candidate; the files are
unchanged.

### A11-106-08 (info, not mandatory, open): leftover and standard library license texts are not compared

### A11-106-09 (info, not mandatory, resolved): a required check failed on its first attempt

The job dev (ubuntu-latest) failed in "Test the embedded Postgres": TestDevPostgres got status 429 from
repo.maven.apache.org while downloading the database binaries, a rate limit at an external host. No Go or workflow file
had changed. The second attempt of the same run on this head, started by someone other than the reviewer, passed.

### A11-106-10 (info, not mandatory, open): the override goes past a declared range

css-select 6.0.0 declares domutils ^3.2.2 and now gets 4.1.2, next to the older domhandler 5 it still uses itself. The
website build jobs, lighthouse and foundation pass. Remove the override once css-select declares support.

### A11-106-11 (info, not mandatory, open): moderate website advisories remain

The same audit still reports six moderate entries (css-what through css-select, svgo and astro). They are below the
gate level.

### A11-106-12 (info, not mandatory, open): earlier records live only in branch history

The records of the earlier candidate were committed and then removed by the next commit. They remain in the branch
history (my two files there are identical to what I wrote), and a squash merge would leave them out of main.

## Tests

On this candidate, on macOS with Go 1.27.5 and gitleaks 8.30.1.

- Passed: secret scan tests (8), license tests (4), release tests (44), certification gate tests, secret scan over the
  ten PR commits (no leaks), documentation status, npm audit at high level on the new lock, registry integrity
  comparison.
- Not run locally: website build, PostgreSQL suites, GoReleaser snapshot. Go build, vet and govulncheck were run on the
  earlier candidate; the Go sources are identical.
- CI on the exact head, read only: all build and test jobs passed (dev on Ubuntu on its second attempt,
  A11-106-09), including test (17), test (18), release-snapshot, containment, lighthouse, foundation, secret-scan and sdk.
  agent-certification and gate fail, as expected before evidence exists.

## Limitations

- The website was not built locally; the result relies on CI.
- Unchanged paths were not reread; their review is that of the earlier candidates.
- Deleted generated files were checked by path and file name, a reference search and builds; their contents were not
  read. Dashboard license texts were checked by opening lines only. License headers inside source files were not
  searched. No legal opinion is given.
- This review does not show the absence of secrets in the tree or in Git history.
- No workflow was run or re-run by the reviewer. The session id was supplied by the coordinator and not verified.
- The reviewer received background text from the coordinating session, including an owner release directive. It held
  no verdict and was treated as context only.
- Agent assessment only; it grants no merge, release or deployment authority.

## Verdict

PASS

No mandatory or high finding is open. The open items are one low and seven informational findings.
