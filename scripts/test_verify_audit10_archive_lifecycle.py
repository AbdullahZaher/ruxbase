import importlib.util
import json
import pathlib
import tempfile
import unittest

spec = importlib.util.spec_from_file_location("lifecycle", pathlib.Path(__file__).with_name(
    "verify-audit10-archive-lifecycle.py"))
life = importlib.util.module_from_spec(spec)
spec.loader.exec_module(life)


class LifecycleTest(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = pathlib.Path(temp.name)
        self.nodes = ["fl-a", "fl-b"]
        self.campaign = "DEV-ONLY-FAULTLAB-s7-soak-evidence-1"
        self.head = "f" * 40
        for i, node in enumerate(self.nodes):
            for g in (1, 2):
                start = dict(classification="DIAGNOSTIC_ONLY", campaign=self.campaign,
                             head=self.head, node=node, generation=g, containerId=str(i+1)*64,
                             pid=100+i*2+g, startedAt=f"2026-12-07T00:0{2*g}:00Z")
                witness = dict(start, finishedAt=f"2026-12-07T00:0{2*g+1}:00Z",
                               exitCode=137 if g == 1 else 0, oomKilled=False,
                               observedTermination=True, terminationMode="SIGKILL" if g == 1 else "POST_CAMPAIGN_STOP",
                               recoveryCredit=False, qualificationPass=False)
                kinds = dict(archive_start=1, bind=1, queue_intent=1, write_result=1)
                if g == 2:
                    kinds["archive_end"] = 1
                prefix = dict(classification="DIAGNOSTIC_ONLY", prefixIntegrityVerified=True,
                              archiveEndObserved=g == 2, records=sum(kinds.values()), bytes=1024,
                              sha256=str(i*2+g)*64, lastRecordSHA256="a"*64, kinds=kinds,
                              tailCompletenessEstablished=False, recoveryCredit=False,
                              qualificationPass=False, witness=witness)
                for kind, data in (("start", start), ("witness", witness), ("prefix", prefix)):
                    self.path(node, g, kind).write_text(json.dumps(data))

    def path(self, node, g, kind):
        return self.root / f"archive-{node}-g{g}-{kind}.json"

    def verify(self):
        return life.verify(self.root, self.campaign, self.head, self.nodes)

    def mutate(self, node, g, kind, key, value):
        path = self.path(node, g, kind)
        data = json.loads(path.read_text())
        data[key] = value
        path.write_text(json.dumps(data))

    def test_valid_inventory_is_not_recovery(self):
        r = self.verify()
        self.assertEqual(r["processCount"], 4)
        self.assertEqual(r["totalBytes"], 4096)
        self.assertFalse(r["recoveryCredit"])
        self.assertFalse(r["successorReconciliationEstablished"])

    def test_s2_requires_six_exact_generations(self):
        self.campaign = "DEV-ONLY-FAULTLAB-s2-kill-replay-1"
        for i, node in enumerate(self.nodes):
            for g in (1, 2, 3):
                start = dict(classification="DIAGNOSTIC_ONLY", campaign=self.campaign,
                             head=self.head, node=node, generation=g, containerId=str(i+1)*64,
                             pid=100+i*3+g, startedAt=f"2026-12-07T00:0{2*g}:00Z")
                witness = dict(start, finishedAt=f"2026-12-07T00:0{2*g+1}:00Z",
                               exitCode=137 if g < 3 else 0, oomKilled=False,
                               observedTermination=True, terminationMode="SIGKILL" if g < 3 else "POST_CAMPAIGN_STOP",
                               recoveryCredit=False, qualificationPass=False)
                kinds = dict(archive_start=1, bind=1, queue_intent=1, write_result=1)
                if g == 3:
                    kinds["archive_end"] = 1
                prefix = dict(classification="DIAGNOSTIC_ONLY", prefixIntegrityVerified=True,
                              archiveEndObserved=g == 3, records=sum(kinds.values()), bytes=1024,
                              sha256=str(i*3+g)*64, lastRecordSHA256="a"*64, kinds=kinds,
                              tailCompletenessEstablished=False, recoveryCredit=False,
                              qualificationPass=False, witness=witness)
                for kind, data in (("start", start), ("witness", witness), ("prefix", prefix)):
                    self.path(node, g, kind).write_text(json.dumps(data))
        result = self.verify()
        self.assertEqual(result["processCount"], 6)
        self.assertFalse(result["qualificationPass"])
        self.path("fl-b", 2, "prefix").unlink()
        with self.assertRaises(ValueError):
            self.verify()

    def test_missing_restart(self):
        self.path("fl-a", 2, "prefix").unlink()
        with self.assertRaises(ValueError):
            self.verify()

    def test_extra_generation(self):
        self.path("fl-a", 3, "prefix").write_text("{}")
        with self.assertRaises(ValueError):
            self.verify()

    def test_wrong_campaign(self):
        self.mutate("fl-a", 1, "start", "campaign", "other")
        with self.assertRaises(ValueError):
            self.verify()

    def test_witness_mismatch(self):
        self.mutate("fl-a", 1, "witness", "pid", 999)
        with self.assertRaises(ValueError):
            self.verify()

    def test_duplicate_digest(self):
        self.mutate("fl-a", 2, "prefix", "sha256", "1"*64)
        with self.assertRaises(ValueError):
            self.verify()

    def test_capacity(self):
        self.mutate("fl-b", 2, "prefix", "bytes", life.CAP+1)
        with self.assertRaises(ValueError):
            self.verify()

    def test_no_fake_recovery(self):
        self.mutate("fl-b", 1, "prefix", "recoveryCredit", True)
        with self.assertRaises(ValueError):
            self.verify()

    def test_crash_cannot_claim_clean_archive_end(self):
        self.mutate("fl-b", 1, "prefix", "archiveEndObserved", True)
        with self.assertRaises(ValueError):
            self.verify()

    def test_truncation(self):
        self.mutate("fl-b", 1, "prefix", "kinds",
                    dict(archive_start=1, bind=1, queue_intent=1, truncated=1))
        with self.assertRaises(ValueError):
            self.verify()


if __name__ == "__main__":
    unittest.main()
