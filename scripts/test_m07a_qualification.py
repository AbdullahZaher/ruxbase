import http.server
import json
import sys
import tempfile
import threading
import unittest
from pathlib import Path

from m07a_qualification import (
    NegativeTestOutcome,
    TargetPaths,
    evaluate_qualification_summary,
    prepare_target_dirs,
    validate_target_isolation,
    write_summary,
)
from run_m07a_qualification import (
    RunnerConfig,
    run_qualification,
)


class M07AQualificationTest(unittest.TestCase):
    def test_target_paths_enforce_isolation_and_automigrate_false(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            targets = [
                TargetPaths.for_target(root, "baseline", "ruxbase_qual_base", "127.0.0.1:18091"),
                TargetPaths.for_target(root, "candidate", "ruxbase_qual_cand", "127.0.0.1:18092"),
                TargetPaths.for_target(root, "failtest", "ruxbase_qual_fail", "127.0.0.1:18093"),
            ]
            prepare_target_dirs(targets)
            for target in targets:
                args = target.serve_args()
                self.assertIn("--automigrate=false", args)
                self.assertIn(f"--dir={target.data_dir}", args)
                self.assertIn(f"--migrationsDir={target.migrations_dir}", args)
                self.assertIn(f"--hooksDir={target.hooks_dir}", args)
                self.assertTrue(target.migrations_dir.is_dir())

    def test_rejects_shared_migrations_or_db_identity(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            t1 = TargetPaths.for_target(root, "baseline", "same_db", "127.0.0.1:18091")
            t2 = TargetPaths.for_target(root, "candidate", "same_db", "127.0.0.1:18092")
            with self.assertRaisesRegex(ValueError, "db_name"):
                validate_target_isolation([t1, t2])

            t3 = TargetPaths(
                name="candidate",
                root_dir=root / "candidate",
                data_dir=root / "candidate" / "pb_data",
                migrations_dir=t1.migrations_dir,
                hooks_dir=root / "candidate" / "pb_hooks",
                db_name="other_db",
                http_addr="127.0.0.1:18092",
            )
            with self.assertRaisesRegex(ValueError, "migrations_dir"):
                validate_target_isolation([t1, t3])

    def test_rejects_nonempty_migrations_dir(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            t1 = TargetPaths.for_target(root, "candidate", "ruxbase_qual_cand", "127.0.0.1:18092")
            t1.migrations_dir.mkdir(parents=True)
            (t1.migrations_dir / "1796245657_created_bench_items.js").write_text("// stale", encoding="utf-8")
            with self.assertRaisesRegex(ValueError, "not empty"):
                prepare_target_dirs([t1])

    def test_negative_test_fails_if_app_never_became_ready(self):
        outcome = NegativeTestOutcome(
            app_ready=False,
            observed_classification="startup_migration_error",
            expected_classification="duplicate_fixture_rejected",
        )
        self.assertFalse(outcome.passed)
        summary = evaluate_qualification_summary(
            gates={"G8": True},
            negative_tests=[outcome],
            process_exit_code=0,
        )
        self.assertFalse(summary["overall_pass"])
        self.assertEqual(summary["exit_code"], 1)
        self.assertFalse(summary["negative_tests_passed"])

    def test_summary_preserves_nonzero_exit_code_and_rejects_inconsistent_write(self):
        outcome = NegativeTestOutcome(
            app_ready=True,
            observed_classification="duplicate_fixture_rejected",
            expected_classification="duplicate_fixture_rejected",
            http_status=400,
        )
        self.assertTrue(outcome.passed)
        summary = evaluate_qualification_summary(
            gates={"G8": False},
            negative_tests=[outcome],
            process_exit_code=0,
        )
        self.assertFalse(summary["overall_pass"])
        self.assertEqual(summary["exit_code"], 1)

        with tempfile.TemporaryDirectory() as tmp:
            p = Path(tmp) / "summary.json"
            write_summary(p, summary)
            loaded = json.loads(p.read_text(encoding="utf-8"))
            self.assertEqual(loaded["exit_code"], 1)

            with self.assertRaisesRegex(ValueError, "exit_code=0"):
                write_summary(p, {"overall_pass": False, "exit_code": 0})


class _QualMockHandler(http.server.BaseHTTPRequestHandler):
    health_status = 200
    probe_status = 409
    probe_body = b'{"message":"duplicate fixture already exists"}'

    def do_GET(self):
        if self.path == "/api/health":
            self.send_response(self.health_status)
            self.end_headers()
            self.wfile.write(b'{"code":200}')
            return
        self.send_response(404)
        self.end_headers()

    def do_POST(self):
        if self.path == "/api/qual/negative-fixture":
            self.send_response(self.probe_status)
            self.end_headers()
            self.wfile.write(self.probe_body)
            return
        self.send_response(404)
        self.end_headers()

    def log_message(self, format, *args):
        return


class RunM07AQualificationIntegrationTest(unittest.TestCase):
    def test_runner_enforces_isolation_manifest_and_downstream_execution(self):
        server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), _QualMockHandler)
        port = server.server_address[1]
        thread = threading.Thread(target=server.serve_forever, daemon=True)
        thread.start()
        try:
            _QualMockHandler.health_status = 200
            _QualMockHandler.probe_status = 409
            _QualMockHandler.probe_body = b'{"message":"duplicate fixture already exists"}'

            with tempfile.TemporaryDirectory() as tmp:
                root = Path(tmp)
                marker = root / "downstream_ran.txt"
                cfg = RunnerConfig(
                    work_root=root / "work",
                    evidence_dir=root / "evidence",
                    failtest_addr=f"127.0.0.1:{port}",
                    readiness_timeout_sec=2.0,
                )
                exit_code, summary, manifest = run_qualification(
                    cfg,
                    downstream_commands=[
                        ("G8", [sys.executable, "-c", f"from pathlib import Path; Path({str(marker)!r}).write_text('ok')"]),
                    ],
                )
                self.assertEqual(exit_code, 0)
                self.assertTrue(summary["overall_pass"])
                self.assertTrue(marker.exists())
                self.assertEqual(manifest["downstream_executed"], ["G8"])
                self.assertTrue((cfg.evidence_dir / "summary.json").is_file())
                self.assertTrue((cfg.evidence_dir / "evidence-manifest.json").is_file())
                for target_info in manifest["targets"].values():
                    self.assertIn("--automigrate=false", target_info["serve_args"])
                self.assertEqual(len({t["db_name"] for t in manifest["targets"].values()}), 3)
                self.assertEqual(len({t["migrations_dir"] for t in manifest["targets"].values()}), 3)
        finally:
            server.shutdown()
            server.server_close()

    def test_runner_fail_closed_on_startup_failure(self):
        server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), _QualMockHandler)
        port = server.server_address[1]
        thread = threading.Thread(target=server.serve_forever, daemon=True)
        thread.start()
        try:
            _QualMockHandler.health_status = 503
            _QualMockHandler.probe_status = 409

            with tempfile.TemporaryDirectory() as tmp:
                root = Path(tmp)
                marker = root / "downstream_should_not_run.txt"
                cfg = RunnerConfig(
                    work_root=root / "work",
                    evidence_dir=root / "evidence",
                    failtest_addr=f"127.0.0.1:{port}",
                    readiness_timeout_sec=0.3,
                )
                exit_code, summary, manifest = run_qualification(
                    cfg,
                    downstream_commands=[
                        ("G8", [sys.executable, "-c", f"from pathlib import Path; Path({str(marker)!r}).write_text('bad')"]),
                    ],
                )
                self.assertEqual(exit_code, 1)
                self.assertFalse(summary["overall_pass"])
                self.assertFalse(summary["negative_tests_passed"])
                self.assertFalse(marker.exists())
                self.assertEqual(manifest["downstream_executed"], [])
        finally:
            server.shutdown()
            server.server_close()
