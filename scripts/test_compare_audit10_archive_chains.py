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
                          op="create", journalId="rt.row", collectionId="c", written=True)
        self.bind = dict(clientId="client", principalId="p", tenantId="t",
                         bound=True, truncated=False)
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

    def write_archives(self, written=True, repeated=False):
        self.lifecycle["processes"] = []
        for node in ("fl-a", "fl-b"):
            for generation in (1, 2):
                rows = [("archive_start", "", None)]
                if node == "fl-a" and generation == 1:
                    rows += [("bind", "client", self.bind),
                             ("queue_intent", "client", self.frame)]
                    if written:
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

    def test_modified_archive(self):
        with (self.root / "fl-a-g1.jsonl").open("ab") as stream:
            stream.write(b"bad")
        with self.assertRaises(ValueError):
            self.result()


if __name__ == "__main__":
    unittest.main()
