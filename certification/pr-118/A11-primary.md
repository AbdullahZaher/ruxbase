# A11 primary certification review, pull request 118

Candidate commit: e5d78ce16f6b00b456a8a6f8bce992f15bef4aca
Candidate tree: 70cb9d808899e45ed826aad8f0a0197ece53ecd3
Base: d913e75d07451a2a11cc6b553703df4965335475

## Scope

Realtime record delivery: the live, journal release, replay, cluster message and replication paths, the preparation of delete events, their tests, and the changelog, release note and reference updates. 14 paths differ from the base with rename detection off. This record replaces the ones for the earlier candidates 7ee83adb, 81e408a2, c5372d8e and beddf361. The change since beddf361 is small: the temporary row name of the captured row check is chosen once for each process, and the release note lists more limitations. It was reviewed, and the realtime and sync tests were run on this candidate.

The reviewer did not take part in the implementation and did not modify the candidate. Experiments ran on exported copies with disposable databases.

## What was checked

- On this candidate: the fixed temporary name. Each statement has its own scope for it, concurrent queries share no state through it, the derived alias names do not depend on the collection name, and ordinary subscribers cannot refer to another collection through it. This comes from reading the code and from the test run.
- On beddf361: a captured row must carry only the columns that a rule or filter names; a database-computed column captured as empty counts as not carried; a condition of one subscription withholds the event from that subscription only.
- On beddf361: whether the evaluation of a captured row can read a column that the rule or filter does not name. The evaluator resolves columns from the names in the expression. The exceptions found are the record identifier, which every captured row carries, and the email visibility column, which only narrows a subscription filter. The tenant boundary is checked separately and denies a row without a tenant value.
- On beddf361: rules and filters over stored and virtual database-computed columns on PostgreSQL 18.
- On beddf361: events queued across a column rename and across new columns, with rules and filters.
- On beddf361: the replication source with a running logical replication slot on PostgreSQL 17.
- On earlier candidates: a comparison of delivery decisions over a set of rules and filters, superseded versions, records moved between tenants, an auth collection with a manage rule, hidden fields, deletes, and delta and batch sync. The sync handlers are unchanged since.

## Findings

A11P-118-01, medium, resolved. Evaluation of earlier record versions failed for some name lengths.

A11P-118-02, low, resolved. Queued events across a schema change are withheld from subscribers subject to a rule or filter that names a changed column.

A11P-118-03, info, open, not mandatory. For rules over back relations the decision for an unchanged row still uses two separate statements.

A11P-118-04, low, open, not mandatory. The evaluation sends the stored row to the database for every delivery to a signed-in subscriber, so its cost grows with record size and subscriber count. The release note reports a measured cost; this review did not measure or check it.

A11P-118-05, medium, resolved. Delete events of collections with a search column are delivered again with the replication source.

A11P-118-06, low, resolved. Long field names no longer cause events to be withheld.

A11P-118-07, low, resolved. Events that cannot be judged after a field change close the stream or ask for resynchronization.

A11P-118-08, medium, resolved. Rules and filters are no longer judged on a value of a database-computed column that the capture does not carry.

A11P-118-09, low, resolved. New columns that no rule names no longer close streams, and a condition of one subscription no longer affects other subscribers.

A11P-118-10, low, open, not mandatory. With the replication source, a delete is not delivered when the text of a rule or filter contains the name of a search column. The match is by text, so unrelated text can also trigger it. The release note states this limitation.

A11P-118-11, low, open, not mandatory. Availability. For a collection whose rule names a computed column that the capture never carries, events are withheld and the stream is closed for subscribers subject to the rule, including events of current versions. The release note states this limitation.

A11P-118-12, info, open, not mandatory. Captured rows are matched to columns by name, so a row captured before a column name was given to another column is judged with the earlier value. This comes from reading the code.

## Tests

- Realtime and sync tests of the apis package on PostgreSQL 17: passed.
- Realtime and sync tests of the apis package on PostgreSQL 18: passed.
- go vet and formatting of the apis package and the SQL pattern check: passed.

## Limitations

- The full repository suite, the PocketBase parity comparison, the JavaScript SDK suite and the strict row level security runs were not executed by this review.
- The reviewer probes, including those of the replication source and of computed columns, ran on beddf361 and earlier candidates, not on this one.
- Multiple instances were not run as separate processes.
- Performance and memory were not measured, and the figures in the release note were not checked.
- The race detector was not run on this candidate.

## Verdict

PASS

No mandatory finding remains open in what this review checked.
