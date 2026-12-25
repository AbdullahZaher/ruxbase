# A11 secondary certification: PR 120, Ruxbase v0.43.4

- Candidate commit: `091e89769597d2f43ba132a08b9166580f79677c`
- Candidate tree: `8e10d21e9cac96a0652cc8a2c4130754b72c7ae0`
- Base: `e078f8be342dfa9e5bdd83b9374a228464b9d6cd`
- Agent: A11 (secondary), model `claude-sonnet-5-6`, independent of the implementation, read-only.

## Scope

A security patch release on the unchanged PocketBase baseline v0.43.3. Critical scope: realtime content authorization, a system migration and release files. All 69 files of the diff against the base were inspected: the production, migration, documentation and release diffs, the diffs of existing tests, the new tests, and the dashboard bundle by comparison and rebuild.

The review focused on release metadata and the version gate, release notes against the code, the CHANGELOG, migration and compatibility guides, the public documentation manifest, reference hashes, the migration and SQL on PostgreSQL 17 and 18, the dashboard bundle, changed tests, error handling in realtime delivery, and secrets or private paths in added lines.

The review started on earlier revisions of the candidate. Later changes were reviewed as deltas. The last delta adds two lines to one test fixture in `bench/soak/internal/verifier`; production code, documentation, migrations and the dashboard are identical to the previous revision.

That last change was checked separately. Required CI found two tests of the soak verifier failing on the previous revision. The test application binds an enrich hook to every collection, so a replayed delete carries only its identifiers, as this release documents, while the soak client requires the tenant id in each record frame and reconnects when it is missing. Unbinding the hook in that fixture matches a server without enrich hooks and changes no assertion. With the change both tests pass on PostgreSQL 18; without it both fail, with truncated connections.

The repository was also searched (tests, soak tools, JavaScript SDK test, starters, scripts and documentation examples) for consumers that need more than the three identifiers in a delete event of a collection with enrich hooks. Only the soak tools require more (finding F10).

## Tests

On the candidate commit:

- The two soak verifier tests (signed replay evidence and restart continuity) on PostgreSQL 18: passed; with the fixture change reverted in a temporary copy: both failed, as expected.
- Version alignment gate with upstream verification: passed, runtime version v0.43.4. The upstream Git endpoint did not answer this time, so the gate used its Go module proxy attestation path.
- Documentation status check: passed. All 57 hashes in `docs/contracts/reference.json` match.
- `go vet` and `gofmt` of the changed soak test package: clean.

On the previous revision, identical to the candidate apart from the two lines above:

- `go build ./...`, `go vet` of `apis` and `core`, and `gofmt` of those directories: clean.
- New tests, the database interruption test and, on PostgreSQL 17, the realtime migration tests: passed on PostgreSQL 17 and 18.
- With the production code of the then latest delta reverted, its three new tests failed.

On an older revision, for inputs that later changes did not touch or changed only in wording:

- Release and version Python tests: 106 passed.
- Website document preparation and foundation tests: 32 passed (the locally installed packages differ from the locked website versions).
- Dashboard rebuild with the locked build tool version: byte-identical to the committed `ui/dist`. Against the base it differs only in the version label and the resulting chunk names.
- Migration, with a temporary test on PostgreSQL 17 and 18: a new installation has the new capture mark; rolling the migration record back, restoring the previous function body and migrating again gives the same definition, attributes, privileges, owner and triggers; a second run changes nothing; direct and savepoint changes before a delete are marked and a plain delete is not.
- Reverting individual fixes (rule bounds, current content of create and update events, the capture migration, publication of generated columns) makes the new tests fail.

Not run by this agent: the complete suites, the race detector, the PocketBase parity and SDK suites, and required CI.

## Findings

No critical, high or mandatory finding is open.

Resolved during the review:

- F1 (medium): the re-read of the stored row before sending current content had no retry, and a renamed collection was treated like a deleted row. It now retries briefly and reports an error for a renamed collection.
- F2 (low): one re-read of the stored row turned a database error into a silent denial. The error is now returned.
- F3 (low): a failed catalog read while checking a client filter silently dropped the event. It is now an error.
- F9 (low): two soak verifier tests failed with the new delete event shape because their fixture bound enrich hooks. The fixture no longer does. My earlier focused runs did not include this package.

Open, not mandatory:

- F4 (low): no test depends on delta sync reading from one repeatable-read snapshot. With that statement replaced, the delta sync tests still pass. The code itself sets the isolation level as described.
- F5 (low, present in the base): in the back relation fallback of the content check, a failed re-read of the stored row leads to a denial without an error, so the event can be skipped while the stream stays open.
- F6 (info): changed existing tests. Two fault injection tests now expect a resynchronization request and no longer exercise the injected fault, so they no longer show that a query error in a delete check closes the stream. Some tests unbind all enrich hooks; hook behavior is covered by new tests. One transaction case now expects no delivery, which is documented. Other changes are signature updates or stricter expectations.
- F7 (info): the hook documentation says that the subscriber whose check times out is disconnected. The timeout cancels the shared context of that delete, so the subscribers still waiting are disconnected too. The release notes also state that the affected clients are disconnected and resume.
- F8 (info): the release statements about recovered throughput and about slower cascading deletes were not measured in this review.

- F10 (info): the soak client and the fault lab require a tenant id in delete frames, so they only work against a server without enrich hooks on their collections. These are development tools, not shipped clients.

No release metadata, migration or dashboard bundle problem was found, and no secret or private path was seen in the added lines that were searched (the dashboard bundle was compared instead).

## Limitations

- The result of required CI on this commit was not available to this review.
- Complete suites, race detector, parity and SDK suites were not run by this agent.
- No performance measurement was made, and the publication of the referenced security advisories was not checked.
- Findings F2, F3 and F5 were found by reading the code.
- This certification is not a production qualification or a publication authorization.

## Verdict

PASS

The candidate meets the reviewed requirements. The open items are low or informational and can be handled after this release.
