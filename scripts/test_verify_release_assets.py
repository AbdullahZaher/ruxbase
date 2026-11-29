import hashlib
import tempfile
import unittest
from pathlib import Path

from verify_release_assets import verify_assets


class TestVerifyReleaseAssets(unittest.TestCase):
    def test_exact_asset_digests_required(self):
        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp) / "checksums.txt"
            payload = b"release test\n"
            path.write_bytes(payload)
            entry = {
                "name": path.name,
                "state": "uploaded",
                "digest": "sha256:" + hashlib.sha256(payload).hexdigest(),
            }
            verify_assets([[entry]], [path])
            for assets in ([], [entry, entry], [{**entry, "state": "new"}],
                           [{**entry, "digest": None}], [{**entry, "digest": "sha256:wrong"}],
                           [entry, {**entry, "name": "unreviewed.zip"}]):
                with self.subTest(assets=assets), self.assertRaises(ValueError):
                    verify_assets([assets], [path])
