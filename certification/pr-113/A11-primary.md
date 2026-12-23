# A11 independent certification (primary): pull request 113, round 2

- Candidate commit: `daf265fa69f528dd154904fac4b40d4f3630cb41`
- Candidate tree: `e2a9e415ad238efbdbd0cee035137a2743c97cb6`
- Base (merge base): `82bb56b297b4bde452805cc7a461c137863b09bb`
- Scope: backport of the PocketBase v0.43.2 file handling security fix and the v0.43.3 correction. Classified as critical (security).
- Method: read-only review. The reviewer did not take part in the implementation. Probe tests ran in temporary exports of the commit, on PostgreSQL 17 and 18 test databases.

## Summary of what was checked

Round 1 reviewed commit `9eff43c9b83cc98484341f5d51e783ed17c131cb` and requested changes. Two later commits change core/field_file.go and add tests. All other files are unchanged, so the round 1 comparison with the upstream tags still applies: no part of the upstream security fix was found missing. This round reviewed the delta and repeated the probes on the new candidate.

The id existence check still runs before files are uploaded and before older files are deleted. Removing the own uploads of a failed operation no longer queries the database. Removing an empty record directory checks only the id format.

## Findings

1. A11P-113-01 (medium, resolved). A failed insert inside a transaction, through the batch API or under the tenant write guard now leaves no uploaded file.
2. A11P-113-02 (medium, resolved). Cleanup after a rolled back nested transaction completed in milliseconds with pool sizes of one and three and as many concurrent transactions. The two changed cleanup paths use no database connection. The remaining checks run on the connection of the save itself before the insert, and the check before deleting older files does not query for a saved record.
3. A11P-113-03 (info, open). The id uniqueness check sees only the rows visible to the connection role. No forced row level security was found.
4. A11P-113-04 (info, open). The other v0.43.2 changes are not ported, which the release notes state.
5. A11P-113-05 (low, resolved). Tests for both transaction cases were added. Both did not succeed on the round 1 candidate and succeed now.
6. A11P-113-06 (info, open). The removal of own uploads now relies on the check made before the upload. Only trusted server code which changes the record during the save could alter what it acts on, and it removes only the names of that operation.
7. A11P-113-07 (info, open). One of three runs of the targeted API tests on PostgreSQL 17 did not succeed while another full verification was using the same database server. The output of that run was not kept, so the cause is not known. Two further runs and the PostgreSQL 18 run succeeded.

The upstream protection is not reopened. New records with the id of an existing record, or with an invalid id, were refused with and without validators, inside and outside a transaction, also with a colliding file name, and the existing file kept its content.

## Limitations

- The full test suite, lint and the SDK suite were not run by this reviewer.
- Object storage other than the local test storage was not exercised.
- Upstream dependency updates were not assessed for advisories.
- The cause of the single unsuccessful API test run was not determined.
- This is an agent review, not an external audit, and it does not certify production readiness.

## Tests

- File field and file system tests on PostgreSQL 17 and 18: succeeded.
- Batch and record create and update API tests: succeeded on PostgreSQL 18 and in two reruns on PostgreSQL 17; see A11P-113-07.
- Probes for failed inserts, root and nested rollback, batch API, tenant write guard and small pools: no leftover file and no stall.
- Probes against existing records with validators kept and skipped: refused, existing files intact.
- go vet on core and gofmt: clean.

## Verdict

PASS

Both mandatory findings of round 1 are resolved and the upstream protection is kept. The open items are informational. Merging does not authorize publication, and this record covers only the commit and tree named above.
