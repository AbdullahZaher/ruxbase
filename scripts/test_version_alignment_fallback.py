"""The canonical upstream endpoint can be unavailable; the fallback must stay as strict."""

import os
import subprocess
import tempfile
import unittest
from pathlib import Path

from version_alignment_gate import UPSTREAM_GIT, VersionAlignmentError, verify_official_range


def git(root, *args):
    env = dict(os.environ, GIT_AUTHOR_NAME="t", GIT_AUTHOR_EMAIL="t@example.invalid",
               GIT_COMMITTER_NAME="t", GIT_COMMITTER_EMAIL="t@example.invalid",
               GIT_CONFIG_GLOBAL=os.devnull, GIT_CONFIG_NOSYSTEM="1")
    return subprocess.check_output(["git", "-C", str(root), *args], text=True, env=env, stderr=subprocess.DEVNULL).strip()


class UpstreamFallbackTests(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        self.upstream = self.root / "upstream"
        self.upstream.mkdir()
        git(self.upstream, "init", "--quiet")
        git(self.upstream, "config", "uploadpack.allowAnySHA1InWant", "true")
        shas = []
        for name in ("baseline", "middle", "target"):
            (self.upstream / name).write_text(name)
            git(self.upstream, "add", name)
            git(self.upstream, "commit", "--quiet", "-m", name)
            shas.append(git(self.upstream, "rev-parse", "HEAD"))
        self.baseline, self.middle, self.target = shas
        git(self.upstream, "tag", "v0.1.0", self.baseline)
        git(self.upstream, "tag", "v0.2.0", self.target)
        self.commits = {self.middle, self.target}
        self.manifest = {
            "ancestry_baseline_version": "v0.1.0", "integrated_version": "v0.2.0",
            "known_tags": {tag: {"commit": sha, "tree": git(self.upstream, "rev-parse", f"{sha}^{{tree}}")}
                           for tag, sha in (("v0.1.0", self.baseline), ("v0.2.0", self.target))},
        }
        self.canonical = self.upstream.as_uri()
        self.unavailable = (self.root / "gone").as_uri()
        self.mirror = self.upstream.as_uri()
        self.records = {tag: self.record(tag, entry["commit"]) for tag, entry in self.manifest["known_tags"].items()}

    def record(self, tag, sha, url=UPSTREAM_GIT):
        return {"Version": tag, "Origin": {"VCS": "git", "URL": url, "Ref": f"refs/tags/{tag}", "Hash": sha}}

    def verify(self, canonical=None, mirror=None, commits=None, origin=None):
        return verify_official_range(
            self.manifest, self.commits if commits is None else commits,
            canonical=canonical or self.unavailable, mirror=mirror or self.mirror,
            origin=origin or (lambda tag: self.records[tag]))

    def test_reachable_canonical_endpoint_is_used(self):
        def origin(tag):
            raise AssertionError("the fallback must not run")
        self.assertEqual(self.verify(canonical=self.canonical, origin=origin), "canonical")

    def test_unavailable_upstream_falls_back_to_attested_pinned_objects(self):
        self.assertEqual(self.verify(), "module-proxy")

    def test_reachable_canonical_mismatch_is_not_rescued_by_the_fallback(self):
        git(self.upstream, "tag", "--force", "v0.2.0", self.middle)
        with self.assertRaisesRegex(VersionAlignmentError, "v0.2.0 commit mismatch"):
            self.verify(canonical=self.canonical)

    def test_reachable_endpoint_without_a_pinned_tag_is_not_rescued_by_the_fallback(self):
        git(self.upstream, "tag", "--delete", "v0.2.0")
        with self.assertRaises(subprocess.CalledProcessError):
            self.verify(canonical=self.canonical)

    def test_incorrect_attested_identity_fails(self):
        cases = {
            "other commit": self.record("v0.2.0", self.middle),
            "other source": self.record("v0.2.0", self.target, url="https://example.invalid/fork"),
            "other tag": self.record("v0.1.0", self.target),
            "no origin": {"Version": "v0.2.0"},
            "not a record": [],
        }
        for name, record in cases.items():
            with self.subTest(name):
                self.records["v0.2.0"] = record
                with self.assertRaisesRegex(VersionAlignmentError, "does not attest"):
                    self.verify()

    def test_unreachable_attestation_fails(self):
        def origin(tag):
            raise OSError("proxy unreachable")
        with self.assertRaises(OSError):
            self.verify(origin=origin)

    def test_missing_fallback_objects_fail(self):
        with self.assertRaises(subprocess.CalledProcessError):
            self.verify(mirror=(self.root / "gone").as_uri())

    def test_incorrect_pinned_tree_fails(self):
        self.manifest["known_tags"]["v0.2.0"]["tree"] = "0" * 40
        with self.assertRaisesRegex(VersionAlignmentError, "tree mismatch"):
            self.verify()

    def test_corrupted_fallback_object_fails(self):
        path = self.upstream / ".git/objects" / self.middle[:2] / self.middle[2:]
        path.chmod(0o644)
        path.write_bytes(b"corrupt")
        with self.assertRaises(subprocess.CalledProcessError):
            self.verify()

    def test_range_must_still_match_the_ledger(self):
        with self.assertRaisesRegex(VersionAlignmentError, "complete official upstream range"):
            self.verify(commits={self.target})


if __name__ == "__main__":
    unittest.main()
