#!/usr/bin/env python3
"""Read-only publication preflight against official upstream and authenticated GitHub evidence."""

from __future__ import annotations

import argparse
import base64
from urllib.parse import quote
import hashlib
import json
import os
import subprocess
import sys
from pathlib import Path

from version_alignment_gate import ARCHIVE_TAGS, BASE_TAG_RE, WITHDRAWN_TAG_RE, git, release_order, require, validate_repo_alignment

REPO = "ruxbase/ruxbase"
# The repository belongs to an organization, which cannot author comments. Publication stays
# bound to one named person, by the immutable numeric account id (AbdullahZaher).
MAINTAINER_ID = 29790195
AGENT_CERTIFICATION_CONTEXT = "agent-certification"
CI_JOBS = {
    "lint", "ui", "build", "dev (ubuntu-latest)", "dev (windows-latest)",
    "release-snapshot", "sdk", "test (17)", "test (18)",
}
# Bounded release qualification (ADR-RELEASE-QUALIFICATION.md). Functional checks are the CI_JOBS
# above; these cover race, recovery, stability, performance and supply chain on the exact commit.
QUALIFICATION_WORKFLOW = "release-qualification.yml"
QUALIFICATION_JOBS = {
    "race", "recovery (17)", "recovery (18)", "stability (17)", "stability (18)",
    "performance (quick)", "performance (standard)", "supply-chain", "windows-runtime",
}


def github(path, *, paginate=False, settings=False):
    args = ["gh", "api", path[1:] if path.startswith("/") else f"repos/{REPO}" + (f"/{path}" if path else "")]
    env = os.environ.copy()
    if settings:
        env["GH_TOKEN"] = env.get("RUXBASE_RELEASE_SETTINGS_TOKEN", "")
        require(env["GH_TOKEN"], "release-settings read token is missing")
    if paginate:
        args += ["--paginate", "--slurp"]
    return json.loads(subprocess.check_output(args, text=True, timeout=60, env=env))


def verify_qualification(api, sha, approval):
    """The named run is GitHub's latest qualification of this exact commit and every gate job passed."""
    pages = api(f"actions/workflows/{QUALIFICATION_WORKFLOW}/runs?head_sha={sha}&branch=main&event=workflow_dispatch&per_page=100",
                paginate=True)
    runs = [run for page in pages for run in page["workflow_runs"]
            if run["head_sha"] == sha and run["event"] == "workflow_dispatch" and run["head_branch"] == "main"]
    require(runs, "no release qualification run for the exact candidate")
    run = max(runs, key=lambda item: item["id"])
    require(run["id"] == json.loads(approval["body"])["qualification_run"],
            "owner authorization must name the latest release qualification run of the candidate")
    require(run["status"] == "completed" and run["conclusion"] == "success", "release qualification run did not pass")
    require(run.get("run_attempt") == 1, "a re-run does not qualify: dispatch a new release qualification run")
    require(approval["created_at"] > run["updated_at"], "publication authorization must be recorded after the qualification run")
    pages = api(f"actions/runs/{run['id']}/jobs?filter=latest&per_page=100", paginate=True)
    jobs = [job for page in pages for job in page["jobs"]]
    require(QUALIFICATION_JOBS <= {job["name"] for job in jobs} and all(job["conclusion"] == "success" for job in jobs),
            "required qualification jobs are missing, skipped or unsuccessful")
    return run


def verify_publication(api, manifest, tag, sha, tree, certification, authorization, agent_app_slug, agent_app_id, *, pre_tag=False):
    """Solo-maintainer model (docs/roadmap/SOLO-MAINTAINER-CERTIFICATION.md).

    The named maintainer account records both the independently invoked A11 agent certification and,
    as a separate later comment, that maintainer's publication authorization. Agent independence
    is enforced by the agent-certification status on the release preparation PR head.
    """
    repo = api("")
    require(repo["full_name"] == REPO, "publication preflight must run against the canonical repository")
    require(certification != authorization, "certification and authorization must be separate records")
    # Configured values, not an /apps lookup: a private App is not visible to the workflow token.
    require(isinstance(agent_app_slug, str) and agent_app_slug.strip() and isinstance(agent_app_id, int) and agent_app_id > 0,
            "configure the agent-certification App slug and ID")
    require(api("git/ref/heads/main")["object"]["sha"] == sha, "release commit must be the current origin/main head")
    require(api("immutable-releases", settings=True)["enabled"] is True, "GitHub immutable releases must be enabled")

    expected = {
        "tag": tag, "commit": sha, "tree": tree,
        "upstream_commit": manifest["integrated_commit"], "upstream_tree": manifest["integrated_tree"],
    }
    cert = api(f"issues/comments/{certification}")
    approval = api(f"issues/comments/{authorization}")
    for comment, user_id, kind in ((cert, MAINTAINER_ID, "A11_AGENT_CERTIFICATION"), (approval, MAINTAINER_ID, "PUBLICATION_AUTHORIZATION")):
        require(comment["user"]["id"] == user_id and comment["user"]["type"] == "User", f"unexpected author for {kind}")
        require(comment["created_at"] == comment["updated_at"], f"edited {kind} record; post a fresh record")
        body = json.loads(comment["body"])
        require(body["kind"] == kind and all(body.get(k) == v for k, v in expected.items()), f"{kind} does not match the exact candidate")
        if kind == "A11_AGENT_CERTIFICATION":
            require(body["result"] == "PASS" and body["unresolved_mandatory_findings"] == [], "independent certification must pass without unresolved mandatory findings")
            require(isinstance(body["evidence"], str) and body["evidence"].strip(), "independent certification must reference reviewed evidence")
            agent = body["agent"]
            require(agent["name"] == "A11" and all(isinstance(agent[k], str) and agent[k].strip() for k in ("model", "session_id")),
                    "agent certification must record A11 model and session provenance")
            require(body["participated_in_implementation"] is False and body["read_only"] is True,
                    "A11 must be read-only and independent of the candidate's implementation")
            require(isinstance(body["report_sha256"], str) and len(body["report_sha256"]) == 64,
                    "agent certification must pin its technical report checksum")
        else:
            require(body["decision"] == "GO" and type(body.get("qualification_run")) is int,
                    "owner authorization must explicitly approve publication and name the qualification run")
            if manifest["ruxbase_maintenance_revision"]:
                require(body.get("maintenance_adr_approved") is True, "owner must expressly approve ADR-0002 for maintenance publication")
    require(approval["created_at"] > cert["created_at"], "publication authorization must follow independent certification")
    prefix = f"https://api.github.com/repos/{REPO}/issues/"
    issue = cert["issue_url"]
    require(issue == approval["issue_url"] and issue.startswith(prefix) and issue[len(prefix):].isdigit(),
            "approval and certification must be GitHub comments on the same release preparation PR")
    pr = api(f"pulls/{issue[len(prefix):]}")
    require(pr["merged"] and pr["base"]["ref"] == "main" and pr["merge_commit_sha"] == sha,
            "candidate must be the exact protected merge of the release preparation PR")
    require(cert["created_at"] >= pr["merged_at"], "A11 must certify the exact merged candidate after merge")
    number = pr["number"]
    require(api(f"git/commits/{sha}")["tree"]["sha"] == api(f"git/commits/{pr['head']['sha']}")["tree"]["sha"] == tree,
            "release tree must equal the gated release-preparation PR head tree")
    cert_body = json.loads(cert["body"])
    report_path = cert_body["report_path"]
    require(isinstance(report_path, str) and report_path.startswith(f"certification/pr-{number}/") and ".." not in report_path,
            "agent certification must reference the release PR's committed A11 report")
    blob = api(f"contents/{quote(report_path, safe='/')}?ref={sha}")
    require(blob["encoding"] == "base64" and hashlib.sha256(base64.b64decode(blob["content"])).hexdigest() == cert_body["report_sha256"],
            "committed A11 report does not match the certification record checksum")
    statuses = api(f"commits/{pr['head']['sha']}/statuses?per_page=100", paginate=True)
    gate = [st for page in statuses for st in page if st["context"] == AGENT_CERTIFICATION_CONTEXT]
    latest = max(gate, key=lambda st: (st["created_at"], st["id"]), default=None)
    require(latest is not None and latest["state"] == "success" and latest["creator"]["login"] == f"{agent_app_slug}[bot]",
            "release preparation PR head lacks a passing agent-certification gate status from the certification App")

    runs = api(f"actions/workflows/ci.yml/runs?head_sha={sha}&branch=main&event=push&per_page=100", paginate=True)
    candidates = [run for page in runs for run in page["workflow_runs"]
                  if run["head_sha"] == sha and run["event"] == "push" and run["head_branch"] == "main"]
    require(candidates, "no post-merge CI run for exact candidate")
    run = max(candidates, key=lambda item: item["id"])
    require(run["conclusion"] == "success" and run["status"] == "completed", "latest exact-candidate CI run did not pass")
    pages = api(f"actions/runs/{run['id']}/jobs?filter=latest&per_page=100", paginate=True)
    jobs = [job for page in pages for job in page["jobs"]]
    # Several rulesets can apply to main; their rules combine, so examine every rule of each type.
    protection = {}
    for rule in api("rules/branches/main"):
        protection.setdefault(rule["type"], []).append(rule)
    require({"pull_request", "deletion", "non_fast_forward", "required_status_checks"} <= protection.keys(),
            "main must have active pull request, ref and required CI protections")
    status_rules = protection["required_status_checks"]
    rules = [check for rule in status_rules for check in rule["parameters"]["required_status_checks"]]
    require(any(rule["context"] == AGENT_CERTIFICATION_CONTEXT and rule.get("integration_id") == agent_app_id for rule in rules),
            "main must require the agent-certification status from the certification App")
    require(any(rule["parameters"].get("strict_required_status_checks_policy") is True for rule in status_rules),
            "main must require branches to be up to date so the gated head tree is the merged tree")
    job_names = {job["name"] for job in jobs}
    contexts = {rule["context"] for rule in rules} - {AGENT_CERTIFICATION_CONTEXT}
    require((CI_JOBS | contexts) <= job_names
            and all(job["conclusion"] == "success" for job in jobs), "required CI jobs are missing, skipped or unsuccessful")

    qualification = verify_qualification(api, sha, approval)

    releases = api("releases?per_page=100", paginate=True)
    require(not any(release["tag_name"] == tag for page in releases for release in page), "release identity already exists (including drafts)")
    # Use tuple ordering rather than GitHub's latest heuristic.
    require(not any(not release["draft"] and WITHDRAWN_TAG_RE.fullmatch(release["tag_name"]) for page in releases for release in page),
            "a release uses the withdrawn -rN version form")
    aligned = [release for page in releases for release in page
               if not release["draft"] and not release["prerelease"]
               and BASE_TAG_RE.fullmatch(release["tag_name"]) and release["tag_name"] not in ARCHIVE_TAGS]
    require(all(release.get("immutable") is True for release in aligned), "existing aligned release is not immutable")
    last_published = max((release["tag_name"] for release in aligned), key=release_order, default=None)
    require(manifest["published_ruxbase_version"] == last_published, "last published manifest identity disagrees with GitHub release history")
    refs = api(f"git/matching-refs/tags/{tag}")
    ref = next((ref for ref in refs if ref["ref"] == f"refs/tags/{tag}"), None)
    if pre_tag:
        require(ref is None, "proposed tag already exists")
    else:
        require(ref is not None and ref["object"]["type"] == "tag", "release requires an annotated tag")
        signed = api(f"git/tags/{ref['object']['sha']}")
        require(signed["tag"] == tag and signed["object"]["sha"] == sha and signed["object"]["type"] == "commit"
                and signed["verification"]["verified"] is True, "release tag must be signed, verified and name the exact candidate")
    return {**expected, "upstream_version": manifest["integrated_version"],
            "base_version": manifest["ruxbase_base_version"], "maintenance_revision": manifest["ruxbase_maintenance_revision"],
            "ledger": manifest["ledger_path"], "ci_run": run["html_url"], "qualification_run": qualification["html_url"], "certification": cert["html_url"],
            "publication_authorization": approval["html_url"], "tag_object": ref["object"]["sha"] if ref else None}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--tag", required=True)
    parser.add_argument("--certification", type=int, required=True, help="Issue-comment ID of the A11 agent certification record")
    parser.add_argument("--authorization", type=int, required=True, help="Owner GitHub issue-comment ID")
    parser.add_argument("--pre-tag", action="store_true", help="Verify the owner can create a new tag; does not create it")
    args = parser.parse_args()
    root = Path(__file__).resolve().parent.parent
    try:
        require(not git(root, "status", "--porcelain", "--untracked-files=no"), "release checkout has modified tracked files")
        manifest = validate_repo_alignment(root, verify_upstream=True, release_tag=args.tag)
        sha, tree = git(root, "rev-parse", "HEAD"), git(root, "rev-parse", "HEAD^{tree}")
        report = verify_publication(github, manifest, args.tag, sha, tree, args.certification, args.authorization,
                                    os.environ.get("RUXBASE_AGENT_CERT_APP_SLUG", ""),
                                    int(os.environ.get("RUXBASE_AGENT_CERT_APP_ID", "0") or 0), pre_tag=args.pre_tag)
        if not args.pre_tag:
            require(git(root, "rev-parse", f"refs/tags/{args.tag}") == report["tag_object"], "local and remote release tag objects differ")
    except (ValueError, OSError, KeyError, TypeError, subprocess.SubprocessError) as exc:
        print(f"Publication preflight: FAIL ({exc})", file=sys.stderr)
        return 1
    print(json.dumps(report, indent=2))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
