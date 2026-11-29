"""Tests for scripts/version_alignment_gate.py (UPSYNC-38)."""

import json
import shutil
import tempfile
import unittest
from pathlib import Path

from version_alignment_gate import VersionAlignmentError, compare_versions, validate_repo_alignment


REPO_ROOT = Path(__file__).resolve().parent.parent


def _copy_minimal_repo(tmp: Path) -> None:
    files = [
        "upstream/pocketbase.json",
        "upstream/ledger/v0.40.6-to-v0.42.3.json",
        "UPSTREAM.lock.json",
        "tests/golden/pocketbase-v0.42.3-tests.txt",
        "docs/COMPATIBILITY.md",
        "version.go",
        "cmd/ruxbase-import/main.go",
        "Dockerfile",
        "ui/.env",
        "ui/vite.config.js",
    ]
    for rel in files:
        src = REPO_ROOT / rel
        dst = tmp / rel
        dst.parent.mkdir(parents=True, exist_ok=True)
        shutil.copyfile(src, dst)

    dist_assets = tmp / "ui/dist/assets"
    dist_assets.mkdir(parents=True, exist_ok=True)
    (dist_assets / "index-test.js").write_text('console.log("ruxbase v0.42.3-dev");', encoding="utf-8")


class VersionAlignmentGateTests(unittest.TestCase):
    def test_current_repo_passes(self):
        report = validate_repo_alignment(REPO_ROOT, skip_git_tag_check=True)
        self.assertEqual(report["status"], "PASS")
        self.assertEqual(report["ruxbase_base_version"], "v0.42.3")
        self.assertEqual(report["expected_candidate_version"], "v0.42.3-dev")
        self.assertEqual(report["published_ruxbase_version"], "v1.1.0")
        self.assertEqual(report["last_merged_upstream_version"], "v0.40.6")

    def test_candidate_blocked_from_release_tag_publication(self):
        with self.assertRaises(VersionAlignmentError) as ctx:
            validate_repo_alignment(REPO_ROOT, release_tag="v0.42.3", skip_git_tag_check=True)
        msg = " | ".join(ctx.exception.errors)
        self.assertIn("candidate_pending_human_approval", msg)
        self.assertIn("published_ruxbase_version", msg)

    def test_artificial_version_bump_rejected(self):
        with tempfile.TemporaryDirectory() as td:
            root = Path(td)
            _copy_minimal_repo(root)
            manifest_path = root / "upstream/pocketbase.json"
            manifest = json.loads(manifest_path.read_text(encoding="utf-8"))
            manifest["ruxbase_base_version"] = "v1.2.0"
            manifest["ruxbase_display_version"] = "v1.2.0"
            manifest_path.write_text(json.dumps(manifest), encoding="utf-8")
            with self.assertRaises(VersionAlignmentError) as ctx:
                validate_repo_alignment(root, skip_git_tag_check=True)
            self.assertIn("never advance ahead of qualified upstream", str(ctx.exception))

    def test_stale_ui_version_rejected(self):
        with tempfile.TemporaryDirectory() as td:
            root = Path(td)
            _copy_minimal_repo(root)
            (root / "ui/.env").write_text('PB_VERSION = "v0.1.0-dev"\n', encoding="utf-8")
            (root / "ui/dist/assets/index-test.js").write_text('console.log("v0.1.0-dev");', encoding="utf-8")
            with self.assertRaises(VersionAlignmentError) as ctx:
                validate_repo_alignment(root, skip_git_tag_check=True)
            self.assertIn("v0.1.0-dev", str(ctx.exception))

    def test_authorized_maintenance_release_tag_passes_and_unapproved_adr_fails(self):
        with tempfile.TemporaryDirectory() as td:
            root = Path(td)
            _copy_minimal_repo(root)
            manifest_path = root / "upstream/pocketbase.json"
            manifest = json.loads(manifest_path.read_text(encoding="utf-8"))
            manifest["ruxbase_maintenance_revision"] = 1
            manifest["ruxbase_display_version"] = "v0.42.3-r1"
            manifest["published_ruxbase_version"] = "v0.42.3-r1"
            manifest["last_merged_upstream_version"] = "v0.42.3"
            manifest["release_qualification_status"] = "published"
            manifest_path.write_text(json.dumps(manifest), encoding="utf-8")

            df = root / "Dockerfile"
            df.write_text(
                df.read_text(encoding="utf-8")
                .replace("ARG RUXBASE_MAINTENANCE_REVISION=0", "ARG RUXBASE_MAINTENANCE_REVISION=1")
                .replace("ARG VERSION=v0.42.3-dev", "ARG VERSION=v0.42.3-r1"),
                encoding="utf-8",
            )
            (root / "ui/dist/assets/index-test.js").write_text('console.log("ruxbase v0.42.3-r1");', encoding="utf-8")
            notes = root / "docs/releases/v0.42.3-r1.md"
            notes.parent.mkdir(parents=True, exist_ok=True)
            notes.write_text("# Ruxbase v0.42.3-r1\nRuxbase Base Version: v0.42.3\nQualified PocketBase Upstream Baseline: v0.42.3\n", encoding="utf-8")

            # Must fail while ADR status is still proposed_pending_owner_authorization
            with self.assertRaises(VersionAlignmentError) as ctx:
                validate_repo_alignment(root, release_tag="v0.42.3-r1", skip_git_tag_check=True)
            self.assertIn("adr_status='accepted'", str(ctx.exception))

            # Once ADR is owner-accepted, passes cleanly!
            manifest["maintenance_convention"]["adr_status"] = "accepted"
            manifest_path.write_text(json.dumps(manifest), encoding="utf-8")
            rep = validate_repo_alignment(root, release_tag="v0.42.3-r1", skip_git_tag_check=True)
            self.assertEqual(rep["release_tag_checked"], "v0.42.3-r1")

    def test_maintenance_tuple_ordering(self):
        self.assertEqual(compare_versions("v0.42.3-rc.1", "v0.42.3"), 1)
        self.assertEqual(compare_versions("v0.42.3", "v0.42.3-r1"), 1)
        self.assertEqual(compare_versions("v0.42.3-r1", "v0.42.3"), -1)
        self.assertEqual(compare_versions("v0.42.3-r2", "v0.42.3-r10"), 1)
        self.assertEqual(compare_versions("v0.42.3-r10", "v0.42.4"), 1)
