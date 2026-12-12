import hashlib
import importlib.util
import json
import pathlib
import tempfile
import unittest

import test_audit10_runtime_validation as fixtures

SPEC = importlib.util.spec_from_file_location("bundle", pathlib.Path(__file__).with_name("verify-audit10-runtime-bundle.py"))
bundle = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(bundle)


class RuntimeBundleTests(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.root = pathlib.Path(self.tmp.name)
        self.head = "a"*40
        self.fixture = fixtures.RuntimeEvidenceTests("test_valid_never_qualification")
        self.fixture.setUp()
        self.addCleanup(self.fixture.doCleanups)
        report = self.fixture.validate()
        (self.root/"capacity.jsonl").write_bytes(self.fixture.path.read_bytes())
        self.write("capacity-validated.json",report)
        self.write("capacity-identity.json",dict(head=self.head,postgres_major="17",run_id="123",attempt="1",profile="smoke",classification="DIAGNOSTIC_ONLY",image_id=bundle.IMAGES["17"]))
        for when in ("before","after"):
            (self.root/f"capacity-container-{when}.txt").write_text("b"*64+" "+bundle.IMAGES["17"]+" 1234\n")
            self.write(f"capacity-wal-{when}.json",dict(wal_files=1,wal_file_bytes=16777216,slot_count=0,slot_max_lsn_lag_bytes=0))
        self.seal()

    def write(self,name,value):
        (self.root/name).write_text(json.dumps(value))

    def seal(self):
        (self.root/bundle.MANIFEST).write_text("".join(hashlib.sha256((self.root/n).read_bytes()).hexdigest()+"  "+n+"\n" for n in sorted(bundle.FILES)))

    def verify(self):
        return bundle.verify(self.root,self.head,"17","123","1","smoke")

    def test_valid(self):
        result = self.verify()
        self.assertEqual(result["bundle_integrity"],"VERIFIED")
        self.assertFalse(result["qualification_pass"])

    def test_resealed_false_report(self):
        p = self.root/"capacity-validated.json"
        r = json.loads(p.read_text())
        r["qualification_pass"] = True
        self.write(p.name,r)
        self.seal()
        with self.assertRaisesRegex(ValueError,"derived report mismatch"):
            self.verify()

    def test_wrong_head(self):
        self.head = "c"*40
        with self.assertRaisesRegex(ValueError,"bundle identity mismatch"):
            self.verify()

    def test_extra_file(self):
        (self.root/"extra").write_text("unexpected")
        with self.assertRaisesRegex(ValueError,"inventory mismatch"):
            self.verify()

    def test_corrupted_file(self):
        with (self.root/"capacity.jsonl").open("a") as f:
            f.write("changed\n")
        with self.assertRaisesRegex(ValueError,"checksum mismatch"):
            self.verify()

    def test_symlink(self):
        p = self.root/"capacity-container-after.txt"
        p.unlink()
        p.symlink_to(self.root/"capacity-container-before.txt")
        with self.assertRaises(OSError):
            self.verify()

    def test_resealed_invalid_wal(self):
        self.write("capacity-wal-after.json",dict(wal_files=1,wal_file_bytes=16777216,slot_count=0,slot_max_lsn_lag_bytes=1))
        self.seal()
        with self.assertRaisesRegex(ValueError,"slot lag without slot"):
            self.verify()

    def test_resealed_container_change(self):
        p = self.root/"capacity-container-after.txt"
        p.write_text("c"*64+" "+bundle.IMAGES["17"]+" 1234\n")
        self.seal()
        with self.assertRaisesRegex(ValueError,"container identity changed"):
            self.verify()


if __name__ == "__main__":
    unittest.main()
