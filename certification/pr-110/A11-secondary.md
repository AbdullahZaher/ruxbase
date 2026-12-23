# A11 secondary assessment of pull request 110

- Commit: 66c4fd5d67bd39d53d7a88461e614208eb70c4ad
- Tree: 6fee92d17b85599a75bab6b8263a4dd8a3233fca
- Base: 447d518faf08d2fbd894cdc2d0ce6181a95a855c
- Role: secondary, independent, read-only. The primary assessment was not read.

## Scope

Seven changed files. A lock now covers every read-modify-write of the prepared delete messages of a subscriber
(create, append, take, move to the transaction entry). The release stability test reopens guest streams each cycle
and rejects closed streams. The private key scan of the release workflow also covers one-line and escaped forms.

## Findings

### The data race this change addresses is fixed (info)

The base reports a data race at the unlocked append, both in the existing concurrent duplicate delete test and in an
independent stress run. The candidate reported no race in any run: delete, cascade and batch tests, repeated
concurrent duplicate deletes, cross-node delete tests, and the stress run with subscribers connecting,
resubscribing and disconnecting while deletes were delivered. All accesses to the prepared entries go through the
new helpers, apart from two read-only type checks in the release path. No lock ordering problem was found: the new
lock is taken before the client's own lock and never the other way round, and no database or network work runs
under it. Removing the lock from the append helper makes the new unit test report lost messages.

### F1 (medium, open, not mandatory): a delete event can be lost in a narrow case that predates this change

When one transaction deletes a record id, recreates it and deletes it again, and a subscriber's prepared messages
end up covering only one of the two deletes, the subscriber receives one delete event too few and keeps showing a
record that no longer exists. This can happen when the subscription is added between the two deletes, or when another
delete of the same id fails at the same moment. Both were reproduced deterministically with identical results on
base and candidate. The sealing, holding and release logic involved is unchanged by this pull request. It is not a
data exposure and the stored data is correct; a client refetch corrects the view. It should be tracked and fixed
separately. The claim in the changelog entry of this change is limited to the race and is accurate, but the change
does not make delete delivery complete in this case.

The timing-dependent stress run observed this loss on the candidate in a few of several hundred stream checks and not
on the base. Those counts are too small and too timing-dependent to compare the two revisions; the deterministic
reproductions are the basis for stating that behaviour is the same.

Outside this case the stress run found no missing and no extra delete events against the journal, and no prepared
entries left behind.

### F2 (info, open): limits of the private key scan

The new expression matches everything the old one matched, and additionally one-line and escaped-newline keys. It
does not match indented or space-separated bodies, keys with encryption headers, PGP blocks or doubly escaped
newlines; the old expression did not either. Because the separator is now optional, a header string directly followed
by 40 base64 characters inside a binary would be reported. That did not happen: the release binaries of all nine
targets, built with the release flags, and the other archive contents scan clean with both expressions. Such a hit
would stop the release job, so the direction of the error is safe.

### F3 (info, open): smaller observations

The unit test covers concurrent appends only, not take or move running at the same time. The new lock is global and
the take helper now takes each client's write lock even when there is nothing to remove; no measurable effect was
looked for. Guest streams now live for one cycle, so a delivery to a guest later than that cycle's settle time would
not be seen.

### F4 (info, resolved): base control runs

Runs of the base revision report the data race, as expected for the control.

## Tests

PostgreSQL 17 and 18, race detector where stated.

- Delete, cascade, batch and custom model delete tests in apis, three repeats, candidate: no race, all passed.
- Concurrent duplicate delete test, 30 repeats, candidate: no race, all passed. Base: data race reported.
- Cross-node and reconnect delete tests, five repeats, candidate: no race, all passed.
- Own stress run with concurrent duplicate deletes, recreate churn, transactions, cascades and subscriber churn:
  candidate without race reports, base with race reports; delivery observations as described in F1.
- Own deterministic reproductions for F1 on base and candidate.
- New unit test against a copy with the lock removed: detects the loss.
- Release stability test, 12 minutes, with the required-test check: passed (515 cycles).
- go vet and golangci-lint for apis and tests/e2e, gofmt, documentation status check, contract hash of
  apis/realtime.go: clean.
- Scan expressions under GNU grep on key-shaped fixtures and on release-flag builds of all targets.

One early batch of race runs exceeded its own time limit under load and was replaced by the smaller batches above.

## Limitations

- No run on GitHub runners; goreleaser and SBOM generation were not run. Binaries were built directly with the
  same build flags.
- The stability run used one PostgreSQL version and a shared, loaded machine.
- Frequency of F1 under real traffic is unknown.
- Custom subscription client implementations were not exercised.

## Verdict

PASS

The change removes the data race without altering delivery semantics, and no regression against the base was found.
F1 predates this change and is recorded for separate follow-up.
