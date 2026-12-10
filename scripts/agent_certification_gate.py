#!/usr/bin/env python3
"""Fail-closed Agent Certification evidence gate for pull requests.

Read-only: inspects GitHub API data for one pull request and decides whether its
committed A11 agent certification evidence certifies the exact candidate. It never
checks out or executes pull request code. The canonical workflow runs this file from
the default branch (``pull_request_target``) and publishes the
``agent-certification`` commit status; see
docs/roadmap/SOLO-MAINTAINER-CERTIFICATION.md.

Evidence layout (committed on top of the frozen candidate, nothing else after it)::

    certification/pr-<N>/<name>.json   machine-readable A11 record (schema below)
    certification/pr-<N>/<name>.md     the agent's own full technical report

Any error, missing datum or unexpected shape is a FAIL.
"""

from __future__ import annotations

import argparse
import base64
import hashlib
import json
import os
import re
import subprocess
import sys
from datetime import datetime, timedelta, timezone
from fnmatch import fnmatch
from urllib.parse import quote

REPO = os.environ.get("GITHUB_REPOSITORY", "AbdullahZaher/ruxbase")
STATUS_CONTEXT = "agent-certification"
SCHEMA_VERSION = 1
SHA_RE = re.compile(r"^[0-9a-f]{40}$")
SHA256_RE = re.compile(r"^[0-9a-f]{64}$")
VERDICTS = {"PASS", "REQUEST_CHANGES", "HOLD"}
SEVERITIES = {"critical", "high", "medium", "low", "info"}
FINDING_STATUS = {"open", "resolved"}
TEST_OUTCOMES = {"pass", "fail", "not_run"}
ROLES = {"primary", "secondary"}
MIN_REPORT_CHARS = 1500
GITHUB_FILE_LIST_CAP = 300  # compare/commit file lists silently truncate here
SESSION_RE = re.compile(r"^\S{3,200}$")
VERDICT_LINE_RE = re.compile(r"^[#>*\s_-]*verdict[*_\s]*[:\-\u2014]?[*_\s`]*(PASS|REQUEST_CHANGES|HOLD)\b", re.IGNORECASE | re.MULTILINE)
NEGATING_RE = re.compile(r"\b(NOT\s+(A\s+)?PASS|REQUEST_CHANGES|HOLD|FAIL(ED|S)?|INSUFFICIENT_EVIDENCE)\b")
REPORT_SECTIONS = ("findings", "limitations", "verdict", "tests")
# Changes to these paths are critical security/integrity scope and need a second
# independent agent assessment (policy: "critical security, data integrity, migration
# and release changes").
CRITICAL_PATTERNS = (
    ".github/*", "scripts/*", "migrations/*", "AGENTS.md", "docs/roadmap/SOLO-MAINTAINER-CERTIFICATION.md",
    "docs/releases/*", "*auth*", "*security*", "*crypto*", "*permission*", "*migration*",
    "UPSTREAM.lock.json", "go.mod", "go.sum", "Dockerfile*", "Makefile", "*.goreleaser*", "*compose*.y*ml",
    "ui/package.json", "ui/package-lock.json", "certification/*",
)


class GateError(ValueError):
    """Certification evidence failed a required check."""


def require(condition, message):
    if not condition:
        raise GateError(message)


def is_critical_path(path):
    return any(fnmatch(path, pattern) for pattern in CRITICAL_PATTERNS)


def nonempty_str(value):
    return isinstance(value, str) and value.strip() != ""


def parse_utc(value):
    return datetime.strptime(re.sub(r"\.\d+Z$", "Z", value), "%Y-%m-%dT%H:%M:%SZ").replace(tzinfo=timezone.utc)


def validate_record(record, *, pr_number, candidate, tree, base, changed_files, head_files, candidate_time=None, now=None):
    """Validate one A11 JSON record. Returns the record's role and agent session."""
    require(isinstance(record, dict), "record is not a JSON object")
    require(record.get("schema_version") == SCHEMA_VERSION, "unsupported schema_version")
    require(record.get("kind") == "A11_AGENT_CERTIFICATION", "kind must be A11_AGENT_CERTIFICATION")
    require(record.get("pr") == pr_number, "record names a different pull request")
    require(record.get("role") in ROLES, "role must be primary or secondary")

    cand = record.get("candidate")
    require(isinstance(cand, dict), "candidate block missing")
    require(cand.get("commit") == candidate, "record does not certify the exact candidate commit")
    require(cand.get("tree") == tree, "record does not certify the exact candidate tree")
    require(cand.get("base") == base, "record does not name the exact merge-base")

    agent = record.get("agent")
    require(isinstance(agent, dict) and all(nonempty_str(agent.get(k)) for k in ("name", "model", "session_id", "invoked_at")),
            "agent provenance (name, model, session_id, invoked_at) incomplete")
    require(SESSION_RE.fullmatch(agent["session_id"]), "agent session_id must be a single token without whitespace")
    require(re.fullmatch(r"\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d+)?Z", agent["invoked_at"]), "invoked_at must be an ISO 8601 UTC timestamp")
    if candidate_time is not None:
        invoked = parse_utc(agent["invoked_at"])
        require(candidate_time <= invoked <= (now or datetime.now(timezone.utc)) + timedelta(minutes=5),
                "invoked_at must fall between the candidate commit time and now")
    require(agent["name"] == "A11", "certifying agent must be A11")
    indep = record.get("independence")
    require(isinstance(indep, dict), "independence block missing")
    require(indep.get("participated_in_implementation") is False, "A11 must not have participated in the candidate")
    require(indep.get("read_only") is True, "A11 must have operated read-only")
    implementers = indep.get("implementer_session_ids")
    require(isinstance(implementers, list) and implementers and all(nonempty_str(s) for s in implementers),
            "implementer_session_ids must list the implementing sessions")
    require(agent["session_id"].casefold() not in {i.strip().casefold() for i in implementers}, "A11 session is also an implementer session")

    scope = record.get("scope")
    require(isinstance(scope, dict) and isinstance(scope.get("critical"), bool), "scope.critical must be a boolean")
    inspected = record.get("inspected_files")
    require(isinstance(inspected, list) and inspected and all(nonempty_str(p) for p in inspected), "inspected_files missing")
    missing = sorted(set(changed_files) - set(inspected))
    require(not missing, f"changed files not inspected by A11: {missing[:10]}")

    evidence = record.get("evidence")
    require(isinstance(evidence, list) and evidence, "evidence references missing")
    for item in evidence:
        require(isinstance(item, dict) and nonempty_str(item.get("ref")) and SHA256_RE.match(str(item.get("sha256", ""))),
                "each evidence item needs ref and sha256")
        if item["ref"].startswith("certification/"):
            require(item["ref"] in head_files, f"evidence file not in this PR's evidence directory: {item['ref']}")
            require(hashlib.sha256(head_files[item["ref"]]).hexdigest() == item["sha256"], f"evidence checksum mismatch: {item['ref']}")

    tests = record.get("tests_executed")
    require(isinstance(tests, list) and tests, "tests_executed missing")
    for test in tests:
        require(isinstance(test, dict) and nonempty_str(test.get("command")) and test.get("outcome") in TEST_OUTCOMES,
                "each test needs command and outcome pass|fail|not_run")
        if test["outcome"] == "fail":
            # A failed test is accepted only when tied to a finding A11 rated low/info and not mandatory.
            linked = next((f for f in record.get("findings") or [] if isinstance(f, dict) and f.get("id") == test.get("finding")), None)
            require(linked is not None and linked.get("severity") in {"low", "info"} and linked.get("mandatory") is False,
                    f"independently executed test failed without a linked low/info non-mandatory finding: {test['command']}")
        if test["outcome"] == "not_run":
            require(nonempty_str(test.get("reason")), "not_run tests need a reason")
    require(any(t["outcome"] == "pass" for t in tests), "A11 must independently execute at least one passing test")

    findings = record.get("findings")
    require(isinstance(findings, list), "findings must be a list (empty when none)")
    for f in findings:
        require(isinstance(f, dict) and nonempty_str(f.get("id")) and f.get("severity") in SEVERITIES
                and isinstance(f.get("mandatory"), bool) and f.get("status") in FINDING_STATUS, "malformed finding")
        mandatory = f["mandatory"] or f["severity"] in {"critical", "high"}
        require(not (mandatory and f["status"] == "open"), f"open mandatory finding {f['id']}")
    require(isinstance(record.get("limitations"), list) and all(nonempty_str(x) for x in record["limitations"]),
            "limitations must be a list of statements (may be empty)")

    require(record.get("verdict") in VERDICTS, "verdict must be PASS, REQUEST_CHANGES or HOLD")
    require(record["verdict"] == "PASS", f"A11 verdict is {record['verdict']}")

    report = record.get("report")
    require(isinstance(report, dict) and nonempty_str(report.get("path")) and SHA256_RE.match(str(report.get("sha256", ""))),
            "report path and sha256 required")
    require(report["path"] in head_files, "technical report file not found in evidence directory")
    body = head_files[report["path"]]
    require(hashlib.sha256(body).hexdigest() == report["sha256"], "technical report checksum mismatch")
    text = body.decode("utf-8", errors="strict")
    require(len(text) >= MIN_REPORT_CHARS, "technical report is too short to be a full report")
    require(candidate in text and tree in text, "technical report does not name the exact commit and tree")
    lower = text.lower()
    require(all(section in lower for section in REPORT_SECTIONS), "technical report lacks findings/limitations/verdict/tests sections")
    verdicts = VERDICT_LINE_RE.findall(text)
    require(verdicts and all(v.upper() == "PASS" for v in verdicts), "technical report does not state an unambiguous PASS verdict line")
    section = re.split(r"^#+\s*verdict\b.*$", text, flags=re.IGNORECASE | re.MULTILINE)
    require(len(section) == 2, "technical report needs exactly one Verdict heading")
    verdict_body = re.split(r"^#+\s", section[1], maxsplit=1, flags=re.MULTILINE)[0]
    require(verdict_body.isascii(), "Verdict section must be plain ASCII")
    require(not re.search(r"verdict\W{0,5}(REQUEST_CHANGES|HOLD)", section[0] + verdict_body, re.IGNORECASE),
            "technical report states a non-PASS verdict")
    first = next((line.strip().strip("*_`").strip() for line in verdict_body.splitlines() if line.strip()), "")
    require(first == "PASS", "the Verdict section's first line must be exactly PASS")
    require(not NEGATING_RE.search(verdict_body), "Verdict section contains a non-PASS verdict token")
    return record["role"], agent["session_id"], scope["critical"], report["sha256"]


def tree_entries(api, sha):
    tree = api(f"git/trees/{sha}")
    require(tree.get("truncated") is False, "tree listing truncated")
    return {e["path"]: (e["type"], e["sha"]) for e in tree["tree"]}


def require_only_evidence_differs(api, candidate_tree, head_tree, pr_number):
    """Exact tree check: head == candidate except for certification/pr-<N>/ (independent of file-list caps)."""
    cand, head = tree_entries(api, candidate_tree), tree_entries(api, head_tree)
    require({k: v for k, v in cand.items() if k != "certification"} == {k: v for k, v in head.items() if k != "certification"},
            "head tree differs from the candidate outside certification/")
    require("certification" in head and head["certification"][0] == "tree", "head has no certification directory")
    cert_head = tree_entries(api, head["certification"][1])
    cert_cand = tree_entries(api, cand["certification"][1]) if "certification" in cand else {}
    own = f"pr-{pr_number}"
    require(own not in cert_cand, "candidate already contains this PR's evidence directory")
    require({k: v for k, v in cert_cand.items() if k != own} == {k: v for k, v in cert_head.items() if k != own},
            "head changes certification evidence of other pull requests")
    require(own in cert_head and cert_head[own][0] == "tree", "evidence directory missing at head")


def evaluate(api, pr_number, expected_head=None, now=None):
    """Return a result dict for PR ``pr_number``; raise GateError on any failure."""
    pr = api(f"pulls/{pr_number}")
    require(pr.get("state") == "open", "pull request is not open")
    head = pr["head"]["sha"]
    require(expected_head is None or head == expected_head, "PR head moved since this run started; re-run on the new head")
    require(pr["head"]["repo"] and pr["head"]["repo"]["full_name"] == REPO, "evidence must come from a same-repository branch")
    evidence_dir = f"certification/pr-{pr_number}/"

    commits = []
    page = 1
    while True:
        batch = api(f"pulls/{pr_number}/commits?per_page=100&page={page}")
        commits += batch
        if len(batch) < 100:
            break
        page += 1
    require(commits and commits[-1]["sha"] == head, "commit list does not end at the PR head")

    # Candidate = newest commit whose own changes are not limited to this PR's evidence directory.
    candidate = None
    for item in reversed(commits):
        files = api(f"commits/{item['sha']}").get("files", [])
        paths = [f["filename"] for f in files] + [f["previous_filename"] for f in files if f.get("previous_filename")]
        if files and len(files) < GITHUB_FILE_LIST_CAP and all(p.startswith(evidence_dir) for p in paths):
            continue
        candidate = item["sha"]
        break
    require(candidate and candidate != head, f"no evidence commits under {evidence_dir} on top of the candidate")

    after = api(f"compare/{candidate}...{head}")
    require(after["status"] == "ahead", "head is not a descendant of the candidate")
    after_files = after.get("files", [])
    require(len(after_files) < GITHUB_FILE_LIST_CAP, "too many evidence files to verify")
    require(after_files and all(f["filename"].startswith(evidence_dir) and f["status"] == "added" for f in after_files),
            "commits after the candidate may only add evidence for this PR")

    base = api(f"compare/{pr['base']['sha']}...{candidate}")["merge_base_commit"]["sha"]
    changed, page = [], 1
    while True:
        batch = api(f"pulls/{pr_number}/files?per_page=100&page={page}")
        changed += batch
        if len(batch) < 100:
            break
        page += 1
    require(len(changed) < 3000, "candidate diff too large for verifiable inspection coverage")
    names = sorted({p for f in changed for p in (f["filename"], f.get("previous_filename")) if p and not p.startswith(evidence_dir)})
    require(names, "candidate has no changes relative to its base")
    require(not any(n.startswith("certification/") for n in names),
            "the candidate must not modify certification evidence (its own or historic)")
    for f in changed:
        if f["filename"].startswith(evidence_dir):
            require(f["status"] == "added", "evidence must be newly added by this PR")
    reviewable = names
    critical_paths = sorted(n for n in names if is_critical_path(n))
    cand_commit = api(f"git/commits/{candidate}")
    tree, candidate_time = cand_commit["tree"]["sha"], parse_utc(cand_commit["committer"]["date"])
    require_only_evidence_differs(api, tree, api(f"git/commits/{head}")["tree"]["sha"], pr_number)

    head_files = {}
    for f in after_files:
        blob = api(f"contents/{quote(f['filename'], safe='/')}?ref={head}")
        require(blob.get("encoding") == "base64", f"cannot read evidence file {f['filename']}")
        head_files[f["filename"]] = base64.b64decode(blob["content"])

    records = [p for p in head_files if p.endswith(".json")]
    require(records, "no A11 JSON record in the evidence directory")
    roles, sessions, reports, critical_declared = {}, set(), set(), False
    for path in sorted(records):
        try:
            record = json.loads(head_files[path].decode("utf-8"))
        except (UnicodeDecodeError, json.JSONDecodeError) as exc:
            raise GateError(f"{path}: invalid JSON ({exc})") from exc
        try:
            role, session, critical, report_sha = validate_record(record, pr_number=pr_number, candidate=candidate, tree=tree, base=base,
                                                      changed_files=reviewable, head_files=head_files,
                                                                  candidate_time=candidate_time, now=now)
        except GateError as exc:
            raise GateError(f"{path}: {exc}") from exc
        require(role not in roles, f"duplicate {role} A11 record")
        require(session.casefold() not in sessions, "A11 assessments must come from separate agent sessions")
        require(report_sha not in reports, "each A11 assessment needs its own technical report")
        reports.add(report_sha)
        roles[role], critical_declared = path, critical_declared or critical
        sessions.add(session.casefold())
    referenced = set(records)
    for path in records:
        rec = json.loads(head_files[path])
        referenced |= {rec["report"]["path"]} | {e["ref"] for e in rec["evidence"]}
    stray = sorted(set(head_files) - referenced)
    require(not stray, f"evidence files not referenced by any A11 record: {stray[:5]}")
    require("primary" in roles, "primary A11 record missing")
    critical = critical_declared or bool(critical_paths)
    if critical_paths:
        require(all(json.loads(head_files[p])["scope"]["critical"] for p in records),
                f"critical paths changed but A11 did not classify the scope as critical: {critical_paths[:5]}")
    if critical:
        require("secondary" in roles, "critical scope requires an additional independent (secondary) agent assessment")
    require(api(f"pulls/{pr_number}")["head"]["sha"] == head, "PR head moved during evaluation; re-run on the new head")
    return {"pr": pr_number, "head": head, "candidate": candidate, "tree": tree, "base": base,
            "critical": critical, "critical_paths": critical_paths, "records": roles, "result": "PASS"}


def gh_api(path):
    out = subprocess.check_output(["gh", "api", f"repos/{REPO}/{path}"], text=True, timeout=60)
    return json.loads(out)


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("--pr", type=int, required=True)
    parser.add_argument("--head-sha", help="exact head SHA the status will be published on")
    args = parser.parse_args(argv)
    try:
        result = evaluate(gh_api, args.pr, expected_head=args.head_sha)
    except Exception as exc:  # fail closed on anything unexpected
        print(json.dumps({"pr": args.pr, "result": "FAIL", "reason": f"{type(exc).__name__}: {exc}"}))
        return 1
    print(json.dumps(result, indent=2))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
