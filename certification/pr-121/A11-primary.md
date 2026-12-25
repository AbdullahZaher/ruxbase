# A11 primary certification review, pull request 121

Candidate commit: 35d01565a57a843fa8f40089d3b9d00add1ddc4f
Candidate tree: 1925f2409a70b448a5e4af32a7f1c059213561bd
Base: 95bf32c303bc175d606154566eddc88ea703836a

## Scope

A correction after release qualification of the base commit reported TestReleaseStability on both database versions. The change has five files: the fixture of that test, two clarified statements in the realtime documentation and the release notes, and the reference hash of the realtime guide. No product code, migration, dependency or workflow changes. The reviewer did not take part in the implementation and did not modify the candidate. Experiments ran in a separate copy with disposable databases.

## What was checked

- Cause: the test application binds a counting enrich hook to every collection. For a collection with such hooks, an instance that does not run the delete sends identifiers only. The test counts every record without the expected tenant as a record of another tenant. With the fixture line removed, the test failed again in its first cycle, and the counted frame was a delete event without a tenant field, not a record of another tenant.
- No hidden disclosure: the tenant assertion is unchanged. A reviewer test of the frame reader showed that create and delete frames with another tenant, and a delete frame without a tenant, are still counted, and that a frame of the own tenant is not. Independently of the tenant field, the test also fails for every record identifier that a stream was not expected to receive, including the guest streams.
- The fixture now stands for a server without enrich hooks on both nodes. The product code binds none.
- Other opt-in tests and qualification steps: the environment controlled tests and the commands of the qualification workflow were read. The network stream diagnostic requires a tenant in each frame but only creates records. The race and recovery steps select tests of packages that ordinary CI also runs. The upgrade, import and benchmark steps use built binaries. No other step with the same gap was found.
- Documentation: a delete event with identifiers only has no tenant field, as the code builds it from the identifier, the collection identifier and the collection name. After a check of a delete reaches its time limit, the shared context of that delete is canceled, so the check of that subscriber and those of the remaining subscribers of the record fail and their streams are closed. Both statements match the code.
- All 57 file hashes in the reference document match, and the version gate accepts the release.

## Findings

A11P-121-01, medium, resolved. The release stability test failed because its fixture had an enrich hook, while its tenant check needs delete events with content. The fixture is corrected and the test passes.

A11P-121-02, info, open, not mandatory. The stability test reports a record without a tenant and a record of another tenant with the same message, which made this failure look like a disclosure. Separate messages would help.

## Tests

On this commit, with PostgreSQL 17:

- TestReleaseStability with a duration of 30 seconds: passed, with 23 cycles, 667 writes, 276 denied requests, 1449 events and 23 resumes.
- The same test with the fixture line removed, in a separate copy: failed as expected, which confirms the cause.
- Reviewer test of the tenant check of the frame reader: passed.

Also on this commit: version gate with upstream verification, reference hashes, formatting and go vet of the end to end test package: passed. The upstream part used the Go module proxy attestation, because the upstream repository address was unavailable.

## Limitations

- Required CI had not run when this review was made.
- The stability test ran for 30 seconds on PostgreSQL 17, not for the qualification duration and not on PostgreSQL 18.
- The statement about disconnected subscribers was checked by reading the code, not by a timed test.
- The other opt-in tests were read, not run.
- The product code was reviewed for pull request 120 and not again here.

## Verdict

PASS

No mandatory finding remains open in what this review checked.
