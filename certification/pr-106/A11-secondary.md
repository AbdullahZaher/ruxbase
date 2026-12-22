# A11 secondary assessment, PR 106

- Candidate commit: 2171625192b2e7774d690d3dc1bbdb4c816ea859
- Candidate tree: 6c3ad5ccc7e473fcf682586f5cf547ce294078e4
- Merge-base: ce08d1d54261acb1363bde9fafc5e43b08c34a30
- Role: secondary. Scope: critical (workflows, release configuration, build files, dependency locks, security tooling).
- Agent: A11, claude-sonnet-5-6, session af153a10cad543711. No part in the implementation. No other reviewer's output for this PR was read. No commit, push, comment, setting or workflow run was made.

This follows my assessment of 3fc92a625586d8e731adec089723c2b1237091b6. It is a new assessment of the new candidate, proportionate to what changed.

## Scope and method

The candidate changes 275 paths against the merge-base: 91 added, 15 modified, 169 deleted. Compared with 3fc92a625586d8e731adec089723c2b1237091b6 the tree differs in two files only, website/package.json and website/package-lock.json; I checked this with git diff. Two commits lie between them: one added the earlier certification records, and the next removed them again while adding a `domutils` override. The candidate tree holds no certification/pr-106 directory. The other 273 paths are identical to what I reviewed before, so those results carry over.

For the delta I compared the two lock files entry by entry, ran npm audit on both, installed both with `npm ci --ignore-scripts`, ran the website foundation tests and base build, compared SVGO output, called css-select directly, and read the CI results. On this head I also reran the scripts tests, go build and the secret scans.

## The change

The high advisory is real and is cleared. GHSA-42h4-gpjh-8xhf (domutils up to 4.0.2, published 2026-12-22) makes `npm audit --omit=dev --audit-level=high` exit 1 on the previous lock and 0 on this one; the CI log of the intermediate head shows the same failure. The override moves domutils 3.2.2 to 4.1.2 and dom-serializer 2.0.0 to 3.2.0 with their nested packages. All resolved entries point at the npm registry, and no package with an install script changed. The website is not part of the release archives.

## Findings

No mandatory, critical, high or medium finding.

### H1 (low): the override breaks css-select's default adapter

css-select 6.0.0 declares domutils ^3.2.2 and uses the whole domutils module as its default adapter. domutils 4 no longer exports `isTag`, so a direct call such as `selectAll('div > p', tree)` without an adapter throws `TypeError: adapter.isTag is not a function` on this candidate and works on the previous one.

Nothing in the site reaches this today: the dependency path is astro, svgo, css-select, and svgo passes its own adapter. SVGO output for 22 inputs is identical before and after, the 32 foundation tests pass and the build completes. It is a latent break for any future direct user of css-select. A consistent alternative is to override css-select to ^7, which declares domutils 4; a scratch install of that gave the same SVGO output and one fewer moderate advisory entry. I did not build the site with that alternative.

### H2 (info): moderate css-what advisories remain

npm audit still reports moderate findings through css-what, as before this change. They are below the gate threshold.

### Carried over from 3fc92a625586d8e731adec089723c2b1237091b6, files unchanged

- G1 (low): the Unicode License V3 notice for the generated Unicode tables in the linked regexp2/v2/syntax package is not in the license tree or archives. Recommended before publishing the release.
- G2 (low): the secret scan still passes JWTs and certain values in allowlisted test fixtures, UTF-16 files and default path exceptions; it is not a required check.
- G3 (low): retained evidence and certification records still hold local home paths with an account name; predates this PR.
- G4 (info): the license test cannot see a gap in the collector's selection or extra stale files; superseded modernc-sqlite notices remain.
- G5 (info): three unchanged audit10 runner tests fail on macOS for lack of a Linux tool.
- G6 (info): removed content stays in Git history, now including the earlier certification records for superseded candidates.

## CI on this head

All checks pass except agent-certification and its gate, which is expected before evidence is committed. `dev (ubuntu-latest)` failed on its first attempt: TestDevPostgres could not download the Postgres binaries from Maven Central within the test. The delta touches no Go code, and the job passed on a later attempt on the same head. The website audit jobs, test (17), test (18), release-snapshot, sdk and secret-scan passed.

## Tests

| Check | Result |
|---|---|
| npm audit at high level, previous lock and this lock | 1 and 0 |
| npm ci, foundation tests (32), website base build | passed |
| SVGO output comparison, 22 inputs | identical |
| css-select default adapter | breaks (H1) |
| unittest discover over scripts/test_*.py | 372 run, 3 not passed (G5) |
| go build ./... | passed |
| gitleaks over the tree and the merge-base range | no leaks reported |
| CI | passed as described above |

## Limitations

- Only the two website files were reviewed anew. The snapshot archives, govulncheck, vet, scanner probes and license walk were run on 3fc92a625586d8e731adec089723c2b1237091b6, whose other files are identical; they were not repeated.
- Deleted generated files were checked in the earlier round by path listing, grouping and reference search by file name; their contents were not read line by line. Removed logs were compared byte for byte and scanned, not read.
- Upstream domutils 4 source was not reviewed; the package was checked by lock integrity and behavior. The documentation site was not viewed in a browser.
- PostgreSQL, end-to-end, SDK and dashboard tests were not run locally; this relies on CI.
- Signing, SBOM generation, the container build, the release workflow and actionlint were not run. Git history was not scanned as a whole.
- The session identifier was supplied by the coordinating session.

## Verdict

PASS

The change clears the high advisory that blocked a required check, and the site builds with the same SVG output. H1 is a latent defect outside the release artifacts and is not mandatory. G1 is still worth closing before the release is published. This assessment is not owner approval or publication authorization.
