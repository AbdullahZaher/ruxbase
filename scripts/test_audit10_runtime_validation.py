import importlib.util
import json
import pathlib
import tempfile
import unittest

SPEC = importlib.util.spec_from_file_location("runtime", pathlib.Path(__file__).with_name("validate-audit10-runtime.py"))
runtime = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(runtime)


class RuntimeEvidenceTests(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.path = pathlib.Path(self.tmp.name) / "capacity.jsonl"
        self.rows = []
        self.base = 1767225600000000000
        self.emit("start", test=None)
        self.emit("run")
        self.marker("audit10_cleanup_timeouts", lock_ms=2000, statement_ms=30000)
        now = self.base+100000000
        cpu = 100
        for phase in ("growth_0","growth_1","manifests","cleanup","history_reset"):
            self.marker("audit10_capacity_phase",phase=phase,process_rss_sampled_max_bytes=500,rss_samples=2,elapsed_us=90000)
            for seq in range(2):
                self.marker("audit10_runtime_sample",phase=phase,seq=seq,unix_ns=now+seq*100000000,
                            offset_ns=seq*100000000,memory_bytes=1000+seq,lifetime_peak_bytes=2000,
                            cpu_us=cpu+seq,oom=0,oom_kill=0,connections=3,active=1,lock_waiters=0,
                            wait_locks=0,oldest_wait_us=0,slots=0,active_slots=0,max_slot_wal_bytes=0)
            self.marker("audit10_runtime_phase",phase=phase,samples=2,sampled_memory_max_bytes=1001,
                        container_lifetime_peak_bytes=2000,cpu_delta_us=1,max_connections=3,max_lock_waiters=0,
                        max_wait_locks=0,sampled_oldest_wait_us=0,max_slot_wal_bytes=0,max_gap_us=100000)
            now += 200000000
            cpu += 2
        for phase, count, journal, streams, payload in (
            ("before",0,0,0,0),("growth_0",1000,1000,0,0),("growth_1",2000,2000,0,0),
            ("full",2000,2000,64,1000),("after_cleanup",2000,1000,62,900)
        ):
            counts = (count,journal,1,streams,count,count,0)
            for relation, n in zip(runtime.RELATIONS,counts):
                self.marker("audit10_capacity_relation",phase=phase,relation=relation,rows=n,
                            table_bytes=100,index_bytes=50,total_bytes=150)
            self.marker("audit10_lifecycle_capacity_guard",phase=phase,database_bytes=10000,payload_bytes=payload,
                        internal_bytes=900,gap_registry_bytes=300,warning="true" if streams>=48 else "false",within_limits="true")
        for phase, n in zip(("growth_0","growth_1","growth_complete","full","after_cleanup"),(100,200,200,300,400)):
            self.marker("audit10_lifecycle_wal_guard",phase=phase,wal_bytes=n,warning="false",within_limits="true")
        self.marker("audit10_capacity_lock",blocked_by_fixture="true",observed_after_us=1000,sampled_server_wait_us=500)
        self.marker("audit10_capacity_lock_release",elapsed_us=1200)
        self.marker("audit10_lifecycle_inventory",source_preserved="true",receipts_preserved="true",
                    active_manifests_preserved="true",retained_journal_verified="true")
        self.marker("audit10_capacity_observation",profile="smoke",growth_rounds=2,source_rows=2000,
                    journal_rows_before_cleanup=2000,journal_rows_after_cleanup=1000,receipts_added=2000,
                    manifest_full=64,manifest_after_cleanup=62,expired_removed=2,locked_stream_skipped="true",
                    quota_verified="true",lock_observed="true",generation_rotated="true",manifest_payload_bytes=1000,
                    growth_wal_bytes=200,scope="fixture_capacity_diagnostic")
        self.emit("pass", when="2026-01-01T00:00:02Z")
        self.emit("pass",test=None,when="2026-01-01T00:00:03Z")

    def emit(self, action, test=runtime.TEST, when="2026-01-01T00:00:00Z", **extra):
        row = dict(Time=when,Action=action,Package=runtime.PACKAGE,**extra)
        if test is not None:
            row["Test"] = test
        self.rows.append(row)

    def marker(self, name, **fields):
        self.emit("output",Output="    fixture.go:1: "+name+" "+" ".join(f"{k}={v}" for k,v in fields.items())+"\n")

    def find(self, marker):
        return next(row for row in self.rows if marker in row.get("Output",""))

    def validate(self):
        self.path.write_text("".join(json.dumps(row)+"\n" for row in self.rows))
        return runtime.validate(self.path,"smoke")

    def test_valid_never_qualification(self):
        result = self.validate()
        self.assertFalse(result["qualification_pass"])
        self.assertEqual(result["formal_verdict"],"NOT_EVALUABLE")

    def test_forged_summary(self):
        row = self.find("audit10_runtime_phase phase=growth_0")
        row["Output"] = row["Output"].replace("cpu_delta_us=1","cpu_delta_us=2")
        with self.assertRaisesRegex(ValueError,"runtime summary mismatch"):
            self.validate()

    def test_missing_sample(self):
        self.rows.remove(self.find("audit10_runtime_sample phase=growth_0 seq=1"))
        with self.assertRaisesRegex(ValueError,"missing endpoint"):
            self.validate()

    def test_oom(self):
        row = self.find("audit10_runtime_sample phase=growth_1")
        row["Output"] = row["Output"].replace("oom=0","oom=1")
        with self.assertRaisesRegex(ValueError,"OOM observed"):
            self.validate()

    def test_duplicate_phase(self):
        row = self.find("audit10_runtime_phase phase=cleanup")
        self.rows.insert(self.rows.index(row),dict(row))
        with self.assertRaisesRegex(ValueError,"duplicate observation"):
            self.validate()

    def test_capacity_guard_mismatch(self):
        row = self.find("audit10_lifecycle_capacity_guard phase=full")
        row["Output"] = row["Output"].replace("internal_bytes=900","internal_bytes=901")
        with self.assertRaisesRegex(ValueError,"aggregate accounting mismatch"):
            self.validate()

    def test_missing_or_duplicate_realtime_capture(self):
        row = self.find("audit10_capacity_relation phase=growth_1 relation=_realtime_events")
        original = row["Output"]
        for count in (0, 1999, 2001):
            with self.subTest(count=count):
                row["Output"] = original.replace("rows=2000", f"rows={count}")
                with self.assertRaisesRegex(ValueError,"unexpected fixture registry/replay inventory"):
                    self.validate()

    def test_wal_over_cap(self):
        row = self.find("audit10_lifecycle_wal_guard phase=full")
        row["Output"] = row["Output"].replace("wal_bytes=300","wal_bytes=536870913")
        with self.assertRaisesRegex(ValueError,"WAL guard mismatch"):
            self.validate()

    def test_metric_outside_exact_test(self):
        self.find("audit10_runtime_sample phase=growth_0").pop("Test")
        with self.assertRaisesRegex(ValueError,"metric outside exact test"):
            self.validate()

    def test_missing_package_pass(self):
        self.rows.pop()
        with self.assertRaisesRegex(ValueError,"missing exact"):
            self.validate()

    def test_clock_jump(self):
        row = self.find("audit10_runtime_sample phase=growth_0 seq=1")
        row["Output"] = row["Output"].replace("offset_ns=100000000","offset_ns=500000000")
        with self.assertRaisesRegex(ValueError,"wall clock jump"):
            self.validate()

    def test_timestamp_regression(self):
        self.rows[1]["Time"] = "2025-12-31T23:59:59Z"
        with self.assertRaisesRegex(ValueError,"timestamp regression"):
            self.validate()

    def test_missing_process_phase(self):
        self.rows.remove(self.find("audit10_capacity_phase phase=growth_0"))
        with self.assertRaisesRegex(ValueError,"missing or extra runtime phases"):
            self.validate()

    def test_impossible_process_duration(self):
        row = self.find("audit10_capacity_phase phase=growth_0")
        row["Output"] = row["Output"].replace("elapsed_us=90000","elapsed_us=999999")
        with self.assertRaisesRegex(ValueError,"process phase coverage"):
            self.validate()

    def test_invalid_lock_duration(self):
        row = self.find("audit10_capacity_lock blocked_by_fixture=true")
        row["Output"] = row["Output"].replace("sampled_server_wait_us=500","sampled_server_wait_us=2000")
        with self.assertRaisesRegex(ValueError,"lock probe duration"):
            self.validate()

    def test_impossible_database_size(self):
        row = self.find("audit10_lifecycle_capacity_guard phase=full")
        row["Output"] = row["Output"].replace("database_bytes=10000","database_bytes=100")
        with self.assertRaisesRegex(ValueError,"database smaller"):
            self.validate()

    def test_duplicate_field(self):
        row = self.find("audit10_runtime_sample phase=growth_0")
        row["Output"] = row["Output"].rstrip()+" oom=0\n"
        with self.assertRaisesRegex(ValueError,"duplicate metric"):
            self.validate()


if __name__ == "__main__":
    unittest.main()
