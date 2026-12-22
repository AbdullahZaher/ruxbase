# A11 secondary certification: Ruxbase PR #100 (docs deployment guard)

- Candidate commit: `412166da17b7ed620029298fa5e2c196e3da3496`
- Candidate tree: `6e501a788d9bead780e5141a99d3825ef87eea10`
- Base (merge-base): `35cba3f832558867a4f71599f5d96935e9691ba9`
- Role: secondary. Agent session: `local_181b4679-86a9-4bd4-bab4-a463f9ffb8ee` (claude-sonnet-5-6), read-only.
- Scope classification: **critical**. The change alters the identity check that decides which repository may publish the documentation site. The gate's path patterns would not flag it (`website/scripts/` does not match `scripts/*`), so this is my judgement.

## Verdict

PASS

This certifies the candidate's change only. It is not owner acceptance, merge, deployment or publication authorization.

## Scope and diff

Four commits, six files, 81 insertions and 5 deletions:

- `website/scripts/check-main-ci.mjs`: one token changes, the expected repository (`AbdullahZaher/ruxbase` to `ruxbase/ruxbase`). Ref, SHA, token, required-workflow list, filters, ordering, status/conclusion checks, `redirect:'error'` and timeout are unchanged.
- `website/tests/check-main-ci.test.mjs`: new tests only.
- `website/package.json`: adds that test file to `test:foundation`. No dependency or lock change.
- `website/astro.config.mjs`: the GitHub social link.
- `docs/RLS.md`: one link to the new repository; the linked target exists in the tree.
- `docs/contracts/reference.json`: the evidence blob hash for `docs/RLS.md`. It equals the candidate blob; all 57 path hashes I parsed from that file match the candidate.

`.github` has the identical tree object (`ddd85f53`) at base and candidate. I found no other behavior change.

## Guard and workflow review

The guard and `docs-deploy.yml` together still fail closed:

- Identity: exact, case-sensitive string comparison with `ruxbase/ruxbase`. The API reports `full_name` with the same casing.
- Ref: exactly `refs/heads/main` in the guard, plus `if: github.ref == 'refs/heads/main'` on both `build` and `deploy`.
- SHA: 40 lowercase hex in the guard; the workflow also requires `GITHUB_SHA` and checked-out HEAD to equal the reviewed `expected_commit`.
- Token: must be non-empty; sent only to `api.github.com` in the Authorization header, redirects refused, not printed.
- Required workflows: all seven names exist, each name maps to one workflow, and each has a push trigger on `main`.
- Permissions: workflow default `contents: read`; `build` adds `actions: read`; only `deploy` has `pages: write` and `id-token: write`, and it needs `build`.
- Trigger: `workflow_dispatch` only. The `github-pages` environment (read through the API) allows the `main` branch only.
- The post-deploy check pins `https://ruxbase.github.io/ruxbase/`, which matches the Pages URL the API reports and `site-config.mjs`.

## Tests executed

All runs used a scratch clone checked out at the candidate, on local Node v26.13.0.

- `node scripts/inspect-lock.mjs`: pass, 499 registry entries.
- `npm ci --no-audit --no-fund`: pass, 363 packages.
- `npm run test:foundation`: pass, 32 of 32.
- `node --test tests/check-main-ci.test.mjs`: pass.
- My own probe harness (stubbed fetch, no network): 59 cases, 0 unexpected. It covers lookalike, whitespace, newline, path-suffix, homoglyph, case and unset repository values; ref, SHA and token variants; each required workflow missing or failed; non-success conclusions; unfinished statuses; a newer unfinished run; more than 100 runs; malformed, null and non-OK responses; a throwing fetch. The token appeared in no output other than the stub's own request echo.
- Mutation testing on the scratch copy: 28 weakened guards, 24 caught by the new tests. Caught include the old repository name, accepting both names, a removed or loosened repository, ref, SHA or token check, removed SHA/branch/event filters, a removed conclusion check, oldest-run ordering and each of the seven required names dropped.

## Findings

None is mandatory and none is introduced by a change in guard behavior.

- F1 (low, open, non-mandatory): the new tests do not fail when the `response.ok` check, the `total_count>100` cap, the `status` check or `redirect:'error'` is removed. The lines are unchanged from base and my probes confirm the first three behaviors (status is also largely covered by the conclusion check). `redirect:'error'` was confirmed from the passed request options. Suggested follow-up: add those cases.
- F2 (info, open): the guard matches workflow runs by display name, not workflow file path. All seven names are unique today, and adding a clashing workflow needs a change on `main`. Unchanged from base.
- F3 (info, open): the `github-pages` environment has a branch policy only, no required reviewer, and `can_admins_bypass` is true. A repository setting outside this change.
- F4 (info, open): other `AbdullahZaher/ruxbase` references remain (Go module path, Dockerfile source label, a commented signing identity in `.goreleaser.yaml`, historical documents). They do not feed this guard. The module path is recorded as preserved in `UPSTREAM.lock.json`.

## Limitations

- The guard was run with a stubbed fetch; `docs-deploy` was not dispatched and nothing was deployed.
- Local Node was v26.13.0; CI pins 25.2.1.
- Only `npm ci`, the lock inspection and the foundation tests were run; no site build, `test:ai`, browser or Lighthouse checks.
- `actionlint` was not available; the workflow was reviewed by reading it, and it is unchanged.
- At inspection time PR checks `release-snapshot`, `test (17)`, `test (18)` and `dev (macos-latest)` were pending, and `gate` and `agent-certification` were failing (no evidence committed yet, presumably; I did not read their logs). Those must be green before merge.
- Implementer session ids are the two the task named as excluded; I could not verify from commit metadata which session authored which commit.
- I did not read any other reviewer's folder or records.
