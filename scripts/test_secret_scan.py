"""The secret scan detects newly committed secrets and never prints them."""

import os
import secrets
import shutil
import string
import subprocess
import tempfile
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
SCAN = ROOT / "scripts/secret_scan.sh"
HAS_GITLEAKS = shutil.which(os.environ.get("GITLEAKS", "gitleaks")) is not None


def random_token(length):
    return "".join(secrets.choice(string.ascii_letters + string.digits) for _ in range(length))


def git(repo, *args):
    identity = ["-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false"]
    return subprocess.run(["git", "-C", repo, *identity, *args], check=True, capture_output=True, text=True).stdout.strip()


@unittest.skipUnless(HAS_GITLEAKS or os.environ.get("REQUIRE_GITLEAKS"), "gitleaks is not installed")
class SecretScanTests(unittest.TestCase):
    def scan(self, name, content):
        with tempfile.TemporaryDirectory() as repo:
            git(repo, "init", "-q")
            git(repo, "commit", "-q", "--allow-empty", "-m", "base")
            base = git(repo, "rev-parse", "HEAD")
            Path(repo, name).write_text(content)
            git(repo, "add", name)
            git(repo, "commit", "-q", "-m", "change")
            return self.run_scan(repo, f"{base}..HEAD")

    def run_scan(self, repo, revisions):
        return subprocess.run(["bash", str(SCAN), revisions], cwd=repo, capture_output=True, text=True,
                              env={**os.environ, "GITLEAKS_CONFIG_FILE": str(ROOT / ".gitleaks.toml")})

    def assert_detected_and_redacted(self, result, secret):
        output = result.stdout + result.stderr
        self.assertEqual(result.returncode, 1, output)
        self.assertNotIn(secret, output)

    def test_a_github_token_is_detected_and_redacted(self):
        token = "ghp_" + random_token(36)
        self.assert_detected_and_redacted(self.scan("config.txt", f"token = {token}\n"), token)

    def test_private_key_material_is_detected_and_redacted(self):
        body = "\n".join(random_token(64) for _ in range(8))
        marker = "PRIVATE " + "KEY-----"
        key = f"-----BEGIN RSA {marker}\n{body}\n-----END RSA {marker}\n"
        self.assert_detected_and_redacted(self.scan("server.pem", key), body.splitlines()[0])

    def test_a_secret_added_by_a_merge_commit_is_detected(self):
        token = "ghp_" + random_token(36)
        with tempfile.TemporaryDirectory() as repo:
            git(repo, "init", "-q", "-b", "main")
            git(repo, "commit", "-q", "--allow-empty", "-m", "base")
            base = git(repo, "rev-parse", "HEAD")
            git(repo, "checkout", "-q", "-b", "side")
            git(repo, "commit", "-q", "--allow-empty", "-m", "side")
            git(repo, "checkout", "-q", "main")
            git(repo, "merge", "-q", "--no-ff", "--no-commit", "side")
            Path(repo, "config.txt").write_text(f"token = {token}\n")
            git(repo, "add", "config.txt")
            git(repo, "commit", "-q", "-m", "merge")
            self.assert_detected_and_redacted(self.run_scan(repo, f"{base}..HEAD"), token)

    def test_an_inline_allow_comment_or_a_binary_attribute_does_not_hide_a_secret(self):
        token = "ghp_" + random_token(36)
        self.assert_detected_and_redacted(self.scan("config.txt", f"token = {token} # gitleaks:allow\n"), token)
        self.assert_detected_and_redacted(self.scan("blob.dat", f"\0\ntoken = {token}\n"), token)

    def test_a_private_key_in_the_app_token_test_is_still_detected(self):
        body = "\n".join(random_token(64) for _ in range(8))
        marker = "PRIVATE " + "KEY-----"
        with tempfile.TemporaryDirectory() as repo:
            git(repo, "init", "-q")
            git(repo, "commit", "-q", "--allow-empty", "-m", "base")
            Path(repo, "scripts").mkdir()
            Path(repo, "scripts/test_github_app_token.py").write_text(f"-----BEGIN RSA {marker}\n{body}\n-----END RSA {marker}\n")
            git(repo, "add", "scripts")
            git(repo, "commit", "-q", "-m", "change")
            self.assert_detected_and_redacted(self.run_scan(repo, "HEAD~1..HEAD"), body.splitlines()[0])

    def test_an_invalid_range_is_an_error(self):
        result = self.run_scan(ROOT, "0000000000000000000000000000000000000000..HEAD")
        self.assertEqual(result.returncode, 2, result.stdout + result.stderr)

    def test_an_ordinary_change_passes(self):
        result = self.scan("notes.md", "Set DATABASE_URL before starting the server.\n")
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)

    def test_a_missing_range_is_an_error(self):
        result = subprocess.run(["bash", str(SCAN)], cwd=ROOT, capture_output=True, text=True)
        self.assertEqual(result.returncode, 2)


if __name__ == "__main__":
    unittest.main()
