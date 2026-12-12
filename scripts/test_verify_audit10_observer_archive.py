import hashlib
import importlib.util
import io
import json
import pathlib
import unittest

spec = importlib.util.spec_from_file_location("archive", pathlib.Path(__file__).with_name(
    "verify-audit10-observer-archive.py"))
archive = importlib.util.module_from_spec(spec)
spec.loader.exec_module(archive)


def chain(kinds):
    previous = ""
    output = b""
    for sequence, kind in enumerate(kinds, 1):
        record = dict(version=1, sequence=sequence, previous=previous, kind=kind)
        if kind not in ("archive_start", "archive_end"):
            record["clientId"] = "client"
        record["data"] = None
        raw = json.dumps(record, separators=(",", ":")).encode()
        previous = hashlib.sha256(raw).hexdigest()
        output += b'{"record":' + raw + b',"sha256":"' + previous.encode() + b'"}\n'
    return output


class ArchiveTest(unittest.TestCase):
    def test_crash_prefix_never_earns_credit(self):
        result = archive.inspect(io.BytesIO(chain(["archive_start", "queue_intent", "write_intent"])))
        self.assertTrue(result["prefixIntegrityVerified"])
        self.assertFalse(result["archiveEndObserved"])
        self.assertFalse(result["tailCompletenessEstablished"])
        self.assertFalse(result["recoveryCredit"])

    def test_normal_end_is_not_qualification(self):
        result = archive.inspect(io.BytesIO(chain(["archive_start", "closed", "archive_end"])))
        self.assertTrue(result["archiveEndObserved"])
        self.assertFalse(result["qualificationPass"])

    def test_corrupt_hash(self):
        with self.assertRaises(ValueError):
            archive.inspect(io.BytesIO(chain(["archive_start", "bind"]).replace(b'"bind"', b'"evil"')))

    def test_truncated_line(self):
        with self.assertRaises(ValueError):
            archive.inspect(io.BytesIO(chain(["archive_start", "bind"])[:-1]))

    def test_missing_start(self):
        with self.assertRaises(ValueError):
            archive.inspect(io.BytesIO(chain(["bind"])))

    def test_after_end(self):
        with self.assertRaises(ValueError):
            archive.inspect(io.BytesIO(chain(["archive_start", "archive_end", "bind"])))

    def test_duplicate_start(self):
        with self.assertRaises(ValueError):
            archive.inspect(io.BytesIO(chain(["archive_start", "archive_start"])))

    def test_empty(self):
        with self.assertRaises(ValueError):
            archive.inspect(io.BytesIO(b""))

    def test_record_bound(self):
        with self.assertRaises(ValueError):
            archive.inspect(io.BytesIO(b"x" * (archive.MAX_RECORD + 1)))


if __name__ == "__main__":
    unittest.main()
