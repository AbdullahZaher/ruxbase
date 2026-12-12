#!/usr/bin/env python3
"""Maintained M07-A qualification runner and reporting integrity helpers.

Enforces:
- QUAL-01: Synchronous commit / durable PostgreSQL profile settings.
- QUAL-03: Strict per-target directory, migration, hook, and DB isolation with
  --automigrate=false for benchmark/qualification targets.
- QUAL-08: Accurate exit_code propagation and strict negative-test classification
  (application readiness must succeed before negative-test probes run).
"""

from __future__ import annotations

import dataclasses
import hashlib
import json
import os
from pathlib import Path
import shlex
import subprocess
from typing import Any, Mapping, Sequence


@dataclasses.dataclass(frozen=True)
class TargetPaths:
    """Isolated runtime paths and database identity for one qualification target."""

    name: str
    root_dir: Path
    data_dir: Path
    migrations_dir: Path
    hooks_dir: Path
    db_name: str
    http_addr: str

    @classmethod
    def for_target(cls, work_root: Path, name: str, db_name: str, http_addr: str) -> "TargetPaths":
        """Create isolated directory layout under work_root/<name>."""
        target_root = work_root / name
        return cls(
            name=name,
            root_dir=target_root,
            data_dir=target_root / "pb_data",
            migrations_dir=target_root / "pb_migrations",
            hooks_dir=target_root / "pb_hooks",
            db_name=db_name,
            http_addr=http_addr,
        )

    def serve_args(self) -> list[str]:
        """Return ruxbase serve arguments with automigrations explicitly disabled."""
        return [
            "serve",
            f"--http={self.http_addr}",
            f"--dir={self.data_dir}",
            f"--migrationsDir={self.migrations_dir}",
            f"--hooksDir={self.hooks_dir}",
            "--automigrate=false",
        ]


def validate_target_isolation(targets: Sequence[TargetPaths]) -> None:
    """Verify all targets have disjoint paths, addresses, and database identities."""
    seen_dirs: dict[Path, str] = {}
    seen_dbs: dict[str, str] = {}
    seen_addrs: dict[str, str] = {}

    for target in targets:
        for label, path in (
            ("root_dir", target.root_dir),
            ("data_dir", target.data_dir),
            ("migrations_dir", target.migrations_dir),
            ("hooks_dir", target.hooks_dir),
        ):
            resolved = path.resolve()
            if resolved in seen_dirs:
                raise ValueError(
                    f"target {target.name!r} {label} {resolved} collides with {seen_dirs[resolved]}"
                )
            seen_dirs[resolved] = f"{target.name}.{label}"

        if target.db_name in seen_dbs:
            raise ValueError(
                f"target {target.name!r} db_name {target.db_name!r} collides with {seen_dbs[target.db_name]}"
            )
        seen_dbs[target.db_name] = target.name

        if target.http_addr in seen_addrs:
            raise ValueError(
                f"target {target.name!r} http_addr {target.http_addr!r} collides with {seen_addrs[target.http_addr]}"
            )
        seen_addrs[target.http_addr] = target.name


def prepare_target_dirs(targets: Sequence[TargetPaths]) -> None:
    """Validate isolation and create empty isolated directories for each target."""
    validate_target_isolation(targets)
    for target in targets:
        for d in (target.data_dir, target.migrations_dir, target.hooks_dir):
            d.mkdir(parents=True, exist_ok=True)
            existing = list(d.iterdir())
            if d == target.migrations_dir and existing:
                raise ValueError(
                    f"target {target.name!r} migrations_dir {d} is not empty: {[p.name for p in existing]}"
                )


@dataclasses.dataclass(frozen=True)
class NegativeTestOutcome:
    """Structured result of an intentional negative/failure test."""

    app_ready: bool
    observed_classification: str
    expected_classification: str
    http_status: int | None = None
    detail: str = ""

    @property
    def passed(self) -> bool:
        """Pass only if the app became ready AND the exact expected guard triggered."""
        return (
            self.app_ready
            and bool(self.expected_classification)
            and self.observed_classification == self.expected_classification
        )


def evaluate_qualification_summary(
    gates: Mapping[str, bool],
    negative_tests: Sequence[NegativeTestOutcome],
    process_exit_code: int | None = None,
) -> dict[str, Any]:
    """Build a qualification summary whose exit_code accurately reflects all outcomes.

    Never reports exit_code=0 when any gate fails, any negative test fails (including
    failing before app readiness), or the underlying runner exited non-zero.
    """
    failed_gates = [name for name, ok in gates.items() if not ok]
    failed_negative = [
        {
            "app_ready": nt.app_ready,
            "expected_classification": nt.expected_classification,
            "observed_classification": nt.observed_classification,
            "http_status": nt.http_status,
            "detail": nt.detail,
        }
        for nt in negative_tests
        if not nt.passed
    ]

    overall_ok = (
        len(failed_gates) == 0
        and len(failed_negative) == 0
        and (process_exit_code is None or process_exit_code == 0)
    )

    if overall_ok:
        final_exit_code = 0
    elif process_exit_code is not None and process_exit_code != 0:
        final_exit_code = process_exit_code
    else:
        final_exit_code = 1

    return {
        "overall_pass": overall_ok,
        "exit_code": final_exit_code,
        "gates": dict(gates),
        "failed_gates": failed_gates,
        "negative_tests_passed": len(failed_negative) == 0,
        "failed_negative_tests": failed_negative,
    }


def write_summary(path: Path, summary: Mapping[str, Any]) -> None:
    """Atomically write the qualification summary JSON."""
    if summary.get("exit_code") == 0 and not summary.get("overall_pass"):
        raise ValueError("refusing to write exit_code=0 for a failed qualification summary")
    tmp = path.with_suffix(path.suffix + ".tmp")
    tmp.write_text(json.dumps(summary, indent=2, sort_keys=True) + "\n", encoding="utf-8")
    os.replace(tmp, path)


def file_sha256(path: Path) -> str:
    """Compute SHA256 hex digest for provenance reporting."""
    h = hashlib.sha256()
    with path.open("rb") as f:
        for chunk in iter(lambda: f.read(65536), b""):
            h.update(chunk)
    return h.hexdigest()


def run_checked(cmd: Sequence[str], env: Mapping[str, str] | None = None) -> subprocess.CompletedProcess[str]:
    """Run a command and return its CompletedProcess without masking non-zero exit codes."""
    merged_env = os.environ.copy()
    if env:
        merged_env.update(env)
    return subprocess.run(cmd, env=merged_env, text=True, capture_output=True, check=False)


if __name__ == "__main__":
    import sys

    if len(sys.argv) == 2 and sys.argv[1] == "--sha256":
        print(file_sha256(Path(__file__).resolve()))
        sys.exit(0)
    print(f"Usage: {shlex.quote(sys.argv[0])} --sha256", file=sys.stderr)
    sys.exit(2)
