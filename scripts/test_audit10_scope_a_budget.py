import datetime
import hashlib
import importlib.util
import json
import pathlib
import subprocess
import sys
import tempfile
import unittest

HERE = pathlib.Path(__file__).resolve().parent
spec = importlib.util.spec_from_file_location("scope_a_evaluator", HERE / "evaluate-audit10-scope-a.py")
evaluator = importlib.util.module_from_spec(spec)
spec.loader.exec_module(evaluator)


class ScopeABudgetTest(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.root = pathlib.Path(self.tmp.name)
        self.runs = [self.fixture(major, trial) for major in ("17", "18") for trial in range(3)]

    def seal(self, root):
        (root / "SHA256SUMS.txt").write_text("".join(
            f"{hashlib.sha256(p.read_bytes()).hexdigest()}  ./{p.name}\n"
            for p in sorted(root.iterdir()) if p.name != "SHA256SUMS.txt"
        ))

    def derive(self, root):
        result = subprocess.run([sys.executable, "-I", str(evaluator.frozen_verifier()),
                                 str(root), "16384", "2048"], capture_output=True)
        self.assertEqual(result.returncode, 0, result.stderr.decode())

    def fixture(self, major, trial):
        root = self.root / f"pg{major}-{trial}"
        root.mkdir()
        meta = {k: evaluator.BUDGET[k] for k in ("candidate", "candidate_tree", "baseline", "baseline_tree")}
        meta.update(major=major, profile="extended", capture_transactions_per_phase="16384",
                    fanout_events_per_arm="2048", classification="DIAGNOSTIC_ONLY")
        (root / "environment.txt").write_text("".join(f"{k}={v}\n" for k, v in meta.items()) +
                                              f"imageID={evaluator.IMAGES[major]} repoDigests=[]\nfixture_trial={trial}\n")
        (root / "status.txt").write_text("exit_code=0\nclassification=DIAGNOSTIC_ONLY\nproduction_authorized=false\n")
        capture = [
            f"matched_perf_metric workers={c} round={r} arm={a} samples=16384 errors=0 source_rows=16400 journal_rows={16400 if a == 'capture' else 0} p50_us=10 p95_us=20 p99_us=30 max_us=40 tps=100 elapsed_us=163840000 wal_bytes=100 cpu_usage_us=100 memory_before_bytes=100 memory_after_bytes=100 container_lifetime_peak_bytes=100"
            for c in (1, 8) for r in (1, 2) for a in ("control", "capture")]
        fanout = "matched_fanout_metric events=2048 authorized_clients=16 forbidden_clients=8 delivered=32768 missing=0 unexpected=0 p50_us=10 p95_us=20 p99_us=30 max_us=40 active_events_per_second=100 active_elapsed_us=20480000"
        observations = {
            "capture": capture,
            "crash": ["physical_crash_observation acknowledged_source_losses=0 uncommitted_source_survivors=0 ack_state_verified=true legacy_durability_verified=true crash_to_reconciled_ms=1000"],
            "promotion": ["standby_promotion_observation acknowledged_source_losses=0 uncommitted_source_survivors=0 old_primary_removed=true epoch_rotated=true legacy_durability_verified=true fence_to_reconciled_ms=1000"],
            "concurrent-fanout": ["concurrent_fanout_observation events=1200 authorized_clients=8 forbidden_clients=4 writers=4 delivered=9600 missing=0 unexpected=0 elapsed_ms=60000"],
            **{f"fanout-{a}-{r}": [fanout] for a in ("baseline", "candidate") for r in (1, 2)},
        }
        for test_index, (name, rows) in enumerate(observations.items()):
            pkg, test = evaluator.TESTS[name]
            pkg = evaluator.PACKAGE + pkg
            log = [{"Action": "start", "Package": pkg},
                   {"Action": "run", "Package": pkg, "Test": test}]
            log.extend({"Action": "output", "Package": pkg, "Test": test, "Output": row} for row in rows)
            log.extend([{"Action": "pass", "Package": pkg, "Test": test},
                        {"Action": "pass", "Package": pkg}])
            # Distinct, sequential synthetic invocations and test windows.
            base = datetime.datetime(2026, 1, 1, tzinfo=datetime.timezone.utc)
            base += datetime.timedelta(hours=(int(major)-17)*3+trial, minutes=test_index*3)
            for event_index, event in enumerate(log):
                event["Time"] = (base + datetime.timedelta(seconds=event_index)).isoformat()
            (root / (name + ".jsonl")).write_text("".join(json.dumps(x) + "\n" for x in log))
        self.derive(root)
        self.seal(root)
        return root

    def test_valid_is_never_qualification(self):
        result = evaluator.evaluate(self.runs)
        self.assertFalse(result["qualification_pass"])
        self.assertFalse(result["production_authorized"])
        self.assertEqual(result["formal_verdict"], "NOT_EVALUABLE")
        self.assertEqual(result["diagnostic_comparison"], "WITHIN_PROPOSED_LIMITS")

    def test_frozen_verifier_matches_historical_blob(self):
        data = evaluator.frozen_verifier().read_bytes()
        blob = hashlib.sha1(f"blob {len(data)}\0".encode() + data).hexdigest()
        self.assertEqual(blob, "d512bdd6d3281c02499887feb67abafcee3dd671")
        self.assertNotIn("concurrent_profile", json.loads(
            (self.runs[0] / "observations.json").read_text()))

    def test_frozen_verifier_rejects_tampering(self):
        path = self.root / "altered-verifier.py"
        path.write_bytes(evaluator.FROZEN_VERIFIER.read_bytes() + b"\n# changed\n")
        original = evaluator.FROZEN_VERIFIER
        try:
            evaluator.FROZEN_VERIFIER = path
            with self.assertRaisesRegex(ValueError, "frozen diagnostic verifier identity mismatch"):
                evaluator.frozen_verifier()
        finally:
            evaluator.FROZEN_VERIFIER = original

    def test_duplicate_run(self):
        with self.assertRaisesRegex(ValueError, "duplicate evidence"):
            evaluator.evaluate([self.runs[0], self.runs[0], *self.runs[2:]])

    def test_modified_raw_log(self):
        p = self.runs[0] / "capture.jsonl"
        p.write_text(p.read_text() + "\n")
        with self.assertRaisesRegex(ValueError, "checksum mismatch"):
            evaluator.evaluate(self.runs)

    def test_missing_package_pass_even_if_resealed(self):
        root = self.runs[0]
        p = root / "capture.jsonl"
        p.write_text("\n".join(p.read_text().splitlines()[:-1]) + "\n")
        self.seal(root)
        with self.assertRaisesRegex(ValueError, "missing exact test/package pass"):
            evaluator.evaluate(self.runs)

    def test_forged_summary_even_if_resealed(self):
        root = self.runs[0]
        p = root / "observations.json"
        o = json.loads(p.read_text())
        o["capture"][0]["tps"] = "9999999"
        p.write_text(json.dumps(o))
        self.seal(root)
        with self.assertRaisesRegex(ValueError, "observations differ"):
            evaluator.evaluate(self.runs)

    def test_wrong_candidate_even_if_resealed(self):
        root = self.runs[0]
        p = root / "environment.txt"
        p.write_text(p.read_text().replace(evaluator.BUDGET["candidate"], "0" * 40))
        self.seal(root)
        with self.assertRaisesRegex(ValueError, "identity mismatch"):
            evaluator.evaluate(self.runs)

    def test_outside_limit(self):
        root = self.runs[0]
        p = root / "fanout-candidate-1.jsonl"
        p.write_text(p.read_text().replace("p99_us=30 max_us=40", "p99_us=60000 max_us=60000"))
        self.derive(root)
        self.seal(root)
        result = evaluator.evaluate(self.runs)
        self.assertEqual(result["diagnostic_comparison"], "OUTSIDE_PROPOSED_LIMITS")
        self.assertFalse(result["qualification_pass"])

    def test_missing_runs(self):
        with self.assertRaisesRegex(ValueError, "three extended"):
            evaluator.evaluate(self.runs[:-1])

    def test_rewrapped_raw_log(self):
        root = self.runs[1]
        (root / "capture.jsonl").write_bytes((self.runs[0] / "capture.jsonl").read_bytes())
        self.derive(root)
        self.seal(root)
        with self.assertRaisesRegex(ValueError, "reused raw test log|overlapping"):
            evaluator.evaluate(self.runs)

    def test_inconsistent_rate(self):
        root = self.runs[0]
        p = root / "capture.jsonl"
        p.write_text(p.read_text().replace("tps=100 ", "tps=999 "))
        self.derive(root)
        self.seal(root)
        with self.assertRaisesRegex(ValueError, "inconsistent measured rate"):
            evaluator.evaluate(self.runs)

    def test_metric_outside_test(self):
        root = self.runs[0]
        p = root / "capture.jsonl"
        rows = [json.loads(line) for line in p.read_text().splitlines()]
        del rows[2]["Test"]
        p.write_text("".join(json.dumps(row) + "\n" for row in rows))
        self.derive(root)
        self.seal(root)
        with self.assertRaisesRegex(ValueError, "metric outside exact"):
            evaluator.evaluate(self.runs)

    def test_test_pass_before_run(self):
        root = self.runs[0]
        p = root / "capture.jsonl"
        rows = [json.loads(line) for line in p.read_text().splitlines()]
        rows[1]["Action"] = "pass"
        p.write_text("".join(json.dumps(row) + "\n" for row in rows))
        self.seal(root)
        with self.assertRaisesRegex(ValueError, "invalid root test completion"):
            evaluator.evaluate(self.runs)

    def test_duplicate_json_key(self):
        with self.assertRaisesRegex(ValueError, "duplicate JSON key"):
            evaluator.read_json('{"Action":"pass","Action":"fail"}')

    def test_unlisted_file(self):
        (self.runs[0] / "unlisted.txt").write_text("unlisted")
        with self.assertRaisesRegex(ValueError, "unlisted evidence"):
            evaluator.evaluate(self.runs)


if __name__ == "__main__":
    unittest.main()
