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


PLANNED_DEFAULT = cmp.PLANNED_CLOSE_JOURNAL_RESIDUAL_ACCEPTED


class ResidualAccepted:
    """Exercise the planned-close adjudication as if the owner had accepted the
    disclosed journal residual. The shipped default is False (see
    test_planned_close_unresolved_by_default)."""

    def setUp(self):
        saved = cmp.PLANNED_CLOSE_JOURNAL_RESIDUAL_ACCEPTED
        cmp.PLANNED_CLOSE_JOURNAL_RESIDUAL_ACCEPTED = True
        self.addCleanup(setattr, cmp, "PLANNED_CLOSE_JOURNAL_RESIDUAL_ACCEPTED", saved)
        super().setUp()


class AcceptanceTest(ResidualAccepted, unittest.TestCase):
    def setUp(self):
        super().setUp()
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
        self.successor_principal = "principal"
        self.archive_bind_id = "rt.r0"
        self.archive_close = dict(created="2026-12-09 21:29:42.000000+00", id="rt.r2", xid="92702")
        self.extra_pred_rows = []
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
        principal = self.successor_principal if client == "server-b" else "principal"
        b = dict(clientId=client, principalId=principal, tenantId="tenant", bound=True,
                 bindCount=1, truncated=False)
        if client == "server-a":
            b["bindJournal"] = dict(id=self.archive_bind_id)
        return b

    def records(self, client, frames, closed):
        rows = [("bind", client, self.bind(client))]
        for f in frames:
            rows.append(("queue_intent", client, f))
            if f["written"]:
                rows += [("write_intent", client, f["seq"]), ("write_result", client, f)]
        if client == "server-a":
            rows += self.extra_pred_rows
        if closed:
            rows.append(("closed", client, self.archive_close if client == "server-a" else {}))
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

    def close_at_r3(self):
        """Move the close position (archive and dump) to an appended row rt.r3."""
        later = dict(created="2026-12-09 21:29:43.000000+00", id="rt.r3", xid="92703")
        self.archive_close = later
        self.pair["connections"][0]["Observation"]["journalAtClose"] = dict(later)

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

    def test_planned_close_unresolved_by_default(self):
        self.assertFalse(PLANNED_DEFAULT)
        cmp.PLANNED_CLOSE_JOURNAL_RESIDUAL_ACCEPTED = False
        self.assertFails("A5_planned_close_unresolved")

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
        extra["Row"].update(ID="rt.r3", RecordID="rec-rt.r3", Created="2026-12-09 21:29:43.000000+00", Xid="92703")
        self.pair["journal"].append(extra)
        self.close_at_r3()
        self.assertFails("A5_handoff")

    def test_claimed_gap_differs_from_independent_set(self):
        # Same count and digest, but the independent journal shows a different
        # row after the cursor; the archive never wrote the claimed one.
        self.pair["journal"][2]["Row"].update(ID="rt.r3", RecordID="rec-rt.r3")
        self.archive_close = dict(self.archive_close, id="rt.r3")
        self.pair["connections"][0]["Observation"]["journalAtClose"]["id"] = "rt.r3"
        self.pred_frames[2]["written"] = False
        self.pair["report"]["ConnectionCloseGaps"][0]["Written"] = False
        self.link["gapSha256"] = cmp.close_gap_digest(self.pair["report"])
        self.assertFails("A5_handoff")

    def test_close_not_observed_by_archive(self):
        self.closed = False
        self.assertFails("A5_handoff")

    def test_unauthorized_gap_row(self):
        # The producer claims a denied row that the archive never wrote.
        self.pair["journal"][2]["Authz"]["Allowed"] = False
        self.pred_frames[2]["written"] = False
        self.pair["report"]["ConnectionCloseGaps"][0]["Written"] = False
        self.link["gapSha256"] = cmp.close_gap_digest(self.pair["report"])
        self.assertFails("A5_handoff")

    # A11 M1: prefix completeness in (bind, cursor].
    def test_prefix_row_not_received(self):
        extra = copy.deepcopy(self.pair["journal"][1])
        extra["Row"].update(ID="rt.r0b", RecordID="rec-rt.r0b", Created="2026-12-09 21:29:40.500000+00", Xid="92700")
        self.pair["journal"].insert(1, extra)
        self.assertFails("A5_handoff")

    # A11 R1 (probe P8): the bind position comes from the server archive.
    def test_producer_bind_position_moved_past_unreceived_row(self):
        extra = copy.deepcopy(self.pair["journal"][1])
        extra["Row"].update(ID="rt.r0b", RecordID="rec-rt.r0b", Created="2026-12-09 21:29:40.500000+00", Xid="92700")
        self.pair["journal"].insert(1, extra)
        self.pair["connections"][0]["Observation"]["bindJournal"]["id"] = "rt.r0b"
        self.assertFails("A5_handoff")

    def test_archive_bind_position_missing(self):
        self.archive_bind_id = None
        self.assertFails("A5_handoff")

    # A11 R2 (probe E1): the committed cursor is the last receipt's exact SSE id.
    def test_cursor_differs_from_last_receipt_sse_id(self):
        cursor = "1796851781999_j.rt.r1"
        self.pair["connections"][0]["clientCommittedCursor"] = cursor
        self.pair["connections"][1]["clientRequestedCursor"] = cursor
        self.link["cursorSha256"] = hashlib.sha256(cursor.encode()).hexdigest()
        self.assertFails("A5_handoff")

    # A11 R2 (probe E2): an archive gap frame must match its journal row.
    def test_archive_gap_frame_record_differs_from_journal(self):
        self.pred_frames[2]["recordId"] = "rec-other"
        self.assertFails("A5_handoff")

    def test_archive_gap_frame_written_twice(self):
        self.pred_frames.append(frame(4, "1796851782001_j.rt.r2", "col/*", "live", "rec-rt.r2", "create"))
        self.assertFails("A5_handoff")

    def test_journal_out_of_order(self):
        # Canonical order (recovery/delivery.go position.after): xid first.
        self.pair["journal"][1]["Row"]["Xid"], self.pair["journal"][2]["Row"]["Xid"] = (
            self.pair["journal"][2]["Row"]["Xid"], self.pair["journal"][1]["Row"]["Xid"])
        self.assertFails("A5_handoff")

    def test_canonical_order_uses_commit_fence_before_time(self):
        # Same xid order, timestamps out of text order: canonical order holds.
        self.pair["journal"][1]["Row"]["Created"] = "2026-12-09 21:29:39.000000+00"
        self.assertEqual(self.acceptance()["failedPredicate"], "A7_pending_scenario_status")

    def test_canonical_position_parsing(self):
        p = cmp.journal_position
        self.assertLess(p(dict(Xid="1", Created="2026-12-09 21:29:40.5+00", ID="b")),
                        p(dict(Xid="1", Created="2026-12-09 21:29:40.500001+00", ID="a")))
        self.assertLess(p(dict(Xid="1", Created="2026-12-09 22:00:00+01", ID="a")),
                        p(dict(Xid="1", Created="2026-12-09 21:00:00.000001+00", ID="a")))
        self.assertIsNone(p(dict(Xid="x", Created="2026-12-09 21:00:00+00", ID="a")))
        self.assertIsNone(p(dict(Xid="1", Created="yesterday", ID="a")))

    # WP02: interval accounting from the server archive, independent of the journal fetch.
    def test_archive_queued_unclaimed_frame_after_cursor(self):
        self.pred_frames.append(frame(4, "1796851783000_j.rt.r3", "col/*", "live", "rec-rt.r3", "create", written=False))
        self.assertFails("A5_handoff")

    def test_claimed_gap_never_queued_by_archive(self):
        self.pred_frames = self.pred_frames[:2]
        self.assertFails("A5_handoff")

    def test_archive_queued_frame_before_cursor_not_received(self):
        self.pred_frames.insert(1, frame(5, "1796851780500_j.rt.r0c", "col/*", "live", "rec-rt.r0c", "create"))
        self.assertFails("A5_handoff")

    def test_gap_row_authorization_unknown(self):
        self.pair["journal"][2]["Authz"]["Known"] = False
        self.pred_frames[2]["written"] = False
        self.pair["report"]["ConnectionCloseGaps"][0]["Written"] = False
        self.link["gapSha256"] = cmp.close_gap_digest(self.pair["report"])
        self.assertFails("A5_handoff")

    # A11 4ef785d MEDIUM-1 (Q4): a successful application write never queued.
    def test_archive_write_without_queue_record(self):
        w = frame(9, "1796851783000_j.rt.r9", "col/*", "live", "rec-rt.r9", "create")
        self.extra_pred_rows = [("write_intent", "server-a", 9), ("write_result", "server-a", w)]
        self.assertFails("A5_handoff")

    # A11 4ef785d MEDIUM-2: the dump must end at the archive's close position.
    def test_archive_close_position_later_than_dump(self):
        self.archive_close = dict(created="2026-12-09 21:29:43.000000+00", id="rt.r3", xid="92703")
        self.assertFails("A5_handoff")

    # A11 7d50921 LOW-1 (Q3): an authorized row queued after the cursor, unclaimed.
    def test_bind_row_queued_again_after_cursor_unclaimed(self):
        self.pred_frames.append(frame(4, "1796851779000_j.rt.r0", "col/*", "live", "rec-rt.r0", "create", written=False))
        self.assertFails("A5_handoff")

    def test_producer_close_position_differs_from_archive(self):
        self.pair["connections"][0]["Observation"]["journalAtClose"] = dict(
            created="2026-12-09 21:29:43.000000+00", id="rt.r3", xid="92703")
        self.assertFails("A5_handoff")

    def test_journal_listed_out_of_canonical_order(self):
        # The gap row actually committed before the cursor row (lower commit fence),
        # but the dump lists it after the cursor. The archive queued it after the
        # cursor, so only the canonical-order requirement exposes that it lies in
        # (bind, cursor] and was never received.
        self.pair["journal"][2]["Row"].update(Xid="92700", Created="2026-12-09 21:29:40.500000+00")
        r1 = dict(created="2026-12-09 21:29:41.000000+00", id="rt.r1", xid="92701")
        self.archive_close = r1
        self.pair["connections"][0]["Observation"]["journalAtClose"] = dict(r1)
        self.assertFails("A5_handoff")

    def test_dump_truncated_before_close_position(self):
        later = dict(created="2026-12-09 21:29:43.000000+00", id="rt.r3", xid="92703")
        self.archive_close = later
        self.pair["connections"][0]["Observation"]["journalAtClose"] = dict(later)
        self.assertFails("A5_handoff")

    def test_archive_close_position_missing(self):
        self.archive_close = {}
        self.assertFails("A5_handoff")

    def test_canonical_position_edge_offsets(self):
        p = cmp.journal_position
        self.assertEqual(p(dict(Xid="1", Created="2026-12-09 21:00:00-00:30", ID="a")),
                         p(dict(Xid="1", Created="2026-12-09 21:30:00+00", ID="a")))
        self.assertEqual(p(dict(Xid="1", Created="2026-12-09 21:00:00Z", ID="a")),
                         p(dict(Xid="1", Created="2026-12-09 21:00:00+00:00", ID="a")))
        self.assertIsNone(p(dict(Xid="1", Created="2026-12-09 21:00:00+0030", ID="a")))
        self.assertIsNone(p(dict(Xid="\u0661", Created="2026-12-09 21:00:00+00", ID="a")))

    def test_unauthorized_journal_row_after_cursor_is_not_a_gap(self):
        extra = copy.deepcopy(self.pair["journal"][2])
        extra["Row"].update(ID="rt.r3", RecordID="rec-rt.r3", Created="2026-12-09 21:29:43.000000+00", Xid="92703")
        extra["Authz"]["Allowed"] = False
        self.pair["journal"].append(extra)
        self.close_at_r3()
        self.assertEqual(self.acceptance()["failedPredicate"], "A7_pending_scenario_status")

    def test_journal_row_after_cursor_with_unknown_authorization(self):
        extra = copy.deepcopy(self.pair["journal"][2])
        extra["Row"].update(ID="rt.r3", RecordID="rec-rt.r3", Created="2026-12-09 21:29:43.000000+00", Xid="92703")
        extra["Authz"].update(Known=False, Allowed=False)
        self.pair["journal"].append(extra)
        self.close_at_r3()
        self.assertFails("A5_handoff")

    def test_journal_not_connection_bounded(self):
        self.pair["journalScope"] = "independent_retained_prefix"
        self.assertFails("A5_handoff")

    # A11 M2: Written flags match the archive one-to-one (digest kept consistent).
    def _rebind_digest(self):
        self.link["gapSha256"] = cmp.close_gap_digest(self.pair["report"])

    def test_gap_marked_unwritten_but_archive_wrote_it(self):
        self.pair["report"]["ConnectionCloseGaps"][0]["Written"] = False
        self._rebind_digest()
        self.assertFails("A5_handoff")

    def test_gap_marked_written_but_archive_never_wrote_it(self):
        self.pred_frames[2]["written"] = False
        self.assertFails("A5_handoff")

    # A11 M4: the successor's scope is archive-verified.
    def test_successor_bound_to_other_principal(self):
        self.successor_principal = "intruder"
        self.assertFails("A5_handoff")

    def test_successor_requested_other_cursor(self):
        self.pair["connections"][1]["clientRequestedCursor"] = "1796851780000_j.rt.r0"
        self.assertFails("A5_handoff")

    def test_successor_committed_a_cursor(self):
        self.pair["connections"][1]["clientCommittedCursor"] = "1796851782000_j.rt.r2"
        self.assertFails("A5_handoff")

    def test_predecessor_not_planned_close(self):
        self.pair["connections"][0]["PlannedClose"] = False
        self.assertFails("A5_handoff")

    def test_subscriber_out_of_range(self):
        self.pair["subscriber"] = -1
        self.assertFails("A5_handoff")

    # A11 M5: remaining accounting and evidence guards.
    def test_close_gaps_state_verified_mismatch(self):
        ev = self.rec["sseRecoveryEvidence"]
        ev["invalidatedCloseGapsStateVerified"] = ev["connectionCloseGaps"] = 2
        self.assertFails("A3_accounting")

    def test_link_without_close_gap(self):
        self.link["closeGaps"] = 0
        ev = self.rec["sseRecoveryEvidence"]
        ev["unexplainedMissing"] = ev["connectionCloseGaps"] = ev["invalidatedCloseGapsStateVerified"] = 0
        self.assertFails("A3_accounting")

    def test_candidate_not_frozen(self):
        self.rec["candidateFrozen"] = False
        self.assertFails("A1_evidence")

    def test_binary_not_verified(self):
        self.rec["deployedBinaryVerified"] = False
        self.assertFails("A1_evidence")

    def test_ledger_not_finalized(self):
        self.rec["sseRecoveryEvidence"]["finalized"] = False
        self.assertFails("A1_evidence")

    def test_formal_recovery_incomplete(self):
        self.rec["sseRecoveryEvidence"]["formalRecoveryCompleted"] = False
        self.assertFails("A6_current_state")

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


HEAD = "b" * 40


class FinalizeTest(ResidualAccepted, unittest.TestCase):
    """A1 head, A2 export files, A6 per outcome, A7 (control 8) and the ledger
    summary, applied after the lab to a complete synthetic export."""

    def setUp(self):
        super().setUp()
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = pathlib.Path(tmp.name)
        (self.root / "s7-soak-evidence").mkdir()
        self.status = {n: 0 for n in cmp.EXPECTED_SCENARIOS}
        self.status["s7"] = 1
        self.prior = dict(failedPredicate="A7_pending_scenario_status", label=None,
                          coveredLinks={"unavailable_observation": 0, "planned_close_gap": 1},
                          unexplainedMissing=1, replayCoverageEstablished=False)
        self.integrity, self.mutation = [], []
        self.link = dict(subscriberId="subscriber-0", principalId="principal", tenantId="tenant",
                         predecessor="attempt-a", successor="attempt-b", cursorSha256="c" * 64, generation=1,
                         recoveryVerified=True, kind="planned_close_gap", gapSha256="d" * 64, closeGaps=1)
        self.rec = dict(campaignId=CAMPAIGN, sseCoverageChecked=True, sseCoveragePassed=True,
                        failureReasons=list(cmp.TOLERATED_S7_REASONS[:2]) + [
                            "mandatory staging host isolation not satisfied (ISOLATION WARNING: x)",
                            cmp.TOLERATED_S7_REASONS[3]],
                        missingEvidence=["exact qualifying workload duration 150s (0h) < required 604800s",
                                         "worker-heartbeat.json (campaign-bound worker heartbeat required)",
                                         "backups.jsonl (at least 1 verified online backup)",
                                         "fault drill hour24_worker_kill", "fault drill hour72_pg_disconnect",
                                         "fault drill hour120_backup_restore"],
                        sseRecoveryEvidence=dict(historyInvalidations=[self.link]))
        self.head = HEAD
        self.lifecycle_head = HEAD
        self.runner_exit, self.verification_exit = "0\n", "reconcile=1\naudit=1\n"
        self.manifest_override = None
        ident = dict(campaignId=CAMPAIGN, appRevision=HEAD, toolRevision=HEAD)
        base = dict(identity=ident, subscriberId="subscriber-0")
        self.events = [
            dict(base, eventType="history_invalidated", connectionId="attempt-b", generation=1,
                 historyPredecessor="attempt-a", historyCursorSha256="c" * 64, outcome="unresolved"),
            dict(base, eventType="verification_result", connectionId="attempt-c", generation=1, outcome="ok"),
            dict(base, eventType="recovery_verified", connectionId="attempt-c", generation=1, outcome="verified"),
        ]

    def run_finalize(self, checksums=False):
        ev = self.root / "s7-soak-evidence"
        (self.root / "scenario-status.tsv").write_text("".join(f"{k}\t{v}\n" for k, v in self.status.items()))
        (self.root / "identity.txt").write_text(f"head={self.head}\ntree={'e' * 40}\nruxbase version v0\n")
        (ev / "archive-chain-comparison.json").write_text(json.dumps(dict(stateRecoveryAcceptance=self.prior)))
        (ev / "missing-integrity-checks.json").write_text(json.dumps(self.integrity))
        (ev / "missing-mutation-evidence.json").write_text(json.dumps(self.mutation))
        (ev / "final-reconciliation.json").write_text(json.dumps(self.rec))
        (ev / "archive-lifecycle.json").write_text(json.dumps(dict(head=self.lifecycle_head, campaign=CAMPAIGN)))
        (ev / "runner.exit").write_text(self.runner_exit)
        (ev / "verification.exit").write_text(self.verification_exit)
        (ev / "sse-recovery.jsonl").write_text("".join(json.dumps(e) + "\n" for e in self.events))
        manifest = []
        for name in ("final-reconciliation.json", "sse-recovery.jsonl"):
            digest = hashlib.sha256((ev / name).read_bytes()).hexdigest()
            manifest.append(f"{digest}  {name}")
        (ev / "SHA256SUMS.txt").write_text(self.manifest_override or "\n".join(manifest) + "\n")
        if checksums:
            lines = []
            for path in sorted(p for p in self.root.rglob("*") if p.is_file()):
                rel = path.relative_to(self.root).as_posix()
                lines.append(f"{hashlib.sha256(path.read_bytes()).hexdigest()}  ./{rel}")
            (self.root / "EXPORT-SHA256SUMS.txt").write_text("\n".join(lines) + "\n")
        out = cmp.finalize_acceptance(self.root, checksums)
        self.assertFalse(out["qualificationPass"])
        return out

    def assertNoLabel(self, predicate):
        out = self.run_finalize()
        self.assertIsNone(out["label"])
        self.assertEqual(out["failedPredicate"], predicate)

    def test_label_granted_only_when_every_predicate_holds(self):
        out = self.run_finalize(checksums=True)
        self.assertEqual(out["label"], cmp.ACCEPTANCE_LABEL)
        self.assertIsNone(out["failedPredicate"])
        self.assertEqual(out["strictS7"], "FAIL", "the label never substitutes for strict S7")
        self.assertEqual(out["unexplainedMissing"], 1)

    # H1: the exact scenario matrix, each once.
    def test_missing_scenario(self):
        for name in ("s9", "s11", "upgrade", "bootstrap"):
            with self.subTest(name=name):
                saved = self.status.pop(name)
                self.assertNoLabel("A7_other_requirements")
                self.status[name] = saved

    def test_extra_scenario(self):
        self.status["s99"] = 0
        self.assertNoLabel("A7_other_requirements")

    def test_partial_matrix_bootstrap_and_s7_only(self):
        self.status = dict(bootstrap=0, s7=1)
        self.assertNoLabel("A7_other_requirements")

    def test_other_scenario_failure(self):
        self.status["s9"] = 1
        self.assertNoLabel("A7_other_requirements")

    # L2: never next to a strict S7 PASS.
    def test_strict_s7_pass_gets_no_label(self):
        self.status["s7"] = 0
        self.assertNoLabel("strict_s7_passed")

    # A2 export files.
    def test_missing_integrity_evidence_nonempty(self):
        self.integrity = [dict(confirmedMissingRows=1)]
        self.assertNoLabel("A2_integrity")

    def test_missing_mutation_evidence_nonempty(self):
        self.mutation = [dict(opId="x")]
        self.assertNoLabel("A2_integrity")

    # H2: S7 failed only for tolerated reasons.
    def test_untolerated_failure_reason(self):
        self.rec["failureReasons"].append("sustained memory drift (live_heap_post_gc) 34.97% > 5.0% criterion")
        self.assertNoLabel("A7_other_requirements")

    def test_tolerated_prefix_is_not_a_wildcard(self):
        self.rec["failureReasons"].append("SSE replay coverage is not established by independently reconciled evidence; extra")
        self.assertNoLabel("A7_other_requirements")

    def test_untolerated_missing_evidence(self):
        self.rec["missingEvidence"].append("ledger-summary.json")
        self.assertNoLabel("A7_other_requirements")

    def test_sse_coverage_failed(self):
        self.rec["sseCoveragePassed"] = False
        self.assertNoLabel("A7_other_requirements")

    def test_sse_coverage_unchecked(self):
        self.rec["sseCoverageChecked"] = False
        self.assertNoLabel("A7_other_requirements")

    def test_runner_error(self):
        self.runner_exit = "1\n"
        self.assertNoLabel("A7_other_requirements")

    def test_unexpected_verification_exit(self):
        self.verification_exit = "reconcile=2\naudit=1\n"
        self.assertNoLabel("A7_other_requirements")

    # L1: head binding.
    def test_lifecycle_head_mismatch(self):
        self.lifecycle_head = "f" * 40
        self.assertNoLabel("A1_evidence")

    def test_signed_event_from_other_revision(self):
        self.events[1]["identity"] = dict(self.events[1]["identity"], appRevision="f" * 40)
        self.assertNoLabel("A1_evidence")

    def test_signed_event_from_other_tool_revision(self):
        self.events[1]["identity"] = dict(self.events[1]["identity"], toolRevision="f" * 40)
        self.assertNoLabel("A1_evidence")

    # A11 N1: reconciliation and ledger are bound to the campaign manifest.
    def test_ledger_not_in_campaign_manifest(self):
        # The reconciliation entry is correct; only the ledger digest differs.
        self.run_finalize()
        ev = self.root / "s7-soak-evidence"
        rec_digest = hashlib.sha256((ev / "final-reconciliation.json").read_bytes()).hexdigest()
        self.manifest_override = f"{rec_digest}  final-reconciliation.json\n{'0' * 64}  sse-recovery.jsonl\n"
        self.assertNoLabel("A1_evidence")

    def test_reconciliation_differs_from_campaign_manifest(self):
        self.run_finalize()
        ev = self.root / "s7-soak-evidence"
        lines = (ev / "SHA256SUMS.txt").read_text().splitlines()
        lines[0] = "0" * 64 + "  final-reconciliation.json"
        (ev / "SHA256SUMS.txt").write_text("\n".join(lines) + "\n")
        out = cmp.finalize_acceptance(self.root)
        self.assertIsNone(out["label"])
        self.assertEqual(out["failedPredicate"], "A1_evidence")

    def test_signed_event_from_other_campaign(self):
        self.events[2]["identity"] = dict(self.events[2]["identity"], campaignId="other")
        self.assertNoLabel("A1_evidence")

    # M3: per-outcome current state for covered generations.
    def test_covered_generation_with_failed_recovery_outcome(self):
        self.events.append(dict(self.events[2], connectionId="attempt-d", outcome="ambiguous"))
        self.assertNoLabel("A6_current_state")

    def test_covered_generation_with_failed_diagnostic(self):
        self.events.append(dict(self.events[1], connectionId="attempt-d", outcome="mismatch"))
        self.assertNoLabel("A6_current_state")

    def test_covered_generation_without_recovery_outcome(self):
        del self.events[2]
        self.assertNoLabel("A6_current_state")

    def test_uncovered_generation_outcome_is_ignored(self):
        self.events.append(dict(self.events[2], generation=7, outcome="unresolved"))
        self.assertEqual(self.run_finalize()["label"], cmp.ACCEPTANCE_LABEL)

    # Ledger summary agrees with the reconciliation.
    def test_ledger_link_missing(self):
        del self.events[0]
        self.assertNoLabel("A7_ledger_summary")

    def test_ledger_surplus_link(self):
        self.events.append(dict(self.events[0], connectionId="attempt-z"))
        self.assertNoLabel("A7_ledger_summary")

    def test_ledger_link_field_mismatch(self):
        self.events[0]["historyCursorSha256"] = "0" * 64
        self.assertNoLabel("A7_ledger_summary")

    # Prior predicate and integrity of the export.
    def test_prior_failure_is_preserved(self):
        self.prior["failedPredicate"] = "A5_handoff"
        self.assertNoLabel("A5_handoff")

    def test_checksum_mismatch_fails_closed(self):
        self.run_finalize(checksums=True)
        # Still a valid value after the checksum was taken: only the digest rejects it.
        (self.root / "s7-soak-evidence/runner.exit").write_text("0 \n")
        self.assertIsNone(cmp.finalize_acceptance(self.root, True)["label"])

    def test_missing_comparison_fails_closed(self):
        self.run_finalize()
        (self.root / "s7-soak-evidence/archive-chain-comparison.json").unlink()
        out = cmp.finalize_acceptance(self.root)
        self.assertIsNone(out["label"])
        self.assertEqual(out["failedPredicate"], "malformed")

    def test_missing_ledger_fails_closed(self):
        self.run_finalize()
        (self.root / "s7-soak-evidence/sse-recovery.jsonl").unlink()
        self.assertIsNone(cmp.finalize_acceptance(self.root)["label"])


if __name__ == "__main__":
    unittest.main()
