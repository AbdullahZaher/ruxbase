import copy
import hashlib
import importlib.util
import json
import pathlib
import tempfile
import unittest

spec = importlib.util.spec_from_file_location("compare", pathlib.Path(__file__).with_name(
    "compare-audit10-archive-chains.py"))
cmp = importlib.util.module_from_spec(spec)
spec.loader.exec_module(cmp)

CAMPAIGN = "DEV-ONLY-FAULTLAB-s7-soak-evidence-123"
COMMITTED = "200_j.rt.p2"
REQUESTED = "100_j.rt.q1"


class CrashReceiptAdjudicationTest(unittest.TestCase):
    """DEV-only crash_receipt_reconstruction adjudication (comparator side)."""

    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.witness_dir = pathlib.Path(tmp.name)
        self.lifecycle = dict(campaign=CAMPAIGN, head="a" * 40)
        self.entry = dict(subscriberId="subscriber-3", principalId="p", tenantId="t",
                          crashedPredecessor="Q", crashed="P", successor="S", generation=1,
                          cursorSha256=hashlib.sha256(COMMITTED.encode()).hexdigest(),
                          inventorySha256="b" * 64, requiredRows=2, outcome="candidate",
                          crashedDisconnectedAtUtc="2026-12-01T10:00:05.5Z", historyLinked=False)
        p = dict(clientConnectionId="P", clientRequestedCursor=REQUESTED, clientCommittedCursor=COMMITTED,
                 Observation={}, Client=[dict(Name="PB_CONNECT"), dict(Name="items", SSEID="150_j.rt.p1"),
                                         dict(Name="items", SSEID=COMMITTED)])
        s = dict(clientConnectionId="S", clientRequestedCursor=COMMITTED, Observation={"bound": True},
                 Client=[dict(Name="PB_CONNECT")])
        q = dict(clientConnectionId="Q", clientCommittedCursor=REQUESTED,
                 Observation={"bound": True, "closed": True, "truncated": False}, Client=[])
        self.chains = {
            "chain-subscriber-3-S-crash-successor.json": dict(principal="p", tenant="t", connections=[p, s]),
            "chain-subscriber-3-P.json": dict(principal="p", tenant="t", connections=[q, copy.deepcopy(p)]),
        }
        archive = dict(applicationReceipts=2, archiveSources=1, bindingMatched=True, actualCloseObserved=False,
                       matchedWritten=2, journalAuthorizedMatches=2, matchedIntentOnly=0,
                       unmatchedOrAmbiguous=0, journalUnavailableOrMismatch=0, node="fl-a", generation=1)
        self.items = {"chain-subscriber-3-S-crash-successor.json": [archive, dict(archiveSources=1)]}
        self.witness = dict(terminationMode="SIGKILL", observedTermination=True, exitCode=137, node="fl-a",
                            generation=1, campaign=CAMPAIGN, head="a" * 40,
                            startedAt="2026-12-01T10:00:05Z", finishedAt="2026-12-01T10:00:06Z")
        self.write_witness()
        self.rec = dict(campaignId=CAMPAIGN, mode="dev", nonQualifyingDevMode=True, candidateFrozen=True,
                        deployedBinaryVerified=True, integrityViolations=0, integrityChecksFailed=0,
                        crossTenantLeaks=0, ledgerPersistErrors=0, disqualifyingInterruptions=0,
                        sseRecoveryEvidence=dict(campaignId=CAMPAIGN, schemaVersion=2, evidenceValid=True,
                            finalized=True, unexplainedMissing=1, generationCount=1, verifiedGenerations=1,
                            replayCoverageEstablished=False, crashReceiptReconstructions=[self.entry]))

    def write_witness(self):
        (self.witness_dir / "archive-fl-a-g1-witness.json").write_text(json.dumps(self.witness))

    def failure(self):
        return cmp.crash_candidate_failure(self.entry, self.lifecycle, self.chains, self.items, self.witness_dir)

    def adjudicate(self, handoffs=()):
        return cmp.adjudicate_crash_receipts(self.lifecycle, self.rec, self.chains, self.items,
                                             list(handoffs), self.witness_dir)

    def assert_never_closes(self, out):
        self.assertFalse(out["s7Closed"])
        self.assertFalse(out["qualificationPass"])
        self.assertFalse(out["historicalReplayEstablished"])
        self.assertEqual(out["statement"], cmp.CRASH_STATEMENT)

    def test_complete_candidate_is_reconstructed_with_dev_label_only(self):
        self.assertIsNone(self.failure())
        out = self.adjudicate()
        self.assertEqual(out["crashReplayReconstructed"], 1)
        self.assertEqual(out["ambiguousNotReconstructed"], 0)
        self.assertEqual(out["devLabel"], "DEV_CRASH_RECONSTRUCTION_ONLY")
        self.assert_never_closes(out)
        self.assertIn("not S7 closure", cmp.CRASH_STATEMENT)
        self.assertIn("not merge approval", cmp.CRASH_STATEMENT)
        self.assertIn("not VPS qualification", cmp.CRASH_STATEMENT)
        self.assertIn("not production authorization", cmp.CRASH_STATEMENT)

    def test_control_01_missing_or_wrong_sigkill_witness(self):
        for change in (dict(terminationMode="SIGTERM"), dict(exitCode=0), dict(observedTermination=False),
                       dict(campaign="other"), dict(head="b" * 40), dict(generation=2),
                       dict(startedAt="2026-12-01T10:00:07Z", finishedAt="2026-12-01T10:00:08Z")):
            with self.subTest(change):
                self.setUp()
                self.witness = dict(self.witness, **change)
                self.write_witness()
                self.assertEqual(self.failure(), "witness")
        self.setUp()
        (self.witness_dir / "archive-fl-a-g1-witness.json").unlink()
        self.assertEqual(self.failure(), "witness")

    def test_control_04_predecessor_handoff_cursor(self):
        self.chains["chain-subscriber-3-P.json"]["connections"][0]["clientCommittedCursor"] = "99_j.rt.zz"
        self.assertEqual(self.failure(), "predecessor_handoff")
        self.setUp()
        self.chains["chain-subscriber-3-P.json"]["connections"][0]["Observation"]["closed"] = False
        self.assertEqual(self.failure(), "predecessor_handoff")

    def test_control_cursor_must_be_last_receipt_and_successor_request(self):
        for mutate in (lambda: self.entry.update(cursorSha256="c" * 64),
                       lambda: self.chains["chain-subscriber-3-S-crash-successor.json"]["connections"][1]
                       .update(clientRequestedCursor="150_j.rt.p1"),
                       lambda: self.chains["chain-subscriber-3-S-crash-successor.json"]["connections"][0]
                       ["Client"].pop()):
            self.setUp()
            mutate()
            self.assertIn(self.failure(), ("cursor", "handoff"))

    def test_control_12_archive_must_match_every_receipt(self):
        for change in (dict(matchedWritten=1), dict(journalAuthorizedMatches=1), dict(actualCloseObserved=True),
                       dict(unmatchedOrAmbiguous=1), dict(applicationReceipts=3)):
            with self.subTest(change):
                self.setUp()
                self.items["chain-subscriber-3-S-crash-successor.json"][0].update(change)
                self.assertEqual(self.failure(), "archive")

    def test_scope_and_missing_chain_controls(self):
        self.chains["chain-subscriber-3-P.json"]["tenant"] = "other"
        self.assertEqual(self.failure(), "scope")
        self.setUp()
        del self.chains["chain-subscriber-3-P.json"]
        self.assertEqual(self.failure(), "missing_chain")
        self.setUp()
        self.entry["historyLinked"] = True
        self.assertEqual(self.failure(), "signed_outcome")

    def test_malformed_and_unresolved_entries_are_not_reconstructed(self):
        self.rec["sseRecoveryEvidence"]["crashReceiptReconstructions"] = [
            dict(self.entry, crashedDisconnectedAtUtc="not-a-time"),
            dict(outcome="unresolved", reason="cursor"), "junk"]
        self.rec["sseRecoveryEvidence"]["unexplainedMissing"] = 3
        out = self.adjudicate()
        self.assertEqual(out["crashReplayReconstructed"], 0)
        self.assertEqual(out["failures"], {"entry": 1, "malformed": 1, "producer:cursor": 1})
        self.assertIsNone(out["devLabel"])
        self.assert_never_closes(out)

    def test_dev_label_requires_full_accounting_and_clean_integrity(self):
        cases = dict(
            residual_ambiguity=lambda r: r["sseRecoveryEvidence"].update(unexplainedMissing=2),
            integrity=lambda r: r.update(integrityViolations=1),
            leak=lambda r: r.update(crossTenantLeaks=1),
            not_dev=lambda r: r.update(mode="formal"),
            replay_claimed=lambda r: r["sseRecoveryEvidence"].update(replayCoverageEstablished=True),
            unverified_generation=lambda r: r["sseRecoveryEvidence"].update(verifiedGenerations=0),
        )
        for name, mutate in cases.items():
            with self.subTest(name):
                self.setUp()
                mutate(self.rec)
                out = self.adjudicate()
                self.assertIsNone(out["devLabel"])
                self.assert_never_closes(out)

    def test_invalid_evidence_reconstructs_nothing(self):
        self.rec["sseRecoveryEvidence"]["evidenceValid"] = False
        out = self.adjudicate()
        self.assertEqual(out["failures"], {"evidence": 1})
        self.assertEqual(out["crashReplayReconstructed"], 0)
        self.assert_never_closes(out)


if __name__ == "__main__":
    unittest.main()
