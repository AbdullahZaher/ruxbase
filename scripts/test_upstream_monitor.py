"""Unit and edge-case tests for scripts/upstream_monitor.py (Section 12.5 scenarios 1-15)."""

import json
import tempfile
import unittest
from urllib.request import Request
from pathlib import Path

from upstream_monitor import (
    GitHubIssueClient,
    build_version_report,
    MonitorError,
    SameOriginRedirect,
    default_http_get,
    evaluate_and_sync,
    load_state,
    sanitize_text,
)


def _base_state():
    return {
        "schema_version": 1,
        "project": "Ruxbase",
        "upstream_module": "ganigeorgiev.com/pocketbase/pocketbase",
        "repository_url": "https://ganigeorgiev.com/pocketbase/pocketbase",
        "git_url": "https://ganigeorgiev.com/git/pocketbase/pocketbase",
        "release_api_url": "https://ganigeorgiev.com/api/collections/releases/records",
        "release_channel": "default",
        "expected_channel_id": "txqvk9m38gdowv1",
        "integrated_version": "v0.42.3",
        "integrated_commit": "c5003ce63deee71cc6821f338f0d4e1994b3db40",
        "integration_status": "idle",
        "in_progress_target": None,
        "known_tags": {
            "v0.40.6": {"commit": "9d281ccaba65f2686eb7b0b614ccda72d1116a1b"},
            "v0.42.3": {"commit": "c5003ce63deee71cc6821f338f0d4e1994b3db40"},
        },
    }


def _release(tag, channel="default", draft=False, prerelease=False, content="Release notes"):
    return {
        "id": "rec_" + tag.replace(".", "_"),
        "tag": tag,
        "channel": channel,
        "draft": draft,
        "prerelease": prerelease,
        "content": content,
        "files": ["checksums.txt"],
        "created": "2026-11-29 00:00:00.000Z",
    }


class _FakeIssueClient:
    def __init__(self, initial=None, pulls=None, published=None):
        self.issues = list(initial or [])
        self.pulls = list(pulls or [])
        self.published = published
        self.created = []

    def latest_aligned_release(self):
        return self.published

    def list_tracking_issues(self):
        return list(self.issues)

    def list_open_pull_requests(self):
        return self.pulls

    def create_issue(self, title, body, labels=None):
        issue = {"number": len(self.issues) + 100, "title": title, "body": body}
        self.issues.append(issue)
        self.created.append(issue)
        return issue


def _http_json(items):
    raw = json.dumps({"items": items}).encode("utf-8")
    return lambda _url: (200, raw)


class UpstreamMonitorTests(unittest.TestCase):
    def test_01_no_new_release(self):
        res = evaluate_and_sync(
            _base_state(),
            _http_json([_release("v0.42.3")]),
            lambda _g: {
                "v0.40.6": "9d281ccaba65f2686eb7b0b614ccda72d1116a1b",
                "v0.42.3": "c5003ce63deee71cc6821f338f0d4e1994b3db40",
            },
        )
        self.assertEqual(res["status"], "NO_NEW_RELEASE")
        self.assertEqual(res["issue_action"], "none")

    def test_02_new_stable_release_detected(self):
        client = _FakeIssueClient()
        res = evaluate_and_sync(
            _base_state(),
            _http_json([_release("v0.42.4"), _release("v0.42.3")]),
            lambda _g: {
                "v0.40.6": "9d281ccaba65f2686eb7b0b614ccda72d1116a1b",
                "v0.42.3": "c5003ce63deee71cc6821f338f0d4e1994b3db40",
                "v0.42.4": "1111111111111111111111111111111111111111",
            },
            issue_client=client,
            apply_issues=True,
        )
        self.assertEqual(res["status"], "NEW_RELEASE_AVAILABLE")
        self.assertEqual(res["latest_tag"], "v0.42.4")
        self.assertEqual(res["issue_action"], "created_issue")
        self.assertEqual(len(client.created), 1)

    def test_03_multiple_newer_releases(self):
        archived = {"number": 42, "state": "closed", "body": "<!-- ruxbase-upstream-sync:tag=v0.42.4 -->"}
        client = _FakeIssueClient([archived])
        res = evaluate_and_sync(
            _base_state(),
            _http_json([_release("v0.43.0"), _release("v0.42.5"), _release("v0.42.4"), _release("v0.42.3")]),
            lambda _g: {
                "v0.40.6": "9d281ccaba65f2686eb7b0b614ccda72d1116a1b",
                "v0.42.3": "c5003ce63deee71cc6821f338f0d4e1994b3db40",
                "v0.42.4": "aaaa111111111111111111111111111111111111",
                "v0.42.5": "bbbb111111111111111111111111111111111111",
                "v0.43.0": "cccc111111111111111111111111111111111111",
            },
            issue_client=client,
            apply_issues=True,
        )
        self.assertEqual(res["latest_tag"], "v0.43.0")
        self.assertEqual(res["newer_releases"], ["v0.42.4", "v0.42.5", "v0.43.0"])
        self.assertEqual([r["expected_ruxbase_version"] for r in res["targets"]], res["newer_releases"])
        self.assertEqual([r["issue_action"] for r in res["targets"]], ["unchanged_existing_issue", "created_issue", "created_issue"])
        self.assertEqual(res["targets"][0]["issue_number"], 42)
        self.assertEqual(len(client.created), 2)

    def test_discovers_targets_from_all_official_pages(self):
        seen = []

        def get(url):
            from urllib.parse import parse_qs, urlsplit
            page = int(parse_qs(urlsplit(url).query)["page"][0])
            seen.append(page)
            tags = ["v0.42.5", "v0.42.4"] if page == 1 else ["v0.42.3"]
            return 200, json.dumps({"items": [_release(tag) for tag in tags], "totalPages": 2}).encode()

        state = _base_state()
        identities = {tag: value["commit"] for tag, value in state["known_tags"].items()}
        res = evaluate_and_sync(state, get, lambda _git: {**identities, "v0.42.4": "4" * 40, "v0.42.5": "5" * 40})
        self.assertEqual(seen, [1, 2])
        self.assertEqual(res["newer_releases"], ["v0.42.4", "v0.42.5"])

    def test_04_prerelease_and_draft_exclusion(self):
        res = evaluate_and_sync(
            _base_state(),
            _http_json([
                _release("v0.43.0-rc.1"),
                _release("v0.43.1", prerelease=True),
                _release("v0.44.0", draft=True),
                _release("v0.42.3"),
            ]),
            lambda _g: {
                "v0.40.6": "9d281ccaba65f2686eb7b0b614ccda72d1116a1b",
                "v0.42.3": "c5003ce63deee71cc6821f338f0d4e1994b3db40",
            },
        )
        self.assertEqual(res["status"], "NO_NEW_RELEASE")
        reasons = {s["tag"]: s["reason"] for s in res["skipped"]}
        self.assertEqual(reasons["v0.43.0-rc.1"], "prerelease_excluded")
        self.assertEqual(reasons["v0.43.1"], "prerelease_excluded")
        self.assertEqual(reasons["v0.44.0"], "draft_release")

    def test_05_malformed_metadata_rejection(self):
        with self.assertRaises(MonitorError) as ctx:
            evaluate_and_sync(
                _base_state(),
                lambda _u: (200, b"{not-json"),
                lambda _g: {},
            )
        self.assertEqual(ctx.exception.code, "malformed_metadata")

        with self.assertRaises(MonitorError) as ctx2:
            evaluate_and_sync(
                _base_state(),
                lambda _u: (200, json.dumps({"items": [{"tag": ""}]}).encode("utf-8")),
                lambda _g: {},
            )
        self.assertEqual(ctx2.exception.code, "malformed_metadata")

    def test_06_unexpected_release_channel_rejection(self):
        res = evaluate_and_sync(
            _base_state(),
            _http_json([_release("v0.43.0", channel="beta"), _release("v0.42.3")]),
            lambda _g: {
                "v0.40.6": "9d281ccaba65f2686eb7b0b614ccda72d1116a1b",
                "v0.42.3": "c5003ce63deee71cc6821f338f0d4e1994b3db40",
            },
        )
        self.assertEqual(res["status"], "NO_NEW_RELEASE")
        self.assertEqual(res["skipped"], [{"tag": "v0.43.0", "reason": "unexpected_channel:beta"}])

    def test_07_version_downgrade_prevention(self):
        with self.assertRaises(MonitorError) as ctx:
            evaluate_and_sync(
                _base_state(),
                _http_json([_release("v0.41.0")]),
                lambda _g: {},
            )
        self.assertEqual(ctx.exception.code, "version_downgrade")

    def test_08_duplicate_notification_prevention(self):
        existing_body = "<!-- ruxbase-upstream-sync:monitor tag=v0.42.4 count=1 -->\n<!-- ruxbase-upstream-sync:tag=v0.42.4 -->\n"
        client = _FakeIssueClient([{"number": 77, "title": "old", "body": existing_body}])
        res = evaluate_and_sync(
            _base_state(),
            _http_json([_release("v0.42.4")]),
            lambda _g: {
                "v0.40.6": "9d281ccaba65f2686eb7b0b614ccda72d1116a1b",
                "v0.42.3": "c5003ce63deee71cc6821f338f0d4e1994b3db40",
                "v0.42.4": "1111111111111111111111111111111111111111",
            },
            issue_client=client,
            apply_issues=True,
        )
        self.assertEqual(res["issue_action"], "unchanged_existing_issue")
        self.assertEqual(res["issue_number"], 77)
        self.assertEqual(len(client.created), 0)

    def test_09_upstream_timeout(self):
        def timeout_fetch(_url):
            raise MonitorError("upstream_timeout", "timed out")

        with self.assertRaises(MonitorError) as ctx:
            evaluate_and_sync(_base_state(), timeout_fetch, lambda _g: {})
        self.assertEqual(ctx.exception.code, "upstream_timeout")

    def test_10_invalid_tag_handling(self):
        with self.assertRaises(MonitorError) as ctx:
            evaluate_and_sync(
                _base_state(),
                _http_json([_release("release-2026-invalid")]),
                lambda _g: {},
            )
        self.assertEqual(ctx.exception.code, "invalid_tag")

    def test_11_changed_tag_identity_detection(self):
        with self.assertRaises(MonitorError) as ctx:
            evaluate_and_sync(
                _base_state(),
                _http_json([_release("v0.42.3")]),
                lambda _g: {
                    "v0.40.6": "9d281ccaba65f2686eb7b0b614ccda72d1116a1b",
                    "v0.42.3": "deadbeefdeadbeefdeadbeefdeadbeefdeadbeef",
                },
            )
        self.assertEqual(ctx.exception.code, "changed_tag_identity")

    def test_12_unavailable_release_metadata_handling(self):
        with self.assertRaises(MonitorError) as ctx:
            evaluate_and_sync(
                _base_state(),
                _http_json([]),
                lambda _g: {},
            )
        self.assertEqual(ctx.exception.code, "metadata_unavailable")

        with self.assertRaises(MonitorError) as ctx2:
            evaluate_and_sync(
                _base_state(),
                _http_json([_release("v0.42.4")]),
                lambda _g: {
                    "v0.40.6": "9d281ccaba65f2686eb7b0b614ccda72d1116a1b",
                    "v0.42.3": "c5003ce63deee71cc6821f338f0d4e1994b3db40",
                    # missing v0.42.4 Git tag!
                },
            )
        self.assertEqual(ctx2.exception.code, "metadata_unavailable")

    def test_13_unsafe_metadata_input_sanitization(self):
        dirty = "<!-- inject -->\x1b[31mEvil\x1b[0m <script>alert(1)</script> @everyone ~~~\n```\nhello"
        clean = sanitize_text(dirty)
        self.assertNotIn("<!--", clean)
        self.assertNotIn("<script>", clean)
        self.assertNotIn("\x1b", clean)
        self.assertNotIn("~~~", clean)
        self.assertNotIn("```", clean)
        self.assertIn("@\u200beveryone", clean)

    def test_14_missing_changelog_handling(self):
        client = _FakeIssueClient()
        res = evaluate_and_sync(
            _base_state(),
            _http_json([_release("v0.42.4", content=None)]),
            lambda _g: {
                "v0.40.6": "9d281ccaba65f2686eb7b0b614ccda72d1116a1b",
                "v0.42.3": "c5003ce63deee71cc6821f338f0d4e1994b3db40",
                "v0.42.4": "1111111111111111111111111111111111111111",
            },
            issue_client=client,
            apply_issues=True,
        )
        self.assertIn("_(No changelog provided in upstream release metadata.)_", res["issue_body"])

    def test_15_existing_integration_in_progress(self):
        state = _base_state()
        state["integration_status"] = "in_progress"
        state["in_progress_target"] = {"version": "v0.42.4", "branch": "upstream/pocketbase-v0.42.4-sync"}
        pr_url = "https://github.com/AbdullahZaher/ruxbase/pull/70"
        client = _FakeIssueClient(pulls=[{
            "head": {"ref": "upstream/pocketbase-v0.42.4-sync"},
            "base": {"ref": "main"},
            "html_url": pr_url,
        }])
        res = evaluate_and_sync(
            state,
            _http_json([_release("v0.42.4")]),
            lambda _g: {
                "v0.40.6": "9d281ccaba65f2686eb7b0b614ccda72d1116a1b",
                "v0.42.3": "c5003ce63deee71cc6821f338f0d4e1994b3db40",
                "v0.42.4": "1111111111111111111111111111111111111111",
            },
            issue_client=client,
            apply_issues=True,
        )
        self.assertEqual(res["status"], "NEW_RELEASE_AVAILABLE")
        self.assertEqual(res["targets"][0]["integration_status"], "in_progress")
        self.assertEqual(res["targets"][0]["pull_request"], pr_url)
        self.assertEqual(res["issue_action"], "created_issue")

    def test_manifest_file_valid(self):
        root = Path(__file__).resolve().parents[1]
        state = load_state(root / "upstream/pocketbase.json")
        self.assertEqual(state["schema_version"], 2)
        self.assertEqual(state["version_policy"], "upstream-aligned-pocketbase")
        self.assertEqual(state["integrated_version"], state["ruxbase_base_version"])
        self.assertRegex(state["published_ruxbase_version"], r"^v\d+\.\d+\.\d+$")
        self.assertIn(state["last_certified_upstream_version"], {None, state["integrated_version"]})
        self.assertIn(state["last_merged_upstream_version"], {state["integrated_version"], "v0.42.3"})

    def test_expected_version_skips_published_maintenance_numbers(self):
        for published, expected in ((None, "v0.42.4"), ("v0.42.3", "v0.42.4"), ("v0.42.4", "v0.42.5"),
                                    ("v0.42.6", "v0.42.7"), ("v0.41.9", "v0.42.4")):
            state = {**_base_state(), "published_ruxbase_version": published,
                     "latest_discovered_upstream_version": "v0.42.4"}
            self.assertEqual(build_version_report(state)["expected_ruxbase_version"], expected, published)

    def test_recorded_baseline_is_reported_for_the_recorded_release(self):
        state = {**_base_state(), "published_ruxbase_version": "v0.42.4", "published_upstream_baseline": "v0.42.3"}
        res = evaluate_and_sync(state, _http_json([_release(state["integrated_version"])]), lambda _g: {tag: entry["commit"] for tag, entry in state["known_tags"].items()},
                                issue_client=_FakeIssueClient(published="v0.42.4"))
        self.assertEqual(res["version_report"]["published_upstream_baseline"], "v0.42.3")

    def test_16_version_alignment_title_indicators_and_no_auto_bump(self):
        state = _base_state()
        state["published_ruxbase_version"] = None
        state["published_upstream_baseline"] = None
        state["last_merged_upstream_version"] = "v0.40.6"
        state["last_certified_upstream_version"] = "v0.42.3"
        state["last_reviewed_upstream_version"] = "v0.42.3"
        client = _FakeIssueClient(published="v0.42.3")
        res = evaluate_and_sync(
            state,
            _http_json([
                _release(
                    "v0.42.4",
                    content="Security fix for CVE-2026-9999 auth bypass; Breaking change removed legacy field.",
                )
            ]),
            lambda _g: {
                "v0.40.6": "9d281ccaba65f2686eb7b0b614ccda72d1116a1b",
                "v0.42.3": "c5003ce63deee71cc6821f338f0d4e1994b3db40",
                "v0.42.4": "1111111111111111111111111111111111111111",
            },
            issue_client=client,
            apply_issues=True,
        )
        self.assertEqual(res["issue_title"], "Upstream Sync: PocketBase v0.42.4 → Ruxbase v0.42.4")
        self.assertEqual(res["latest_discovered_upstream"], "v0.42.4")
        self.assertEqual(res["expected_ruxbase_version"], "v0.42.4")
        self.assertEqual(res["published_ruxbase_version"], "v0.42.3")
        self.assertEqual(res["version_report"]["publication_observation"], "github")
        # the record does not cover the observed release, so its baseline is unknown
        self.assertIsNone(res["version_report"]["published_upstream_baseline"])
        self.assertIsNone(res["version_report"]["recorded_published_ruxbase_version"])
        self.assertIsNone(state["published_ruxbase_version"])
        self.assertIn("cve-2026-9999", res["security_indicators"])
        self.assertIn("auth bypass", res["security_indicators"])
        self.assertIn("breaking change", res["breaking_change_indicators"])
        self.assertEqual(res["sync_lag"]["newer_upstream_releases_pending"], 1)
        self.assertIn("Currently Published Ruxbase Version", res["issue_body"])
        self.assertIn("Synchronization Lag", res["issue_body"])

    def test_redirects_stay_on_https_origin(self):
        handler = SameOriginRedirect()
        request = Request("https://api.github.com/repos/example/project")
        allowed = handler.redirect_request(request, None, 302, "", {}, "https://api.github.com/repositories/123")
        self.assertEqual(allowed.full_url, "https://api.github.com/repositories/123")
        for url in ("http://api.github.com/repositories/123", "https://example.invalid/", "https://api.github.com:8443/"):
            with self.subTest(url=url), self.assertRaises(MonitorError) as ctx:
                handler.redirect_request(request, None, 302, "", {}, url)
            self.assertEqual(ctx.exception.code, "unsafe_redirect")

    def test_non_https_urls_rejected(self):
        for bad_url in ("http://ganigeorgiev.com/test", "file:///etc/passwd", "/relative/path"):
            with self.assertRaises(MonitorError) as ctx:
                default_http_get(bad_url)
            self.assertEqual(ctx.exception.code, "invalid_url_scheme")
        gh = GitHubIssueClient("AbdullahZaher/ruxbase", "tok", api_base="http://127.0.0.1:8080")
        with self.assertRaises(MonitorError) as ctx:
            gh.list_tracking_issues()
        self.assertEqual(ctx.exception.code, "invalid_url_scheme")


if __name__ == "__main__":
    unittest.main()
