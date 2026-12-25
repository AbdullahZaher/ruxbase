#!/usr/bin/env python3
"""Automated upstream PocketBase release discovery and tracking-issue synchronizer.

Queries official BugStage release metadata and cross-verifies immutable Git tags
against https://ganigeorgiev.com/git/pocketbase/pocketbase without modifying main
or triggering automated merges.
"""

from __future__ import annotations

import argparse
import html
import json
import os
import re
import ssl
import subprocess
import sys
import time
import urllib.error
import urllib.parse
import urllib.request
from dataclasses import dataclass
from pathlib import Path
from typing import Any, Callable

from version_alignment_gate import ARCHIVE_TAGS, BASE_TAG_RE, release_order

SEMVER_RE = re.compile(r"^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$")
SHA_RE = re.compile(r"^[0-9a-f]{40}$")
ANSI_RE = re.compile(r"\x1b\[[0-9;]*[A-Za-z]")
CTRL_RE = re.compile(r"[\x00-\x08\x0b-\x1f\x7f]")
TRACKING_MARKER_PREFIX = "<!-- ruxbase-upstream-sync:monitor"
ISSUE_LABEL = "upstream-sync"
DEFAULT_MAX_BODY_CHARS = 3500
SECURITY_INDICATOR_RE = re.compile(
    r"\b(?:cve-\d{4}-\d+|ghsa-[0-9a-z-]+|security|vulnerability|vulnerabilities|"
    r"xss|csrf|sql injection|privilege escalation|auth bypass|rce|ssrf|directory traversal)\b",
    re.IGNORECASE,
)
BREAKING_INDICATOR_RE = re.compile(
    r"\b(?:breaking(?:\s+change)?s?|removed|deprecated|incompatible|"
    r"migration\s+required|dropped\s+support)\b",
    re.IGNORECASE,
)


class MonitorError(RuntimeError):
    """Structured fail-closed monitor error."""

    def __init__(self, code: str, message: str) -> None:
        super().__init__(message)
        self.code = code
        self.message = message


def parse_semver(tag: str) -> tuple[int, int, int]:
    """Parse strictly formatted stable vMAJOR.MINOR.PATCH tag."""
    if not isinstance(tag, str):
        raise MonitorError("invalid_tag", f"tag is not a string: {tag!r}")
    match = SEMVER_RE.fullmatch(tag.strip())
    if not match:
        raise MonitorError("invalid_tag", f"invalid or non-stable tag format: {tag!r}")
    return (int(match.group(1)), int(match.group(2)), int(match.group(3)))


def is_prerelease_or_malformed_tag(tag: Any) -> bool:
    """Return True if tag is a non-stable tag (e.g. -rc.1) vs completely invalid."""
    if not isinstance(tag, str):
        return False
    return bool(re.match(r"^v\d+\.\d+\.\d+[-+][0-9A-Za-z.-]+$", tag.strip()))


def sanitize_text(raw: Any, max_len: int = DEFAULT_MAX_BODY_CHARS) -> str:
    """Sanitize untrusted upstream markdown/metadata for safe GitHub issue rendering."""
    if raw is None:
        return ""
    if not isinstance(raw, str):
        raw = str(raw)
    text = raw.replace("\r\n", "\n").replace("\r", "\n")
    text = ANSI_RE.sub("", text)
    text = CTRL_RE.sub("", text)
    # Neutralize HTML tags, comments, and @mentions that could ping arbitrary accounts.
    text = re.sub(r"<!--.*?-->", "", text, flags=re.DOTALL)
    text = text.replace("<", "&lt;").replace(">", "&gt;")
    text = re.sub(r"@([A-Za-z0-9_-]+)", "@\u200b\\1", text)
    # Break nested markdown code fences cleanly.
    text = text.replace("```", "` ` `").replace("~~~", "~ ~ ~")
    text = text.strip()
    if len(text) > max_len:
        text = text[:max_len].rstrip() + "\n... (truncated)"
    return text


def sanitize_url(url: str, allowed_host: str = "ganigeorgiev.com") -> str:
    """Validate HTTPS URL belonging strictly to the expected upstream host."""
    parsed = urllib.parse.urlparse(url)
    if parsed.scheme != "https" or parsed.hostname != allowed_host:
        raise MonitorError("unsafe_url", f"disallowed upstream URL host/scheme: {url!r}")
    return url


def _ssl_context() -> ssl.SSLContext:
    ctx = ssl.create_default_context()
    # Respect standard cert paths cleanly without ever disabling verification.
    if os.path.exists("/etc/ssl/cert.pem") and not os.environ.get("SSL_CERT_FILE"):
        try:
            ctx.load_verify_locations(cafile="/etc/ssl/cert.pem")
        except OSError:
            pass
    return ctx


def _require_https_url(url: str) -> str:
    """Validate that url is an HTTPS endpoint with a non-empty network location."""
    parsed = urllib.parse.urlparse(url)
    if parsed.scheme != "https" or not parsed.netloc:
        raise MonitorError("invalid_url_scheme", f"Refusing non-HTTPS URL: {url!r}")
    return url


class SameOriginRedirect(urllib.request.HTTPRedirectHandler):
    """Do not forward metadata requests or GitHub credentials to another origin."""

    def redirect_request(self, req, fp, code, msg, headers, newurl):
        origin = urllib.parse.urlsplit(req.full_url)
        target = urllib.parse.urlsplit(newurl)
        if (target.scheme != "https" or target.netloc.lower() != origin.netloc.lower()
                or target.username is not None):
            raise MonitorError("unsafe_redirect", "Refusing upstream or GitHub redirect outside its HTTPS origin")
        return super().redirect_request(req, fp, code, msg, headers, newurl)


def https_opener():
    return urllib.request.build_opener(
        urllib.request.HTTPSHandler(context=_ssl_context()), SameOriginRedirect(),
    )


def default_http_get(
    url: str,
    headers: dict[str, str] | None = None,
    timeout: float = 10.0,
    retries: int = 2,
) -> tuple[int, bytes]:
    """Perform bounded HTTPS GET request with retries; never falls back to insecure TLS."""
    _require_https_url(url)
    req = urllib.request.Request(
        url,
        headers={"User-Agent": "ruxbase-upstream-monitor/1.0", **(headers or {})},
        method="GET",
    )
    last_err: Exception | None = None
    opener = https_opener()
    for attempt in range(retries + 1):
        try:
            with opener.open(req, timeout=timeout) as resp:
                return resp.status, resp.read()
        except urllib.error.HTTPError as exc:
            body = exc.read()
            if exc.code >= 500 and attempt < retries:
                last_err = exc
                time.sleep(0.3 * (attempt + 1))
                continue
            raise MonitorError("metadata_unavailable", f"HTTP {exc.code} from {url}: {body[:200]!r}") from exc
        except TimeoutError as exc:
            last_err = exc
            if attempt < retries:
                time.sleep(0.3 * (attempt + 1))
                continue
            raise MonitorError("upstream_timeout", f"Timeout querying {url}: {exc}") from exc
        except urllib.error.URLError as exc:
            last_err = exc
            reason_str = str(exc.reason).lower()
            if "timed out" in reason_str:
                if attempt < retries:
                    time.sleep(0.3 * (attempt + 1))
                    continue
                raise MonitorError("upstream_timeout", f"Timeout querying {url}: {exc.reason}") from exc
            if attempt < retries:
                time.sleep(0.3 * (attempt + 1))
                continue
            raise MonitorError("metadata_unavailable", f"Network error querying {url}: {exc.reason}") from exc
    raise MonitorError("metadata_unavailable", f"Failed querying {url}: {last_err}")


def default_git_ls_remote(git_url: str, timeout: float = 15.0) -> dict[str, str]:
    """Query remote Git tags (dereferenced to commit SHA when annotated) via git ls-remote."""
    sanitize_url(git_url)
    try:
        out = subprocess.check_output(
            ["git", "-c", "http.followRedirects=false", "ls-remote", "--tags", git_url],
            timeout=timeout,
            stderr=subprocess.PIPE,
        ).decode("utf-8", errors="replace")
    except subprocess.TimeoutExpired as exc:
        raise MonitorError("upstream_timeout", f"Timeout executing git ls-remote on {git_url}") from exc
    except subprocess.CalledProcessError as exc:
        raise MonitorError(
            "metadata_unavailable",
            f"git ls-remote failed ({exc.returncode}): {exc.stderr.decode('utf-8', errors='replace')[:200]}",
        ) from exc

    tags: dict[str, str] = {}
    for line in out.splitlines():
        line = line.strip()
        if not line:
            continue
        parts = line.split("\t", 1)
        if len(parts) != 2:
            continue
        sha, ref = parts
        if not SHA_RE.fullmatch(sha) or not ref.startswith("refs/tags/"):
            continue
        tag_name = ref[len("refs/tags/") :]
        if tag_name.endswith("^{}"):
            # Prefer peeled annotated commit SHA over tag object SHA.
            tags[tag_name[:-3]] = sha
        elif tag_name not in tags:
            tags[tag_name] = sha
    return tags


@dataclass
class ReleaseCandidate:
    tag: str
    semver: tuple[int, int, int]
    record_id: str
    channel: str
    created: str
    changelog: str
    release_url: str
    checksums_available: bool
    git_commit: str | None = None


def load_state(manifest_path: Path) -> dict[str, Any]:
    """Load and validate persistent upstream state manifest."""
    if not manifest_path.exists():
        raise MonitorError("invalid_manifest", f"missing state manifest: {manifest_path}")
    try:
        state = json.loads(manifest_path.read_text(encoding="utf-8"))
    except json.JSONDecodeError as exc:
        raise MonitorError("invalid_manifest", f"malformed JSON in {manifest_path}: {exc}") from exc

    for key in (
        "repository_url",
        "git_url",
        "release_api_url",
        "release_channel",
        "integrated_version",
        "integrated_commit",
    ):
        if not state.get(key):
            raise MonitorError("invalid_manifest", f"manifest missing required key: {key}")

    sanitize_url(state["repository_url"])
    sanitize_url(state["git_url"])
    sanitize_url(state["release_api_url"])
    parse_semver(state["integrated_version"])
    if not SHA_RE.fullmatch(state["integrated_commit"]):
        raise MonitorError("invalid_manifest", "invalid integrated_commit SHA in manifest")
    return state


def validate_and_select_releases(
    payload_bytes: bytes,
    state: dict[str, Any],
) -> tuple[list[ReleaseCandidate], list[dict[str, Any]]]:
    """Parse BugStage JSON payload cleanly and enforce channel/semver/downgrade/safety policies."""
    try:
        payload = json.loads(payload_bytes.decode("utf-8"))
    except Exception as exc:
        raise MonitorError("malformed_metadata", f"upstream release metadata is not valid JSON: {exc}") from exc

    if not isinstance(payload, dict) or not isinstance(payload.get("items"), list):
        raise MonitorError("malformed_metadata", "release payload missing 'items' list")

    items = payload["items"]
    if len(items) == 0:
        raise MonitorError("metadata_unavailable", "upstream returned zero release items")

    expected_channel = state.get("release_channel", "default")
    expected_channel_id = state.get("expected_channel_id")
    baseline_tag = state["integrated_version"]
    baseline_semver = parse_semver(baseline_tag)

    valid_releases: list[ReleaseCandidate] = []
    skipped: list[dict[str, Any]] = []
    seen_tags: set[str] = set()

    for idx, item in enumerate(items):
        if not isinstance(item, dict):
            raise MonitorError("malformed_metadata", f"release item #{idx} is not an object")

        raw_tag = item.get("tag")
        if raw_tag is None or not isinstance(raw_tag, str) or not raw_tag.strip():
            raise MonitorError("malformed_metadata", f"release item #{idx} missing valid string 'tag'")
        tag = raw_tag.strip()

        # Draft exclusion
        if bool(item.get("draft", False)):
            skipped.append({"tag": tag, "reason": "draft_release"})
            continue

        # Prerelease flag or prerelease semver exclusion
        if bool(item.get("prerelease", False)) or is_prerelease_or_malformed_tag(tag):
            skipped.append({"tag": tag, "reason": "prerelease_excluded"})
            continue

        # Enforce strict stable semver format (invalid non-prerelease tag -> fail closed)
        parsed_semver = parse_semver(tag)

        # Channel validation: check explicit channel_name, expand.channel.name, or channel field
        ch_name: str | None = None
        if isinstance(item.get("channel_name"), str):
            ch_name = item["channel_name"]
        elif isinstance(item.get("expand"), dict) and isinstance(item["expand"].get("channel"), dict):
            ch_name = item["expand"]["channel"].get("name")

        raw_ch = item.get("channel")
        if ch_name is not None:
            if ch_name != expected_channel:
                skipped.append({"tag": tag, "reason": f"unexpected_channel:{ch_name}"})
                continue
        elif isinstance(raw_ch, str) and raw_ch.strip():
            allowed_channels = {expected_channel}
            if expected_channel_id:
                allowed_channels.add(expected_channel_id)
            if raw_ch.strip() not in allowed_channels:
                skipped.append({"tag": tag, "reason": f"unexpected_channel:{raw_ch.strip()}"})
                continue
        else:
            raise MonitorError("malformed_metadata", f"release {tag} missing channel metadata")

        if tag in seen_tags:
            continue
        seen_tags.add(tag)

        rec_id = str(item.get("id") or "")
        files = item.get("files") if isinstance(item.get("files"), list) else []
        checksums_ok = "checksums.txt" in files
        raw_content = item.get("content")
        changelog = sanitize_text(raw_content if raw_content is not None else "")
        release_url = sanitize_url(
            f"{state['repository_url'].rstrip('/')}/releases?filter="
            + urllib.parse.quote(f"tag='{tag}'", safe="")
        )

        valid_releases.append(
            ReleaseCandidate(
                tag=tag,
                semver=parsed_semver,
                record_id=rec_id,
                channel=expected_channel,
                created=sanitize_text(str(item.get("created") or ""), max_len=64),
                changelog=changelog,
                release_url=release_url,
                checksums_available=checksums_ok,
            )
        )

    if not valid_releases:
        # All returned entries were drafts, prereleases, or non-default channels -> no stable default release
        return [], skipped

    valid_releases.sort(key=lambda r: r.semver)
    highest = valid_releases[-1]

    # Version downgrade detection: highest valid stable release is strictly lower than integrated baseline
    if highest.semver < baseline_semver:
        raise MonitorError(
            "version_downgrade",
            f"highest valid upstream release {highest.tag} is lower than integrated baseline {baseline_tag}",
        )

    newer = [r for r in valid_releases if r.semver > baseline_semver]
    return newer, skipped


def cross_verify_git_tags(
    candidates: list[ReleaseCandidate],
    state: dict[str, Any],
    git_ls_remote_fn: Callable[[str], dict[str, str]],
) -> dict[str, str]:
    """Cross-verify known immutable tags and any newly discovered candidate tags against remote Git."""
    remote_tags = git_ls_remote_fn(state["git_url"])

    # Check Scenario 11: changed tag identity on known integrated tags (including baseline & target)
    known_tags: dict[str, Any] = dict(state.get("known_tags") or {})
    known_tags.setdefault(state["integrated_version"], {"commit": state["integrated_commit"]})

    for ktag, meta in known_tags.items():
        expected_sha = meta.get("commit") if isinstance(meta, dict) else str(meta)
        if not expected_sha or not SHA_RE.fullmatch(expected_sha):
            continue
        if ktag in remote_tags and remote_tags[ktag] != expected_sha:
            raise MonitorError(
                "changed_tag_identity",
                f"upstream tag {ktag} changed commit SHA from {expected_sha} to {remote_tags[ktag]}",
            )

    # Verify each candidate release tag exists cleanly on upstream Git and attach resolved commit SHA
    for cand in candidates:
        if cand.tag not in remote_tags:
            raise MonitorError(
                "metadata_unavailable",
                f"release {cand.tag} listed in BugStage API is missing Git tag refs/tags/{cand.tag}",
            )
        cand.git_commit = remote_tags[cand.tag]

    return remote_tags


def extract_change_indicators(releases: list[ReleaseCandidate]) -> dict[str, list[str]]:
    """Detect non-authoritative security and breaking-change keyword hits across release notes."""
    security_hits: list[str] = []
    breaking_hits: list[str] = []
    seen_sec: set[str] = set()
    seen_brk: set[str] = set()

    for rel in releases:
        text = rel.changelog or ""
        for match in SECURITY_INDICATOR_RE.findall(text):
            norm = match.lower()
            if norm not in seen_sec:
                seen_sec.add(norm)
                security_hits.append(norm)
        for match in BREAKING_INDICATOR_RE.findall(text):
            norm = match.lower()
            if norm not in seen_brk:
                seen_brk.add(norm)
                breaking_hits.append(norm)

    return {
        "security_indicators": security_hits,
        "breaking_change_indicators": breaking_hits,
    }


def expected_version(discovered: str, published: str | None) -> str:
    """The number a release on the discovered baseline gets: ADR-0002 never reuses a published one."""
    major, minor, patch = parse_semver(discovered)
    if published and parse_semver(published)[:2] == (major, minor) and parse_semver(published)[2] >= patch:
        patch = parse_semver(published)[2] + 1
    return f"v{major}.{minor}.{patch}"


def build_version_report(
    state: dict[str, Any],
    newer: list[ReleaseCandidate] | None = None,
    latest: ReleaseCandidate | None = None,
    in_progress_target: str | None = None,
) -> dict[str, Any]:
    """Assemble Section 4 / Section 8 separated release-state telemetry without mutating state."""
    integrated = state["integrated_version"]
    discovered = latest.tag if latest is not None else (state.get("latest_discovered_upstream_version") or integrated)
    expected_ruxbase = expected_version(discovered, state.get("published_ruxbase_version"))
    published_ver = state.get("published_ruxbase_version") or "unreleased"
    published_baseline = state.get("published_upstream_baseline")
    reviewed = state.get("last_reviewed_upstream_version")
    certified = state.get("last_certified_upstream_version")
    merged = state.get("last_merged_upstream_version")

    pending_tags = [r.tag for r in (newer or [])]
    indicators = extract_change_indicators(newer or [])

    return {
        "version_policy": state.get("version_policy") or "upstream-aligned-pocketbase",
        "latest_discovered_upstream_version": discovered,
        "expected_ruxbase_version": expected_ruxbase,
        "upstream_under_evaluation": state.get("upstream_under_evaluation"),
        "in_progress_target": in_progress_target if in_progress_target is not None else state.get("in_progress_target"),
        "current_synchronization_target": state.get("current_synchronization_target"),
        "last_reviewed_upstream_version": reviewed,
        "last_certified_upstream_version": certified,
        "last_merged_upstream_version": merged,
        "ruxbase_base_version": state.get("ruxbase_base_version") or integrated,
        "ruxbase_maintenance_revision": state.get("ruxbase_maintenance_revision", 0),
        "ruxbase_display_version": state.get("ruxbase_display_version") or integrated,
        "published_ruxbase_version": published_ver,
        "published_upstream_baseline": published_baseline,
        "recorded_published_ruxbase_version": state.get("recorded_published_ruxbase_version", state.get("published_ruxbase_version")),
        "publication_observation": state.get("publication_observation", "manifest"),
        "integration_status": state.get("integration_status") or "unknown",
        "release_qualification_status": state.get("release_qualification_status") or "unspecified",
        "sync_lag": {
            "newer_upstream_releases_pending": len(pending_tags),
            "pending_upstream_tags": pending_tags,
            "integrated_vs_discovered": f"{integrated} -> {discovered}",
            "published_baseline_vs_discovered": f"{published_ver} ({published_baseline or 'no baseline recorded'}) -> {discovered}",
        },
        "security_indicators": indicators["security_indicators"],
        "breaking_change_indicators": indicators["breaking_change_indicators"],
    }


def format_issue_body(
    state: dict[str, Any],
    newer: list[ReleaseCandidate],
    latest: ReleaseCandidate,
    report: dict[str, Any] | None = None,
) -> str:
    """Build deterministic sanitized GitHub tracking issue markdown body."""
    meta = report or build_version_report(state, newer=newer, latest=latest)
    intermediate_lines = "\n".join(
        f"- `{r.tag}` (`{r.git_commit or 'unverified'}`)" for r in newer
    )
    changelog_block = (
        f"~~~text\n{latest.changelog}\n~~~"
        if latest.changelog
        else "_(No changelog provided in upstream release metadata.)_"
    )
    sec_hits = ", ".join(f"`{h}`" for h in meta["security_indicators"]) or "`none_detected`"
    brk_hits = ", ".join(f"`{h}`" for h in meta["breaking_change_indicators"]) or "`none_detected`"
    return (
        f"{TRACKING_MARKER_PREFIX} tag={latest.tag} count={len(newer)} -->\n"
        f"<!-- ruxbase-upstream-sync:tag={latest.tag} -->\n\n"
        f"## Upstream Sync: PocketBase `{latest.tag}` → Ruxbase `{meta['expected_ruxbase_version']}`\n\n"
        f"- **Latest Upstream Release Discovered:** `{latest.tag}` (`{latest.git_commit or 'pending'}`)\n"
        f"- **Expected Corresponding Ruxbase Version:** `{meta['expected_ruxbase_version']}` (policy: `{meta['version_policy']}`)\n"
        f"- **Currently Published Ruxbase Version:** `{meta['published_ruxbase_version']}` (upstream baseline: `{meta['published_upstream_baseline'] or 'none'}`)\n"
        f"- **Last Integrated / Reviewed Upstream Baseline:** `{state['integrated_version']}` (`{state['integrated_commit']}`) / `{meta['last_reviewed_upstream_version']}`\n"
        f"- **Last Certified / Merged Upstream Versions:** `{meta['last_certified_upstream_version'] or 'not recorded'}` / `{meta['last_merged_upstream_version'] or 'not recorded'}`\n"
        f"- **Integration Status:** `{meta['integration_status']}`; existing integration PR: {meta.get('pull_request') or 'none found'}\n"
        f"- **Synchronization Lag:** `{meta['sync_lag']['newer_upstream_releases_pending']}` release(s) pending (`{meta['sync_lag']['integrated_vs_discovered']}`)\n"
        f"- **Security Indicators (heuristic):** {sec_hits}\n"
        f"- **Breaking-Change Indicators (heuristic):** {brk_hits}\n"
        f"- **Canonical Module:** `{state['upstream_module']}`\n"
        f"- **Canonical Git Endpoint:** {state['git_url']}\n"
        f"- **Release Page:** {html.escape(latest.release_url, quote=True)}\n"
        f"- **BugStage Checksums Present:** `{'yes' if latest.checksums_available else 'no'}`\n\n"
        f"> Note: Ruxbase release versions are never auto-advanced prior to controlled synchronization, verification, A11 certification, and human release authorization.\n\n"
        f"### Newer Stable Releases Since `{state['integrated_version']}` ({len(newer)})\n\n"
        f"{intermediate_lines}\n\n"
        f"### Upstream Changelog Excerpt (`{latest.tag}`)\n\n"
        f"{changelog_block}\n\n"
        f"### Required Next Steps (No Auto-Merge / No Auto-Version Bump)\n\n"
        f"1. Follow [UPSTREAM-MAINTAINER-RUNBOOK.md](docs/operations/UPSTREAM-MAINTAINER-RUNBOOK.md) and [RELEASE-PROCESS.md](docs/releases/RELEASE-PROCESS.md).\n"
        f"2. If no sync is already open, create an isolated branch (e.g. `upstream/pocketbase-{latest.tag}-sync`) from `main`.\n"
        f"3. Classify 100% of upstream commits in `upstream/ledger/{state['integrated_version']}-to-{latest.tag}.json`.\n"
        f"4. Verify PostgreSQL 17 & 18, `RUXBASE_RLS_STRICT=true`, SDK tests, `scripts/version_alignment_gate.py`, security scans, benchmark parity, and independent A11 certification.\n"
    )


class GitHubIssueClient:
    """Minimal HTTPS client for GitHub repository issues using stdlib urllib."""

    def __init__(self, repo: str, token: str, api_base: str = "https://api.github.com") -> None:
        self.repo = repo
        self.token = token
        self.api_base = api_base.rstrip("/")

    def _request(self, method: str, path: str, payload: dict[str, Any] | None = None) -> Any:
        url = _require_https_url(f"{self.api_base}{path}")
        data = json.dumps(payload).encode("utf-8") if payload is not None else None
        req = urllib.request.Request(
            url,
            data=data,
            headers={
                "Accept": "application/vnd.github+json",
                "Authorization": f"Bearer {self.token}",
                "User-Agent": "ruxbase-upstream-monitor/1.0",
                "X-GitHub-Api-Version": "2022-11-28",
                **({"Content-Type": "application/json"} if data is not None else {}),
            },
            method=method,
        )
        try:
            with https_opener().open(req, timeout=15.0) as resp:
                raw = resp.read()
                return json.loads(raw.decode("utf-8")) if raw else None
        except (OSError, ValueError) as exc:
            raise MonitorError("github_unavailable", f"GitHub {method} request failed: {exc}") from exc

    def _list(self, path: str, state: str | None = None) -> list[dict[str, Any]]:
        result = []
        for page in range(1, 101):
            params = {"per_page": 100, "page": page}
            if state is not None:
                params["state"] = state
            entries = self._request("GET", f"/repos/{self.repo}/{path}?{urllib.parse.urlencode(params)}")
            if not isinstance(entries, list):
                raise MonitorError("github_bad_response", f"unexpected GitHub {path} response")
            result.extend(entries)
            if len(entries) < 100:
                return result
        raise MonitorError("github_pagination_limit", f"cannot safely deduplicate {path}")

    def list_tracking_issues(self) -> list[dict[str, Any]]:
        # Closed issues also reserve an upstream target; never silently reopen them.
        return [it for it in self._list("issues", "all") if "pull_request" not in it
                and (it.get("author_association") in {"OWNER", "MEMBER", "COLLABORATOR"}
                     or (it.get("user") or {}).get("login") == "github-actions[bot]")]

    def list_open_pull_requests(self) -> list[dict[str, Any]]:
        # A same-named branch in an arbitrary fork is not an active sync branch.
        return [pr for pr in self._list("pulls", "open")
                if ((pr["head"].get("repo") or {}).get("full_name", "")).casefold() == self.repo.casefold()]

    def latest_aligned_release(self) -> str | None:
        tags = [release["tag_name"] for release in self._list("releases")
                if not release["draft"] and not release["prerelease"]
                and BASE_TAG_RE.fullmatch(release["tag_name"]) and release["tag_name"] not in ARCHIVE_TAGS]
        return max(tags, key=release_order, default=None)

    def create_issue(self, title: str, body: str, labels: list[str] | None = None) -> dict[str, Any]:
        payload: dict[str, Any] = {"title": title, "body": body}
        if labels:
            payload["labels"] = labels
        return self._request("POST", f"/repos/{self.repo}/issues", payload)


def evaluate_and_sync(
    state: dict[str, Any],
    http_get_fn: Callable[[str], tuple[int, bytes]],
    git_ls_remote_fn: Callable[[str], dict[str, str]],
    issue_client: Any | None = None,
    open_branches: list[str] | None = None,
    apply_issues: bool = False,
) -> dict[str, Any]:
    """Run full upstream check, verification, in-progress lock handling, and optional issue sync."""
    items = []
    for page in range(1, 101):
        qs = urllib.parse.urlencode({
            "page": page, "perPage": 100, "sort": "-semver",
            "filter": (
                f'channel.name="{state["release_channel"]}" && '
                'channel.repository.name="pocketbase" && '
                'channel.repository.project.name="pocketbase"'
            ),
        })
        status, raw = http_get_fn(f"{state['release_api_url']}?{qs}")
        if status >= 400:
            raise MonitorError("metadata_unavailable", f"BugStage API status {status}")
        try:
            payload = json.loads(raw)
            entries = payload["items"]
            pages = payload.get("totalPages", 1)
            if not isinstance(entries, list) or type(pages) is not int or not 0 <= pages <= 100:
                raise ValueError("invalid items or pagination metadata")
        except (ValueError, TypeError, KeyError) as exc:
            raise MonitorError("malformed_metadata", f"invalid BugStage release page {page}: {exc}") from exc
        items.extend(entries)
        if page >= pages:
            break

    newer, skipped = validate_and_select_releases(json.dumps({"items": items}).encode(), state)

    # Always verify immutable known tags even when there are no newer releases!
    remote_tags = cross_verify_git_tags(newer, state, git_ls_remote_fn)

    if issue_client is not None:
        observed = issue_client.latest_aligned_release()
        # Report distribution reality even if the post-publication PR has not
        # yet updated the checkout. Neither source is changed by discovery.
        state = {**state, "publication_observation": "github",
                 "recorded_published_ruxbase_version": state.get("published_ruxbase_version"),
                 "published_ruxbase_version": observed,
                 # a release number does not tell its baseline, only the reviewed record does
                 "published_upstream_baseline": state.get("published_upstream_baseline")
                 if observed == state.get("published_ruxbase_version") else None}

    if not newer:
        version_report = build_version_report(state)
        return {
            "status": "NO_NEW_RELEASE",
            "integrated_version": state["integrated_version"],
            "latest_tag": state["integrated_version"],
            "latest_discovered_upstream": version_report["latest_discovered_upstream_version"],
            "expected_ruxbase_version": version_report["expected_ruxbase_version"],
            "published_ruxbase_version": version_report["published_ruxbase_version"],
            "sync_lag": version_report["sync_lag"],
            "security_indicators": [],
            "breaking_change_indicators": [],
            "version_report": version_report,
            "newer_releases": [],
            "skipped": skipped,
            "verified_known_tags": len(state.get("known_tags") or {}),
            "issue_action": "none",
        }

    latest = newer[-1]

    in_progress = state.get("in_progress_target")
    active_tag = in_progress.get("version") if isinstance(in_progress, dict) else in_progress
    issues = issue_client.list_tracking_issues() if issue_client is not None else []
    pulls = issue_client.list_open_pull_requests() if issue_client is not None else []
    branches = set(open_branches or [])
    targets = []
    for candidate in newer:
        tag = candidate.tag
        branch_names = {f"upstream/pocketbase-{tag}-sync", f"integration/pocketbase-{tag}"}
        pr = next((p for p in pulls if p["head"]["ref"] in branch_names and p["base"]["ref"] == "main"), None)
        meta = build_version_report(state, newer=[candidate], latest=candidate)
        meta["integration_status"] = "in_progress" if pr or tag == active_tag or branches & branch_names else "awaiting_triage"
        meta["pull_request"] = pr["html_url"] if pr else None
        meta["remaining_qualification"] = [
            "Verify immutable upstream commit/tree and classify the complete range",
            "Resolve mandatory findings and pass the PG 17/18, strict RLS, SDK, security and performance gates",
            "Obtain independent exact-candidate certification, protected merge, post-merge verification and publication authorization",
        ]
        title = f"Upstream Sync: PocketBase {tag} → Ruxbase {tag}"
        body = format_issue_body(state, [candidate], candidate, report=meta)
        marker = f"<!-- ruxbase-upstream-sync:tag={tag} -->"
        existing = next((i for i in issues if marker in (i.get("body") or "").splitlines() or i.get("title") == title), None)
        action = "dry_run"
        if existing:
            action = "unchanged_existing_issue"
        elif apply_issues and issue_client is not None:
            existing = issue_client.create_issue(title, body)
            action = "created_issue"
        targets.append({**meta, "upstream_commit": candidate.git_commit, "issue_number": existing["number"] if existing else None,
                        "issue_url": existing.get("html_url") if existing else None, "issue_action": action,
                        "issue_title": title, "issue_body": body})

    version_report = build_version_report(state, newer=newer, latest=latest, in_progress_target=active_tag)
    latest_target = targets[-1]

    return {
        "status": "NEW_RELEASE_AVAILABLE",
        "integrated_version": state["integrated_version"],
        "latest_tag": latest.tag,
        "latest_commit": latest.git_commit,
        "latest_discovered_upstream": latest.tag,
        "expected_ruxbase_version": version_report["expected_ruxbase_version"],
        "published_ruxbase_version": version_report["published_ruxbase_version"],
        "sync_lag": version_report["sync_lag"],
        "security_indicators": version_report["security_indicators"],
        "breaking_change_indicators": version_report["breaking_change_indicators"],
        "version_report": version_report,
        "newer_releases": [r.tag for r in newer],
        "skipped": skipped,
        "remote_tag_count": len(remote_tags),
        "targets": targets,
        **{key: latest_target[key] for key in ("issue_action", "issue_number", "issue_title", "issue_body")},
    }


def _list_remote_sync_branches(repo_root: Path) -> list[str]:
    try:
        out = subprocess.check_output(
            ["git", "-C", str(repo_root), "ls-remote", "--heads", "origin", "upstream/pocketbase-*-sync"],
            timeout=10.0,
            stderr=subprocess.DEVNULL,
        ).decode("utf-8", errors="replace")
    except Exception:
        return []
    branches = []
    for line in out.splitlines():
        parts = line.split("\t", 1)
        if len(parts) == 2 and parts[1].startswith("refs/heads/"):
            branches.append(parts[1][len("refs/heads/") :])
    return branches


def main() -> int:
    parser = argparse.ArgumentParser(description="Ruxbase upstream PocketBase release monitor")
    parser.add_argument("--manifest", default="upstream/pocketbase.json", help="Path to upstream state manifest")
    parser.add_argument("--apply-issues", action="store_true", help="Create/update GitHub tracking issue on new release")
    parser.add_argument("--repo", default=os.environ.get("GITHUB_REPOSITORY", ""), help="GitHub owner/repo")
    parser.add_argument("--output", help="Optional JSON report output path")
    args = parser.parse_args()

    manifest_path = Path(args.manifest)
    repo_root = Path.cwd()
    try:
        state = load_state(manifest_path)
        issue_client = None
        token = os.environ.get("GITHUB_TOKEN", "")
        if args.apply_issues and (not args.repo or not token):
            raise MonitorError("missing_github_auth", "--apply-issues requires --repo / GITHUB_REPOSITORY and GITHUB_TOKEN")
        if args.repo and token:
            issue_client = GitHubIssueClient(args.repo, token)

        branches = _list_remote_sync_branches(repo_root)
        result = evaluate_and_sync(
            state=state,
            http_get_fn=lambda u: default_http_get(u),
            git_ls_remote_fn=lambda g: default_git_ls_remote(g),
            issue_client=issue_client,
            open_branches=branches,
            apply_issues=args.apply_issues,
        )
    except MonitorError as exc:
        err_payload = {"status": "ERROR", "error_code": exc.code, "message": exc.message}
        if args.output:
            Path(args.output).write_text(json.dumps(err_payload, indent=2) + "\n", encoding="utf-8")
        print(json.dumps(err_payload, indent=2), file=sys.stderr)
        return 1

    encoded = json.dumps(result, indent=2) + "\n"
    if args.output:
        Path(args.output).parent.mkdir(parents=True, exist_ok=True)
        Path(args.output).write_text(encoded, encoding="utf-8")
    print(encoded, end="")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
