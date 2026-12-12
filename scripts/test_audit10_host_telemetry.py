import importlib.util
import json
import pathlib
import tempfile
import unittest

HERE = pathlib.Path(__file__).resolve().parent


def module(name, path):
    spec = importlib.util.spec_from_file_location(name, HERE / path)
    result = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(result)
    return result


analyzer = module("host_analyzer", "analyze-audit10-host-telemetry.py")
sampler = module("host_sampler", "audit10-host-telemetry.py")


class HostTelemetryTest(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.root = pathlib.Path(self.tmp.name)
        self.path = self.root / "host.jsonl"
        self.start = analyzer.ns("2026-12-04T12:00:00Z")
        self.header = {"kind": "header", "schema": 1, "classification": "DIAGNOSTIC_ONLY",
                       "interval_s": 1, "logical_cpus": 8, "boot_id": "fixture"}
        self.rows = []
        for i in range(41):
            self.rows.append({"kind": "sample", "sequence": i, "wall_ns": self.start+i*10**9,
                              "monotonic_ns": i*10**9,
                              "cpu_ticks": dict(zip(analyzer.CPU_FIELDS, [30*i,0,20*i,45*i,0,0,0,5*i])),
                              "memory_total_bytes": 100, "memory_available_bytes": 30,
                              "disk_total_bytes": 100, "disk_available_bytes": 40,
                              "swap_in_pages": 0, "swap_out_pages": 0, "oom_kills": 0})

    def write(self, end=True):
        rows = [self.header, *self.rows]
        if end:
            rows.append({"kind":"end", "reason":"duration", "boot_id":"fixture", "samples":len(self.rows)})
        self.path.write_text("".join(json.dumps(x)+"\n" for x in rows))

    def check(self):
        self.write()
        _, intervals = analyzer.load(self.path)
        return analyzer.summarize(intervals, self.start, self.start+40*10**9)

    def test_valid(self):
        result = self.check()
        self.assertEqual(result["cpu_busy_p95_pct"],50)
        self.assertEqual(result["cpu_steal_p95_pct"],5)
        self.assertTrue(result["within_proposed_host_limits"])

    def test_oom(self):
        self.rows[-1]["oom_kills"] = 1
        self.assertFalse(self.check()["within_proposed_host_limits"])

    def test_low_memory(self):
        self.rows[4]["memory_available_bytes"] = 20
        self.assertFalse(self.check()["within_proposed_host_limits"])

    def test_wall_jump(self):
        self.rows[12]["wall_ns"] += 500_000_000
        with self.assertRaisesRegex(ValueError, "clock jump"):
            self.check()

    def test_counter_reset(self):
        self.rows[12]["cpu_ticks"]["user"] = 0
        with self.assertRaisesRegex(ValueError, "counter regression"):
            self.check()

    def test_missing_end(self):
        self.write(end=False)
        with self.assertRaisesRegex(ValueError, "incomplete"):
            analyzer.load(self.path)

    def test_uncovered_window(self):
        self.write()
        _, intervals = analyzer.load(self.path)
        with self.assertRaisesRegex(ValueError, "not fully covered"):
            analyzer.summarize(intervals, self.start-1, self.start+40*10**9)

    def test_short_window(self):
        self.write()
        _, intervals = analyzer.load(self.path)
        with self.assertRaisesRegex(ValueError, "too short"):
            analyzer.summarize(intervals, self.start, self.start+10*10**9)

    def test_missing_sample(self):
        del self.rows[12]
        with self.assertRaisesRegex(ValueError, "missing/reordered"):
            self.check()

    def test_exact_test_window(self):
        p = self.root / "test.jsonl"
        rows = [{"Action":"run","Package":"fixture","Test":"TestWork","Time":"2026-12-04T12:00:00.123456789Z"},
                {"Action":"pass","Package":"fixture","Test":"TestWork","Time":"2026-12-04T12:00:40Z"},
                {"Action":"pass","Package":"fixture"}]
        p.write_text("".join(json.dumps(x)+"\n" for x in rows))
        self.assertEqual(analyzer.window(p,"fixture","TestWork"),(self.start+123456789,self.start+40*10**9))
        with self.assertRaisesRegex(ValueError,"missing exact"):
            analyzer.window(p,"fixture","TestOther")

    def test_sampler_fixture(self):
        proc = self.root / "proc"
        proc.mkdir()
        (proc / "stat").write_text("cpu 10 0 20 30 4 0 0 2 0 0\n")
        (proc / "meminfo").write_text("MemTotal: 1000 kB\nMemAvailable: 500 kB\n")
        (proc / "vmstat").write_text("pswpin 0\npswpout 1\noom_kill 0\n")
        (proc / "diskstats").write_text("8 0 sda 1 0 8 0 2 0 16 0 0 3 4\n")
        row = sampler.sample(proc, self.root)
        self.assertEqual(row["memory_available_bytes"],512000)
        self.assertEqual(row["disk_devices"]["8:0"]["write_sectors"],16)
        self.assertEqual(row["swap_out_pages"],1)

    def test_duplicate_json(self):
        with self.assertRaisesRegex(ValueError,"duplicate"):
            analyzer.read('{"kind":"sample","kind":"end"}')


if __name__ == "__main__":
    unittest.main()
