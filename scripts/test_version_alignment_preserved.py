"""Preserved commit objects stand in only when neither the official host nor the mirror has them."""

import hashlib
import json
import subprocess
import unittest
from pathlib import Path

from test_version_alignment_fallback import UpstreamFallbackTests as Fallback, git
from version_alignment_gate import PRESERVED_OBJECTS, VersionAlignmentError, verify_official_range

ROOT = Path(__file__).resolve().parent.parent


class PreservedObjectTests(unittest.TestCase):
    """The mirror stops at `middle`; only the preserved bundle holds `target`."""

    def setUp(self):
        Fallback.setUp(self)
        mirror = self.root / "mirror"
        mirror.mkdir()
        git(mirror, "init", "--quiet", "--bare")
        git(mirror, "config", "uploadpack.allowAnySHA1InWant", "true")
        git(self.upstream, "push", "--quiet", mirror.as_uri(), f"{self.middle}:refs/heads/main", "v0.1.0")
        self.mirror = mirror.as_uri()
        self.bundle = self.root / "preserved.bundle"
        git(self.upstream, "bundle", "create", str(self.bundle), "refs/tags/v0.2.0", f"^{self.middle}")
        self.preserved = {"bundle": self.bundle, "sha256": hashlib.sha256(self.bundle.read_bytes()).hexdigest(),
                          "prerequisite": self.middle, "tags": {"v0.2.0": self.target}}

    record = Fallback.record

    def verify(self, **overrides):
        options = {"canonical": self.unavailable, "mirror": self.mirror, "preserved": self.preserved,
                   "origin": lambda tag: self.records[tag]}
        return verify_official_range(self.manifest, self.commits, **{**options, **overrides})

    def test_the_bundle_supplies_the_commits_the_mirror_lacks(self):
        self.assertEqual(self.verify(), "module-proxy+preserved-objects")

    def test_a_reachable_official_endpoint_never_uses_the_bundle(self):
        self.preserved["sha256"] = "0" * 64
        self.assertEqual(self.verify(canonical=self.canonical), "canonical")

    def test_a_changed_bundle_is_rejected(self):
        self.bundle.write_bytes(self.bundle.read_bytes() + b"x")
        with self.assertRaisesRegex(VersionAlignmentError, "bundle"):
            self.verify()

    def test_the_bundle_covers_only_its_listed_versions_and_commits(self):
        for tags in ({"v0.3.0": self.target}, {"v0.2.0": self.middle}):
            self.preserved["tags"] = tags
            with self.subTest(tags=tags), self.assertRaises(subprocess.CalledProcessError):
                self.verify()

    def test_the_proxy_attestation_is_still_required(self):
        self.records["v0.2.0"] = self.record("v0.2.0", self.middle)
        with self.assertRaisesRegex(VersionAlignmentError, "does not attest"):
            self.verify()

    def test_the_tree_and_the_ledger_range_are_still_checked(self):
        self.commits = {self.target}
        with self.assertRaisesRegex(VersionAlignmentError, "complete official upstream range"):
            self.verify()
        self.manifest["known_tags"]["v0.2.0"]["tree"] = "0" * 40
        with self.assertRaisesRegex(VersionAlignmentError, "tree mismatch"):
            self.verify()


class CommittedEvidenceTests(unittest.TestCase):
    def test_the_exception_is_limited_to_the_two_versions_and_the_committed_bundle(self):
        self.assertEqual(sorted(PRESERVED_OBJECTS["tags"]), ["v0.43.2", "v0.43.3"])
        bundle = PRESERVED_OBJECTS["bundle"]
        self.assertEqual(hashlib.sha256(bundle.read_bytes()).hexdigest(), PRESERVED_OBJECTS["sha256"])
        known = json.loads((ROOT / "upstream/pocketbase.json").read_text())["known_tags"]
        for tag, commit in PRESERVED_OBJECTS["tags"].items():
            self.assertEqual(known[tag]["commit"], commit)
        self.assertEqual(known["v0.43.1"]["commit"], PRESERVED_OBJECTS["prerequisite"])
        listed = subprocess.check_output(["git", "bundle", "list-heads", str(bundle)], text=True).split()
        self.assertEqual(dict(zip((ref.removeprefix("refs/tags/") for ref in listed[1::2]), listed[::2])),
                         PRESERVED_OBJECTS["tags"])


if __name__ == "__main__":
    unittest.main()
