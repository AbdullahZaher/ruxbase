import os
import pathlib
import subprocess
import tempfile
import unittest

RUNNER = pathlib.Path(__file__).with_name("audit10-vps-diagnostics.sh").resolve()
SHA = "a" * 40


class RunnerSafetyTest(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.root = pathlib.Path(self.tmp.name)
        self.bin = self.root / "bin"
        self.bin.mkdir()
        self.log = self.root / "docker.log"
        self.command("git", """
case "$*" in
  'rev-parse --show-toplevel') printf '%s\n' "$HOME" ;;
  'rev-parse HEAD') printf '%s\n' "$MOCK_SHA" ;;
  'status --porcelain --untracked-files=all') [ "$MOCK_GIT_FAIL" != 1 ] || exit 1 ;;
  cat-file*|merge-base*) exit 0 ;;
  *) exit 91 ;;
esac
""")
        self.command("docker", """
printf '%s\n' "$*" >> "$HOME/docker.log"
case "$*" in
  'context show') echo default ;;
  context\ inspect*) echo unix:///var/run/docker.sock ;;
  info*) echo 2 ;;
  'ps -q')
    case "$MOCK_DOCKER" in
      fail) exit 1 ;;
      busy) echo other-container ;;
      *) exit 91 ;;
    esac ;;
  *) exit 92 ;;
esac
""")
        self.command("id", "echo 1000")
        self.command("uname", 'case "$1" in -s) echo Linux ;; -m) echo x86_64 ;; esac')
        for tool in ("go", "jq"):
            self.command(tool, "exit 99")

    def command(self, name, body):
        path = self.bin / name
        path.write_text("#!/bin/bash\n" + body)
        path.chmod(0o700)

    def run_blocked(self, git_fail, docker_mode, message):
        env = {**os.environ, "HOME": str(self.root), "PATH": str(self.bin) + ":" + os.environ["PATH"],
               "MOCK_SHA": SHA, "MOCK_GIT_FAIL": git_fail, "MOCK_DOCKER": docker_mode,
               "AUDIT10_DISPOSABLE_HOST": "YES", "AUDIT10_PROFILE": "preflight"}
        env.pop("DOCKER_HOST", None)
        env.pop("DOCKER_CONTEXT", None)
        result = subprocess.run(["bash", str(RUNNER), SHA, "17"], env=env, capture_output=True, text=True)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn(message, result.stderr)
        self.assertNotIn("run ", self.log.read_text() if self.log.exists() else "")

    def test_failed_docker_inspection_blocks(self):
        self.run_blocked("0", "fail", "cannot inspect running containers")

    def test_busy_docker_blocks(self):
        self.run_blocked("0", "busy", "other running containers detected")

    def test_failed_git_inspection_blocks(self):
        self.run_blocked("1", "fail", "cannot inspect checkout")


if __name__ == "__main__":
    unittest.main()
