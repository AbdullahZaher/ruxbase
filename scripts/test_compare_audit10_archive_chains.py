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


class ComparisonTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = pathlib.Path(tmp.name)
        self.chains = self.root / "chains"
        self.chains.mkdir()
        self.frame = dict(seq=1, sseId="123_j.rt.row", name="items", recordId="r",
                          op="create", journalId="rt.row", collectionId="c", origin="replay", written=True)
        self.bind = dict(clientId="client", principalId="p", tenantId="t",
                         bound=True, bindCount=1, truncated=False)
        self.data = dict(principal="p", tenant="t", connections=[
            dict(clientReportedId="client", Observation={}, Client=[
                dict(SSEID="123_j.rt.row", Name="items", RecordID="r", Action="create")])],
            journal=[dict(Row=dict(ID="rt.row", CollectionID="c", RecordID="r", Op="create"),
                          Authz=dict(Known=True, Allowed=True))])
        self.lifecycle = dict(processInventoryVerified=True, recoveryCredit=False,
                              qualificationPass=False, campaign="fixture", head="a"*40, processes=[])
        self.write_archives()
        self.write_chain()

    def write_chain(self):
        (self.chains / "chain-fixture.json").write_text(json.dumps(self.data))

    def write_archives(self, written=True, repeated=False, intent=True):
        self.lifecycle["processes"] = []
        for node in ("fl-a", "fl-b"):
            for generation in (1, 2):
                rows = [("archive_start", "", None)]
                if node == "fl-a" and generation == 1:
                    rows += [("bind", "client", self.bind),
                             ("queue_intent", "client", self.frame)]
                    if written:
                        if intent:
                            rows += [("write_intent", "client", self.frame["seq"])]
                        rows += [("write_result", "client", self.frame)]
                    if repeated:
                        rows += [("write_result", "client", self.frame)]
                if generation == 2:
                    rows += [("archive_end", "", None)]
                previous = ""
                raw = b""
                for i, (kind, client, data) in enumerate(rows, 1):
                    rec = dict(version=1, sequence=i, previous=previous, kind=kind)
                    if client:
                        rec["clientId"] = client
                    rec["data"] = data
                    encoded = json.dumps(rec, separators=(",", ":")).encode()
                    previous = hashlib.sha256(encoded).hexdigest()
                    raw += b'{"record":' + encoded + b',"sha256":"' + previous.encode() + b'"}\n'
                (self.root / f"{node}-g{generation}.jsonl").write_bytes(raw)
                self.lifecycle["processes"].append(dict(node=node, generation=generation,
                    sha256=hashlib.sha256(raw).hexdigest(), bytes=len(raw), records=len(rows)))

    def result(self):
        report = cmp.compare(self.lifecycle, self.root, self.chains)
        self.assertFalse(report["recoveryCredit"])
        self.assertFalse(report["successorReconciliationEstablished"])
        return report["comparisons"][0]

    def test_exact_match_does_not_prove_close(self):
        r = self.result()
        self.assertEqual(r["matchedWritten"], 1)
        self.assertEqual(r["journalAuthorizedMatches"], 1)
        self.assertFalse(r["actualCloseObserved"])

    def test_live_cursor_without_explicit_journal_id(self):
        self.frame["origin"] = "live"
        del self.frame["journalId"]
        self.write_archives()
        self.assertEqual(self.result()["journalAuthorizedMatches"], 1)

    def test_conflicting_explicit_journal_id(self):
        self.frame["journalId"] = "rt.other"
        self.write_archives()
        r = self.result()
        self.assertEqual(r["journalAuthorizedMatches"], 0)
        self.assertEqual(r["journalMismatchKinds"], {"invalid_or_conflicting_cursor": 1})

    def test_replay_requires_explicit_journal_id(self):
        del self.frame["journalId"]
        self.write_archives()
        self.assertEqual(self.result()["journalAuthorizedMatches"], 0)

    def test_non_journal_and_gap_cursor_rejected(self):
        for cursor in ("123_j.missing.row", "123_legacy", "123_j.rt.row_extra"):
            with self.subTest(cursor=cursor):
                self.assertIsNone(cmp.journal_identity(dict(sseId=cursor, origin="live")))

    def test_denied_journal_fact(self):
        self.data["journal"][0]["Authz"]["Allowed"] = False
        self.write_chain()
        r = self.result()
        self.assertEqual(r["journalAuthorizedMatches"], 0)
        self.assertEqual(r["journalMismatchKinds"], {"authorization_unknown_or_denied": 1})

    def test_written_without_prior_intent_is_ambiguous(self):
        self.write_archives(intent=False)
        self.assertEqual(self.result()["unmatchedOrAmbiguous"], 1)

    def test_conflicting_observation_identity(self):
        self.data["connections"][0]["Observation"]["clientId"] = "other"
        self.write_chain()
        with self.assertRaises(ValueError):
            self.result()

    def test_multiple_bind_count_is_ambiguous(self):
        self.bind["bindCount"] = 2
        self.write_archives()
        self.assertEqual(self.result()["unmatchedOrAmbiguous"], 1)

    def test_intent_only(self):
        self.write_archives(written=False)
        r = self.result()
        self.assertEqual(r["matchedWritten"], 0)
        self.assertEqual(r["matchedIntentOnly"], 1)

    def test_missing_journal(self):
        self.data["journal"] = None
        self.write_chain()
        self.assertEqual(self.result()["journalUnavailableOrMismatch"], 1)

    def test_wrong_tenant(self):
        self.data["tenant"] = "other"
        self.write_chain()
        self.assertEqual(self.result()["unmatchedOrAmbiguous"], 1)

    def test_duplicate_write(self):
        self.write_archives(repeated=True)
        self.assertEqual(self.result()["unmatchedOrAmbiguous"], 1)

    def test_truncated_capture(self):
        self.data["connections"][0]["Observation"]["truncated"] = True
        self.write_chain()
        self.assertEqual(self.result()["unmatchedOrAmbiguous"], 1)

    def test_state_only_requires_every_verified_signed_link_and_independent_handoff(self):
        self.lifecycle["campaign"] = "DEV-ONLY-FAULTLAB-s7-soak-evidence-123"
        link = dict(subscriberId="subscriber-0", principalId="p", tenantId="t",
                    predecessor="old", successor="new", generation=1, cursorSha256="a"*64,
                    recoveryVerified=True)
        rec = dict(campaignId=self.lifecycle["campaign"], mode="dev", nonQualifyingDevMode=True,
                   candidateFrozen=True, deployedBinaryVerified=True, integrityViolations=0,
                   integrityChecksFailed=0, crossTenantLeaks=0, ledgerPersistErrors=0,
                   disqualifyingInterruptions=0,
                   sseRecoveryEvidence=dict(campaignId=self.lifecycle["campaign"], schemaVersion=2,
                       evidenceValid=True, finalized=True, formalRecoveryCompleted=True,
                       stateRecoveryCandidate=True, replayCoverageEstablished=False,
                       unexplainedMissing=1, generationCount=1, verifiedGenerations=1,
                       replayWindows=1, replayFrames=1, historyInvalidations=[link]))
        handoff = {k: v for k, v in link.items() if k != "recoveryVerified"}
        passed = cmp.adjudicate_state_only(self.lifecycle, rec, [handoff])
        self.assertTrue(passed["stateRecoveryAdjudicated"])
        self.assertFalse(passed["historicalReplayEstablished"])
        self.assertFalse(passed["qualificationPass"])
        for bad in ([], [handoff, handoff], [dict(handoff, cursorSha256="b"*64)]):
            self.assertFalse(cmp.adjudicate_state_only(self.lifecycle, rec, bad)["stateRecoveryAdjudicated"])
        for field in ("crossTenantLeaks", "integrityViolations", "ledgerPersistErrors", "disqualifyingInterruptions"):
            self.assertFalse(cmp.adjudicate_state_only(self.lifecycle, dict(rec, **{field: 1}),
                                                      [handoff])["stateRecoveryAdjudicated"])
        link["recoveryVerified"] = False
        self.assertFalse(cmp.adjudicate_state_only(self.lifecycle, rec, [handoff])["stateRecoveryAdjudicated"])

    def _state_only_fixture(self, count=2):
        self.lifecycle["campaign"] = "DEV-ONLY-FAULTLAB-s7-soak-evidence-123"
        links = [dict(subscriberId=f"subscriber-{i}", principalId="p", tenantId="t",
                      predecessor=f"old-{i}", successor=f"new-{i}", generation=1,
                      cursorSha256=str(i) * 64, recoveryVerified=True) for i in range(count)]
        rec = dict(campaignId=self.lifecycle["campaign"], mode="dev", nonQualifyingDevMode=True,
                   candidateFrozen=True, deployedBinaryVerified=True, integrityViolations=0,
                   integrityChecksFailed=0, crossTenantLeaks=0, ledgerPersistErrors=0,
                   disqualifyingInterruptions=0,
                   sseRecoveryEvidence=dict(campaignId=self.lifecycle["campaign"], schemaVersion=2,
                       evidenceValid=True, finalized=True, formalRecoveryCompleted=True,
                       stateRecoveryCandidate=True, replayCoverageEstablished=False,
                       unexplainedMissing=count, generationCount=1, verifiedGenerations=1,
                       replayWindows=1, replayFrames=1, historyInvalidations=links))
        handoffs = [{k: v for k, v in link.items() if k != "recoveryVerified"} for link in links]
        return rec, handoffs

    def test_state_only_requires_exact_one_to_one_handoffs(self):
        rec, handoffs = self._state_only_fixture()
        exact = cmp.adjudicate_state_only(self.lifecycle, rec, list(reversed(handoffs)))
        self.assertTrue(exact["stateRecoveryAdjudicated"])
        self.assertEqual(exact["matchedInvalidations"], 2)
        self.assertFalse(exact["historicalReplayEstablished"])
        self.assertFalse(exact["qualificationPass"])
        surplus = dict(handoffs[0], subscriberId="subscriber-9", predecessor="old-9", successor="new-9")
        cases = dict(
            surplus=handoffs + [surplus],
            missing=handoffs[:1],
            duplicate=handoffs + [handoffs[1]],
            mismatched=[handoffs[0], dict(handoffs[1], cursorSha256="f" * 64)],
            malformed=[handoffs[0], {k: v for k, v in handoffs[1].items() if k != "generation"}],
            not_a_record=[handoffs[0], "subscriber-1"],
        )
        for name, bad in cases.items():
            with self.subTest(name):
                out = cmp.adjudicate_state_only(self.lifecycle, rec, bad)
                self.assertFalse(out["stateRecoveryAdjudicated"])
                self.assertFalse(out["qualificationPass"])
                self.assertFalse(out["historicalReplayEstablished"])

    def test_state_only_rejects_unverified_crash_handoff(self):
        rec, handoffs = self._state_only_fixture()
        self.assertTrue(cmp.adjudicate_state_only(self.lifecycle, rec, handoffs,
                                                  unverified_handoffs=0)["stateRecoveryAdjudicated"])
        out = cmp.adjudicate_state_only(self.lifecycle, rec, handoffs, unverified_handoffs=1)
        self.assertFalse(out["stateRecoveryAdjudicated"])
        self.assertFalse(out["qualificationPass"])

    def test_state_history_handoff_requires_crash_receipts_controls_and_cursor(self):
        data = dict(subscriber=0, principal="p", tenant="t",
                    journalScope="independent_retained_prefix_not_connection_close", connections=[
            dict(clientConnectionId="old", clientReportedId="client-a", Generation=0,
                 clientCommittedCursor="123_j.rt.row", PlannedClose=False, Observation={},
                 Client=[dict(Name="items", SSEID="123_j.rt.row")]),
            dict(clientConnectionId="new", clientReportedId="client-b", Generation=1,
                 clientRequestedCursor="123_j.rt.row", Observation={},
                 Client=[dict(Name="PB_CONNECT"), dict(Name="PB_RESYNC_REQUIRED")])])
        old = dict(archiveSources=1, generation=1, actualCloseObserved=False, bindingMatched=True,
                   applicationReceipts=1, matchedWritten=1, journalAuthorizedMatches=1,
                   matchedIntentOnly=0, unmatchedOrAmbiguous=0, journalUnavailableOrMismatch=0)
        new = dict(archiveSources=1, applicationReceipts=0, controlOnlyMatched=True)
        name = "chain-fixture-crash-resync-successor.json"
        handoff = cmp.state_history_handoff(name, data, [old, new])
        self.assertIsNotNone(handoff)
        self.assertEqual(handoff["subscriberId"], "subscriber-0")
        for wrong in ("subscriber-0", True, -1):
            data["subscriber"] = wrong
            self.assertIsNone(cmp.state_history_handoff(name, data, [old, new]))
        data["subscriber"] = 0
        for bad in (dict(old, generation=2), dict(old, matchedWritten=0),
                    dict(old, journalAuthorizedMatches=0), dict(old, actualCloseObserved=True)):
            self.assertIsNone(cmp.state_history_handoff(name, data, [bad, new]))
        self.assertIsNone(cmp.state_history_handoff(name, data, [old, dict(new, controlOnlyMatched=False)]))
        data["connections"][1]["clientRequestedCursor"] = "123_j.rt.other"
        self.assertIsNone(cmp.state_history_handoff(name, data, [old, new]))

    def test_modified_archive(self):
        with (self.root / "fl-a-g1.jsonl").open("ab") as stream:
            stream.write(b"bad")
        with self.assertRaises(ValueError):
            self.result()


if __name__ == "__main__":
    unittest.main()
