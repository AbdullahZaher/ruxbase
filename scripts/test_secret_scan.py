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
            return subprocess.run(["bash", str(SCAN), f"{base}..HEAD"], cwd=repo, capture_output=True, text=True,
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

    def test_an_ordinary_change_passes(self):
        result = self.scan("notes.md", "Set DATABASE_URL before starting the server.\n")
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)

    def test_a_missing_range_is_an_error(self):
        result = subprocess.run(["bash", str(SCAN)], cwd=ROOT, capture_output=True, text=True)
        self.assertEqual(result.returncode, 2)


if __name__ == "__main__":
    unittest.main()
