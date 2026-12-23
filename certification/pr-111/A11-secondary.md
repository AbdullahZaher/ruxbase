# A11 secondary certification: pull request 111

Candidate commit `dc3a561f9bef720d72b6c1b3aae803cfadd27b13`, tree `8c95e6094a70c55558b89364b55e9ba347b17de9`, base `cbd900a8369b58e58437c8bf6b72c8b14c9d8ce8`.
Scope: delete journal rows of a transaction that deleted one record id more than once are served from their journal snapshots.

## Findings

Introduced by this change:

- F1 (low, open). In a narrow case a delete event that the base delivered is now withheld: one transaction deletes, recreates and deletes the same id and also removes a related record that the subscription rule depends on, and either the subscriber joined between the two deletes or one of the two deletes bypassed the record hooks. The event is withheld, not sent to anyone who is not allowed to see it. The base already withholds both events from a subscriber present throughout when both deletes go through the hooks.
- F2 (info). The changelog says both deletes are announced to every subscriber; subscription rules still apply, so the sentence is broader than the behaviour.
- F3 (info). The added journal query is one more read on the release path. An error there goes through the existing hold, gap record and disconnect handling.

Predating this change (same result on base):

- F4 (low, open). Subscribers whose rule depends on a related record removed in the same transaction receive no delete event for a record deleted twice in that transaction.
- F5 (medium, open). Under concurrent delete transactions with many connected subscribers, delivery stalled for minutes and the observed stream received none of those events. Base and candidate behaved the same. Details were given to the coordinator privately.

Improvements observed against base (F6, info, resolved): a subscriber who joined between the two deletes now receives both, including across more than one release batch (130 ids: base gave the late subscriber 130 delete events, the candidate 260, none duplicated); in two mixed hook and direct SQL cases the candidate delivered the expected events where the base delivered fewer or delivered data of the wrong generation.

No duplicated delete event and no delivery to a subscriber not allowed by the rule was observed on the candidate.

## Tests

- Own probe on PostgreSQL 17, candidate and base: owner changed between generations, guest, late subscriber, cascade, twice-deleted child with parent removal, mixed hook and direct SQL deletes, id change, auth collection with a hidden field and the deleted account's own stream, 130 ids across release batches with a disconnect during the transaction, concurrent transactions.
- Own concurrency probe with an open rule and one subscriber: all 16 delete events delivered once.
- Targeted delete tests of the candidate, including both new tests, on PostgreSQL 18: pass.

## Limitations

- No full suite, race detector, long stability run or multi-node run by this reviewer.
- The new tests were not run against the base; base behaviour was compared with the own probe.
- Tenant separation, relation expand and replay after reconnect were reviewed by reading code only; these paths are unchanged.
- Probes ran on PostgreSQL 17; PostgreSQL 18 ran the candidate tests only.
- The cause of F5 is inferred from stack dumps and database activity, not proven.

## Verdict

PASS

The change repairs lost delete events and introduces no duplicated or unauthorized delivery in the cases exercised. The one narrower behaviour (F1) needs an unusual combination inside a single transaction, withholds an event and discloses nothing, and matches what the base already does for hook deletes. F4 and F5 predate the change and should be tracked separately.
