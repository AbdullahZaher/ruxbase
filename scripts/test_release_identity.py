"""Release identity guards: canonical repository, named maintainer and signing identity."""

import re
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
CANONICAL = "ruxbase/ruxbase"
LEGACY = "AbdullahZaher/ruxbase"
MAINTAINER = "AbdullahZaher"
WORKFLOW = (ROOT / ".github/workflows/release.yaml").read_text()
SECURITY = (ROOT / ".github/SECURITY.md").read_text()


def preflight_allows(**context):
    """Evaluate the preflight job's own condition against a GitHub context."""
    block = re.search(r"^  preflight:\n    if: >-\n((?:      .*\n)+)", WORKFLOW, re.M).group(1)
    clauses = [clause.strip() for clause in " ".join(block.split()).split("&&")]
    values = {"github.repository": CANONICAL, "github.ref": "refs/heads/main",
              "github.actor": MAINTAINER, "github.triggering_actor": MAINTAINER}
    values.update({"github." + key: value for key, value in context.items()})
    parsed = [re.fullmatch(r"(github\.\w+) == '([^']*)'", clause) for clause in clauses]
    assert all(parsed), f"unsupported condition: {clauses}"
    assert {m.group(1) for m in parsed} == set(values), "a guard clause was added or removed"
    return all(values[m.group(1)] == m.group(2) for m in parsed)


class ReleaseWorkflowGuardTests(unittest.TestCase):
    def test_canonical_maintainer_dispatch_on_main_is_allowed(self):
        self.assertTrue(preflight_allows())

    def test_other_repositories_refs_and_actors_are_rejected(self):
        for context in ({"repository": LEGACY}, {"repository": "someone/ruxbase"}, {"repository": "ruxbase/ruxbase-fork"},
                        {"ref": "refs/heads/develop"}, {"ref": "refs/tags/v0.42.3"},
                        {"actor": "ruxbase"}, {"actor": "someone"}, {"triggering_actor": "someone"}):
            with self.subTest(**context):
                self.assertFalse(preflight_allows(**context))

    def test_the_settings_token_is_read_only_from_the_release_environment(self):
        jobs = re.split(r"(?m)^  (?=[a-z]+:\n)", WORKFLOW.split("\njobs:\n", 1)[1])
        holders = [job for job in jobs if "secrets.RUXBASE_RELEASE_SETTINGS_TOKEN" in job]
        self.assertEqual([job.split(":", 1)[0] for job in holders], ["preflight"])
        self.assertRegex(holders[0], r"(?m)^    environment: release\n")

    def test_publish_still_depends_on_preflight(self):
        self.assertRegex(WORKFLOW, r"(?m)^  publish:\n    needs: preflight\n")


class SigningIdentityTests(unittest.TestCase):
    identity = f"https://github.com/{CANONICAL}/.github/workflows/release.yaml@refs/heads/main"

    def test_documented_identity_is_the_exact_release_workflow_identity(self):
        self.assertIn('identity="https://github.com/$GITHUB_REPOSITORY/.github/workflows/release.yaml@refs/heads/main"', WORKFLOW)
        for text in (SECURITY, (ROOT / ".goreleaser.yaml").read_text()):
            self.assertIn(f"--certificate-identity '{self.identity}'", text)
            self.assertIn("--certificate-oidc-issuer https://token.actions.githubusercontent.com", text)

    def test_no_pattern_or_legacy_identity_is_accepted(self):
        self.assertNotIn("--certificate-identity-regexp", SECURITY)
        self.assertNotIn(LEGACY, SECURITY)


class CertificationGateDefaultTests(unittest.TestCase):
    def test_default_repository_is_canonical(self):
        source = (ROOT / "scripts/agent_certification_gate.py").read_text()
        self.assertIn(f'REPO = os.environ.get("GITHUB_REPOSITORY", "{CANONICAL}")', source)


if __name__ == "__main__":
    unittest.main()
