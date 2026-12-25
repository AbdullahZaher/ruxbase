#!/usr/bin/env python3
"""Verify version authority, ledger, dashboard and binary identity; never authorize publication."""

from __future__ import annotations

import argparse
from collections import Counter
import hashlib
import json
import re
import subprocess
import sys
import tempfile
import urllib.request
from pathlib import Path

BASE_TAG_RE = re.compile(r"v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)")
# The "-rN" maintenance form of ADR-0002 is withdrawn: it was never published and ranks below vX.Y.Z.
WITHDRAWN_TAG_RE = re.compile(BASE_TAG_RE.pattern + r"-r[0-9]+")
HEX40_RE = re.compile(r"[0-9a-f]{40}")
UPSTREAM_GIT = "https://ganigeorgiev.com/git/pocketbase/pocketbase"
UPSTREAM_MODULE = "ganigeorgiev.com/pocketbase/pocketbase"
# Used only while UPSTREAM_GIT is unavailable, see verify_official_range.
UPSTREAM_OBJECT_MIRROR = "https://github.com/pocketbase/pocketbase"
MODULE_PROXY = "https://proxy.golang.org"
# Commits of two releases that were cloned from UPSTREAM_GIT while it was up and
# that the mirror never received (upstream/evidence/v0.43.3-provenance.md).
# No other version may be added without a new owner decision.
PRESERVED_OBJECTS = {
    "bundle": Path(__file__).resolve().parent.parent / "upstream/objects/pocketbase-v0.43.1-v0.43.3.bundle",
    "sha256": "226f5a704601f85aa08a121ca8bce8b8fcc26ee1a2259d3c081ebe9c328db32f",
    "prerequisite": "8e44a21343687c926bc03aadf19e64cf2065ad5d",
    "tags": {"v0.43.2": "e8c0117a0cd66d425b7a3d29764fa0ca3c550c6a",
             "v0.43.3": "4149fda8c52905f09fdfc8e8265aa56c3f057016"},
}
ARCHIVE_TAGS = {"v1.0.0", "v1.1.0"}
CLASSIFICATIONS = {
    "DIRECT_IMPORT", "ADAPTED_IMPORT", "NOT_APPLICABLE", "DEPENDENCY_UPDATE",
    "ARCHITECTURALLY_INCOMPATIBLE", "SUPERSEDED", "SQLITE_SPECIFIC",
}


class VersionAlignmentError(ValueError):
    """Version evidence failed a required check."""


def require(condition, message):
    if not condition:
        raise VersionAlignmentError(message)


def git(root, *args):
    return subprocess.check_output(["git", "-C", str(root), *args], text=True, timeout=120).strip()


def release_order(tag):
    return tuple(int(part) for part in BASE_TAG_RE.fullmatch(tag).groups())


def display_version(base, revision):
    """The baseline with its patch raised by the maintenance revision."""
    match = BASE_TAG_RE.fullmatch(base)
    require(match is not None, f"invalid stable upstream version: {base!r}")
    major, minor, patch = (int(part) for part in match.groups())
    return f"v{major}.{minor}.{patch + revision}"


def expected_candidate_version(manifest):
    display = manifest["ruxbase_display_version"]
    status = manifest["release_qualification_status"]
    if status == "qualified_for_release" or (status == "published" and manifest["published_ruxbase_version"] == display):
        return display
    return f"{display}-dev"


def module_origin(tag):
    """The Go module proxy's record of where it read the upstream tag from."""
    with urllib.request.urlopen(f"{MODULE_PROXY}/{UPSTREAM_MODULE}/@v/{tag}.info", timeout=60) as response:
        return json.loads(response.read(65536))


def fetch_upstream(repository, depth, refspecs):
    """Fetch into a new temporary bare repository and return its directory handle."""
    tmp = tempfile.TemporaryDirectory(prefix="ruxbase-upstream-")
    try:
        git(tmp.name, "init", "--bare", "--quiet")
        git(tmp.name, "-c", "http.followRedirects=false", "-c", "fetch.fsckObjects=true",
            "fetch", "--quiet", "--no-tags", f"--depth={depth}", repository, *refspecs)
    except BaseException:
        tmp.cleanup()
        raise
    return tmp


def is_listable(repository):
    """Whether the endpoint answers at all, as opposed to lacking what was asked for."""
    try:
        subprocess.run(["git", "-c", "http.followRedirects=false", "ls-remote", repository],
                       check=True, capture_output=True, timeout=120)
    except (subprocess.CalledProcessError, subprocess.TimeoutExpired):
        return False
    return True


def fetch_with_preserved(mirror, depth, manifest, preserved):
    """Fetch the older history from the mirror and the target from the preserved bundle."""
    baseline, target = manifest["ancestry_baseline_version"], manifest["integrated_version"]
    bundle = Path(preserved["bundle"])
    require(hashlib.sha256(bundle.read_bytes()).hexdigest() == preserved["sha256"], "preserved bundle differs from its pinned hash")
    tmp = fetch_upstream(mirror, depth, [f"{manifest['known_tags'][baseline]['commit']}:refs/tags/{baseline}",
                                         f"{preserved['prerequisite']}:refs/preserved/prerequisite"])
    try:
        git(tmp.name, "-c", "fetch.fsckObjects=true", "fetch", "--quiet", "--no-tags", str(bundle),
            f"refs/tags/{target}:refs/tags/{target}")
    except BaseException:
        tmp.cleanup()
        raise
    return tmp


def verify_official_range(manifest, commits, *, canonical=UPSTREAM_GIT, mirror=UPSTREAM_OBJECT_MIRROR, origin=module_origin,
                          preserved=PRESERVED_OBJECTS):
    """Verify the pinned tags and the complete commit range. Never update local tags.

    The official endpoint is authoritative: whatever it answers is what counts.
    Only when it cannot even be listed, each pinned commit must be attested for
    its tag by the Go module proxy, as read from that same endpoint, and the
    content-addressed objects are fetched by commit ID from the mirror. The
    fallback cannot see a tag moved upstream after the proxy recorded it.
    If the mirror lacks the target commit and it is one of PRESERVED_OBJECTS,
    that commit and its history come from the pinned bundle in this repository.
    """
    target = manifest["integrated_version"]
    baseline = manifest["ancestry_baseline_version"]
    tags = [baseline, target]
    # Include one generation beyond the claimed range. Reject a truncated
    # range rather than trusting an incomplete list from a shallow checkout.
    depth = len(commits) + 2
    source = "canonical"
    try:
        fetched = fetch_upstream(canonical, depth, [f"refs/tags/{tag}:refs/tags/{tag}" for tag in set(tags)])
    except (subprocess.CalledProcessError, subprocess.TimeoutExpired):
        if is_listable(canonical):
            raise
        source = "module-proxy"
        print(f"Version alignment: {canonical} is unavailable, using the Go module proxy attestation", file=sys.stderr)
        for tag in tags:
            expected = {"VCS": "git", "URL": UPSTREAM_GIT, "Ref": f"refs/tags/{tag}", "Hash": manifest["known_tags"][tag]["commit"]}
            record = origin(tag)
            require(isinstance(record, dict) and record.get("Version") == tag and record.get("Origin") == expected,
                    f"the Go module proxy does not attest the pinned {tag} commit")
        try:
            fetched = fetch_upstream(mirror, depth, [f"{manifest['known_tags'][tag]['commit']}:refs/tags/{tag}" for tag in set(tags)])
        except subprocess.CalledProcessError:
            if preserved["tags"].get(target) != manifest["known_tags"][target]["commit"]:
                raise
            source = "module-proxy+preserved-objects"
            print(f"Version alignment: {mirror} lacks {target}, using the preserved bundle", file=sys.stderr)
            fetched = fetch_with_preserved(mirror, depth, manifest, preserved)

    with fetched as tmp:
        for tag in tags:
            ref = f"refs/tags/{tag}"
            identity = manifest["known_tags"][tag]
            require(git(tmp, "rev-parse", f"{ref}^{{commit}}") == identity["commit"], f"official {tag} commit mismatch")
            require(git(tmp, "rev-parse", f"{ref}^{{tree}}") == identity["tree"], f"official {tag} tree mismatch")
        start, end = (f"refs/tags/{tag}^{{commit}}" for tag in (baseline, target))
        git(tmp, "merge-base", "--is-ancestor", start, end)
        expected = set(git(tmp, "rev-list", f"{start}..{end}").splitlines())
        shallow = Path(tmp) / "shallow"
        require(not shallow.is_file() or not (expected & set(shallow.read_text().splitlines())),
                "official upstream range was truncated by a shallow boundary")
        require(commits == expected, "ledger does not classify the complete official upstream range")
    return source


def validate_repo_alignment(root, *, verify_upstream=False, release_tag=None):
    def read_json(path):
        return json.loads(path.read_text(encoding="utf-8"))

    manifest = read_json(root / "upstream/pocketbase.json")
    require(manifest["schema_version"] == 2 and manifest["version_policy"] == "upstream-aligned-pocketbase", "invalid version authority")
    require(manifest["git_url"] == UPSTREAM_GIT, "unexpected upstream Git endpoint")
    base = manifest["ruxbase_base_version"]
    integrated = manifest["integrated_version"]
    baseline = manifest["ancestry_baseline_version"]
    display = manifest["ruxbase_display_version"]
    revision = manifest["ruxbase_maintenance_revision"]
    status = manifest["release_qualification_status"]
    published = manifest["published_ruxbase_version"]
    published_base = manifest["published_upstream_baseline"]
    reviewed = manifest["last_reviewed_upstream_version"]
    certified = manifest["last_certified_upstream_version"]
    merged = manifest["last_merged_upstream_version"]
    discovered = manifest["latest_discovered_upstream_version"]
    require(status in {"candidate_pending_human_approval", "merged_pending_release_authorization", "qualified_for_release", "published"}, "invalid release_qualification_status")
    require(type(revision) is int and revision >= 0, "invalid ruxbase_maintenance_revision")
    require(base == integrated, "ruxbase_base_version must match integrated_version")
    require(display == display_version(base, revision), "ruxbase_display_version disagrees with base and revision")

    def semver(value):
        match = BASE_TAG_RE.fullmatch(value or "")
        require(match is not None, f"invalid stable upstream version: {value!r}")
        return tuple(int(part) for part in match.groups())

    require(semver(baseline) <= semver(integrated) <= semver(discovered), "invalid baseline/integrated/discovered ordering")
    require(semver(merged) <= semver(reviewed) <= semver(integrated), "invalid merged/reviewed/integrated ordering")
    if certified is not None:
        require(semver(merged) <= semver(certified) <= semver(reviewed), "invalid merged/certified/reviewed ordering")
    for field in ("upstream_under_evaluation", "in_progress_target", "current_synchronization_target"):
        if manifest[field] is not None:
            semver(manifest[field])
    require(manifest["integration_status"] in {"idle", "in_progress"}
            and (manifest["integration_status"] == "in_progress") == (manifest["in_progress_target"] is not None),
            "integration_status and in_progress_target disagree")
    require((published is None) == (published_base is None), "published version and upstream baseline must be recorded together")
    if published is not None:
        require(BASE_TAG_RE.fullmatch(published) and published not in ARCHIVE_TAGS
                and semver(published_base)[:2] == semver(published)[:2] and semver(published_base) <= semver(published),
                "published identity must match published upstream baseline and cannot be a historical archive tag")
        require(semver(published_base) <= semver(merged), "published upstream baseline cannot exceed merged upstream")
        # The number no longer tells the baseline, so the record must agree with the notes of that release.
        published_notes = root / f"docs/releases/{published}.md"
        require(published_notes.is_file() and f"**Qualified PocketBase Upstream Baseline:** `{published_base}`"
                in published_notes.read_text(encoding="utf-8"),
                "published upstream baseline disagrees with the release notes of the published version")
    if status == "published":
        require(published == display and published_base == base and merged == certified == integrated, "published status requires matching published, certified and merged identity")

    known = manifest["known_tags"]
    for tag in (baseline, integrated):
        entry = known[tag]
        require(all(HEX40_RE.fullmatch(entry[key]) for key in ("commit", "tree")), f"invalid immutable identity for {tag}")
    identity = {"commit": manifest["integrated_commit"], "tree": manifest["integrated_tree"]}
    require(known[integrated] == identity and known[baseline]["commit"] == manifest["ancestry_baseline_commit"], "known tags do not match integrated or baseline identity")
    lock = read_json(root / "UPSTREAM.lock.json")["upstream"]
    for key, value in {
        "git_url": UPSTREAM_GIT, "reference_version": integrated, "reference_commit": identity["commit"],
        "reference_tree": identity["tree"], "last_integrated_commit": identity["commit"],
        "ancestry_baseline_version": baseline, "ancestry_baseline_commit": known[baseline]["commit"],
    }.items():
        require(lock[key] == value, f"UPSTREAM.lock.json {key} mismatch")

    ledger_path = (root / manifest["ledger_path"]).resolve()
    require(ledger_path.is_relative_to((root / "upstream/ledger").resolve()), "ledger must be under upstream/ledger")
    ledger = read_json(ledger_path)
    require(ledger["target_release"] == integrated and ledger["target_commit"] == identity["commit"]
            and ledger["baseline_release"] == baseline and ledger["baseline_commit"] == known[baseline]["commit"],
            "ledger does not match baseline or target identity")
    releases = {entry["tag"]: {"commit": entry["commit"], "tree": entry["tree"]} for entry in ledger["releases_covered"]}
    require(all(releases.get(tag) == known[tag] for tag in (baseline, integrated)), "ledger release commit/tree mismatch")
    rows = ledger["commits"]
    commits = set()
    summary = Counter()
    for i, row in enumerate(rows, 1):
        sha, classification = row["upstream_commit"], row["classification"]
        require(row["index"] == i and HEX40_RE.fullmatch(sha) and sha not in commits, f"invalid or duplicate ledger entry {i}")
        require(classification in CLASSIFICATIONS and row["rationale"].strip(), f"unresolved ledger classification {sha}")
        commits.add(sha)
        summary[classification] += 1
    require(ledger["total_upstream_commits"] == len(commits) and ledger["classification_summary"] == dict(summary), "ledger counts are incomplete or inconsistent")

    require((root / f"tests/golden/pocketbase-{integrated}-tests.txt").is_file(), "missing golden parity suite")
    require(f"PocketBase {integrated} REST API" in (root / "docs/COMPATIBILITY.md").read_text(encoding="utf-8"), "compatibility baseline mismatch")
    runtime = expected_candidate_version(manifest)
    # Match the complete label so vX.Y.Z cannot pass with a stale vX.Y.Z-dev bundle.
    bundles = sorted((root / "ui/dist/assets").glob("index-*.js"))
    labels = [label for bundle in bundles for label in re.findall(r"label:[`\"']ruxbase ([^`\"']+)[`\"']", bundle.read_text(encoding="utf-8"))]
    require(labels == [runtime], f"dashboard version mismatch: expected exactly {runtime}; rebuild ui/dist")

    if release_tag is not None or status == "qualified_for_release":
        release_tag = release_tag if release_tag is not None else display
        require(release_tag == display and release_tag not in ARCHIVE_TAGS, "release tag must be the aligned display version and cannot reuse an archive tag")
        require(status == "qualified_for_release", f"cannot prepare publication while release_qualification_status={status!r}")
        require(base == reviewed == certified == merged, "release requires integrated, reviewed, certified and merged upstream alignment")
        require(manifest["integration_status"] == "idle", "release preparation requires a closed synchronization target")
        if published is not None:
            require(semver(display) > semver(published) and semver(base) >= semver(published_base),
                    "release identity does not advance the published version")
        if revision:
            require(manifest["maintenance_convention"]["adr_status"] == "accepted", "maintenance release requires ADR-0002 acceptance")
            # Numbers Ruxbase published or PocketBase is known to have released on this minor line are taken.
            line = semver(base)[:2]
            floor = max(semver(tag)[2] for tag in (base, published, discovered, *known) if tag and semver(tag)[:2] == line)
            require(semver(display)[2] == floor + 1, "maintenance release must take the smallest unused patch above "
                    "the baseline, the published version and the known upstream releases")
        notes = (root / f"docs/releases/{release_tag}.md").read_text(encoding="utf-8")
        for text in (f"**Ruxbase Release Version:** `{display}`", f"**Ruxbase Base Version:** `{base}`",
                     f"**Ruxbase Maintenance Revision:** `{revision}`", f"**Qualified PocketBase Upstream Baseline:** `{base}`",
                     identity["commit"], identity["tree"], manifest["ledger_path"],
                     "## Inherited Upstream Improvements & Fixes", "## Adapted PostgreSQL, RLS & Architecture Changes",
                     "## Ruxbase-Specific Fixes (Runtime, Security, Maintenance)", "## Schema, Migration & Compatibility Notes",
                     "## Verification & Certification Evidence", "## Known Limitations & Non-Goals"):
            require(text in notes, f"required release note content missing: {text}")

    if verify_upstream:
        verify_official_range(manifest, commits)
    return manifest


def validate_binaries(manifest, server, importer):
    runtime = expected_candidate_version(manifest)
    if server:
        actual = json.loads(subprocess.check_output([str(server.resolve()), "version", "--json"], text=True, timeout=30))
        for key, value in {
            "version": runtime, "mcpVersion": runtime, "ruxbaseBaseVersion": manifest["ruxbase_base_version"],
            "ruxbaseMaintenanceRevision": manifest["ruxbase_maintenance_revision"],
            "ruxbaseDisplayVersion": manifest["ruxbase_display_version"], "upstreamIntegratedVersion": manifest["integrated_version"],
            "upstreamIntegratedCommit": manifest["integrated_commit"], "upstreamIntegratedTree": manifest["integrated_tree"],
        }.items():
            require(actual.get(key) == value, f"server version metadata mismatch: {key}")
    if importer:
        actual = subprocess.check_output([str(importer.resolve()), "--version"], text=True, timeout=30).strip()
        expected = f"ruxbase-import {runtime} (base={manifest['ruxbase_base_version']}, upstream={manifest['integrated_version']})"
        require(actual == expected, "importer version metadata mismatch")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--root", type=Path, default=Path(__file__).resolve().parent.parent)
    parser.add_argument("--verify-upstream", action="store_true")
    parser.add_argument("--server", type=Path)
    parser.add_argument("--importer", type=Path)
    parser.add_argument("--snapshot-version", action="store_true", help="Print the artifact version without the leading v")
    args = parser.parse_args()
    try:
        manifest = validate_repo_alignment(args.root.resolve(), verify_upstream=args.verify_upstream)
        validate_binaries(manifest, args.server, args.importer)
    except (ValueError, OSError, KeyError, TypeError, subprocess.SubprocessError) as exc:
        print(f"Version alignment: FAIL ({exc})", file=sys.stderr)
        return 1
    runtime = expected_candidate_version(manifest)
    if args.snapshot_version:
        # A snapshot of a release-prepared tree is not a published archive.
        print(runtime.removeprefix("v") + ("-snapshot" if runtime == manifest["ruxbase_display_version"] else ""))
    else:
        print(json.dumps({"status": "PASS", "runtime_version": runtime, "upstream_verified": args.verify_upstream}))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
