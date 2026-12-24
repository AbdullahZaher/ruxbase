# A11 secondary review of pull request 118

Candidate commit: e5d78ce16f6b00b456a8a6f8bce992f15bef4aca
Candidate tree: 70cb9d808899e45ed826aad8f0a0197ece53ecd3
Base: d913e75d07451a2a11cc6b553703df4965335475

Independent, read-only review. Probes ran in temporary copies against disposable PostgreSQL 17 and 18 databases.

## Scope

Access checks of realtime delivery on the live, delete, journal release, replay, cluster message and replication paths, the two sync endpoints, the new test files, the test helpers, the changelog, the release notes and the contract reference. Several successive candidates were reviewed; this record applies to the commit above only.

## Verification

- Read the changes since the previous candidate: the name used inside the captured record check is now chosen once per process, and the release notes state further limits. No way was found for that name to collide across concurrent checks, or for a user without administrator rights to make use of it.
- Read the field resolution code that the captured record check relies on.
- Checked that the columns required to judge a captured record cover the columns the evaluation can read.
- Probed uncommon database column configurations on PostgreSQL 18, compared with the base.

## Tests

Database tests ran on the previous candidate, beddf361dca559d61d7e8678f92bbcb16e02c5e2, and were not repeated on this commit. The tests of the pull request added for realtime delivery passed on PostgreSQL 17 and 18. The tests added or changed since the previous candidate failed on that candidate where they describe corrected behavior. Build, vet, formatting and the version alignment gate were clean on the candidate commit. Some additional probes on uncommon column configurations did not receive an event that the base delivers; they are linked to finding 10.

## Findings

1. Resolved, high. Reading a stored row.
2. Resolved, low. The window between the rule check and the content comparison, for ordinary rules.
3. Open, information. A comparison of stored rows depends on session settings and remains in use for some rules.
4. Resolved, medium. Events that cannot be verified are signalled to the client.
5. Resolved, medium. Valid collection schemas that lost events.
6. Open, low, not mandatory. A narrower naming case remains for long relation paths.
7. Open, information. One sync listing judges older entries differently from realtime delivery, and the cost of the added checks was not measured by this review.
8. Open, low, not mandatory. With the optional replication source, one naming case closes streams more often than needed.
9. Resolved, medium. An uncommon database column configuration now fails closed.
10. Open, low, not mandatory. With uncommon database column configurations some permitted events are not delivered, or clients have to resynchronize, in line with the limits stated in the release notes.

## Limitations

Only selected tests of the apis package were run in this round; the complete suite is verified separately. The end to end tests and software development kit tests were not run. Performance was not measured, and the figures in the release notes were not verified. Reuse of the prepared statement across schema changes was assessed by reading only. Logical replication itself was not run; its delivery function was called directly. The coverage of required columns was established by reading the code.

## Verdict

PASS

No mandatory finding remains open. The open items are low severity or information and are suitable for later work.
