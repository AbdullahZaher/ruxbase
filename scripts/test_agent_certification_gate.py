"""Positive and fail-closed negative tests for the Agent Certification evidence gate."""

import base64
import copy
import hashlib
import json
import unittest

from datetime import datetime, timezone

import agent_certification_gate
from agent_certification_gate import REPO, GateError, evaluate, main

FIXED_NOW = datetime(2026, 12, 11, tzinfo=timezone.utc)  # fixed test clock: no dependence on the real date

PR = 90
BASE_TIP, MERGE_BASE = "a" * 40, "b" * 40
CANDIDATE, TREE, HEAD = "c" * 40, "d" * 40, "e" * 40
HEAD_TREE, CERT_TREE = "9" * 40, "8" * 40
EVIDENCE = f"certification/pr-{PR}/"
CHANGED = ["docs/guide.md", "core/feature.go"]


def report_text(verdict="PASS", role="primary"):
    body = (f"# A11 {role} technical report\n\nCandidate commit {CANDIDATE}, tree {TREE}, base {MERGE_BASE}.\n\n"
            "## Inspected source\n\n- docs/guide.md\n- core/feature.go\n\n## Tests independently executed\n\n"
            "go test ./core/... : pass\n\n## Findings\n\nNone open.\n\n## Limitations\n\nSame model family.\n\n"
            f"## Verdict\n\n{verdict}\n")
    return (body + "\n" + "Detailed reasoning. " * 100).encode()


def record(role="primary", session="a11-session-1", **overrides):
    rec = {
        "schema_version": 1, "kind": "A11_AGENT_CERTIFICATION", "pr": PR, "role": role,
        "candidate": {"commit": CANDIDATE, "tree": TREE, "base": MERGE_BASE},
        "agent": {"name": "A11", "model": "model-x", "session_id": session, "invoked_at": "2026-12-10T17:00:00Z"},
        "independence": {"participated_in_implementation": False, "read_only": True, "implementer_session_ids": ["impl-1"]},
        "scope": {"critical": False, "categories": ["docs"]},
        "inspected_files": list(CHANGED),
        "evidence": [{"ref": f"{EVIDENCE}A11-{role}.md", "sha256": hashlib.sha256(report_text(role=role)).hexdigest()}],
        "tests_executed": [{"command": "go test ./core/...", "outcome": "pass"}],
        "findings": [{"id": "F1", "severity": "low", "mandatory": False, "status": "open"}],
        "limitations": ["Same underlying model family as the implementer."],
        "verdict": "PASS",
        "report": {"path": f"{EVIDENCE}A11-{role}.md", "sha256": hashlib.sha256(report_text(role=role)).hexdigest()},
    }
    rec.update(overrides)
    return rec


class FakeGitHub:
    def __init__(self):
        self.changed = list(CHANGED)
        self.evidence = {}
        self.put("primary", record())
        self.commits = [CANDIDATE, HEAD]
        self.after_status = "ahead"
        self.cand_tree = {"core": ("tree", "1" * 40), "docs": ("tree", "2" * 40)}
        self.head_tree = dict(self.cand_tree, certification=("tree", CERT_TREE))
        self.cert_tree = {f"pr-{PR}": ("tree", "3" * 40)}
        self.renames = {}

    def put(self, role, rec, report=None):
        self.evidence[f"{EVIDENCE}A11-{role}.json"] = json.dumps(rec).encode()
        self.evidence[f"{EVIDENCE}A11-{role}.md"] = report if report is not None else report_text(role=role)

    def __call__(self, path):
        if path == f"pulls/{PR}":
            return {"state": "open", "head": {"sha": HEAD, "repo": {"full_name": REPO}}, "base": {"sha": BASE_TIP}}
        if path.startswith(f"pulls/{PR}/commits"):
            return [{"sha": s} for s in self.commits]
        if path == f"commits/{HEAD}":
            return {"files": [{"filename": f} for f in self.evidence if f.startswith(EVIDENCE)]}
        if path == f"commits/{CANDIDATE}":
            return {"files": [{"filename": f} for f in self.changed]}
        if path == f"compare/{CANDIDATE}...{HEAD}":
            return {"status": self.after_status, "files": [{"filename": f, "status": "added"} for f in self.evidence]}
        if path == f"compare/{BASE_TIP}...{CANDIDATE}":
            return {"merge_base_commit": {"sha": MERGE_BASE}}
        if path.startswith(f"pulls/{PR}/files"):
            page = int(path.rsplit("page=", 1)[1])
            files = [dict({"filename": f, "status": "modified"}, **({"status": "renamed", "previous_filename": self.renames[f]} if f in self.renames else {}))
                     for f in self.changed]
            files += [{"filename": f, "status": "added"} for f in self.evidence]
            return files if page == 1 else []
        if path == f"git/commits/{CANDIDATE}":
            return {"tree": {"sha": TREE}, "committer": {"date": "2026-12-10T16:00:00Z"}}
        if path == f"git/commits/{HEAD}":
            return {"tree": {"sha": HEAD_TREE}}
        if path.startswith("git/trees/"):
            sha = path.rsplit("/", 1)[1]
            entries = {TREE: self.cand_tree, HEAD_TREE: self.head_tree, CERT_TREE: self.cert_tree}[sha]
            return {"truncated": False, "tree": [{"path": k, "type": t, "sha": h} for k, (t, h) in entries.items()]}
        if path.startswith("contents/"):
            name = path[len("contents/"):].split("?", 1)[0]
            return {"encoding": "base64", "content": base64.b64encode(self.evidence[name]).decode()}
        raise KeyError(path)


class AgentCertificationGateTests(unittest.TestCase):
    def setUp(self):
        self.gh = FakeGitHub()

    def fails(self, pattern):
        with self.assertRaisesRegex(GateError, pattern):
            evaluate(self.gh, PR, now=FIXED_NOW)

    def test_exact_candidate_with_complete_record_passes(self):
        result = evaluate(self.gh, PR, now=FIXED_NOW)
        self.assertEqual((result["candidate"], result["tree"], result["result"]), (CANDIDATE, TREE, "PASS"))
        self.assertFalse(result["critical"])

    def test_missing_evidence_fails_closed(self):
        self.gh.evidence = {}
        self.fails("no evidence commits")

    def test_stale_candidate_commit_rejected(self):
        self.gh.put("primary", record(candidate={"commit": "f" * 40, "tree": TREE, "base": MERGE_BASE}))
        self.fails("exact candidate commit")

    def test_stale_tree_rejected(self):
        self.gh.put("primary", record(candidate={"commit": CANDIDATE, "tree": "f" * 40, "base": MERGE_BASE}))
        self.fails("exact candidate tree")

    def test_non_pass_verdicts_rejected(self):
        for verdict in ("HOLD", "REQUEST_CHANGES", "INSUFFICIENT_EVIDENCE", None):
            self.gh.put("primary", record(verdict=verdict))
            with self.subTest(verdict=verdict), self.assertRaises(GateError):
                evaluate(self.gh, PR, now=FIXED_NOW)

    def test_open_mandatory_finding_blocks(self):
        self.gh.put("primary", record(findings=[{"id": "F9", "severity": "medium", "mandatory": True, "status": "open"}]))
        self.fails("open mandatory finding F9")

    def test_open_high_severity_is_mandatory(self):
        self.gh.put("primary", record(findings=[{"id": "F8", "severity": "high", "mandatory": False, "status": "open"}]))
        self.fails("open mandatory finding F8")

    def test_self_certification_rejected(self):
        rec = record()
        rec["independence"]["implementer_session_ids"] = ["a11-session-1"]
        self.gh.put("primary", rec)
        self.fails("also an implementer")

    def test_participation_rejected(self):
        rec = record()
        rec["independence"]["participated_in_implementation"] = True
        self.gh.put("primary", rec)
        self.fails("must not have participated")

    def test_inspection_must_cover_every_changed_file(self):
        self.gh.put("primary", record(inspected_files=["docs/guide.md"]))
        self.fails("not inspected")

    def test_failed_independent_test_blocks(self):
        self.gh.put("primary", record(tests_executed=[{"command": "go test ./...", "outcome": "fail"}]))
        self.fails("test failed")

    def test_no_executed_tests_blocks(self):
        self.gh.put("primary", record(tests_executed=[{"command": "go test ./...", "outcome": "not_run", "reason": "no db"}]))
        self.fails("at least one passing test")

    def test_report_checksum_tamper_detected(self):
        self.gh.evidence[f"{EVIDENCE}A11-primary.md"] = report_text().replace(b"None open", b"None  open")
        self.fails("checksum mismatch")

    def test_template_report_rejected(self):
        short = f"{CANDIDATE} {TREE} findings limitations verdict tests PASS".encode()
        digest = hashlib.sha256(short).hexdigest()
        self.gh.put("primary", record(report={"path": f"{EVIDENCE}A11-primary.md", "sha256": digest},
                                      evidence=[{"ref": "external", "sha256": digest}]), report=short)
        self.fails("too short")

    def test_non_evidence_change_after_candidate_rejected(self):
        self.gh.evidence["core/sneaky.go"] = b"package core"
        self.fails("may only add evidence")

    def test_candidate_must_not_touch_certification_evidence(self):
        self.gh.changed.append("certification/pr-84/A11-primary.json")
        self.fails("must not modify certification evidence")

    def test_critical_scope_requires_secondary_assessment(self):
        self.gh.changed.append(".github/workflows/ci.yml")
        rec = record(inspected_files=CHANGED + [".github/workflows/ci.yml"], scope={"critical": True})
        self.gh.put("primary", rec)
        self.fails("secondary")
        self.gh.put("secondary", copy.deepcopy(record(role="secondary", session="a11-session-2",
                                                      inspected_files=rec["inspected_files"], scope={"critical": True})))
        self.assertTrue(evaluate(self.gh, PR, now=FIXED_NOW)["critical"])

    def test_critical_paths_must_be_classified_critical(self):
        self.gh.changed.append("scripts/release_publication_gate.py")
        files = CHANGED + ["scripts/release_publication_gate.py"]
        self.gh.put("primary", record(inspected_files=files))
        self.gh.put("secondary", record(role="secondary", session="a11-session-2", inspected_files=files))
        self.fails("did not classify")

    def test_secondary_must_be_a_separate_session(self):
        self.gh.put("primary", record(scope={"critical": True}))
        self.gh.put("secondary", record(role="secondary", session="a11-session-1", scope={"critical": True}))
        self.fails("separate agent sessions")

    def test_fork_evidence_rejected(self):
        original = self.gh.__call__

        def fork(path):
            reply = original(path)
            if path == f"pulls/{PR}":
                reply["head"]["repo"] = {"full_name": "someone/fork"}
            return reply
        with self.assertRaisesRegex(GateError, "same-repository"):
            evaluate(fork, PR, now=FIXED_NOW)

    def test_hidden_change_after_candidate_detected_by_tree(self):
        # A11-S-1: file lists can truncate; the exact tree comparison cannot.
        self.gh.head_tree["core"] = ("tree", "f" * 40)
        self.fails("head tree differs")

    def test_head_editing_other_prs_evidence_rejected(self):
        self.gh.cert_tree["pr-84"] = ("tree", "4" * 40)
        self.fails("evidence of other pull requests")

    def test_truncated_evidence_file_list_rejected(self):
        for i in range(300):
            self.gh.evidence[f"{EVIDENCE}pad{i}.txt"] = b"x"
        self.fails("^no evidence commits")

    def test_rename_source_counts_for_scope_and_coverage(self):
        # A11-S-2: renaming the gate away from a critical path is still critical scope.
        self.gh.changed = ["docs/old-gate.txt"]
        self.gh.renames = {"docs/old-gate.txt": "scripts/agent_certification_gate.py"}
        self.gh.put("primary", record(inspected_files=["docs/old-gate.txt"]))
        self.fails("not inspected")
        self.gh.put("primary", record(inspected_files=["docs/old-gate.txt", "scripts/agent_certification_gate.py"]))
        self.fails("did not classify")

    def test_head_moved_since_run_started(self):
        # A11-S-3
        with self.assertRaisesRegex(GateError, "head moved"):
            evaluate(self.gh, PR, expected_head="0" * 40, now=FIXED_NOW)
        self.assertEqual(evaluate(self.gh, PR, expected_head=HEAD, now=FIXED_NOW)["head"], HEAD)

    def test_keyword_stuffed_report_rejected(self):
        # A11-S-4
        stuffed = report_text().replace(b"## Verdict\n\nPASS", b"## Verdict\n\nNOT PASS (keywords: PASS)")
        digest = hashlib.sha256(stuffed).hexdigest()
        self.gh.put("primary", record(report={"path": f"{EVIDENCE}A11-primary.md", "sha256": digest},
                                      evidence=[{"ref": f"{EVIDENCE}A11-primary.md", "sha256": digest}]), report=stuffed)
        self.fails("unambiguous PASS verdict line")

    def test_nonexistent_evidence_ref_rejected(self):
        rec = record()
        rec["evidence"].append({"ref": f"{EVIDENCE}missing.log", "sha256": "0" * 64})
        self.gh.put("primary", rec)
        self.fails("not in this PR's evidence directory")

    def test_secondary_cannot_reuse_primary_report(self):
        self.gh.put("primary", record(scope={"critical": True}))
        sec = record(role="secondary", session="a11-session-2", scope={"critical": True})
        primary_sha = hashlib.sha256(report_text(role="primary")).hexdigest()
        sec["report"] = {"path": f"{EVIDENCE}A11-primary.md", "sha256": primary_sha}
        sec["evidence"] = [{"ref": f"{EVIDENCE}A11-primary.md", "sha256": primary_sha}]
        self.gh.put("secondary", sec)
        self.fails("its own technical report")

    def test_whitespace_session_id_rejected(self):
        for session in ("impl-1 ", "impl-1\n", "IMPL-1"):
            self.gh.put("primary", record(session=session))
            with self.subTest(session=session), self.assertRaises(GateError):
                evaluate(self.gh, PR, now=FIXED_NOW)

    def test_qualified_pass_in_prose_rejected(self):
        text = report_text().replace(b"## Verdict\n\nPASS", b"## Verdict\n\nPASS, conditional on fixing the open items")
        digest = hashlib.sha256(text).hexdigest()
        self.gh.put("primary", record(report={"path": f"{EVIDENCE}A11-primary.md", "sha256": digest},
                                      evidence=[{"ref": f"{EVIDENCE}A11-primary.md", "sha256": digest}]), report=text)
        self.fails("first line must be exactly PASS|non-PASS")

    def test_invoked_at_must_follow_candidate_and_not_be_future(self):
        for when in ("2001-01-01T00:00:00Z", "2099-01-01T00:00:00Z", "2026-12-10"):
            rec = record()
            rec["agent"]["invoked_at"] = when
            self.gh.put("primary", rec)
            with self.subTest(when=when), self.assertRaises(GateError):
                evaluate(self.gh, PR, now=FIXED_NOW)

    def test_unreferenced_evidence_file_rejected(self):
        self.gh.evidence[f"{EVIDENCE}notes.md"] = b"unreviewed"
        self.fails("not referenced")

    def test_prose_after_bare_pass_is_not_interpreted(self):
        """The gate does not parse prose; the JSON verdict and findings are authoritative (documented)."""
        text = report_text().replace(b"## Verdict\n\nPASS", b"## Verdict\n\nPASS\n\nCovers the candidate code and docs.")
        digest = hashlib.sha256(text).hexdigest()
        self.gh.put("primary", record(report={"path": f"{EVIDENCE}A11-primary.md", "sha256": digest},
                                      evidence=[{"ref": f"{EVIDENCE}A11-primary.md", "sha256": digest}]), report=text)
        self.assertEqual(evaluate(self.gh, PR, now=FIXED_NOW)["result"], "PASS")

    def test_failed_probe_needs_linked_low_finding(self):
        failing = [{"command": "probe", "outcome": "fail", "finding": "F1"}, {"command": "go test", "outcome": "pass"}]
        self.gh.put("primary", record(tests_executed=failing))
        self.assertEqual(evaluate(self.gh, PR, now=FIXED_NOW)["result"], "PASS")
        self.gh.put("primary", record(tests_executed=[dict(failing[0], finding="nope"), failing[1]]))
        self.fails("without a linked")
        self.gh.put("primary", record(tests_executed=failing,
                                      findings=[{"id": "F1", "severity": "medium", "mandatory": False, "status": "open"}]))
        self.fails("without a linked")

    def test_lowercase_hold_qualifier_rejected(self):
        text = report_text().replace(b"## Verdict\n\nPASS", b"## Verdict\n\nPASS. Owner should hold the merge.")
        digest = hashlib.sha256(text).hexdigest()
        self.gh.put("primary", record(report={"path": f"{EVIDENCE}A11-primary.md", "sha256": digest},
                                      evidence=[{"ref": f"{EVIDENCE}A11-primary.md", "sha256": digest}]), report=text)
        self.fails("first line must be exactly PASS|non-PASS")

    def test_hedged_or_contradicted_verdicts_rejected(self):
        for hedge in (b"PASS, subject to the owner restoring approvals.", b"PASS only if the App is configured.",
                      b"PASS\u2014with caveats.".decode("unicode_escape").encode()):
            text = report_text().replace(b"## Verdict\n\nPASS", b"## Verdict\n\n" + hedge)
            digest = hashlib.sha256(text).hexdigest()
            self.gh.put("primary", record(report={"path": f"{EVIDENCE}A11-primary.md", "sha256": digest},
                                          evidence=[{"ref": f"{EVIDENCE}A11-primary.md", "sha256": digest}]), report=text)
            with self.subTest(hedge=hedge), self.assertRaises(GateError):
                evaluate(self.gh, PR, now=FIXED_NOW)

    def test_head_moving_during_evaluation_rejected(self):
        original, calls = self.gh.__call__, []

        def moving(path):
            reply = original(path)
            if path == f"pulls/{PR}":
                calls.append(1)
                if len(calls) > 1:
                    reply["head"]["sha"] = "0" * 40
            return reply
        with self.assertRaisesRegex(GateError, "moved during evaluation"):
            evaluate(moving, PR, now=FIXED_NOW)

    def test_cli_reports_fail_closed_on_api_error(self):
        import agent_certification_gate as gate

        def boom(_path):
            raise OSError("network down")
        saved, gate.gh_api = gate.gh_api, boom
        try:
            self.assertEqual(main(["--pr", str(PR)]), 1)
        finally:
            gate.gh_api = saved


if __name__ == "__main__":
    unittest.main()
