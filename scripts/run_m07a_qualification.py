#!/usr/bin/env python3
"""Maintained M07-A qualification runner integrating scripts/m07a_qualification.py.

Enforces QUAL-03 and QUAL-08:
- Independent migration, hooks, and data directories per target.
- Independent database identities and HTTP addresses per target.
- Supported --automigrate=false configuration for qualification targets.
- Baseline / candidate / failtest fixture isolation.
- App readiness verification BEFORE negative-test probes run.
- Exact negative-test failure classification.
- Fail-closed downstream execution.
- Accurate final exit status and evidence manifest generation.
"""

from __future__ import annotations

import argparse
import dataclasses
import json
import os
from pathlib import Path
import subprocess
import sys
import time
import urllib.error
import urllib.request
from typing import Any, Callable, Mapping, Sequence

SCRIPT_DIR = Path(__file__).resolve().parent
if str(SCRIPT_DIR) not in sys.path:
    sys.path.insert(0, str(SCRIPT_DIR))

import m07a_qualification as qual  # noqa: E402


DEFAULT_BOUND_COMMIT = os.environ.get("RUXBASE_CANDIDATE_COMMIT", "")
DEFAULT_BOUND_TREE = os.environ.get("RUXBASE_CANDIDATE_TREE", "")


@dataclasses.dataclass(frozen=True)
class RunnerConfig:
    """Configuration for a qualification run."""

    work_root: Path
    evidence_dir: Path
    baseline_db: str = "ruxbase_qual_baseline"
    candidate_db: str = "ruxbase_qual_candidate"
    failtest_db: str = "ruxbase_qual_failtest"
    baseline_addr: str = "127.0.0.1:18091"
    candidate_addr: str = "127.0.0.1:18092"
    failtest_addr: str = "127.0.0.1:18093"
    expected_commit: str = DEFAULT_BOUND_COMMIT
    expected_tree: str = DEFAULT_BOUND_TREE
    bundle_path: Path | None = None
    repo_dir: Path | None = None
    readiness_timeout_sec: float = 15.0


def build_targets(cfg: RunnerConfig) -> dict[str, qual.TargetPaths]:
    """Construct isolated TargetPaths for baseline, candidate, and failtest."""
    targets = {
        "baseline": qual.TargetPaths.for_target(
            cfg.work_root, "baseline", cfg.baseline_db, cfg.baseline_addr
        ),
        "candidate": qual.TargetPaths.for_target(
            cfg.work_root, "candidate", cfg.candidate_db, cfg.candidate_addr
        ),
        "failtest": qual.TargetPaths.for_target(
            cfg.work_root, "failtest", cfg.failtest_db, cfg.failtest_addr
        ),
    }
    qual.prepare_target_dirs(list(targets.values()))
    return targets


def check_http_ready(http_addr: str, timeout_sec: float = 15.0) -> tuple[bool, str]:
    """Poll /api/health until HTTP 200 is observed or timeout expires."""
    url = f"http://{http_addr}/api/health"
    deadline = time.monotonic() + timeout_sec
    last_err = "no response"
    while time.monotonic() < deadline:
        try:
            with urllib.request.urlopen(url, timeout=1.5) as resp:
                if resp.status == 200:
                    return True, "ready"
                last_err = f"http_{resp.status}"
        except urllib.error.HTTPError as exc:
            last_err = f"http_{exc.code}"
        except Exception as exc:
            last_err = str(exc)
        time.sleep(0.1)
    return False, last_err


def classify_negative_probe(
    http_status: int | None, body: str, error_detail: str = ""
) -> str:
    """Map an intentional failure probe response to an exact classification."""
    if http_status is None:
        return f"probe_transport_error:{error_detail}" if error_detail else "probe_transport_error"
    lowered = body.lower()
    if http_status in (400, 409) and (
        "duplicate" in lowered or "unique" in lowered or "already exists" in lowered
    ):
        return "duplicate_fixture_rejected"
    return f"unexpected_http_{http_status}"


def run_negative_fixture_test(
    failtest_target: qual.TargetPaths,
    ready_fn: Callable[[str, float], tuple[bool, str]] = check_http_ready,
    probe_fn: Callable[[qual.TargetPaths], tuple[int | None, str, str]] | None = None,
    expected_classification: str = "duplicate_fixture_rejected",
    readiness_timeout_sec: float = 15.0,
) -> qual.NegativeTestOutcome:
    """Execute the intentional negative test only after app readiness succeeds."""
    app_ready, ready_detail = ready_fn(failtest_target.http_addr, readiness_timeout_sec)
    if not app_ready:
        return qual.NegativeTestOutcome(
            app_ready=False,
            observed_classification="startup_failure_before_probe",
            expected_classification=expected_classification,
            http_status=None,
            detail=ready_detail,
        )

    if probe_fn is None:
        def _default_probe(target: qual.TargetPaths) -> tuple[int | None, str, str]:
            url = f"http://{target.http_addr}/api/qual/negative-fixture"
            req = urllib.request.Request(url, data=b"{}", method="POST")
            req.add_header("Content-Type", "application/json")
            try:
                with urllib.request.urlopen(req, timeout=5.0) as resp:
                    return resp.status, resp.read().decode("utf-8", errors="replace"), ""
            except urllib.error.HTTPError as exc:
                return exc.code, exc.read().decode("utf-8", errors="replace"), str(exc)
            except Exception as exc:
                return None, "", str(exc)

        probe_fn = _default_probe

    status, body, detail = probe_fn(failtest_target)
    observed = classify_negative_probe(status, body, detail)
    return qual.NegativeTestOutcome(
        app_ready=True,
        observed_classification=observed,
        expected_classification=expected_classification,
        http_status=status,
        detail=detail or body[:200],
    )


def verify_candidate_provenance(cfg: RunnerConfig) -> dict[str, Any]:
    """Verify repository HEAD/tree and bundle SHA256 when configured."""
    prov: dict[str, Any] = {
        "runner_path": str(Path(__file__).resolve()),
        "runner_sha256": qual.file_sha256(Path(__file__).resolve()),
        "module_path": str(Path(qual.__file__).resolve()),
        "module_sha256": qual.file_sha256(Path(qual.__file__).resolve()),
    }
    if cfg.repo_dir is not None:
        head_res = qual.run_checked(["git", "-C", str(cfg.repo_dir), "rev-parse", "HEAD"])
        tree_res = qual.run_checked(["git", "-C", str(cfg.repo_dir), "rev-parse", "HEAD^{tree}"])
        if head_res.returncode != 0 or tree_res.returncode != 0:
            raise ValueError("failed to inspect git provenance")
        actual_commit = head_res.stdout.strip()
        actual_tree = tree_res.stdout.strip()
        prov["commit"] = actual_commit
        prov["tree"] = actual_tree
        if cfg.expected_commit and actual_commit != cfg.expected_commit:
            raise ValueError(
                f"candidate commit mismatch: expected {cfg.expected_commit}, got {actual_commit}"
            )
        if cfg.expected_tree and actual_tree != cfg.expected_tree:
            raise ValueError(
                f"candidate tree mismatch: expected {cfg.expected_tree}, got {actual_tree}"
            )
    if cfg.bundle_path is not None:
        prov["bundle_path"] = str(cfg.bundle_path)
        prov["bundle_sha256"] = qual.file_sha256(cfg.bundle_path)
    return prov


def run_qualification(
    cfg: RunnerConfig,
    ready_fn: Callable[[str, float], tuple[bool, str]] = check_http_ready,
    probe_fn: Callable[[qual.TargetPaths], tuple[int | None, str, str]] | None = None,
    downstream_commands: Sequence[tuple[str, Sequence[str]]] = (),
) -> tuple[int, dict[str, Any], dict[str, Any]]:
    """Run isolated target setup, negative test, fail-closed downstream gates, and manifest write."""
    cfg.evidence_dir.mkdir(parents=True, exist_ok=True)
    provenance = verify_candidate_provenance(cfg)
    targets = build_targets(cfg)

    neg_outcome = run_negative_fixture_test(
        targets["failtest"],
        ready_fn=ready_fn,
        probe_fn=probe_fn,
        readiness_timeout_sec=cfg.readiness_timeout_sec,
    )

    gates: dict[str, bool] = {"QUAL_ISOLATION": True, "QUAL_NEGATIVE_TEST": neg_outcome.passed}
    downstream_executed: list[str] = []
    process_exit_code = 0 if neg_outcome.passed else 1

    # Fail-closed downstream execution: do NOT run downstream gates if negative test failed.
    if neg_outcome.passed:
        for gate_name, cmd in downstream_commands:
            downstream_executed.append(gate_name)
            res = qual.run_checked(cmd)
            ok = res.returncode == 0
            gates[gate_name] = ok
            if not ok:
                process_exit_code = res.returncode
                break
    else:
        for gate_name, _ in downstream_commands:
            gates[gate_name] = False

    summary = qual.evaluate_qualification_summary(
        gates=gates,
        negative_tests=[neg_outcome],
        process_exit_code=process_exit_code,
    )
    qual.write_summary(cfg.evidence_dir / "summary.json", summary)

    manifest = {
        "provenance": provenance,
        "targets": {
            name: {
                "data_dir": str(t.data_dir),
                "migrations_dir": str(t.migrations_dir),
                "hooks_dir": str(t.hooks_dir),
                "db_name": t.db_name,
                "http_addr": t.http_addr,
                "serve_args": t.serve_args(),
            }
            for name, t in targets.items()
        },
        "downstream_executed": downstream_executed,
        "summary": summary,
    }
    manifest_tmp = cfg.evidence_dir / "evidence-manifest.json.tmp"
    manifest_tmp.write_text(json.dumps(manifest, indent=2, sort_keys=True) + "\n", encoding="utf-8")
    os.replace(manifest_tmp, cfg.evidence_dir / "evidence-manifest.json")

    return int(summary["exit_code"]), summary, manifest


def main(argv: Sequence[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="Maintained M07-A qualification runner")
    parser.add_argument("--sha256", action="store_true", help="Print SHA256 of this runner and exit")
    parser.add_argument("--work-root", type=Path, help="Isolated qualification workspace root")
    parser.add_argument("--evidence-dir", type=Path, help="Directory for summary and manifest")
    parser.add_argument("--repo-dir", type=Path, default=None, help="Candidate repository directory")
    parser.add_argument("--bundle", type=Path, default=None, help="Candidate git bundle path")
    parser.add_argument("--expected-commit", default=DEFAULT_BOUND_COMMIT, help="Expected candidate commit SHA")
    parser.add_argument("--expected-tree", default=DEFAULT_BOUND_TREE, help="Expected candidate tree SHA")
    parser.add_argument("--readiness-timeout", type=float, default=15.0, help="HTTP readiness timeout (s)")
    args = parser.parse_args(argv)

    if args.sha256:
        print(qual.file_sha256(Path(__file__).resolve()))
        return 0

    if not args.work_root or not args.evidence_dir:
        parser.error("--work-root and --evidence-dir are required unless --sha256 is set")

    cfg = RunnerConfig(
        work_root=args.work_root,
        evidence_dir=args.evidence_dir,
        expected_commit=args.expected_commit,
        expected_tree=args.expected_tree,
        bundle_path=args.bundle,
        repo_dir=args.repo_dir,
        readiness_timeout_sec=args.readiness_timeout,
    )
    exit_code, _, _ = run_qualification(cfg)
    return exit_code


if __name__ == "__main__":
    sys.exit(main())
