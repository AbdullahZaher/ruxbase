#!/usr/bin/env python3
"""Recompute diagnostic capacity observations; never certify a formal run."""
import argparse
import datetime
import json
import pathlib
import re
import sys

MIB = 1 << 20
PACKAGE = "github.com/AbdullahZaher/ruxbase/tests/e2e"
TEST = "TestAudit10CapacityAccounting"
RELATIONS = ("audit10_capacity_source", "_sync_journal", "_sync_capture_registry",
             "_sync_manifest_streams", "_sync_delete_receipts", "_realtime_events",
             "_realtime_replay_gaps")
SAMPLE = "seq unix_ns offset_ns memory_bytes lifetime_peak_bytes cpu_us oom oom_kill connections active lock_waiters wait_locks oldest_wait_us slots active_slots max_slot_wal_bytes"
SUMMARY = "samples sampled_memory_max_bytes container_lifetime_peak_bytes cpu_delta_us max_connections max_lock_waiters max_wait_locks sampled_oldest_wait_us max_slot_wal_bytes max_gap_us"


def require(ok, message):
    if not ok:
        raise ValueError(message)


def unique(pairs):
    result = {}
    for k, v in pairs:
        require(k not in result, "duplicate JSON key")
        result[k] = v
    return result


def load_json(text):
    def invalid(_):
        raise ValueError("nonfinite JSON")
    return json.loads(text, object_pairs_hook=unique, parse_constant=invalid)


def integer(value):
    require(isinstance(value, str) and re.fullmatch(r"0|[1-9][0-9]{0,18}", value), "invalid unsigned metric")
    n = int(value)
    require(n <= 2**63-1, "metric overflow")
    return n


def fields(raw):
    result = {}
    for token in raw.split():
        key, sep, value = token.partition("=")
        require(sep and key and value and key not in result, "invalid or duplicate metric field")
        result[key] = value
    return result


def ints(row, keys):
    require(set(row) == set(keys.split()), "metric schema mismatch")
    return {k: integer(v) for k, v in row.items()}


def insert(dest, key, row):
    require(key not in dest, "duplicate observation")
    dest[key] = row


def validate_samples(samples, claimed):
    require(len(samples) >= 2, "missing endpoint sample")
    first, last = samples[0], samples[-1]
    gaps = []
    for i, s in enumerate(samples):
        require(s["seq"] == i, "sample sequence mismatch")
        require(s["memory_bytes"] > 0 and s["lifetime_peak_bytes"] >= s["memory_bytes"], "invalid memory")
        require(s["oom"] == s["oom_kill"] == 0, "OOM observed")
        require(s["active"] <= s["connections"] and s["lock_waiters"] <= s["connections"]
                and s["active_slots"] <= s["slots"], "invalid activity cardinality")
        require(s["slots"] > 0 or s["max_slot_wal_bytes"] == 0, "slot lag without slot")
        require(s["wait_locks"] > 0 or s["oldest_wait_us"] == 0, "wait age without lock")
        require(abs((s["unix_ns"]-first["unix_ns"])-s["offset_ns"]) <= 100_000_000, "wall clock jump")
        if i:
            p = samples[i-1]
            gap = s["offset_ns"]-p["offset_ns"]
            require(0 < gap <= 3_000_000_000 and s["unix_ns"] > p["unix_ns"], "invalid sample gap")
            require(s["cpu_us"] >= p["cpu_us"] and s["lifetime_peak_bytes"] >= p["lifetime_peak_bytes"], "counter regression")
            gaps.append(gap//1000)
    require(first["offset_ns"] == 0, "missing phase origin")
    expected = dict(samples=len(samples), sampled_memory_max_bytes=max(s["memory_bytes"] for s in samples),
                    container_lifetime_peak_bytes=last["lifetime_peak_bytes"],
                    cpu_delta_us=last["cpu_us"]-first["cpu_us"],
                    max_connections=max(s["connections"] for s in samples),
                    max_lock_waiters=max(s["lock_waiters"] for s in samples),
                    max_wait_locks=max(s["wait_locks"] for s in samples),
                    sampled_oldest_wait_us=max(s["oldest_wait_us"] for s in samples),
                    max_slot_wal_bytes=max(s["max_slot_wal_bytes"] for s in samples),
                    max_gap_us=max(gaps))
    require(expected == claimed, "runtime summary mismatch")
    return expected


def capacity_check(rel, guard, count, streams):
    require(set(rel) == set(RELATIONS), "missing relation inventory")
    for row in rel.values():
        require(row["total_bytes"] == row["table_bytes"]+row["index_bytes"], "relation accounting mismatch")
    j, r, m, l = (rel[k] for k in ("_sync_journal", "_sync_delete_receipts", "_sync_manifest_streams", "_realtime_events"))
    require(rel[RELATIONS[0]]["rows"] == count and r["rows"] == count and m["rows"] == streams, "row inventory mismatch")
    require(rel["_sync_capture_registry"]["rows"] == 1 and l["rows"] == count and rel["_realtime_replay_gaps"]["rows"] == 0,
            "unexpected fixture registry/replay inventory")
    require((streams == 0 and guard["payload_bytes"] == 0) or (streams > 0 and guard["payload_bytes"] > 0), "payload inventory mismatch")
    require(guard["database_bytes"] >= sum(row["total_bytes"] for row in rel.values()), "database smaller than relation inventory")
    total = sum(rel[k]["total_bytes"] for k in RELATIONS[1:])
    gap = rel["_sync_capture_registry"]["total_bytes"]+rel["_realtime_replay_gaps"]["total_bytes"]
    require(guard["internal_bytes"] == total and guard["gap_registry_bytes"] == gap, "aggregate accounting mismatch")
    require(0 < guard["database_bytes"] <= 1024*MIB and 0 <= guard["payload_bytes"] <= 32*MIB
            and total <= 512*MIB and gap <= 16*MIB and j["rows"] <= 100000 and r["rows"] <= 100000
            and all(x["total_bytes"] <= 128*MIB for x in (j,r,m,l)) and streams <= 64,
            "capacity envelope exceeded")
    warn = (guard["database_bytes"] >= 768*MIB or guard["payload_bytes"] >= 24*MIB
            or total >= 384*MIB or gap >= 8*MIB or j["rows"] >= 80000 or r["rows"] >= 80000
            or j["total_bytes"] >= 64*MIB or r["total_bytes"] >= 64*MIB
            or streams >= 48 or l["total_bytes"] >= 64*MIB)
    require(guard["warning"] == ("true" if warn else "false"), "incorrect capacity warning")


def validate(path, profile):
    rounds, batch = (2,1000) if profile == "smoke" else (10,10000)
    growth = ["growth_"+str(i) for i in range(rounds)]
    phases = growth+["manifests","cleanup","history_reset"]
    snapshots = ["before"]+growth+["full","after_cleanup"]
    wal_phases = growth+["growth_complete","full","after_cleanup"]
    samples, summaries, relations, guards, wals, singles, process_phases = {}, {}, {}, {}, {}, {}, {}
    package_started = running = passed = package_passed = False
    start_ns = 0
    end_ns = 0
    last_event_ns = None
    markers = ("audit10_runtime_sample", "audit10_runtime_phase", "audit10_capacity_relation",
               "audit10_lifecycle_capacity_guard", "audit10_lifecycle_wal_guard",
               "audit10_lifecycle_inventory", "audit10_cleanup_timeouts", "audit10_capacity_observation",
               "audit10_capacity_phase", "audit10_capacity_lock", "audit10_capacity_lock_release")
    def stamp(value):
        # Go test timestamps are RFC3339Nano; preserve all nine digits.
        m = re.fullmatch(r"(\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d)(?:\.(\d{1,9}))?(Z|[+-]\d\d:\d\d)", value)
        require(m is not None, "invalid Go timestamp")
        dt = datetime.datetime.fromisoformat(m[1]+m[3].replace("Z","+00:00"))
        delta = dt-datetime.datetime(1970,1,1,tzinfo=datetime.timezone.utc)
        return (delta.days*86400+delta.seconds)*10**9+int((m[2] or "").ljust(9,"0"))
    for line in path.read_text().splitlines():
        row = load_json(line)
        require(row.get("Package") == PACKAGE and not package_passed, "foreign package or trailing event")
        event_ns = stamp(row["Time"])
        require(last_event_ns is None or event_ns >= last_event_ns, "Go event timestamp regression")
        last_event_ns = event_ns
        action, name = row.get("Action"), row.get("Test")
        require(action in ("start","run","output","pass") and name in (None,TEST), "unexpected test event")
        if action == "start":
            require(not package_started and name is None, "duplicate package start")
            package_started = True
        require(package_started, "event before package start")
        if action == "run":
            require(name == TEST and not running and not passed, "duplicate test run")
            start_ns = stamp(row["Time"])
            running = True
        if action == "pass":
            if name == TEST:
                require(running and not passed, "invalid test completion")
                end_ns = stamp(row["Time"])
                running, passed = False, True
            else:
                require(passed and not running, "package before test pass")
                package_passed = True
        output = row.get("Output","")
        for marker in markers:
            if marker+" " not in output:
                continue
            require(action == "output" and name == TEST and running, "metric outside exact test")
            data = fields(output.split(marker+" ",1)[1])
            if marker == "audit10_runtime_sample":
                phase = data.pop("phase")
                require(phase not in summaries, "sample after phase summary")
                samples.setdefault(phase,[]).append(ints(data,SAMPLE))
            elif marker == "audit10_runtime_phase":
                phase = data.pop("phase")
                require(phase in samples, "summary before samples")
                insert(summaries,phase,ints(data,SUMMARY))
            elif marker == "audit10_capacity_phase":
                insert(process_phases,data.pop("phase"),ints(data,"process_rss_sampled_max_bytes rss_samples elapsed_us"))
            elif marker == "audit10_capacity_relation":
                phase, relation = data.pop("phase"), data.pop("relation")
                insert(relations.setdefault(phase,{}),relation,ints(data,"rows table_bytes index_bytes total_bytes"))
            elif marker in ("audit10_lifecycle_capacity_guard","audit10_lifecycle_wal_guard"):
                phase = data.pop("phase")
                require(data.pop("within_limits") == "true", "reported guard failure")
                warning = data.pop("warning")
                require(warning in ("true","false"), "invalid warning")
                if marker.endswith("wal_guard"):
                    v = ints(data,"wal_bytes")["wal_bytes"]
                    require(v <= 512*MIB and warning == ("true" if v >= 384*MIB else "false"), "WAL guard mismatch")
                    insert(wals,phase,v)
                else:
                    value = ints(data,"database_bytes payload_bytes internal_bytes gap_registry_bytes")
                    value["warning"] = warning
                    insert(guards,phase,value)
            else:
                insert(singles,marker,data)
    require(package_passed and start_ns < end_ns, "missing exact test/package pass")
    require(set(samples)==set(summaries)==set(process_phases)==set(phases), "missing or extra runtime phases")
    require(list(samples)==list(summaries)==list(process_phases)==phases, "runtime phase order mismatch")
    require(list(relations)==list(guards)==snapshots and list(wals)==wal_phases, "capacity phase order mismatch")
    require(set(relations)==set(guards)==set(snapshots) and set(wals)==set(wal_phases), "missing or extra capacity phases")
    previous = None
    for phase in phases:
        validate_samples(samples[phase],summaries[phase])
        p = process_phases[phase]
        require(p["process_rss_sampled_max_bytes"] > 0 and p["rss_samples"] >= 2
                and 0 < p["elapsed_us"] <= samples[phase][-1]["offset_ns"]//1000+1,
                "invalid process phase coverage")
        for s in samples[phase]:
            require(start_ns <= s["unix_ns"] <= end_ns, "sample outside test window")
            if previous is not None:
                require(s["unix_ns"] > previous["unix_ns"] and s["cpu_us"] >= previous["cpu_us"]
                        and s["lifetime_peak_bytes"] >= previous["lifetime_peak_bytes"], "cross-phase regression")
            previous = s
    count = 0
    for phase in snapshots:
        if phase in growth:
            count += batch
        streams = 64 if phase=="full" else 62 if phase=="after_cleanup" else 0
        capacity_check(relations[phase],guards[phase],count,streams)
        require(relations[phase]["_sync_journal"]["rows"] == count-(1000 if phase=="after_cleanup" else 0), "journal inventory mismatch")
    require(all(wals[a]<=wals[b] for a,b in zip(wal_phases,wal_phases[1:])) and wals["growth_complete"]>0, "WAL regression")
    require(singles.get("audit10_cleanup_timeouts")=={"lock_ms":"2000","statement_ms":"30000"}, "cleanup timeout evidence missing")
    require(singles.get("audit10_lifecycle_inventory")==dict(source_preserved="true",receipts_preserved="true",active_manifests_preserved="true",retained_journal_verified="true"), "inventory evidence missing")
    lock = singles["audit10_capacity_lock"].copy()
    require(lock.pop("blocked_by_fixture") == "true", "missing observed blocker")
    lock = ints(lock,"observed_after_us sampled_server_wait_us")
    release = ints(singles["audit10_capacity_lock_release"],"elapsed_us")["elapsed_us"]
    require(0 < lock["sampled_server_wait_us"] <= lock["observed_after_us"] <= release <= 10_000_000, "invalid lock probe duration")
    require(guards["after_cleanup"]["payload_bytes"] <= guards["full"]["payload_bytes"], "payload grew during cleanup")
    o = singles["audit10_capacity_observation"]
    expected = dict(profile=profile,growth_rounds=str(rounds),source_rows=str(count),journal_rows_before_cleanup=str(count),
                    journal_rows_after_cleanup=str(count-1000),receipts_added=str(count),manifest_full="64",manifest_after_cleanup="62",
                    expired_removed="2",locked_stream_skipped="true",quota_verified="true",lock_observed="true",generation_rotated="true",
                    manifest_payload_bytes=str(guards["full"]["payload_bytes"]),growth_wal_bytes=str(wals["growth_complete"]),scope="fixture_capacity_diagnostic")
    require(o==expected and guards["full"]["payload_bytes"]>0, "final observation mismatch")
    return {"classification":"DIAGNOSTIC_ONLY","formal_verdict":"NOT_EVALUABLE","qualification_pass":False,
            "production_authorized":False,"profile":profile,"runtime":summaries,"process":process_phases,"capacity":guards,"wal":wals,"lock_probe":lock,"lock_release_us":release}


def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("log",type=pathlib.Path)
    p.add_argument("--profile",choices=("smoke","extended"),required=True)
    a = p.parse_args()
    try:
        print(json.dumps(validate(a.log,a.profile),indent=2,allow_nan=False))
    except (ValueError,KeyError,TypeError,OSError,IndexError,OverflowError) as e:
        print(json.dumps({"qualification_pass":False,"formal_verdict":"NOT_EVALUABLE","error":str(e)}))
        return 2
    return 0


if __name__=="__main__":
    sys.exit(main())
