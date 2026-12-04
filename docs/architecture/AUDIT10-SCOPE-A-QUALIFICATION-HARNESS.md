# AUDIT-10 Scope A qualification harness — instrumentation stage 1

**Proposed budget only. No approval or execution authorization.**

This separate tooling branch is based on frozen candidate 8283d8efc5bd34673616a92b9ab5699aa5304d24.
It must not be merged into the candidate under review or used to substitute
a new application build. The owner approved Scope A, not the numeric budget,
formal runtime execution, production, or AUDIT-10 closure. See
[budget proposal](https://github.com/AbdullahZaher/ruxbase/pull/78#issuecomment-7423924434).

The JSON budget is a machine-readable subset of the proposed B02–B06 and
B10–B11 limits. B01 correctness checks already enforced by the diagnostic
runner are necessary but not the complete independent inventory. B07, B08,
B09, B12 and B13 remain unmeasured. The evaluator is read-only with respect to
source evidence. It requires six distinct extended-run manifests, checks
their complete file inventory and SHA-256, verifies exact test/package passes
and candidate/base/image/profile identity, regenerates observations from raw
logs, then compares the available metrics. A matching checksum is not proof
of authentic provenance or independent execution. Independent evidence
review remains mandatory. No claim of approval or formal pass is possible.

After an actual authorized diagnostic campaign, run this separately reviewed
tool against the six evidence directories in any order:

    python3 -I scripts/evaluate-audit10-scope-a.py DIR1 DIR2 DIR3 DIR4 DIR5 DIR6

Exit 0 means **within proposed limits on measured diagnostic metrics only**.
Exit 1 means outside proposed limits. Exit 2 means invalid/incomplete evidence.
Every report has qualification_pass=false and formal_verdict=NOT_EVALUABLE.
A shell exit 0 is not a qualification verdict.

Next instrumentation increments: B09 host time series and resource attribution;
B07 real socket SSE with offered-load and independent event inventory;
B08 HTTP pull/ACK under ordinary and strict RLS; B12 bounded backup/restore;
B13 per-phase memory/RSS, relation sizes, locks and retention/capacity.
No automatic provisioning, host execution, approval or merge.

Run unit tests on synthetic evidence only:

    python3 -m unittest discover -s scripts -p 'test_audit10_scope_a_budget.py'

The synthetic fixtures demonstrate evaluator behavior, not real performance.
