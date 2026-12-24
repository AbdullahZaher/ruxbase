"""Regression coverage for the offline and release-candidate alignment checks."""

import json
import shutil
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

from version_alignment_gate import VersionAlignmentError, expected_candidate_version, validate_repo_alignment

ROOT = Path(__file__).resolve().parent.parent


class VersionAlignmentGateTests(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        self.manifest_path = self.root / "upstream/pocketbase.json"
        for rel in (
            "upstream/pocketbase.json", "upstream/ledger/v0.40.6-to-v0.43.3.json", "UPSTREAM.lock.json",
            "tests/golden/pocketbase-v0.43.3-tests.txt", "docs/COMPATIBILITY.md",
        ):
            dst = self.root / rel
            dst.parent.mkdir(parents=True, exist_ok=True)
            shutil.copyfile(ROOT / rel, dst)
        self.manifest = json.loads(self.manifest_path.read_text())
        self.base = self.manifest["ruxbase_base_version"]
        # every scenario starts from an unprepared candidate, whatever state the checkout is in
        self.update_manifest(release_qualification_status="candidate_pending_human_approval",
                             last_certified_upstream_version=None, last_merged_upstream_version="v0.42.3",
                             published_ruxbase_version=None, published_upstream_baseline=None)
        assets = self.root / "ui/dist/assets"
        assets.mkdir(parents=True)
        self.bundle = assets / "index-test.js"
        self.bundle.write_text(f'const nav={{label:`ruxbase {self.manifest["ruxbase_display_version"]}-dev`}};')

    def update_manifest(self, **values):
        self.manifest.update(values)
        self.manifest_path.write_text(json.dumps(self.manifest))

    def prepare(self, tag=None, revision=0):
        if tag is None:
            tag = self.base
        base = tag.split("-")[0]
        self.update_manifest(release_qualification_status="qualified_for_release", last_certified_upstream_version=base,
                             last_merged_upstream_version=base, ruxbase_base_version=base, ruxbase_display_version=tag, ruxbase_maintenance_revision=revision,
                             integration_status="idle", in_progress_target=None)
        self.bundle.write_text(f'const nav={{label:`ruxbase {tag}`}};')
        notes = self.root / f"docs/releases/{tag}.md"
        notes.parent.mkdir(parents=True, exist_ok=True)
        notes.write_text(f"""# Ruxbase {tag}
- **Ruxbase Release Version:** `{tag}`
- **Ruxbase Base Version:** `{base}`
- **Ruxbase Maintenance Revision:** `{revision}`
- **Qualified PocketBase Upstream Baseline:** `{base}` ({self.manifest['integrated_commit']}, {self.manifest['integrated_tree']})
- {self.manifest['ledger_path']}
## Inherited Upstream Improvements & Fixes
## Adapted PostgreSQL, RLS & Architecture Changes
## Ruxbase-Specific Fixes (Runtime, Security, Maintenance)
## Schema, Migration & Compatibility Notes
## Verification & Certification Evidence
## Known Limitations & Non-Goals
""")

    def test_current_checkout_passes(self):
        manifest = validate_repo_alignment(ROOT)
        prepared = manifest["release_qualification_status"] == "qualified_for_release"
        self.assertEqual(expected_candidate_version(manifest), self.base if prepared else f"{self.base}-dev")

    def test_candidate_cannot_prepare_release(self):
        with self.assertRaisesRegex(VersionAlignmentError, "candidate_pending_human_approval"):
            validate_repo_alignment(self.root, release_tag=self.base)

    def test_prepared_candidate_does_not_require_faking_publication(self):
        self.prepare()
        manifest = validate_repo_alignment(self.root, release_tag=self.base)
        self.assertIsNone(manifest["published_ruxbase_version"])
        self.assertEqual(expected_candidate_version(manifest), self.base)

    def test_artificial_version_bump_rejected(self):
        self.update_manifest(ruxbase_base_version="v1.2.0", ruxbase_display_version="v1.2.0")
        with self.assertRaisesRegex(VersionAlignmentError, "must match integrated_version"):
            validate_repo_alignment(self.root)

    def test_stale_dev_suffix_not_a_match_for_stable_release(self):
        self.prepare()
        self.bundle.write_text(f'const nav={{label:`ruxbase {self.base}-dev`}};')
        with self.assertRaisesRegex(VersionAlignmentError, "dashboard version mismatch"):
            validate_repo_alignment(self.root, release_tag="v0.42.3")

    def test_release_ledger_cannot_contain_unresolved_classification(self):
        path = self.root / self.manifest["ledger_path"]
        ledger = json.loads(path.read_text())
        ledger["commits"][0]["classification"] = "UNRESOLVED"
        path.write_text(json.dumps(ledger))
        with self.assertRaisesRegex(VersionAlignmentError, "unresolved ledger classification"):
            validate_repo_alignment(self.root)

    def test_release_checks_complete_official_git_range_not_only_counts(self):
        sha = self.manifest["integrated_commit"]
        tree = self.manifest["integrated_tree"]
        baseline = self.manifest["known_tags"]["v0.40.6"]

        def git_response(_, command, *args):
            if command == "rev-parse":
                identity = baseline if "v0.40.6" in args[0] else {"commit": sha, "tree": tree}
                return identity["commit" if args[0].endswith("{commit}") else "tree"]
            if command == "rev-list":
                return sha
            return ""

        with patch("version_alignment_gate.git", side_effect=git_response):
            with self.assertRaisesRegex(VersionAlignmentError, "complete official upstream range"):
                validate_repo_alignment(self.root, verify_upstream=True)

    def test_maintenance_requires_approved_convention_and_previous_release(self):
        self.prepare(f"{self.base}-r1", 1)
        self.update_manifest(published_ruxbase_version=self.base, published_upstream_baseline=self.base)
        with self.assertRaisesRegex(VersionAlignmentError, "ADR-0002 acceptance"):
            validate_repo_alignment(self.root, release_tag=f"{self.base}-r1")
        self.manifest["maintenance_convention"]["adr_status"] = "accepted"
        self.update_manifest()
        validate_repo_alignment(self.root, release_tag=f"{self.base}-r1")
        self.update_manifest(published_ruxbase_version=None, published_upstream_baseline=None)
        with self.assertRaisesRegex(VersionAlignmentError, "must follow the last published revision"):
            validate_repo_alignment(self.root, release_tag=f"{self.base}-r1")
