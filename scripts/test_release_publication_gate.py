"""Verify publication rules without writing tags, comments or GitHub releases."""

import base64
import hashlib
import json
import unittest

from release_publication_gate import CI_JOBS, MAINTAINER_ID, QUALIFICATION_JOBS, REPO, verify_publication
from version_alignment_gate import VersionAlignmentError

TAG, SHA, TREE = "v0.42.3", "1" * 40, "2" * 40
UPSTREAM, UPSTREAM_TREE = "3" * 40, "4" * 40
TAG_SHA = "5" * 40
PR_HEAD = "7" * 40
REPORT = b"A11 technical report"
REPORT_PATH = "certification/pr-70/A11-primary.md"
NOW = "2026-11-30T00:00:00Z"
CANONICAL, LEGACY, ORGANIZATION_ID = "ruxbase/ruxbase", "AbdullahZaher/ruxbase", 999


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
        self.qualification_path = (f"actions/workflows/release-qualification.yml/runs?head_sha={SHA}"
                                   "&branch=main&event=workflow_dispatch&per_page=100")
        self.replies = {
            "": {"full_name": CANONICAL, "owner": {"id": ORGANIZATION_ID, "type": "Organization"}},
            "git/ref/heads/main": {"object": {"sha": SHA}},
            "immutable-releases": {"enabled": True},
            "rules/branches/main": [
                {"type": "deletion"}, {"type": "non_fast_forward"},
                {"type": "pull_request", "parameters": {"required_approving_review_count": 1}},
                {"type": "required_status_checks", "parameters": {"strict_required_status_checks_policy": True, "required_status_checks": [
                    {"context": "build"}, {"context": "agent-certification", "integration_id": 4242}]}},
            ],
            "issues/comments/11": comment(MAINTAINER_ID, {"kind": "A11_AGENT_CERTIFICATION", "result": "PASS", "unresolved_mandatory_findings": [],
                                              "evidence": "report", "agent": {"name": "A11", "model": "m", "session_id": "s"},
                                              "participated_in_implementation": False, "read_only": True,
                                              "report_path": REPORT_PATH, "report_sha256": hashlib.sha256(REPORT).hexdigest()}),
            "issues/comments/12": comment(MAINTAINER_ID, {"kind": "PUBLICATION_AUTHORIZATION", "decision": "GO", "qualification_run": 88}),
            # owner authorization strictly after the certification record
            f"git/commits/{SHA}": {"tree": {"sha": TREE}},
            f"git/commits/{PR_HEAD}": {"tree": {"sha": TREE}},
            f"contents/{REPORT_PATH}?ref={SHA}": {"encoding": "base64", "content": base64.b64encode(REPORT).decode()},
            "pulls/70": {"number": 70, "merged": True, "merged_at": NOW, "base": {"ref": "main"}, "user": {"id": 1}, "merge_commit_sha": SHA,
                         "head": {"sha": PR_HEAD}},
            f"commits/{PR_HEAD}/statuses?per_page=100": [[
                {"id": 1, "context": "agent-certification", "state": "pending", "created_at": NOW, "creator": {"login": "ruxbase-agent-cert[bot]"}},
                {"id": 2, "context": "agent-certification", "state": "success", "created_at": NOW, "creator": {"login": "ruxbase-agent-cert[bot]"}},
            ]],
            self.ci_path: [{"workflow_runs": [{"head_sha": SHA, "head_branch": "main", "event": "push", "status": "completed",
                                               "conclusion": "success", "id": 77, "html_url": "run"}]}],
            "actions/runs/77/jobs?filter=latest&per_page=100": [{"jobs": [{"name": n, "conclusion": "success"} for n in CI_JOBS]}],
            self.qualification_path: [{"workflow_runs": [{"head_sha": SHA, "head_branch": "main", "event": "workflow_dispatch", "status": "completed",
                                                          "conclusion": "success", "id": 88, "html_url": "qualification", "updated_at": NOW,
                                                          "run_attempt": 1}]}],
            "actions/runs/88/jobs?filter=latest&per_page=100": [{"jobs": [{"name": n, "conclusion": "success"} for n in sorted(QUALIFICATION_JOBS)]}],
            "releases?per_page=100": [[]],
            f"git/matching-refs/tags/{TAG}": [{"ref": f"refs/tags/{TAG}", "object": {"type": "tag", "sha": TAG_SHA}}],
            f"git/tags/{TAG_SHA}": {"tag": TAG, "object": {"sha": SHA, "type": "commit"}, "verification": {"verified": True}},
        }

    def check(self, **kwargs):
        self.replies["issues/comments/12"]["created_at"] = self.replies["issues/comments/12"].get("_at", "2026-11-30T00:05:00Z")
        self.replies["issues/comments/12"]["updated_at"] = self.replies["issues/comments/12"]["created_at"]
        return verify_publication(lambda path, **_: self.replies[path], self.manifest, TAG, SHA, TREE, 11, 12, "ruxbase-agent-cert", 4242, **kwargs)

    def set_comment(self, comment_id, **changes):
        comment = self.replies[f"issues/comments/{comment_id}"]
        comment["body"] = json.dumps({**json.loads(comment["body"]), **changes})

    def test_read_only_acceptance_of_frozen_candidate(self):
        self.assertEqual(self.check()["tag_object"], TAG_SHA)

    def test_withdrawn_revision_release_blocks_publication(self):
        self.replies["releases?per_page=100"] = [[{"tag_name": "v0.42.2-r1", "draft": False, "prerelease": False, "immutable": True}]]
        with self.assertRaisesRegex(ValueError, "withdrawn"):
            self.check()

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

    def test_owner_authorization_is_only_the_owners_decision(self):
        self.replies["issues/comments/12"]["user"]["id"] = 2
        with self.assertRaisesRegex(VersionAlignmentError, "unexpected author for PUBLICATION_AUTHORIZATION"):
            self.check()

    def qualification_run(self):
        return self.replies[self.qualification_path][0]["workflow_runs"][0]

    def test_report_names_the_verified_qualification_run(self):
        self.assertEqual(self.check()["qualification_run"], "qualification")

    def test_free_text_staging_evidence_no_longer_qualifies(self):
        self.set_comment(12, qualification_run=None, staging_evidence="soak report")
        with self.assertRaisesRegex(VersionAlignmentError, "qualification run"):
            self.check()

    def test_qualification_must_have_run_for_the_exact_candidate(self):
        self.qualification_run()["head_sha"] = "f" * 40
        with self.assertRaisesRegex(VersionAlignmentError, "no release qualification run"):
            self.check()

    def test_authorization_must_name_the_latest_qualification_run(self):
        self.replies[self.qualification_path][0]["workflow_runs"].append(
            {**self.qualification_run(), "id": 89, "conclusion": "failure"})
        with self.assertRaisesRegex(VersionAlignmentError, "latest release qualification run"):
            self.check()

    def test_rerun_until_green_does_not_qualify(self):
        self.qualification_run()["run_attempt"] = 2
        with self.assertRaisesRegex(VersionAlignmentError, "re-run does not qualify"):
            self.check()

    def test_failed_qualification_run_does_not_qualify(self):
        self.qualification_run()["conclusion"] = "failure"
        with self.assertRaisesRegex(VersionAlignmentError, "did not pass"):
            self.check()

    def test_every_qualification_job_must_exist_and_pass(self):
        jobs = self.replies["actions/runs/88/jobs?filter=latest&per_page=100"][0]["jobs"]
        jobs[0]["conclusion"] = "skipped"
        with self.assertRaisesRegex(VersionAlignmentError, "qualification jobs"):
            self.check()
        jobs.pop(0)
        with self.assertRaisesRegex(VersionAlignmentError, "qualification jobs"):
            self.check()

    def test_authorization_must_follow_qualification(self):
        self.qualification_run()["updated_at"] = "2026-11-30T01:00:00Z"
        with self.assertRaisesRegex(VersionAlignmentError, "after the qualification run"):
            self.check()

    def test_certification_and_authorization_are_separate_records(self):
        with self.assertRaisesRegex(VersionAlignmentError, "separate records"):
            verify_publication(lambda path, **_: self.replies[path], self.manifest, TAG, SHA, TREE, 12, 12, "ruxbase-agent-cert", 4242)

    def test_legacy_human_auditor_record_is_not_agent_certification(self):
        self.set_comment(11, kind="A11_CERTIFICATION")
        with self.assertRaisesRegex(VersionAlignmentError, "does not match"):
            self.check()

    def test_agent_provenance_and_independence_required(self):
        self.set_comment(11, participated_in_implementation=True)
        with self.assertRaisesRegex(VersionAlignmentError, "independent of the candidate"):
            self.check()
        self.set_comment(11, participated_in_implementation=False, agent={"name": "A11", "model": "m", "session_id": ""})
        with self.assertRaisesRegex(VersionAlignmentError, "provenance"):
            self.check()

    def test_authorization_must_follow_certification(self):
        self.replies["issues/comments/12"]["_at"] = NOW  # same instant is not "after"
        with self.assertRaisesRegex(VersionAlignmentError, "must follow"):
            self.check()

    def test_release_pr_needs_passing_agent_gate_from_actions(self):
        statuses = self.replies[f"commits/{PR_HEAD}/statuses?per_page=100"][0]
        statuses[1]["creator"]["login"] = "github-actions[bot]"
        with self.assertRaisesRegex(VersionAlignmentError, "agent-certification gate"):
            self.check()
        statuses[1]["creator"]["login"] = "ruxbase-agent-cert[bot]"
        statuses.append({"id": 3, "context": "agent-certification", "state": "failure", "created_at": NOW,
                         "creator": {"login": "ruxbase-agent-cert[bot]"}})
        with self.assertRaisesRegex(VersionAlignmentError, "agent-certification gate"):
            self.check()

    def test_main_must_require_agent_gate_from_actions(self):
        rules = self.replies["rules/branches/main"][3]["parameters"]["required_status_checks"]
        rules[1]["integration_id"] = 15368  # GitHub Actions: spoofable by any PR workflow
        with self.assertRaisesRegex(VersionAlignmentError, "require the agent-certification"):
            self.check()

    def test_main_without_pull_request_rule_rejected(self):
        self.replies["rules/branches/main"].pop(2)
        with self.assertRaisesRegex(VersionAlignmentError, "pull request, ref and required CI"):
            self.check()

    def test_rules_from_several_rulesets_are_combined(self):
        rules = self.replies["rules/branches/main"]
        pinned = rules.pop(3)
        # A second ruleset's unrelated status-check rule must not hide the App-pinned requirement.
        rules.insert(3, {"type": "required_status_checks", "parameters": {"required_status_checks": [{"context": "lint"}]}})
        rules.append(pinned)
        self.assertEqual(self.check()["tag_object"], TAG_SHA)
        # ...and the requirement still cannot be satisfied by an unpinned entry in any ruleset.
        pinned["parameters"]["required_status_checks"][1]["integration_id"] = None
        with self.assertRaisesRegex(VersionAlignmentError, "require the agent-certification"):
            self.check()

    def test_gated_head_tree_must_be_release_tree(self):
        self.replies[f"git/commits/{PR_HEAD}"]["tree"]["sha"] = "f" * 40
        with self.assertRaisesRegex(VersionAlignmentError, "gated release-preparation PR head tree"):
            self.check()

    def test_report_checksum_tied_to_committed_report(self):
        self.set_comment(11, report_sha256="6" * 64)
        with self.assertRaisesRegex(VersionAlignmentError, "does not match the certification record checksum"):
            self.check()
        self.set_comment(11, report_sha256=hashlib.sha256(REPORT).hexdigest(), report_path="docs/elsewhere.md")
        with self.assertRaisesRegex(VersionAlignmentError, "committed A11 report"):
            self.check()

    def test_strict_up_to_date_policy_required(self):
        self.replies["rules/branches/main"][3]["parameters"]["strict_required_status_checks_policy"] = False
        with self.assertRaisesRegex(VersionAlignmentError, "up to date"):
            self.check()

    def test_app_must_be_configured(self):
        for slug, app_id in (("", 4242), ("ruxbase-agent-cert", 0)):
            with self.subTest(slug=slug, app_id=app_id), self.assertRaisesRegex(VersionAlignmentError, "App slug and ID"):
                verify_publication(lambda path, **_: self.replies[path], self.manifest, TAG, SHA, TREE, 11, 12, slug, app_id)

    def test_ruleset_must_pin_the_configured_app_id(self):
        rules = self.replies["rules/branches/main"][3]["parameters"]["required_status_checks"]
        rules[1]["integration_id"] = 9999
        with self.assertRaisesRegex(VersionAlignmentError, "require the agent-certification"):
            self.check()

    def test_zero_human_approvals_is_accepted_with_agent_gate(self):
        self.replies["rules/branches/main"][2]["parameters"]["required_approving_review_count"] = 0
        self.assertEqual(self.check()["tag_object"], TAG_SHA)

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

    def test_gate_reads_the_canonical_repository(self):
        self.assertEqual(REPO, CANONICAL)
        self.assertEqual(MAINTAINER_ID, 29790195)

    def test_organization_or_other_accounts_cannot_certify_or_authorize(self):
        for comment_id, kind in ((11, "A11_AGENT_CERTIFICATION"), (12, "PUBLICATION_AUTHORIZATION")):
            for author in (ORGANIZATION_ID, 2):
                with self.subTest(kind=kind, author=author):
                    self.setUp()
                    self.replies[f"issues/comments/{comment_id}"]["user"]["id"] = author
                    with self.assertRaisesRegex(VersionAlignmentError, f"unexpected author for {kind}"):
                        self.check()

    def test_bot_account_cannot_authorize(self):
        self.replies["issues/comments/12"]["user"]["type"] = "Bot"
        with self.assertRaisesRegex(VersionAlignmentError, "unexpected author"):
            self.check()

    def test_another_repository_is_rejected(self):
        for name in (LEGACY, "someone/ruxbase"):
            with self.subTest(name=name):
                self.replies[""]["full_name"] = name
                with self.assertRaisesRegex(VersionAlignmentError, "canonical repository"):
                    self.check()

    def test_records_from_the_legacy_repository_url_are_rejected(self):
        legacy = f"https://api.github.com/repos/{LEGACY}/issues/70"
        for comment_id in (11, 12):
            self.replies[f"issues/comments/{comment_id}"]["issue_url"] = legacy
        with self.assertRaisesRegex(VersionAlignmentError, "same release preparation PR"):
            self.check()
