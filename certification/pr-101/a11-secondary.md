# A11 secondary certification: Ruxbase PR #101 (release identity migration)

- Candidate commit: `65a4e0258062d1dbecddda54e29d6e5ad97512fe`
- Candidate tree: `501d7d02624db47f26873664d0926648a43dfe24`
- Base (merge-base): `4fcc1fa8bd86f22d052ac1d8a5e646aa7e192311`
- Role: secondary. Agent session: `local_181b4679-86a9-4bd4-bab4-a463f9ffb8ee` (claude-sonnet-5-6), read-only.
- Scope classification: **critical** (release workflow, publication gate, certification gate, signing identity).

## Verdict

PASS

This certifies the candidate's change only. It is not owner acceptance, merge, release, publication or deployment authorization. Finding F1 is a repository access matter outside this diff that the owner should decide on before a release.

## Scope and diff

One fix commit plus a merge of `main`; 14 files.

- `scripts/release_publication_gate.py`: repository becomes `ruxbase/ruxbase`; the comment author is pinned to numeric id 29790195 instead of the repository owner's id; new `full_name` check. The GitHub API reports 29790195 as user `AbdullahZaher` (type User), and the repository owner is now an organization (340578817).
- `.github/workflows/release.yaml`: one line, the repository in the preflight condition. Ref, actor, triggering actor, permissions, `needs: preflight` and triggers are unchanged.
- `scripts/agent_certification_gate.py`: one line, the default repository. No other certification gate change.
- `.github/workflows/ci.yml`: one added step in `lint` running the release tests. No permission, trigger or job change. `lint` is already required, so this can only make it stricter.
- `.github/SECURITY.md`, `.goreleaser.yaml` (comment only): documented cosign identity.
- Two test files; links and one image label in the remaining files.

## Publication safety assessment

- Certify or authorize through the gate: only the pinned account. My 36 cases (organization id, the other collaborator's id, string and off-by-one ids, bot and organization types, other or case-changed repository names, foreign and malformed issue URLs) were all rejected except the valid baseline. The pin is as narrow as before: one account, now independent of repository ownership.
- Release workflow: runs its jobs only for `ruxbase/ruxbase`, `refs/heads/main`, with actor and triggering actor `AbdullahZaher`; `publish` needs `preflight`; dispatch only.
- Cosign identity: the documented value is one exact string, `https://github.com/ruxbase/ruxbase/.github/workflows/release.yaml@refs/heads/main`, equal to what the workflow itself verifies. It replaces a pattern accepting any `refs/tags/v*` run of the legacy repository, so it is narrower. The repository currently has no releases and no `v*` tags, so no existing release here stops verifying.
- Current state fails closed: immutable releases are disabled, and the API returned no repository-level Actions variables or secrets. These must be configured before any release.

## Tests executed

Scratch clone at the candidate, Python 3.13.7, `PYTHONDONTWRITEBYTECODE=1`, no network in the tests.

- `unittest discover -s scripts -p 'test_release*.py'` (the new CI step): 42 pass.
- `test_verify_release_assets.py`: 1 pass.
- `test_agent_certification_gate.py`: 38 pass.
- `test_version_alignment_gate.py`: 8 pass.
- Probe harness against `verify_publication`: 36 cases, 0 unexpected.
- Mutation testing: 24 weakened variants, 18 caught, 6 survived (F3). Caught include every change to the maintainer id pin, id and type checks, repository checks, each preflight condition clause, `needs: preflight` removal, a looser or other-ref identity in SECURITY.md and the legacy certification default.

## Findings

None is mandatory, and none is a regression introduced by this candidate.

- F1 (medium, open, non-mandatory, outside the diff): the API lists a second account, `a3zdv`, with write access. The gate and the workflow condition do not stop a write user from acting around them. No tag ruleset exists, so that account can create tags and releases directly (unsigned by the `main` identity). The `main` ruleset requires 0 approvals and the certification gate cannot prove who wrote committed evidence, so a write user could fabricate evidence, merge a change to `release.yaml` and have it run with the exact `main` signing identity. The certification policy states the residual limit on the assumption of a solo owner account. Suggested owner action: confirm the access is intended; otherwise reduce it, or add a tag ruleset, a protected release environment and required human approval.
- F2 (info, open): the workflow actor condition compares login names, not `actor_id`. Unchanged from base. Comments posted through a token or app acting as the maintainer also pass the gate, as before.
- F3 (low, open, non-mandatory): the static tests do not catch `if: always()` on `publish`, an added tag-push trigger, an added unguarded job with write permissions, the preflight step no longer invoking the gate, a loosened `cosign verify-blob` identity inside the workflow, or a second looser command added to SECURITY.md (spelled `-regex`). None is present in the candidate.
- F4 (info, open): `docs/releases/v1.1.0.md` still shows the legacy pattern identity. It is a historical note; no such release exists in this repository now.
- F5 (info, open): the new `lint` step duplicates tests that the later `test_*.py` discovery step in `ci.yml` already runs.

## Limitations

- No workflow was dispatched and no release, tag or signature was created; the workflow and cosign identity were checked by reading and static tests, not by signing.
- Organization roles, App installations, environment secrets and organization-level variables were not fully visible or checked. Repository settings can change after this review.
- At inspection time `lint` (which carries the new step), `release-snapshot`, `test (17)`, `test (18)`, `build` (one of two), `compose`, `lighthouse` and `starter-integration` were pending; `gate` and `agent-certification` were failing (presumably no evidence yet; logs not read).
- Implementer session ids are taken from the review request.
- The same session issued the secondary record for PR 100, whose F4 noted leftover legacy references that this candidate partly updates. I authored no part of this candidate.
- I did not read any other reviewer's folder or records.
