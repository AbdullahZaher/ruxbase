"""Verify publication rules without writing tags, comments or GitHub releases."""

import json
import unittest

from release_publication_gate import CI_JOBS, REPO, verify_publication
from version_alignment_gate import VersionAlignmentError

TAG, SHA, TREE = "v0.42.3", "1" * 40, "2" * 40
UPSTREAM, UPSTREAM_TREE = "3" * 40, "4" * 40
TAG_SHA = "5" * 40
NOW = "2026-11-30T00:00:00Z"


class PublicationGateTests(unittest.TestCase):
    def setUp(self):
        self.manifest = {
            "integrated_version": TAG, "integrated_commit": UPSTREAM, "integrated_tree": UPSTREAM_TREE,
            "ruxbase_base_version": TAG, "ruxbase_maintenance_revision": 0, "published_ruxbase_version": None,
            "ledger_path": "upstream/ledger/test.json",
        }
        expected = {"tag": TAG, "commit": SHA, "tree": TREE, "upstream_commit": UPSTREAM, "upstream_tree": UPSTREAM_TREE}

        def comment(author_id, body):
            return {"user": {"id": author_id, "type": "User"}, "created_at": NOW, "updated_at": NOW,
                    "issue_url": f"https://api.github.com/repos/{REPO}/issues/70", "html_url": f"https://github.com/{REPO}/pull/70",
                    "body": json.dumps({**expected, **body})}

        self.ci_path = f"actions/workflows/ci.yml/runs?head_sha={SHA}&branch=main&event=push&per_page=100"
        self.replies = {
            "": {"owner": {"id": 1}},
            "git/ref/heads/main": {"object": {"sha": SHA}},
            "immutable-releases": {"enabled": True},
            "rules/branches/main": [
                {"type": "deletion"}, {"type": "non_fast_forward"},
                {"type": "pull_request", "parameters": {"required_approving_review_count": 1}},
                {"type": "required_status_checks", "parameters": {"required_status_checks": [{"context": "build"}]}},
            ],
            "issues/comments/11": comment(2, {"kind": "A11_CERTIFICATION", "result": "PASS", "unresolved_mandatory_findings": [], "evidence": "report"}),
            "issues/comments/12": comment(1, {"kind": "PUBLICATION_AUTHORIZATION", "decision": "GO", "staging_evidence": "staging report"}),
            "pulls/70": {"merged": True, "merged_at": NOW, "base": {"ref": "main"}, "user": {"id": 3}, "merge_commit_sha": SHA},
            self.ci_path: [{"workflow_runs": [{"head_sha": SHA, "head_branch": "main", "event": "push", "status": "completed",
                                               "conclusion": "success", "id": 77, "html_url": "run"}]}],
            "actions/runs/77/jobs?filter=latest&per_page=100": [{"jobs": [{"name": n, "conclusion": "success"} for n in CI_JOBS]}],
            "releases?per_page=100": [[]],
            f"git/matching-refs/tags/{TAG}": [{"ref": f"refs/tags/{TAG}", "object": {"type": "tag", "sha": TAG_SHA}}],
            f"git/tags/{TAG_SHA}": {"tag": TAG, "object": {"sha": SHA, "type": "commit"}, "verification": {"verified": True}},
        }

    def check(self, **kwargs):
        return verify_publication(lambda path, **_: self.replies[path], self.manifest, TAG, SHA, TREE, 2, 11, 12, **kwargs)

    def set_comment(self, comment_id, **changes):
        comment = self.replies[f"issues/comments/{comment_id}"]
        comment["body"] = json.dumps({**json.loads(comment["body"]), **changes})

    def test_read_only_acceptance_of_frozen_candidate(self):
        self.assertEqual(self.check()["tag_object"], TAG_SHA)

    def test_required_ci_checks_are_not_inferred_from_success(self):
        self.replies["actions/runs/77/jobs?filter=latest&per_page=100"][0]["jobs"].pop()
        with self.assertRaisesRegex(VersionAlignmentError, "required CI jobs"):
            self.check()

    def test_stale_certification_cannot_be_reused(self):
        self.set_comment(11, tree="f" * 40)
        with self.assertRaisesRegex(VersionAlignmentError, "does not match the exact candidate"):
            self.check()

    def test_findings_block_publication(self):
        self.set_comment(11, unresolved_mandatory_findings=["not ready"])
        with self.assertRaisesRegex(VersionAlignmentError, "unresolved mandatory findings"):
            self.check()

    def test_owner_authorization_is_not_the_reviewers_decision(self):
        self.replies["issues/comments/12"]["user"]["id"] = 2
        with self.assertRaisesRegex(VersionAlignmentError, "unexpected author for PUBLICATION_AUTHORIZATION"):
            self.check()

    def test_immutable_releases_required(self):
        self.replies["immutable-releases"]["enabled"] = False
        with self.assertRaisesRegex(VersionAlignmentError, "immutable releases must be enabled"):
            self.check()

    def test_pre_tag_refuses_even_same_commit_tag(self):
        with self.assertRaisesRegex(VersionAlignmentError, "tag already exists"):
            self.check(pre_tag=True)
        self.replies[f"git/matching-refs/tags/{TAG}"] = []
        self.assertIsNone(self.check(pre_tag=True)["tag_object"])

    def test_tag_has_to_be_verified_and_exact(self):
        self.replies[f"git/tags/{TAG_SHA}"]["verification"]["verified"] = False
        with self.assertRaisesRegex(VersionAlignmentError, "tag must be signed"):
            self.check()

    def test_preexisting_release_draft_blocks_artifact_reuse(self):
        self.replies["releases?per_page=100"].append([{"tag_name": TAG, "draft": True}])
        with self.assertRaisesRegex(VersionAlignmentError, "release identity already exists"):
            self.check()
