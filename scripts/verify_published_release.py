#!/usr/bin/env python3
"""Verify a published release. Read-only: nothing is built, uploaded or edited."""

import argparse
import hashlib
import json
import subprocess
import sys
import tempfile
import time
from pathlib import Path

from verify_release_assets import verify_assets

ATTEMPTS = 20
DELAY_SECONDS = 15
# GitHub creates the release attestation shortly after publication.
NOT_YET_ATTESTED = "no attestations"
ISSUER = "https://token.actions.githubusercontent.com"
METADATA = {"checksums.txt", "checksums.txt.sigstore.json",
            "release-provenance.json", "release-provenance.json.sigstore.json"}
# the archives .goreleaser.yaml builds
SERVER_PLATFORMS = ("linux_amd64", "linux_arm64", "linux_armv7", "linux_ppc64le", "linux_s390x",
                    "darwin_amd64", "darwin_arm64", "windows_amd64", "windows_arm64")
IMPORT_PLATFORMS = ("linux_amd64", "linux_arm64", "darwin_amd64", "darwin_arm64", "windows_amd64", "windows_arm64")


def execute(command):
    return subprocess.run(command, capture_output=True, text=True, timeout=900)


def require(condition, message):
    if not condition:
        raise ValueError(message)


def checked(run, command):
    result = run(command)
    require(result.returncode == 0, f"{' '.join(command[:4])} failed: {result.stderr.strip()}")
    return result.stdout


def verify_attestation(run, command, sleep=time.sleep):
    for attempt in range(1, ATTEMPTS + 1):
        result = run(command)
        if result.returncode == 0:
            return
        if NOT_YET_ATTESTED not in result.stderr or attempt == ATTEMPTS:
            break
        sleep(DELAY_SECONDS)
    raise ValueError(f"{' '.join(command[:4])} failed: {result.stderr.strip()}")


def expected_archives(tag):
    version = tag.removeprefix("v")
    return ([f"ruxbase_{version}_{platform}.zip" for platform in SERVER_PLATFORMS]
            + [f"ruxbase-import_{version}_{platform}.zip" for platform in IMPORT_PLATFORMS])


def verify_checksums(directory, tag):
    listed = {}
    for line in (directory / "checksums.txt").read_text().splitlines():
        digest, name = line.split()
        listed[name] = digest
    expected = {name + suffix for name in expected_archives(tag) for suffix in ("", ".sbom.json")}
    require(set(listed) == expected, "signed checksums do not list the expected archives and SBOMs")
    present = {path.name for path in directory.iterdir()}
    require(present == set(listed) | METADATA, "release assets differ from the signed checksums")
    for name, digest in listed.items():
        require(hashlib.sha256((directory / name).read_bytes()).hexdigest() == digest,
                f"checksum mismatch: {name}")


def verify_release(run, tag, repository, directory, sleep=time.sleep):
    def api(path):
        return json.loads(checked(run, ["gh", "api", f"repos/{repository}/{path}"]))

    release = api(f"releases/tags/{tag}")
    require(release["tag_name"] == tag and release["draft"] is False and release.get("immutable") is True,
            "release is not a published immutable release")
    checked(run, ["gh", "release", "download", tag, "--repo", repository, "--dir", str(directory)])
    files = sorted(directory.iterdir())
    verify_assets([release["assets"]], files)
    verify_checksums(directory, tag)

    identity = f"https://github.com/{repository}/.github/workflows/release.yaml@refs/heads/main"
    for name in ("checksums.txt", "release-provenance.json"):
        checked(run, ["cosign", "verify-blob", "--bundle", str(directory / f"{name}.sigstore.json"),
                      "--certificate-identity", identity, "--certificate-oidc-issuer", ISSUER,
                      str(directory / name)])

    provenance = json.loads((directory / "release-provenance.json").read_text())
    ref = api(f"git/ref/tags/{tag}")["object"]
    require(ref["type"] == "tag", "release tag is not annotated")
    commit = api(f"git/tags/{ref['sha']}")["object"]["sha"]
    require((provenance["tag"], provenance["tag_object"], provenance["commit"]) == (tag, ref["sha"], commit),
            "signed provenance does not match the release tag")

    verify_attestation(run, ["gh", "release", "verify", tag, "--repo", repository], sleep)
    for path in files:
        verify_attestation(run, ["gh", "release", "verify-asset", tag, str(path), "--repo", repository], sleep)
    return len(files)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("tag")
    parser.add_argument("--repository", default="ruxbase/ruxbase")
    args = parser.parse_args()
    with tempfile.TemporaryDirectory() as directory:
        try:
            count = verify_release(execute, args.tag, args.repository, Path(directory))
        except (ValueError, OSError, KeyError, TypeError, subprocess.SubprocessError) as exc:
            sys.exit(f"Published release verification failed: {exc}")
    print(f"Verified published release {args.tag}: {count} assets")


if __name__ == "__main__":
    main()
