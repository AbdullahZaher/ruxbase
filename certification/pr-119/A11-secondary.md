# A11 secondary certification, pull request 119

## Candidate

- Commit: `48403a55ebef9aa12fa0fcd02a9333b1bf1ef20a`
- Tree: `822dcf32c198f27f519db372ef0611b90701f710`
- Base (merge base): `f4a09a8b80982cf0c3ed2095bec09584de9ecce7`
- The pull request head at the time of review equals the candidate commit.
- Assessment: secondary, independent and read-only. The primary assessment was not consulted. No part was taken in the implementation.
- This report covers this exact candidate. It includes a review of the change since the earlier candidate `d14b42f26f6c7b79c18c11593167067b1b9f17e6`.

## Scope

ADR-0002 maintenance numbering changes from the unpublished `-rN` suffix to the next plain patch number, with the version alignment gate, publication gate, upstream monitor, their tests and the governance text. Critical scope: scripts, release documents and AGENTS.md change.

Inspected files (18):

- `AGENTS.md`
- `MASTER-CHECKLIST.md`
- `MASTER-ROADMAP.md`
- `docs/COMPATIBILITY.md`
- `docs/architecture/UPSTREAM-SYNCHRONIZATION.md`
- `docs/architecture/W11-08-PRODUCTION-GO-NOGO.md`
- `docs/architecture/decisions/ADR-UPSTREAM-VERSION-ALIGNMENT.md`
- `docs/contracts/reference.json`
- `docs/releases/RELEASE-PROCESS.md`
- `scripts/release_publication_gate.py`
- `scripts/test_release_publication_gate.py`
- `scripts/test_upstream_monitor.py`
- `scripts/test_upstream_requirements.py`
- `scripts/test_version_alignment_gate.py`
- `scripts/upstream_monitor.py`
- `scripts/version_alignment_gate.py`
- `upstream/pocketbase.json`
- `upstream/requirements-v0.42.3.json`

Also read for consistency (unchanged): the release, release qualification and monitor workflows, GoReleaser configuration, Dockerfile labels, provenance, OCI version, release state, published release and asset verification scripts, `internal/version`, `version.go`, the version fields of the CLI, and repository-wide searches for the old suffix and for assumptions that a release number equals the PocketBase baseline.

## Checks and results

- The gate computes the display version as the base patch plus the revision. A release preparation must advance the published version in plain SemVer order, must not move the baseline back, and for a revision above 0 must take the patch directly above the highest of base, recorded published version, recorded discovered release and known tags on the same minor line. ADR acceptance and the owner's express approval for a maintenance release are still required.
- The recorded published baseline must now agree with the release notes of the published version, and with status `published` it must equal the integrated baseline. The path is built only from a value already checked to be a plain version. The current record, v0.43.1, agrees with its notes.
- The publication gate and the monitor accept only plain `vX.Y.Z` releases; the publication gate stops if a non-draft `-rN` release exists. The monitor reports a published baseline only when the observed release is the recorded one.
- No release workflow, build configuration or verification script was found that requires the tag to equal the baseline. Release notes must still state the actual baseline and its commit and tree.
- All 57 hashes in `docs/contracts/reference.json` equal `git hash-object` of the named files.
- The version identity is unchanged: base, display, published, integrated and qualification fields of `upstream/pocketbase.json` are not edited.
- The ADR, release process, roadmap, compatibility page and requirement registry agree with the code. No unrelated change, secret, private data or security-sensitive detail was found in the diff.

## Tests

Executed on the candidate:

- Python unit tests, all passing: version alignment gate (24), its fallback (10) and preserved bundle (17) suites, publication gate (37), upstream monitor (22), requirement registry (1), release identity (7), release qualification (6), release build (1), agent certification gate (38).
- `scripts/version_alignment_gate.py --verify-upstream`: passed, runtime version v0.43.3.
- `go test -count=1 ./internal/version`: passed.
- Regression strength, in temporary copies: with the three changed scripts from the base, 13 version gate tests, 1 publication gate test and 3 monitor tests did not pass. With the version gate of the earlier candidate, the 3 new gate tests did not pass. With the monitor's baseline handling replaced by either a guessed value or no value, at least one monitor test did not pass.
- A temporary probe: a release number that PocketBase might use but that is absent from both `known_tags` and the discovered field is still accepted, as expected for data the repository does not record.

Not run: the full Go suites on PostgreSQL, lint, SDK, end-to-end and release snapshot builds, because no Go, UI or build file changes; these belong to required CI. At the time of review several required CI jobs were still pending; the completed build and test jobs shown had passed, and the certification gate was waiting for this evidence.

## Findings

No mandatory finding.

Earlier observations on the previous candidate:

- F1 (low, resolved): known tags on the same minor line now count as taken numbers, with a test. What remains is F6.
- F2 (low, resolved): the monitor's baseline reporting now has tests in both directions.
- F4 (info, resolved): the roadmap, registry and compatibility wording is corrected. A historical audit report keeps its earlier statement, which is appropriate.

Open:

- F3 (info, present before this change): `published_ruxbase_version` records v0.43.1 while the newest GitHub release is v0.43.3. The version gate computes the next number from the recorded value; the publication gate rejects a record that disagrees with the release history, so the next release preparation must update it.
- F5 (info): the earlier rule that a maintenance release must follow a published release of the same base is gone. This agrees with the written rule.
- F6 (info): the gate can only count PocketBase releases that the repository records. The collision rule in ADR-0002 covers a release that becomes known later.

## Limitations

- The owner approval dated 2026-12-25 is stated by the candidate and the pull request; it could not be verified independently from repository data.
- The PocketBase upstream check covers the integrated range, not whether newer upstream releases exist.
- No release was prepared or exercised end to end with a maintenance number.
- Required CI was not complete when this report was written.

## Verdict

PASS

The change is consistent with its description, keeps the current version identity and authorizes no release. The open items are informational and do not block integration. Required CI must still complete successfully.
