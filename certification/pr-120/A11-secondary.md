# A11 secondary certification: PR 120, Ruxbase v0.43.4

- Candidate commit: `a356ea13f7550333548a52ebb87d4870557a3055`
- Candidate tree: `b401148ac9ab297e52675d295ca23c63923047c0`
- Base: `e078f8be342dfa9e5bdd83b9374a228464b9d6cd`
- Agent: A11 (secondary), model `claude-sonnet-5-6`, independent of the implementation, read-only.

## Scope

A security patch release on the unchanged PocketBase baseline v0.43.3. Critical scope: realtime content authorization, a system migration and release files. All 68 files of the diff against the base were inspected: the production, migration, documentation and release diffs, the diffs of existing tests, the new tests, and the dashboard bundle by comparison and rebuild.

The review focused on release metadata and the version gate, release notes against the code, the CHANGELOG, migration and compatibility guides, the public documentation manifest, reference hashes, the migration and SQL on PostgreSQL 17 and 18, the dashboard bundle, changed tests, error handling in realtime delivery, and secrets or private paths in added lines.

The review started on an earlier revision of the candidate. The later changes to it were reviewed as a delta, and the affected checks were repeated on the commit above.

## Tests

On the candidate commit:

- Version alignment gate with upstream verification: passed, runtime version v0.43.4.
- Documentation status check: passed. All 57 hashes in `docs/contracts/reference.json` match.
- `go build ./...`, `go vet` of `apis` and `core`, and `gofmt` of those directories: clean.
- New tests, the database interruption test and, on PostgreSQL 17, the realtime migration tests: passed on PostgreSQL 17 and 18 (`apis`, `core`, `tests/e2e`; `migrations` on 17).
- With the production code of the delta reverted, its three new tests fail.

On the earlier revision, for inputs that the later changes did not touch or changed only in wording:

- Release and version Python tests: 106 passed.
- Website document preparation and foundation tests: 32 passed (the locally installed packages differ from the locked website versions).
- Dashboard rebuild with the locked build tool version: byte-identical to the committed `ui/dist`. Against the base it differs only in the version label and the resulting chunk names.
- Migration, with a temporary test on PostgreSQL 17 and 18: a new installation has the new capture mark; rolling the migration record back, restoring the previous function body and migrating again gives the same definition, attributes, privileges, owner and triggers; a second run changes nothing; direct and savepoint changes before a delete are marked and a plain delete is not. The migration and capture code are unchanged since.
- Broader selection of migration and changed tests on both PostgreSQL versions: passed.
- Reverting individual fixes (rule bounds, current content of create and update events, the capture migration, publication of generated columns) makes the new tests fail.
- `go vet` of `migrations` and `tests/e2e`: clean.

Not run by this agent: the complete suites, the race detector, the PocketBase parity and SDK suites, and required CI.

## Findings

No critical, high or mandatory finding is open.

Resolved during the review:

- F1 (medium): the re-read of the stored row before sending current content had no retry, and a renamed collection was treated like a deleted row. It now retries briefly and reports an error for a renamed collection.
- F2 (low): one re-read of the stored row turned a database error into a silent denial. The error is now returned.
- F3 (low): a failed catalog read while checking a client filter silently dropped the event. It is now an error.

Open, not mandatory:

- F4 (low): no test depends on delta sync reading from one repeatable-read snapshot. With that statement replaced, the delta sync tests still pass. The code itself sets the isolation level as described.
- F5 (low, present in the base): in the back relation fallback of the content check, a failed re-read of the stored row leads to a denial without an error, so the event can be skipped while the stream stays open.
- F6 (info): changed existing tests. Two fault injection tests now expect a resynchronization request and no longer exercise the injected fault, so they no longer show that a query error in a delete check closes the stream. Some tests unbind all enrich hooks; hook behavior is covered by new tests. One transaction case now expects no delivery, which is documented. Other changes are signature updates or stricter expectations.
- F7 (info): the hook documentation says that the subscriber whose check times out is disconnected. The timeout cancels the shared context of that delete, so the subscribers still waiting are disconnected too. The release notes also state that the affected clients are disconnected and resume.
- F8 (info): the release statements about recovered throughput and about slower cascading deletes were not measured in this review.

No release metadata, migration or dashboard bundle problem was found, and no secret or private path was seen in the added lines that were searched (the dashboard bundle was compared instead).

## Limitations

- Required CI had not run on this commit when it was reviewed.
- Complete suites, race detector, parity and SDK suites were not run by this agent.
- No performance measurement was made, and the publication of the referenced security advisories was not checked.
- Findings F2, F3 and F5 were found by reading the code.
- This certification is not a production qualification or a publication authorization.

## Verdict

PASS

The candidate meets the reviewed requirements. The open items are low or informational and can be handled after this release.
