"""DEV_STATE_RECOVERY_ACCEPTED: positive path and the ten mandatory negative controls.

The planned-close pair is the controlled fixture written by the real Go producer
(TestPlannedCloseResyncDumpsPairForIndependentAdjudication); archives are
synthetic. Neither is hosted evidence.
"""
import copy
import hashlib
import importlib.util
import json
import pathlib
import tempfile
import unittest

HERE = pathlib.Path(__file__).parent
spec = importlib.util.spec_from_file_location("compare", HERE / "compare-audit10-archive-chains.py")
cmp = importlib.util.module_from_spec(spec)
spec.loader.exec_module(cmp)

FIXTURE = HERE / "testdata" / "planned-close-controlled"
PAIR = "chain-subscriber-0-attempt-b-planned-close-resync-successor.json"
CAMPAIGN = "DEV-ONLY-FAULTLAB-s7-soak-evidence-1"


def frame(seq, sse, name, origin, record="", op="", written=True):
    f = dict(seq=seq, sseId=sse, name=name, origin=origin, written=written)
    if record:
        f.update(recordId=record, op=op, collectionId="col")
    return f


class AcceptanceTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = pathlib.Path(tmp.name)
        self.archives = self.root / "archives"
        self.chains = self.root / "chains"
        self.archives.mkdir()
        self.chains.mkdir()
        self.pair = json.loads((FIXTURE / PAIR).read_text())
        signed = json.loads((FIXTURE / "signed-link.json").read_text())
        self.link = dict(subscriberId=signed["subscriberId"], principalId=signed["principalId"],
                         tenantId=signed["tenantId"], predecessor=signed["historyPredecessor"],
                         successor=signed["connectionId"], cursorSha256=signed["historyCursorSha256"],
                         generation=signed["generation"], recoveryVerified=True, kind="planned_close_gap",
                         gapSha256=signed["historyGapSha256"], closeGaps=1)
        self.pred_frames = [frame(1, "cid-a", "PB_CONNECT", "control"),
                            frame(2, "1796851781000_j.rt.r1", "col/*", "live", "rec-rt.r1", "create"),
                            frame(3, "1796851782000_j.rt.r2", "col/*", "live", "rec-rt.r2", "create")]
        self.succ_frames = [frame(1, "cid-b", "PB_CONNECT", "control"),
                            frame(2, "", "PB_RESYNC_REQUIRED", "control")]
        self.closed = True
        self.rec = dict(campaignId=CAMPAIGN, mode="dev", nonQualifyingDevMode=True, candidateFrozen=True,
                        deployedBinaryVerified=True, integrityViolations=0, integrityChecksFailed=0,
                        integrityChecksPassed=3, crossTenantLeaks=0, httpCrossTenantLeaks=0,
                        sseCrossTenantLeaks=0, ledgerPersistErrors=0, disqualifyingInterruptions=0,
                        qualificationPass=False,
                        sseRecoveryEvidence=dict(campaignId=CAMPAIGN, schemaVersion=2, evidenceValid=True,
                                                 finalized=True, unexplainedMissing=1, connectionCloseGaps=1,
                                                 invalidatedCloseGapsStateVerified=1, generationCount=2,
                                                 verifiedGenerations=2, formalRecoveryCompleted=True,
                                                 replayCoverageEstablished=False, verificationAttempts=0,
                                                 diagnosticVerifications=0, historyInvalidations=[self.link]))

    def bind(self, client):
        return dict(clientId=client, principalId="principal", tenantId="tenant", bound=True,
                    bindCount=1, truncated=False)

    def records(self, client, frames, closed):
        rows = [("bind", client, self.bind(client))]
        for f in frames:
            rows.append(("queue_intent", client, f))
            if f["written"]:
                rows += [("write_intent", client, f["seq"]), ("write_result", client, f)]
        if closed:
            rows.append(("closed", client, {}))
        return rows

    def write(self):
        processes = []
        content = {("fl-a", 1): self.records("server-a", self.pred_frames, self.closed),
                   ("fl-b", 1): self.records("server-b", self.succ_frames, False)}
        for node in ("fl-a", "fl-b"):
            for generation in (1, 2):
                rows = [("archive_start", "", None)] + content.get((node, generation), [])
                if generation == 2:
                    rows.append(("archive_end", "", None))
                previous, raw = "", b""
                for i, (kind, client, data) in enumerate(rows, 1):
                    rec = dict(version=1, sequence=i, previous=previous, kind=kind)
                    if client:
                        rec["clientId"] = client
                    rec["data"] = data
                    encoded = json.dumps(rec, separators=(",", ":")).encode()
                    previous = hashlib.sha256(encoded).hexdigest()
                    raw += b'{"record":' + encoded + b',"sha256":"' + previous.encode() + b'"}\n'
                (self.archives / f"{node}-g{generation}.jsonl").write_bytes(raw)
                processes.append(dict(node=node, generation=generation, sha256=hashlib.sha256(raw).hexdigest(),
                                      bytes=len(raw), records=len(rows)))
        (self.chains / PAIR).write_text(json.dumps(self.pair))
        self.lifecycle = dict(processInventoryVerified=True, recoveryCredit=False, qualificationPass=False,
                              campaign=CAMPAIGN, head="a" * 40, processes=processes)

    def acceptance(self):
        self.write()
        before = copy.deepcopy(self.rec)
        result = cmp.compare(self.lifecycle, self.archives, self.chains, self.rec)
        # Control 10: no counter, outcome or qualification flag is ever changed.
        self.assertEqual(self.rec, before)
        self.assertFalse(result["qualificationPass"])
        self.assertFalse(result["recoveryCredit"])
        acc = result["stateRecoveryAcceptance"]
        self.assertFalse(acc["qualificationPass"])
        self.assertEqual(acc["strictS7"], "FAIL")
        self.assertEqual(acc["unexplainedMissing"], self.rec["sseRecoveryEvidence"]["unexplainedMissing"])
        self.assertIsNone(acc["label"], "the in-lab comparator never grants the label before A7")
        return acc

    def assertFails(self, predicate):
        self.assertEqual(self.acceptance()["failedPredicate"], predicate)

    # Positive path: A1-A6 hold; only the post-export A7 remains.
    def test_planned_close_link_independently_adjudicated(self):
        acc = self.acceptance()
        self.assertEqual(acc["failedPredicate"], "A7_pending_scenario_status")
        self.assertEqual(acc["coveredLinks"], {"unavailable_observation": 0, "planned_close_gap": 1})

    # Control 1
    def test_unverified_link(self):
        self.link["recoveryVerified"] = False
        self.assertFails("A4_verified_state")

    # Control 2
    def test_uncovered_unexplained_outcome(self):
        self.rec["sseRecoveryEvidence"]["unexplainedMissing"] = 2
        self.assertFails("A3_accounting")

    def test_close_gap_count_mismatch(self):
        self.rec["sseRecoveryEvidence"]["connectionCloseGaps"] = 2
        self.assertFails("A3_accounting")

    # Control 3
    def test_other_link_kind(self):
        # Accounting alone would balance; only the kind guard rejects it.
        self.link["kind"] = "ambiguous"
        ev = self.rec["sseRecoveryEvidence"]
        ev["unexplainedMissing"] = ev["connectionCloseGaps"] = ev["invalidatedCloseGapsStateVerified"] = 0
        self.write()
        (self.chains / PAIR).unlink()
        result = cmp.compare(self.lifecycle, self.archives, self.chains, self.rec)
        self.assertEqual(result["stateRecoveryAcceptance"]["failedPredicate"], "A3_accounting")

    def test_unlinked_crash_candidate(self):
        self.rec["sseRecoveryEvidence"]["crashReceiptCandidates"] = 1
        self.assertFails("A3_accounting")

    # Control 4
    def test_missing_handoff(self):
        self.write()
        (self.chains / PAIR).unlink()
        result = cmp.compare(self.lifecycle, self.archives, self.chains, self.rec)
        self.assertEqual(result["stateRecoveryAcceptance"]["failedPredicate"], "A5_handoff")

    def test_mismatched_handoff_fields(self):
        for field, value in (("successor", "other"), ("generation", 2), ("cursorSha256", "0" * 64),
                             ("subscriberId", "subscriber-9"), ("tenantId", "x")):
            with self.subTest(field=field):
                saved = self.link[field]
                self.link[field] = value
                self.assertFails("A5_handoff")
                self.link[field] = saved

    def test_duplicated_link_and_handoff(self):
        self.rec["sseRecoveryEvidence"]["historyInvalidations"] = [self.link, dict(self.link)]
        self.rec["sseRecoveryEvidence"]["unexplainedMissing"] = 2
        self.rec["sseRecoveryEvidence"]["invalidatedCloseGapsStateVerified"] = 2
        self.rec["sseRecoveryEvidence"]["connectionCloseGaps"] = 2
        self.write()
        (self.chains / ("chain-subscriber-0-dup-" + PAIR.removeprefix("chain-subscriber-0-"))).write_text(json.dumps(self.pair))
        result = cmp.compare(self.lifecycle, self.archives, self.chains, self.rec)
        self.assertEqual(result["stateRecoveryAcceptance"]["failedPredicate"], "A5_handoff")

    def test_surplus_unverified_handoff(self):
        self.write()
        bogus = copy.deepcopy(self.pair)
        bogus["connections"][1]["Generation"] = 5
        (self.chains / ("chain-subscriber-0-extra-" + PAIR.removeprefix("chain-subscriber-0-"))).write_text(json.dumps(bogus))
        result = cmp.compare(self.lifecycle, self.archives, self.chains, self.rec)
        self.assertEqual(result["stateRecoveryAcceptance"]["failedPredicate"], "A5_handoff")

    # Control 5
    def test_wrong_gap_digest(self):
        self.link["gapSha256"] = "0" * 64
        self.assertFails("A5_handoff")

    def test_confirmed_gap_frame(self):
        self.pair["connections"][0]["Client"].append(dict(
            SSEID="1796851782000_j.rt.r2", Name="col/*", RecordID="rec-rt.r2", Action="create"))
        self.assertFails("A5_handoff")

    def test_successor_not_control_only(self):
        # The archive shows the successor was also sent a live frame.
        self.succ_frames.append(frame(3, "1796851783000_j.rt.r3", "col/*", "live", "rec-rt.r3", "create"))
        self.assertFails("A5_handoff")

    def test_generation_skip(self):
        self.pair["connections"][1]["Generation"] = 2
        self.link["generation"] = 2
        self.assertFails("A5_handoff")

    def test_producer_claims_gap_absent_from_journal(self):
        self.pair["journal"] = self.pair["journal"][:2]
        self.assertFails("A5_handoff")

    def test_unclaimed_journal_row_after_cursor(self):
        extra = copy.deepcopy(self.pair["journal"][2])
        extra["Row"].update(ID="rt.r3", RecordID="rec-rt.r3", Created="2026-12-09 21:29:43.000000+00")
        self.pair["journal"].append(extra)
        self.assertFails("A5_handoff")

    def test_claimed_gap_differs_from_independent_set(self):
        # Same count and digest, but the independent journal shows a different
        # row after the cursor; the archive never wrote the claimed one.
        self.pair["journal"][2]["Row"].update(ID="rt.r3", RecordID="rec-rt.r3")
        self.pred_frames[2]["written"] = False
        self.assertFails("A5_handoff")

    def test_close_not_observed_by_archive(self):
        self.closed = False
        self.assertFails("A5_handoff")

    def test_unauthorized_gap_row(self):
        # The producer claims a denied row that the archive never wrote.
        self.pair["journal"][2]["Authz"]["Allowed"] = False
        self.pred_frames[2]["written"] = False
        self.assertFails("A5_handoff")

    # Control 6: integrity alone is necessary, never sufficient.
    def test_nonzero_integrity_counters(self):
        for field in ("integrityViolations", "integrityChecksFailed", "crossTenantLeaks",
                      "ledgerPersistErrors", "disqualifyingInterruptions", "sseCrossTenantLeaks"):
            with self.subTest(field=field):
                self.rec[field] = 1
                self.assertFails("A2_integrity")
                self.rec[field] = 0

    def test_zero_integrity_without_links_is_not_acceptance(self):
        ev = self.rec["sseRecoveryEvidence"]
        ev["historyInvalidations"] = []
        ev["unexplainedMissing"] = ev["connectionCloseGaps"] = ev["invalidatedCloseGapsStateVerified"] = 0
        self.write()
        (self.chains / PAIR).unlink()
        result = cmp.compare(self.lifecycle, self.archives, self.chains, self.rec)
        self.assertEqual(result["stateRecoveryAcceptance"]["failedPredicate"], "A3_accounting")

    # Control 7
    def test_unresolved_generation(self):
        self.rec["sseRecoveryEvidence"]["unresolvedGenerations"] = [dict(generation=1)]
        self.assertFails("A3_accounting")

    def test_unverified_generation(self):
        self.rec["sseRecoveryEvidence"]["verifiedGenerations"] = 1
        self.assertFails("A3_accounting")

    def test_interrupted_process(self):
        self.rec["sseRecoveryEvidence"]["interruptedProcesses"] = ["p"]
        self.assertFails("A3_accounting")

    def test_state_discrepancy(self):
        self.rec["sseRecoveryEvidence"]["verificationAttempts"] = 1
        self.assertFails("A6_current_state")

    def test_no_final_integrity_pass(self):
        self.rec["integrityChecksPassed"] = 0
        self.assertFails("A6_current_state")

    # Control 9
    def test_campaign_mismatch(self):
        self.rec["sseRecoveryEvidence"]["campaignId"] = "DEV-ONLY-FAULTLAB-s7-soak-evidence-2"
        self.assertFails("A1_evidence")

    def test_invalid_signed_evidence(self):
        self.rec["sseRecoveryEvidence"]["evidenceValid"] = False
        self.assertFails("A1_evidence")

    def test_non_dev_mode(self):
        self.rec["mode"] = "formal"
        self.assertFails("A1_evidence")

    def test_malformed_reconciliation_fails_closed(self):
        # A malformed reconciliation rejects the whole comparison (main exits 1):
        # no acceptance block is produced at all.
        self.rec["sseRecoveryEvidence"]["historyInvalidations"] = "x"
        self.write()
        with self.assertRaises((AttributeError, ValueError, TypeError)):
            cmp.compare(self.lifecycle, self.archives, self.chains, self.rec)
        self.rec["sseRecoveryEvidence"]["historyInvalidations"] = [dict(self.link, kind=None)]
        self.assertFails("A3_accounting")


class FinalizeTest(unittest.TestCase):
    """A2 export files and control 8 (A7), applied after the lab."""

    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = pathlib.Path(tmp.name)
        (self.root / "s7-soak-evidence").mkdir()
        self.status = dict(bootstrap=0, s1=0, s2=0, s7=1, s9=0)
        self.prior = dict(failedPredicate="A7_pending_scenario_status", label=None,
                          coveredLinks={"unavailable_observation": 4, "planned_close_gap": 1},
                          unexplainedMissing=5, replayCoverageEstablished=False)
        self.integrity, self.mutation = [], []

    def run_finalize(self, checksums=False):
        (self.root / "scenario-status.tsv").write_text("".join(f"{k}\t{v}\n" for k, v in self.status.items()))
        (self.root / "s7-soak-evidence/archive-chain-comparison.json").write_text(
            json.dumps(dict(stateRecoveryAcceptance=self.prior)))
        (self.root / "s7-soak-evidence/missing-integrity-checks.json").write_text(json.dumps(self.integrity))
        (self.root / "s7-soak-evidence/missing-mutation-evidence.json").write_text(json.dumps(self.mutation))
        if checksums:
            lines = []
            for path in sorted(p for p in self.root.rglob("*") if p.is_file()):
                rel = path.relative_to(self.root).as_posix()
                lines.append(f"{hashlib.sha256(path.read_bytes()).hexdigest()}  ./{rel}")
            (self.root / "EXPORT-SHA256SUMS.txt").write_text("\n".join(lines) + "\n")
        out = cmp.finalize_acceptance(self.root, checksums)
        self.assertFalse(out["qualificationPass"])
        return out

    def test_label_granted_only_when_every_predicate_holds(self):
        out = self.run_finalize(checksums=True)
        self.assertEqual(out["label"], cmp.ACCEPTANCE_LABEL)
        self.assertEqual(out["strictS7"], "FAIL", "the label never substitutes for strict S7")
        self.assertEqual(out["unexplainedMissing"], 5)

    def test_other_scenario_failure(self):
        self.status["s9"] = 1
        out = self.run_finalize()
        self.assertIsNone(out["label"])
        self.assertEqual(out["failedPredicate"], "A7_other_requirements")

    def test_missing_integrity_evidence_nonempty(self):
        self.integrity = [dict(confirmedMissingRows=1)]
        out = self.run_finalize()
        self.assertIsNone(out["label"])
        self.assertEqual(out["failedPredicate"], "A2_integrity")

    def test_prior_failure_is_preserved(self):
        self.prior["failedPredicate"] = "A5_handoff"
        out = self.run_finalize()
        self.assertIsNone(out["label"])
        self.assertEqual(out["failedPredicate"], "A5_handoff")

    def test_checksum_mismatch_fails_closed(self):
        self.run_finalize(checksums=True)
        (self.root / "scenario-status.tsv").write_text("s7\t0\ns1\t0\n")
        out = cmp.finalize_acceptance(self.root, True)
        self.assertIsNone(out["label"])

    def test_missing_comparison_fails_closed(self):
        self.run_finalize()
        (self.root / "s7-soak-evidence/archive-chain-comparison.json").unlink()
        self.assertIsNone(cmp.finalize_acceptance(self.root)["label"])


if __name__ == "__main__":
    unittest.main()
