#!/usr/bin/env python3
"""Build a local, manifest-labelled image and verify OCI and runtime versions (never push)."""

import argparse
import json
import os
import subprocess
from pathlib import Path

from version_alignment_gate import expected_candidate_version, git, require, validate_repo_alignment


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("image", help="Local image tag to build and inspect")
    args = parser.parse_args()
    root = Path(__file__).resolve().parent.parent
    os.chdir(root)
    manifest = validate_repo_alignment(root)
    version = expected_candidate_version(manifest)
    labels = {
        "org.opencontainers.image.version": ("VERSION", version),
        "org.opencontainers.image.revision": ("RUXBASE_SOURCE_REVISION", git(root, "rev-parse", "HEAD")),
        "io.ruxbase.base-version": ("RUXBASE_BASE_VERSION", manifest["ruxbase_base_version"]),
        "io.ruxbase.maintenance-revision": ("RUXBASE_MAINTENANCE_REVISION", str(manifest["ruxbase_maintenance_revision"])),
        "io.ruxbase.upstream.pocketbase.version": ("RUXBASE_UPSTREAM_VERSION", manifest["integrated_version"]),
    }
    build_args = [arg for name, value in labels.values() for arg in ("--build-arg", f"{name}={value}")]
    subprocess.run(["docker", "build", *build_args, "-t", args.image, "."], check=True)
    actual = json.loads(subprocess.check_output(["docker", "image", "inspect", "--format", "{{json .Config.Labels}}", args.image], text=True))
    require(all(actual.get(key) == value for key, (_, value) in labels.items()), "OCI version labels disagree with the manifest")
    server = json.loads(subprocess.check_output(["docker", "run", "--rm", "--network=none", args.image, "version", "--json"], text=True))
    require(server["version"] == version and server["upstreamIntegratedCommit"] == manifest["integrated_commit"], "OCI server runtime version mismatch")
    importer = subprocess.check_output(["docker", "run", "--rm", "--network=none", "--entrypoint", "ruxbase-import", args.image, "--version"], text=True)
    require(importer.strip() == f"ruxbase-import {version} (base={manifest['ruxbase_base_version']}, upstream={manifest['integrated_version']})", "OCI importer runtime version mismatch")
    print("OCI version metadata: PASS")


if __name__ == "__main__":
    main()
