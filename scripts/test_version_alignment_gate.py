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
                             published_ruxbase_version=None, published_upstream_baseline=None,
                             ruxbase_maintenance_revision=0, ruxbase_display_version=self.base,
                             latest_discovered_upstream_version=self.base)
        major, minor, patch = (int(part) for part in self.base[1:].split("."))
        # the first patches above the integrated upstream baseline, and the next minor line
        self.next, self.after = f"v{major}.{minor}.{patch + 1}", f"v{major}.{minor}.{patch + 2}"
        assets = self.root / "ui/dist/assets"
        assets.mkdir(parents=True)
        self.bundle = assets / "index-test.js"
        self.bundle.write_text(f'const nav={{label:`ruxbase {self.base}-dev`}};')

    def update_manifest(self, **values):
        self.manifest.update(values)
        self.manifest_path.write_text(json.dumps(self.manifest))

    def prepare(self, tag=None, revision=0, base=None):
        tag = tag or self.base
        base = base or self.base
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
        display = manifest["ruxbase_display_version"]
        released = (manifest["release_qualification_status"] == "qualified_for_release"
                    or (manifest["release_qualification_status"] == "published"
                        and manifest["published_ruxbase_version"] == display))
        self.assertEqual(expected_candidate_version(manifest), display if released else f"{display}-dev")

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

    def accept_adr(self):
        self.manifest["maintenance_convention"]["adr_status"] = "accepted"
        self.update_manifest()

    def publish(self, version, baseline=None, noted=None):
        baseline = baseline or self.base
        self.update_manifest(published_ruxbase_version=version, published_upstream_baseline=baseline)
        notes = self.root / f"docs/releases/{version}.md"
        notes.parent.mkdir(parents=True, exist_ok=True)
        notes.write_text(f"- **Qualified PocketBase Upstream Baseline:** `{noted or baseline}` (commit)\n")

    def test_first_maintenance_release_takes_the_next_patch(self):
        self.prepare(self.next, 1)
        self.publish(self.base)
        self.accept_adr()
        manifest = validate_repo_alignment(self.root, release_tag=self.next)
        self.assertEqual((manifest["ruxbase_base_version"], expected_candidate_version(manifest)), (self.base, self.next))

    def test_maintenance_release_requires_approved_convention(self):
        self.prepare(self.next, 1)
        self.publish(self.base)
        self.manifest["maintenance_convention"]["adr_status"] = "proposed_pending_owner_authorization"
        self.update_manifest()
        with self.assertRaisesRegex(VersionAlignmentError, "ADR-0002 acceptance"):
            validate_repo_alignment(self.root, release_tag=self.next)

    def test_withdrawn_revision_suffix_rejected(self):
        self.prepare(f"{self.base}-r1", 1)
        self.accept_adr()
        with self.assertRaisesRegex(VersionAlignmentError, "disagrees with base and revision"):
            validate_repo_alignment(self.root, release_tag=f"{self.base}-r1")

    def test_withdrawn_revision_suffix_rejected_as_published_version(self):
        self.publish(f"{self.base}-r1")
        with self.assertRaisesRegex(VersionAlignmentError, "published"):
            validate_repo_alignment(self.root)

    def test_display_must_equal_baseline_plus_revision(self):
        self.update_manifest(ruxbase_display_version=self.next)
        with self.assertRaisesRegex(VersionAlignmentError, "disagrees with base and revision"):
            validate_repo_alignment(self.root)

    def test_skipping_a_number_rejected(self):
        self.prepare(self.after, 2)
        self.publish(self.base)
        self.accept_adr()
        with self.assertRaisesRegex(VersionAlignmentError, "smallest unused patch"):
            validate_repo_alignment(self.root, release_tag=self.after)

    def test_reusing_the_published_number_rejected(self):
        self.prepare(self.next, 1)
        self.publish(self.next)
        self.accept_adr()
        with self.assertRaisesRegex(VersionAlignmentError, "does not advance"):
            validate_repo_alignment(self.root, release_tag=self.next)

    def test_base_release_cannot_reuse_a_published_maintenance_number(self):
        self.prepare()
        self.publish(self.next)
        with self.assertRaisesRegex(VersionAlignmentError, "does not advance"):
            validate_repo_alignment(self.root, release_tag=self.base)

    def test_number_of_a_discovered_upstream_release_rejected(self):
        self.prepare(self.next, 1)
        self.publish(self.base)
        self.accept_adr()
        self.update_manifest(latest_discovered_upstream_version=self.next)
        with self.assertRaisesRegex(VersionAlignmentError, "smallest unused patch"):
            validate_repo_alignment(self.root, release_tag=self.next)
        self.prepare(self.after, 2)
        validate_repo_alignment(self.root, release_tag=self.after)

    def test_known_upstream_number_rejected_when_a_newer_minor_is_discovered(self):
        self.prepare(self.next, 1)
        self.publish(self.base)
        self.accept_adr()
        major, minor, _ = (int(part) for part in self.base[1:].split("."))
        self.manifest["known_tags"][self.next] = self.manifest["known_tags"][self.base]
        self.update_manifest(latest_discovered_upstream_version=f"v{major}.{minor + 1}.0")
        with self.assertRaisesRegex(VersionAlignmentError, "smallest unused patch"):
            validate_repo_alignment(self.root, release_tag=self.next)

    def test_published_baseline_must_match_the_notes_of_that_release(self):
        major, minor, patch = (int(part) for part in self.base[1:].split("."))
        older = f"v{major}.{minor}.{patch - 1}"
        self.update_manifest(last_merged_upstream_version=self.base)
        self.publish(self.base, baseline=older, noted=self.base)
        with self.assertRaisesRegex(VersionAlignmentError, "release notes of the published version"):
            validate_repo_alignment(self.root)
        (self.root / f"docs/releases/{self.base}.md").unlink()
        with self.assertRaisesRegex(VersionAlignmentError, "release notes of the published version"):
            validate_repo_alignment(self.root)

    def test_published_status_requires_the_current_baseline(self):
        major, minor, patch = (int(part) for part in self.base[1:].split("."))
        self.prepare(self.next, 1)
        self.publish(self.next, baseline=f"v{major}.{minor}.{patch - 1}")
        self.update_manifest(release_qualification_status="published")
        with self.assertRaisesRegex(VersionAlignmentError, "published status requires"):
            validate_repo_alignment(self.root)
        self.publish(self.next)
        validate_repo_alignment(self.root)

    def test_upstream_release_reusing_a_maintenance_number_moves_up(self):
        # PocketBase later releases the number Ruxbase already published: that baseline is released one above
        root_base, base = self.base, self.next
        path = self.root / self.manifest["ledger_path"]
        ledger = json.loads(path.read_text())
        identity = self.manifest["known_tags"][root_base]
        ledger["target_release"] = base
        ledger["releases_covered"].append({"tag": base, **identity})
        path.write_text(json.dumps(ledger))
        lock_path = self.root / "UPSTREAM.lock.json"
        lock = json.loads(lock_path.read_text())
        lock["upstream"]["reference_version"] = base
        lock_path.write_text(json.dumps(lock))
        (self.root / f"tests/golden/pocketbase-{base}-tests.txt").write_text("")
        with (self.root / "docs/COMPATIBILITY.md").open("a") as doc:
            doc.write(f"PocketBase {base} REST API\n")
        self.manifest["known_tags"][base] = identity
        self.update_manifest(integrated_version=base, latest_discovered_upstream_version=base,
                             last_reviewed_upstream_version=base)
        self.prepare(self.after, 1, base=base)
        self.publish(self.next, baseline=root_base)
        self.accept_adr()
        validate_repo_alignment(self.root, release_tag=self.after)
        # the unmodified upstream number is taken
        self.prepare(base, 0, base=base)
        self.publish(self.next, baseline=root_base)
        with self.assertRaisesRegex(VersionAlignmentError, "does not advance"):
            validate_repo_alignment(self.root, release_tag=base)

    def test_new_minor_returns_to_revision_zero(self):
        self.prepare()
        major, minor, _ = (int(part) for part in self.base[1:].split("."))
        self.publish(f"v{major}.{minor - 1}.9", baseline=f"v{major}.{minor - 1}.1")
        validate_repo_alignment(self.root, release_tag=self.base)

    def test_published_maintenance_version_records_its_real_baseline(self):
        self.update_manifest(last_merged_upstream_version=self.base)
        self.publish(self.next)
        validate_repo_alignment(self.root)
        for published, baseline in ((self.base, self.next), (self.base, "v0.42.3")):
            self.publish(published, baseline=baseline)
            with self.assertRaisesRegex(VersionAlignmentError, "published"):
                validate_repo_alignment(self.root)

    def test_release_baseline_cannot_go_back(self):
        self.prepare(self.next, 1)
        self.publish(self.base, baseline=self.next)
        self.accept_adr()
        with self.assertRaises(VersionAlignmentError):
            validate_repo_alignment(self.root, release_tag=self.next)

    def test_baseline_ahead_of_integrated_rejected(self):
        self.update_manifest(ruxbase_base_version=self.next, ruxbase_display_version=self.next)
        with self.assertRaisesRegex(VersionAlignmentError, "must match integrated_version"):
            validate_repo_alignment(self.root)
