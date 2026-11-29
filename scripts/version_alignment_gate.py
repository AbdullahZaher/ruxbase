#!/usr/bin/env python3
"""Fail-closed CI & release Version Alignment Gate (UPSYNC-38).

Enforces consistency between upstream/pocketbase.json, UPSTREAM.lock.json,
the 100%-classified upstream commit ledger, Go runtime defaults, UI Vite bundle,
Dockerfile defaults, compatibility/golden artifacts, and immutable release tags.
"""

from __future__ import annotations

import argparse
import json
import re
import subprocess
import sys
from pathlib import Path
from typing import Any

BASE_TAG_RE = re.compile(r"^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$")
DISPLAY_TAG_RE = re.compile(r"^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(?:-r([1-9][0-9]*))?$")
HEX40_RE = re.compile(r"^[0-9a-f]{40}$")
QUALIFICATION_ALLOWED = {
    "candidate_pending_human_approval",
    "merged_pending_release_authorization",
    "qualified_for_release",
    "published",
}


class VersionAlignmentError(RuntimeError):
    """Structured fail-closed gate failure."""

    def __init__(self, errors: list[str]) -> None:
        super().__init__("; ".join(errors))
        self.errors = errors


def parse_version_tuple(raw: str) -> tuple[tuple[int, ...], int, int, tuple[str, ...]]:
    """Parse version string into sortable tuple where prerelease < base < -r1 < -r2 < ..."""
    s = raw.strip()
    if s.startswith("v"):
        s = s[1:]
    if "+" in s:
        s = s.split("+", 1)[0]
    core_part, _, suffix = s.partition("-")
    nums = tuple(int(p) if p.isdigit() else 0 for p in core_part.split(".")) if core_part else ()

    maint_rev = 0
    pre = ""
    if suffix:
        first, dash, rest = suffix.partition("-")
        if len(first) > 1 and first[0] in ("r", "R") and first[1:].isdigit() and int(first[1:]) >= 1:
            maint_rev = int(first[1:])
            pre = rest if dash else ""
        else:
            pre = suffix

    non_pre = 0 if pre else 1
    pre_parts = tuple(pre.split(".")) if pre else ()
    return (nums, maint_rev, non_pre, pre_parts)


def compare_versions(a: str, b: str) -> int:
    """Return 1 when b > a, -1 when a > b, 0 when equal."""
    ta = parse_version_tuple(a)
    tb = parse_version_tuple(b)
    if ta < tb:
        return 1
    if ta > tb:
        return -1
    return 0


def expected_candidate_version(manifest: dict[str, Any]) -> str:
    display = str(manifest.get("ruxbase_display_version") or "").strip()
    if manifest.get("release_qualification_status") == "published" and manifest.get("published_ruxbase_version") == display:
        return display
    return f"{display}-dev"


def validate_repo_alignment(
    root: Path,
    release_tag: str | None = None,
    skip_git_tag_check: bool = False,
) -> dict[str, Any]:
    """Validate version alignment across repository files and optional release tag target."""
    errors: list[str] = []

    def check(cond: bool, msg: str) -> None:
        if not cond:
            errors.append(msg)

    manifest_path = root / "upstream/pocketbase.json"
    if not manifest_path.exists():
        raise VersionAlignmentError(["missing upstream/pocketbase.json"])

    manifest = json.loads(manifest_path.read_text(encoding="utf-8"))
    check(manifest.get("schema_version", 0) >= 2, "upstream/pocketbase.json schema_version must be >= 2")
    check(
        manifest.get("version_policy") == "upstream-aligned-pocketbase",
        "version_policy must be 'upstream-aligned-pocketbase'",
    )

    base_ver = str(manifest.get("ruxbase_base_version") or "")
    maint_rev = manifest.get("ruxbase_maintenance_revision")
    display_ver = str(manifest.get("ruxbase_display_version") or "")
    integrated_ver = str(manifest.get("integrated_version") or "")
    integrated_commit = str(manifest.get("integrated_commit") or "")
    integrated_tree = str(manifest.get("integrated_tree") or "")
    ancestry_ver = str(manifest.get("ancestry_baseline_version") or "")
    reviewed_ver = str(manifest.get("last_reviewed_upstream_version") or "")
    certified_ver = str(manifest.get("last_certified_upstream_version") or "")
    merged_ver = str(manifest.get("last_merged_upstream_version") or "")
    discovered_ver = str(manifest.get("latest_discovered_upstream_version") or "")
    published_ver = str(manifest.get("published_ruxbase_version") or "")
    published_base = str(manifest.get("published_upstream_baseline") or "")
    qual_status = str(manifest.get("release_qualification_status") or "")

    check(bool(BASE_TAG_RE.fullmatch(base_ver)), f"invalid ruxbase_base_version: {base_ver!r}")
    check(isinstance(maint_rev, int) and maint_rev >= 0, f"invalid ruxbase_maintenance_revision: {maint_rev!r}")
    if isinstance(maint_rev, int):
        expected_disp = base_ver if maint_rev == 0 else f"{base_ver}-r{maint_rev}"
        check(
            display_ver == expected_disp,
            f"ruxbase_display_version ({display_ver!r}) must equal {expected_disp!r}",
        )

    check(bool(BASE_TAG_RE.fullmatch(integrated_ver)), f"invalid integrated_version: {integrated_ver!r}")
    check(
        base_ver == integrated_ver,
        f"ruxbase_base_version ({base_ver!r}) must equal integrated_version ({integrated_ver!r}) — never advance ahead of qualified upstream",
    )
    check(bool(HEX40_RE.fullmatch(integrated_commit)), "invalid integrated_commit SHA")
    check(bool(HEX40_RE.fullmatch(integrated_tree)), "invalid integrated_tree SHA")
    check(qual_status in QUALIFICATION_ALLOWED, f"invalid release_qualification_status: {qual_status!r}")

    for field_name, val in (
        ("last_reviewed_upstream_version", reviewed_ver),
        ("last_certified_upstream_version", certified_ver),
        ("last_merged_upstream_version", merged_ver),
        ("latest_discovered_upstream_version", discovered_ver),
        ("published_upstream_baseline", published_base),
    ):
        check(bool(BASE_TAG_RE.fullmatch(val)), f"invalid {field_name}: {val!r}")
    check(bool(DISPLAY_TAG_RE.fullmatch(published_ver)), f"invalid published_ruxbase_version: {published_ver!r}")

    # Monotonicity checks across 7 states using tuple comparator
    check(
        compare_versions(merged_ver, certified_ver) >= 0,
        f"last_merged_upstream_version ({merged_ver}) cannot exceed last_certified_upstream_version ({certified_ver})",
    )
    check(
        compare_versions(certified_ver, reviewed_ver) >= 0,
        f"last_certified_upstream_version ({certified_ver}) cannot exceed last_reviewed_upstream_version ({reviewed_ver})",
    )
    check(
        compare_versions(reviewed_ver, integrated_ver) >= 0,
        f"last_reviewed_upstream_version ({reviewed_ver}) cannot exceed integrated_version ({integrated_ver})",
    )
    check(
        compare_versions(published_base, integrated_ver) >= 0,
        f"published_upstream_baseline ({published_base}) cannot exceed integrated_version ({integrated_ver})",
    )

    known_tags = manifest.get("known_tags") or {}
    tag_entry = known_tags.get(integrated_ver)
    check(
        isinstance(tag_entry, dict)
        and tag_entry.get("commit") == integrated_commit
        and tag_entry.get("tree") == integrated_tree,
        f"known_tags[{integrated_ver!r}] must match integrated_commit and integrated_tree",
    )

    # Ledger consistency
    ledger_rel = str(manifest.get("ledger_path") or "")
    ledger_path = root / ledger_rel
    check(bool(ledger_rel) and ledger_path.exists(), f"missing commit provenance ledger: {ledger_rel!r}")
    if ledger_path.exists():
        ledger = json.loads(ledger_path.read_text(encoding="utf-8"))
        check(ledger.get("target_release") == integrated_ver, "ledger target_release mismatch")
        check(ledger.get("target_commit") == integrated_commit, "ledger target_commit mismatch")
        check(ledger.get("baseline_release") == ancestry_ver, "ledger baseline_release mismatch")

    # UPSTREAM.lock.json consistency
    lock_path = root / "UPSTREAM.lock.json"
    check(lock_path.exists(), "missing UPSTREAM.lock.json")
    if lock_path.exists():
        lock = json.loads(lock_path.read_text(encoding="utf-8"))
        up = lock.get("upstream") or {}
        check(up.get("reference_version") == integrated_ver, "UPSTREAM.lock.json reference_version mismatch")
        check(up.get("reference_commit") == integrated_commit, "UPSTREAM.lock.json reference_commit mismatch")
        check(up.get("reference_tree") == integrated_tree, "UPSTREAM.lock.json reference_tree mismatch")
        check(up.get("last_integrated_commit") == integrated_commit, "UPSTREAM.lock.json last_integrated_commit mismatch")

    # Golden tests list & COMPATIBILITY.md
    golden_tests = root / f"tests/golden/pocketbase-{integrated_ver}-tests.txt"
    check(golden_tests.exists(), f"missing golden parity suite {golden_tests.relative_to(root)}")

    compat_path = root / "docs/COMPATIBILITY.md"
    if compat_path.exists():
        compat_text = compat_path.read_text(encoding="utf-8")
        check(
            f"PocketBase {integrated_ver} REST API" in compat_text,
            f"docs/COMPATIBILITY.md must reference 'PocketBase {integrated_ver} REST API'",
        )

    # Go runtime centralization
    version_go = root / "version.go"
    check(version_go.exists() and "//go:embed upstream/pocketbase.json" in version_go.read_text(encoding="utf-8"),
          "version.go must embed upstream/pocketbase.json")

    expected_runtime_ver = expected_candidate_version(manifest)

    # cmd/ruxbase-import/main.go defaults
    importer_path = root / "cmd/ruxbase-import/main.go"
    if importer_path.exists():
        importer_src = importer_path.read_text(encoding="utf-8")
        check(f'baseVersion      = "{base_ver}"' in importer_src,
              f"cmd/ruxbase-import/main.go baseVersion default must match {base_ver!r}")
        check(f'upstreamBaseline = "{integrated_ver}"' in importer_src,
              f"cmd/ruxbase-import/main.go upstreamBaseline default must match {integrated_ver!r}")

    # Dockerfile ARG defaults
    dockerfile_path = root / "Dockerfile"
    if dockerfile_path.exists():
        df_src = dockerfile_path.read_text(encoding="utf-8")
        check(f"ARG RUXBASE_BASE_VERSION={base_ver}" in df_src,
              f"Dockerfile RUXBASE_BASE_VERSION default must match {base_ver}")
        check(f"ARG RUXBASE_UPSTREAM_VERSION={integrated_ver}" in df_src,
              f"Dockerfile RUXBASE_UPSTREAM_VERSION default must match {integrated_ver}")
        check(f"ARG RUXBASE_MAINTENANCE_REVISION={maint_rev}" in df_src,
              f"Dockerfile RUXBASE_MAINTENANCE_REVISION default must match {maint_rev}")
        check(f"ARG VERSION={expected_runtime_ver}" in df_src,
              f"Dockerfile runtime VERSION default must match {expected_runtime_ver}")

    # UI Vite centralization and built dist verification
    ui_env_path = root / "ui/.env"
    if ui_env_path.exists():
        ui_env = ui_env_path.read_text(encoding="utf-8")
        check("v0.1.0-dev" not in ui_env and not re.search(r"^\s*PB_VERSION\s*=", ui_env, re.MULTILINE),
              "ui/.env must not hardcode stale PB_VERSION placeholder")

    ui_vite_path = root / "ui/vite.config.js"
    if ui_vite_path.exists():
        vite_src = ui_vite_path.read_text(encoding="utf-8")
        check("../upstream/pocketbase.json" in vite_src,
              "ui/vite.config.js must derive PB_VERSION from ../upstream/pocketbase.json")

    ui_dist_assets = root / "ui/dist/assets"
    if ui_dist_assets.exists():
        js_files = sorted(ui_dist_assets.glob("index-*.js"))
        check(bool(js_files), "ui/dist/assets/index-*.js missing; run npm --prefix ui run build")
        if js_files:
            bundle_hit = any(expected_runtime_ver in f.read_text(encoding="utf-8", errors="ignore") for f in js_files)
            stale_hit = any("v0.1.0-dev" in f.read_text(encoding="utf-8", errors="ignore") for f in js_files)
            check(bundle_hit, f"ui/dist bundle does not contain expected version {expected_runtime_ver!r}; rebuild ui/dist")
            check(not stale_hit, "ui/dist bundle still contains stale 'v0.1.0-dev'")

    # Tuple ordering self-check for -rN maintenance semantics
    check(compare_versions("v0.42.3-rc.1", "v0.42.3") == 1, "tuple check failed: -rc.1 < base")
    check(compare_versions("v0.42.3", "v0.42.3-r1") == 1, "tuple check failed: base < -r1")
    check(compare_versions("v0.42.3-r1-dev", "v0.42.3-r1") == 1, "tuple check failed: -r1-dev < -r1")
    check(compare_versions("v0.42.3-r2", "v0.42.3-r10") == 1, "tuple check failed: -r2 < -r10")
    check(compare_versions("v0.42.3-r10", "v0.42.4") == 1, "tuple check failed: -r10 < next patch")

    # Release-tag specific authorization and immutability gate
    if release_tag is not None:
        m = DISPLAY_TAG_RE.fullmatch(release_tag.strip())
        check(
            m is not None,
            f"release tag {release_tag!r} must match vX.Y.Z or vX.Y.Z-rN (prerelease/RC tags cannot publish releases)",
        )
        if m is not None:
            rel_base = f"v{m.group(1)}.{m.group(2)}.{m.group(3)}"
            rel_rev = int(m.group(4)) if m.group(4) else 0
            check(
                release_tag == display_ver,
                f"release tag {release_tag!r} does not match manifest ruxbase_display_version {display_ver!r}",
            )
            check(
                rel_base == integrated_ver == certified_ver == merged_ver,
                f"release base {rel_base!r} requires integrated/certified/merged upstream == {rel_base!r} "
                f"(got integrated={integrated_ver!r}, certified={certified_ver!r}, merged={merged_ver!r})",
            )
            check(
                qual_status in {"qualified_for_release", "published"},
                f"cannot publish tag {release_tag!r} while release_qualification_status={qual_status!r}",
            )
            check(
                published_ver == release_tag,
                f"cannot publish tag {release_tag!r} unless manifest published_ruxbase_version matches {release_tag!r}",
            )
            if rel_rev >= 1:
                adr_status = str((manifest.get("maintenance_convention") or {}).get("adr_status") or "")
                check(
                    adr_status == "accepted",
                    f"maintenance tag {release_tag!r} requires ADR-0002 adr_status='accepted' (got {adr_status!r})",
                )
            notes_path = root / "docs/releases" / f"{release_tag}.md"
            check(notes_path.exists(), f"missing mandatory release notes file {notes_path.relative_to(root)}")
            if notes_path.exists():
                notes = notes_path.read_text(encoding="utf-8")
                check("Ruxbase Base Version" in notes and "Qualified PocketBase Upstream Baseline" in notes,
                      f"{notes_path.relative_to(root)} must follow Section 10 Release Notes template")
            if not skip_git_tag_check:
                try:
                    head_sha = subprocess.check_output(["git", "-C", str(root), "rev-parse", "HEAD"], text=True).strip()
                    existing_tag_sha = subprocess.check_output(
                        ["git", "-C", str(root), "rev-list", "-n", "1", f"refs/tags/{release_tag}"],
                        text=True,
                        stderr=subprocess.DEVNULL,
                    ).strip()
                    if existing_tag_sha and existing_tag_sha != head_sha:
                        errors.append(
                            f"immutable tag {release_tag!r} already points to {existing_tag_sha}, refusing move to {head_sha}"
                        )
                except subprocess.CalledProcessError:
                    pass  # tag does not yet exist locally -> valid pre-tag check

    if errors:
        raise VersionAlignmentError(errors)

    return {
        "status": "PASS",
        "version_policy": manifest["version_policy"],
        "ruxbase_base_version": base_ver,
        "ruxbase_maintenance_revision": maint_rev,
        "ruxbase_display_version": display_ver,
        "expected_candidate_version": expected_runtime_ver,
        "published_ruxbase_version": published_ver,
        "integrated_version": integrated_ver,
        "last_certified_upstream_version": certified_ver,
        "last_merged_upstream_version": merged_ver,
        "release_qualification_status": qual_status,
        "release_tag_checked": release_tag,
    }


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--root", type=Path, default=Path(__file__).resolve().parent.parent, help="Repository root")
    parser.add_argument("--release-tag", default=None, help="Verify candidate is qualified to publish exact Git tag")
    parser.add_argument("--skip-git-tag-check", action="store_true", help="Skip local Git tag immutability lookup")
    args = parser.parse_args()

    try:
        report = validate_repo_alignment(
            args.root.resolve(),
            release_tag=args.release_tag,
            skip_git_tag_check=args.skip_git_tag_check,
        )
    except VersionAlignmentError as exc:
        print(json.dumps({"status": "FAIL", "errors": exc.errors}, indent=2), file=sys.stderr)
        return 1

    print(json.dumps(report, indent=2))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
