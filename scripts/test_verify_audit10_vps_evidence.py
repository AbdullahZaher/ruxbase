import json
import os
import pathlib
import subprocess
import sys
import tempfile
import unittest

SCRIPT = pathlib.Path(__file__).with_name("verify-audit10-vps-evidence.py")


class EvidenceTest(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = pathlib.Path(self.temp.name)
        self.latency = "p50_us=10 p95_us=20 p99_us=30 max_us=40"
        self.capture = [
            f"matched_perf_metric workers={c} round={r} arm={a} samples=256 errors=0 source_rows=272 journal_rows={272 if a == 'capture' else 0} {self.latency} tps=100 elapsed_us=1000 wal_bytes=100 cpu_usage_us=100 memory_before_bytes=100 memory_after_bytes=100 container_lifetime_peak_bytes=100"
            for c in (1, 8) for r in (1, 2) for a in ("control", "capture")
        ]
        self.write("capture", self.capture)
        self.fanout = f"matched_fanout_metric events=64 authorized_clients=16 forbidden_clients=8 delivered=1024 missing=0 unexpected=0 {self.latency} active_events_per_second=100 active_elapsed_us=1000"
        for arm in ("baseline", "candidate"):
            for r in (1, 2):
                self.write(f"fanout-{arm}-{r}", [self.fanout])
        self.concurrent = "concurrent_fanout_observation events=40 authorized_clients=8 forbidden_clients=4 writers=4 delivered=320 missing=0 unexpected=0 elapsed_ms=2500"
        latency = {"p50": 10, "p95": 20, "p99": 30, "max": 40}
        self.profile = {
            "classification": "DIAGNOSTIC_ONLY", "profile": "preflight", "events": 40,
            "authorizedClients": 8, "forbiddenClients": 4, "writers": 4,
            "enqueueToSaveUs": dict(latency), "saveUs": dict(latency),
            "saveStartToAllBrokerReceiptsUs": dict(latency), "postSaveDrainUs": dict(latency),
            "dbPoolWaitCount": 0, "dbPoolWaitUs": 0, "maxBatchBefore": 1, "maxBatchAfter": 4,
            "frontierCounterDelta": {
                "horizonFallbacks": 0, "blockedPolls": 2, "loopErrors": 0,
                "steps": 60, "emptySteps": 20, "rows": 40, "horizonMs": 1,
                "rowsQueryMs": 2, "loadMs": 3, "prepareMs": 4, "fanoutMs": 5,
            },
        }
        self.write_profile()
        self.write("crash", ["physical_crash_observation acknowledged_source_losses=0 uncommitted_source_survivors=0 ack_state_verified=true legacy_durability_verified=true"])
        self.write("promotion", ["standby_promotion_observation acknowledged_source_losses=0 uncommitted_source_survivors=0 old_primary_removed=true epoch_rotated=true legacy_durability_verified=true"])

    def write(self, name, rows):
        (self.root / (name + ".jsonl")).write_text("".join(json.dumps({"Action": "output", "Output": row}) + "\n" for row in rows))

    def write_profile(self, raw=None, test="TestRealtimeConcurrentTenantFanout", repeats=1):
        rows = [{"Action": "output", "Output": self.concurrent, "Test": test}]
        payload = json.dumps(self.profile) if raw is None else raw
        rows.extend({"Action": "output", "Output": "concurrent_fanout_profile " + payload,
                     "Test": test} for _ in range(repeats))
        (self.root / "concurrent-fanout.jsonl").write_text(
            "".join(json.dumps(row) + "\n" for row in rows))

    def verify(self, success):
        result = subprocess.run([sys.executable, "-O", str(SCRIPT), str(self.root), "256", "64"], env={**os.environ, "PYTHONOPTIMIZE": "1"}, capture_output=True)
        self.assertEqual(result.returncode == 0, success, result.stderr.decode())
        self.assertEqual((self.root / "observations.json").exists(), success)

    def test_valid(self):
        self.verify(True)
        result = json.loads((self.root / "observations.json").read_text())
        self.assertEqual(result["concurrent_profile"], self.profile)
        self.assertIs(result["qualification_pass"], False)
        self.assertIsNone(result["approved_budgets"])

    def test_missing_profile_removes_old_report(self):
        self.verify(True)
        self.write_profile(repeats=0)
        self.verify(False)

    def test_duplicate_profile(self):
        self.write_profile(repeats=2)
        self.verify(False)

    def test_wrong_test_profile(self):
        self.write_profile(test="TestOther")
        self.verify(False)

    def test_duplicate_nested_key(self):
        raw = json.dumps(self.profile).replace('"p50": 10', '"p50": 10, "p50": 10', 1)
        self.write_profile(raw=raw)
        self.verify(False)

    def test_negative_phase(self):
        self.profile["frontierCounterDelta"]["fanoutMs"] = -1
        self.write_profile()
        self.verify(False)

    def test_missing_phase_counter(self):
        del self.profile["frontierCounterDelta"]["rowsQueryMs"]
        self.write_profile()
        self.verify(False)

    def test_invalid_latency_order(self):
        self.profile["saveUs"]["p99"] = 1
        self.write_profile()
        self.verify(False)

    def test_nonfinite_profile_value(self):
        self.profile["dbPoolWaitUs"] = float("nan")
        self.write_profile()
        self.verify(False)

    def test_boolean_not_counter(self):
        self.profile["dbPoolWaitCount"] = True
        self.write_profile()
        self.verify(False)

    def test_inconsistent_workload(self):
        self.profile["events"] = 41
        self.write_profile()
        self.verify(False)

    def test_insufficient_processed_rows(self):
        self.profile["frontierCounterDelta"]["rows"] = 39
        self.write_profile()
        self.verify(False)

    def test_nonzero_errors_retained(self):
        self.profile["frontierCounterDelta"]["loopErrors"] = 2
        self.write_profile()
        self.verify(True)
        result = json.loads((self.root / "observations.json").read_text())
        self.assertEqual(result["concurrent_profile"]["frontierCounterDelta"]["loopErrors"], 2)
        self.assertIs(result["qualification_pass"], False)

    def test_duplicate_phase(self):
        self.write("capture", self.capture[:-1] + [self.capture[0]])
        self.verify(False)

    def test_missing_phase(self):
        self.write("capture", self.capture[:-1])
        self.verify(False)

    def test_duplicate_metric(self):
        self.write("capture", self.capture[:-1] + [self.capture[-1] + " errors=0"])
        self.verify(False)

    def test_forbidden_delivery(self):
        self.write("fanout-candidate-1", [self.fanout.replace("unexpected=0", "unexpected=1")])
        self.verify(False)

    def test_nonfinite_rate(self):
        self.write("fanout-candidate-1", [self.fanout.replace("active_events_per_second=100", "active_events_per_second=nan")])
        self.verify(False)

    def test_missing_ack(self):
        self.write("crash", ["physical_crash_observation acknowledged_source_losses=0 uncommitted_source_survivors=0"])
        self.verify(False)

    def test_missing_legacy_crash_evidence(self):
        self.write("crash", ["physical_crash_observation acknowledged_source_losses=0 uncommitted_source_survivors=0 ack_state_verified=true"])
        self.verify(False)

    def test_missing_legacy_promotion_evidence(self):
        self.write("promotion", ["standby_promotion_observation acknowledged_source_losses=0 uncommitted_source_survivors=0 old_primary_removed=true epoch_rotated=true"])
        self.verify(False)

    def test_stale_report_removed(self):
        self.verify(True)
        self.write("capture", [])
        self.verify(False)


if __name__ == "__main__":
    unittest.main()
