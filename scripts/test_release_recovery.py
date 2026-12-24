"""Regressions from the v0.43.1 publication: a delayed release attestation and a rerun after publishing."""

import hashlib
import json
import re
import subprocess
import tempfile
import unittest
from pathlib import Path

from release_state import release_state
from verify_published_release import ATTEMPTS, expected_archives, verify_attestation, verify_release

ROOT = Path(__file__).resolve().parent.parent
WORKFLOW = (ROOT / ".github/workflows/release.yaml").read_text()
TAG = "v9.9.9"
REPO = "ruxbase/ruxbase"
DELAYED = f"no attestations for tag {TAG} (sha1:abc)"


def jobs():
    parts = re.split(r"(?m)^  (?=[a-z]+:\n)", WORKFLOW.split("\njobs:\n", 1)[1])
    return {part.split(":", 1)[0]: part for part in parts if part}


def steps(job):
    return re.split(r"(?m)^      - ", job)[1:]


def done(command, code=0, out="", err=""):
    return subprocess.CompletedProcess(command, code, out, err)


class ReleaseStateTests(unittest.TestCase):
    def release(self, **fields):
        return {"tag_name": TAG, "draft": False, "immutable": True, **fields}

    def test_no_release_for_the_tag_means_publish(self):
        self.assertEqual(release_state([[self.release(tag_name="v1.0.0")], []], TAG), "publish")

    def test_a_published_release_means_verify_only(self):
        self.assertEqual(release_state([[], [self.release()]], TAG), "verify")

    def test_a_draft_stops_before_anything_is_built(self):
        with self.assertRaisesRegex(ValueError, "draft"):
            release_state([[self.release(draft=True, immutable=False)]], TAG)

    def test_a_mutable_or_duplicated_release_is_refused(self):
        with self.assertRaisesRegex(ValueError, "immutable"):
            release_state([[self.release(immutable=False)]], TAG)
        with self.assertRaisesRegex(ValueError, "more than one"):
            release_state([[self.release(), self.release(draft=True)]], TAG)


class AttestationRetryTests(unittest.TestCase):
    def runner(self, results):
        calls, waits = [], []

        def run(command):
            calls.append(command)
            code, err = results[min(len(calls), len(results)) - 1]
            return done(command, code, err=err)
        return run, calls, waits

    def test_a_delayed_attestation_is_retried_until_it_exists(self):
        run, calls, waits = self.runner([(1, DELAYED), (1, DELAYED), (0, "")])
        verify_attestation(run, ["gh", "release", "verify", TAG], sleep=waits.append)
        self.assertEqual((len(calls), len(waits)), (3, 2))

    def test_retries_are_bounded(self):
        run, calls, waits = self.runner([(1, DELAYED)])
        with self.assertRaisesRegex(ValueError, "no attestations"):
            verify_attestation(run, ["gh", "release", "verify", TAG], sleep=waits.append)
        self.assertEqual((len(calls), len(waits)), (ATTEMPTS, ATTEMPTS - 1))

    def test_a_failed_verification_is_not_retried(self):
        run, calls, waits = self.runner([(1, "verification failed: digest mismatch")])
        with self.assertRaisesRegex(ValueError, "digest mismatch"):
            verify_attestation(run, ["gh", "release", "verify", TAG], sleep=waits.append)
        self.assertEqual((len(calls), waits), (1, []))


class FakeGitHub:
    """A published release served through the commands the verifier runs."""

    def __init__(self):
        files = {name + suffix: (name + suffix).encode()
                 for name in expected_archives(TAG) for suffix in ("", ".sbom.json")}
        self.files = dict(files)
        self.files["checksums.txt"] = "".join(
            f"{hashlib.sha256(data).hexdigest()}  {name}\n" for name, data in files.items()).encode()
        self.files["checksums.txt.sigstore.json"] = b"{}"
        self.files["release-provenance.json"] = json.dumps(
            {"tag": TAG, "commit": "c" * 40, "tag_object": "t" * 40}).encode()
        self.files["release-provenance.json.sigstore.json"] = b"{}"
        self.release = {"tag_name": TAG, "draft": False, "immutable": True, "assets": [
            {"name": name, "state": "uploaded", "digest": "sha256:" + hashlib.sha256(data).hexdigest()}
            for name, data in self.files.items()]}
        self.served = dict(self.files)
        self.commands = []

    def drop(self, name):
        del self.served[name]
        self.served["checksums.txt"] = b"".join(
            line for line in self.served["checksums.txt"].splitlines(True) if line.split()[1].decode() != name)
        self.release["assets"] = [asset for asset in self.release["assets"] if asset["name"] != name]
        for asset in self.release["assets"]:
            asset["digest"] = "sha256:" + hashlib.sha256(self.served[asset["name"]]).hexdigest()

    def __call__(self, command):
        self.commands.append(command)
        if command[:2] == ["gh", "api"]:
            path = command[2]
            if path.endswith(f"releases/tags/{TAG}"):
                return done(command, out=json.dumps(self.release))
            if path.endswith(f"git/ref/tags/{TAG}"):
                return done(command, out=json.dumps({"object": {"type": "tag", "sha": "t" * 40}}))
            return done(command, out=json.dumps({"object": {"sha": "c" * 40}}))
        if command[:3] == ["gh", "release", "download"]:
            directory = Path(command[command.index("--dir") + 1])
            for name, data in self.served.items():
                (directory / name).write_bytes(data)
        return done(command)


class VerificationOnlyTests(unittest.TestCase):
    def verify(self, github):
        with tempfile.TemporaryDirectory() as directory:
            verify_release(github, TAG, REPO, Path(directory), sleep=lambda _: None)

    def test_a_published_release_verifies_without_changing_it(self):
        github = FakeGitHub()
        self.verify(github)
        verbs = {" ".join(command[:3]) for command in github.commands if command[:2] == ["gh", "release"]}
        self.assertEqual(verbs, {"gh release download", "gh release verify", "gh release verify-asset"})
        self.assertFalse([c for c in github.commands if "--method" in c or "-X" in c or "-f" in c])
        self.assertEqual(sum(c[:2] == ["cosign", "verify-blob"] for c in github.commands), 2)
        self.assertEqual(sum(c[:3] == ["gh", "release", "verify-asset"] for c in github.commands), len(github.files))

    def test_an_altered_download_is_rejected(self):
        github = FakeGitHub()
        github.served["ruxbase_9.9.9_linux_amd64.zip"] = b"other"
        with self.assertRaises(ValueError):
            self.verify(github)

    def test_signed_checksums_without_every_platform_are_rejected(self):
        for missing in ("ruxbase_9.9.9_windows_arm64.zip", "ruxbase_9.9.9_linux_s390x.zip.sbom.json"):
            github = FakeGitHub()
            github.drop(missing)
            with self.subTest(missing), self.assertRaisesRegex(ValueError, "expected"):
                self.verify(github)

    def test_the_archive_set_matches_the_build_configuration(self):
        names = expected_archives("v0.43.1")
        self.assertEqual((len(names), len([n for n in names if n.startswith("ruxbase-import_")])), (15, 6))
        self.assertIn("ruxbase_0.43.1_linux_armv7.zip", names)

    def test_a_failed_signature_is_rejected_and_the_identity_is_pinned(self):
        github = FakeGitHub()
        self.verify(github)
        identity = f"https://github.com/{REPO}/.github/workflows/release.yaml@refs/heads/main"
        for command in (c for c in github.commands if c[0] == "cosign"):
            self.assertEqual(command[command.index("--certificate-identity") + 1], identity)
            self.assertEqual(command[command.index("--certificate-oidc-issuer") + 1],
                             "https://token.actions.githubusercontent.com")

        def unsigned(command):
            if command[0] == "cosign":
                return done(command, 1, err="no matching signatures")
            return github(command)
        with self.assertRaisesRegex(ValueError, "cosign"), tempfile.TemporaryDirectory() as directory:
            verify_release(unsigned, TAG, REPO, Path(directory), sleep=lambda _: None)

    def test_a_draft_or_mutable_release_is_rejected(self):
        for field, value in (("draft", True), ("immutable", False)):
            github = FakeGitHub()
            github.release[field] = value
            with self.subTest(field), self.assertRaisesRegex(ValueError, "immutable"):
                self.verify(github)

    def test_an_asset_outside_the_checksums_is_rejected(self):
        github = FakeGitHub()
        github.served["extra.bin"] = b"x"
        github.release["assets"].append({"name": "extra.bin", "state": "uploaded",
                                         "digest": "sha256:" + hashlib.sha256(b"x").hexdigest()})
        with self.assertRaisesRegex(ValueError, "checksums"):
            self.verify(github)

    def test_provenance_for_another_commit_is_rejected(self):
        github = FakeGitHub()
        original = github.__call__

        def moved(command):
            if command[:2] == ["gh", "api"] and "git/tags/" in command[2]:
                return done(command, out=json.dumps({"object": {"sha": "d" * 40}}))
            return original(command)
        with self.assertRaisesRegex(ValueError, "provenance"):
            with tempfile.TemporaryDirectory() as directory:
                verify_release(moved, TAG, REPO, Path(directory), sleep=lambda _: None)


class WorkflowTests(unittest.TestCase):
    def test_an_existing_release_is_detected_before_any_build_or_upload(self):
        publish = steps(jobs()["publish"])
        check = next(i for i, step in enumerate(publish) if "release_state.py" in step)
        first_build = next(i for i, step in enumerate(publish)
                           if re.search(r"go build|goreleaser|gh release upload|setup-go", step))
        self.assertLess(check, first_build)
        for step in publish[check + 1:]:
            self.assertIn("if: steps.state.outputs.mode == 'publish'", step)

    def test_preflight_skips_the_publication_gate_for_a_published_release(self):
        preflight = jobs()["preflight"]
        self.assertIn("release_state.py", preflight)
        gate = next(step for step in steps(preflight) if "release_publication_gate.py" in step)
        self.assertIn("if: steps.state.outputs.mode == 'publish'", gate)
        self.assertIn("if: needs.preflight.outputs.mode == 'publish'", jobs()["publish"])
        self.assertNotIn("|| true", WORKFLOW)
        self.assertNotIn("continue-on-error", WORKFLOW)

    def test_verification_is_a_separate_read_only_job(self):
        verify = jobs()["verify"]
        self.assertIn("needs: [preflight, publish]", verify)
        self.assertIn("needs.preflight.result == 'success'", verify)
        self.assertIn("needs.publish.result == 'skipped'", verify)
        self.assertIn("    permissions:\n      contents: read\n    steps:", verify)
        self.assertIn("verify_published_release.py", verify)
        self.assertNotIn("contents: write", verify)
        self.assertNotIn("id-token", verify)
        self.assertNotRegex(verify, r"goreleaser|gh release (upload|edit|create|delete)")
        self.assertNotIn("gh release verify", jobs()["publish"])


if __name__ == "__main__":
    unittest.main()
