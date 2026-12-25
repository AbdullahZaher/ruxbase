# A11 primary certification review, pull request 119

Candidate commit: 48403a55ebef9aa12fa0fcd02a9333b1bf1ef20a
Candidate tree: 822dcf32c198f27f519db372ef0611b90701f710
Base: f4a09a8b80982cf0c3ed2095bec09584de9ecce7

## Scope

The change of ADR-0002 maintenance numbering from the unpublished "-rN" suffix to the next plain patch number: the version alignment gate, the publication gate, the upstream monitor, their tests, the version manifest, the requirement registry and the governance documents. 18 paths differ from the base with rename detection off. All were read on the preceding candidate d14b42f2, and the complete difference from that candidate to this one was read for this record. The Go version comparison and the update plugins are unchanged and were tested for compatibility.

The reviewer did not take part in the implementation and did not modify the candidate. Experiments ran on temporary copies.

## What was checked

- Approval text. The documents say that the owner approved the numbering on 2026-12-25 and that this authorizes no release. Each maintenance publication still needs its own owner authorization record with the ADR-0002 confirmation. The approval is not widened. It was given to the reviewer as a quotation and was not verified at its source.
- Publication, certification and branch protection checks of the publication gate are unchanged, apart from the version pattern and a new refusal when a published release uses the "-rN" form.
- Version identity and published fields of the manifest are unchanged by this pull request.
- 43 constructed manifests against the version gate, all with the expected result. Refused: a published baseline that differs from the release notes of that version, missing notes, skipped, reused or lower numbers, numbers of known PocketBase releases on the same minor line, "-rN" versions, archive tags, a published version without a baseline, and malformed or wrongly typed values. Accepted: v0.43.4 on baseline v0.43.3, v0.43.5 after it, and the "published" status with the true baseline.
- Recording v0.43.3 as published in a copy of the checkout: refused with baseline v0.43.1, accepted with v0.43.3.
- The candidate's tests cover a later PocketBase release of a number already used and a new minor line.
- The monitor's expected version follows the same rule as the gate. It no longer derives a baseline from a release number and reports none when the observed release differs from the record.
- The wording of the ADR, release process, roadmap, compatibility page and requirement registry agrees with the gate.

## Findings

A11P-119-01, medium, mandatory, resolved. On the preceding candidate the version gate accepted a wrong baseline of the published release. The baseline must now equal the one in the release notes of the published version, and the integrated baseline when the status is "published". All cases accepted before are refused, and tests were added.

A11P-119-02, low, not mandatory, resolved. PocketBase releases recorded in the known tags of the same minor line now count as taken numbers, also when the newest discovered release is on a newer line.

A11P-119-03, info, open, not mandatory. A maintenance release does not require that its base was published by Ruxbase first, and the version gate alone accepts v0.43.4 with an outdated published version or none. The publication gate refuses this when the record differs from the release history. No change is needed.

## Tests

- Unit tests of the version gate (24), publication gate (37), upstream monitor (22) and requirement registry (1): passed.
- Version alignment gate without and with the official upstream check: passed.
- Go tests of internal/version, plugins/update and plugins/ghupdate: passed.
- Constructed manifests: passed, 43 of 43 with the expected result.
- The recorded hash of the compatibility document in the contract reference matches the file: passed.

## Limitations

- The full repository suite, database tests, SDK tests and release tooling were not run by this review. Most required CI checks were still pending when it was written.
- The publication gate was tested with its unit test fixtures, not with a real release preparation.
- The monitor was reviewed by reading and unit tests, not run against live services.
- The gate knows only the PocketBase releases that the manifest records; it does not query upstream for newer ones.
- The owner approval was provided as a quotation and not verified at its source.

## Verdict

PASS

No mandatory finding is open for this exact candidate.
