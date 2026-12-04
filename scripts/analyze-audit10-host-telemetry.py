#!/usr/bin/env python3
"""Summarize host telemetry for externally reconciled test windows."""
import argparse
import datetime
import json
import math
import pathlib
import sys

CPU_FIELDS = ("user", "nice", "system", "idle", "iowait", "irq", "softirq", "steal")


def require(ok, message):
    if not ok:
        raise ValueError(message)


def unique(pairs):
    result = {}
    for k, v in pairs:
        require(k not in result, "duplicate JSON key")
        result[k] = v
    return result


def read(text):
    def invalid(_):
        raise ValueError("nonfinite JSON")
    return json.loads(text, object_pairs_hook=unique, parse_constant=invalid)


def ns(value):
    # Go test emits RFC3339Nano. Preserve the nanosecond fraction instead
    # of rounding through a floating-point Unix timestamp.
    import re
    m = re.fullmatch(r"(\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d)(?:\.(\d{1,9}))?(Z|[+-]\d\d:\d\d)", value)
    require(m is not None, "invalid test timestamp")
    dt = datetime.datetime.fromisoformat(m[1] + m[3].replace("Z", "+00:00"))
    delta = dt - datetime.datetime(1970, 1, 1, tzinfo=datetime.timezone.utc)
    return (delta.days * 86400 + delta.seconds) * 10**9 + int((m[2] or "").ljust(9, "0"))


def integer(value):
    require(type(value) is int and value >= 0, "invalid counter")
    return value


def percentile(values, p):
    require(bool(values), "missing interval observations")
    return sorted(values)[math.ceil(len(values) * p / 100) - 1]


def load(path):
    rows = [read(line) for line in path.read_text().splitlines()]
    require(len(rows) >= 5, "incomplete telemetry")
    header, end = rows[0], rows[-1]
    samples = rows[1:-1]
    require(header["kind"] == "header" and header["schema"] == 1
            and header["classification"] == "DIAGNOSTIC_ONLY", "wrong schema")
    require(end["kind"] == "end" and end["reason"] in ("duration", "signal")
            and end["boot_id"] == header["boot_id"] and end["samples"] == len(samples),
            "incomplete or cross-boot telemetry")
    interval = integer(header["interval_s"])
    require(1 <= interval <= 5 and integer(header["logical_cpus"]) > 0, "invalid host settings")
    intervals = []
    for i, row in enumerate(samples):
        require(row["kind"] == "sample" and row["sequence"] == i, "missing/reordered sample")
        for name in ("memory", "disk"):
            total, available = integer(row[name + "_total_bytes"]), integer(row[name + "_available_bytes"])
            require(total > 0 and available <= total, "invalid capacity")
        require(set(row["cpu_ticks"]) == set(CPU_FIELDS), "invalid CPU fields")
        for value in row["cpu_ticks"].values():
            integer(value)
        for key in ("swap_in_pages", "swap_out_pages", "oom_kills", "wall_ns", "monotonic_ns"):
            integer(row[key])
        if not i:
            continue
        prev = samples[i-1]
        elapsed = row["monotonic_ns"] - prev["monotonic_ns"]
        wall = row["wall_ns"] - prev["wall_ns"]
        require(0 < elapsed <= interval * 2 * 10**9 and wall > 0
                and abs(wall-elapsed) <= 100_000_000, "sampling gap or wall-clock jump")
        d = {k: row["cpu_ticks"][k] - prev["cpu_ticks"][k] for k in CPU_FIELDS}
        require(min(d.values()) >= 0 and sum(d.values()) > 0, "CPU counter regression")
        require(row["memory_total_bytes"] == prev["memory_total_bytes"]
                and row["disk_total_bytes"] == prev["disk_total_bytes"], "host capacity changed")
        total = sum(d.values())
        item = {"start_ns": prev["wall_ns"], "end_ns": row["wall_ns"],
                "cpu_busy_pct": 100 * (total-d["idle"]-d["iowait"]-d["steal"])/total,
                "cpu_steal_pct": 100*d["steal"]/total, "cpu_iowait_pct": 100*d["iowait"]/total,
                "memory_available_pct": min(100*x["memory_available_bytes"]/x["memory_total_bytes"] for x in (prev,row)),
                "disk_available_pct": min(100*x["disk_available_bytes"]/x["disk_total_bytes"] for x in (prev,row))}
        for key in ("swap_in_pages", "swap_out_pages", "oom_kills"):
            item[key] = row[key] - prev[key]
            require(item[key] >= 0, "VM counter regression")
        intervals.append(item)
    return header, intervals


def window(path, package, test):
    rows = [read(line) for line in path.read_text().splitlines()]
    starts = [ns(r["Time"]) for r in rows if r.get("Action") == "run" and r.get("Package") == package and r.get("Test") == test]
    ends = [ns(r["Time"]) for r in rows if r.get("Action") == "pass" and r.get("Package") == package and r.get("Test") == test]
    require(len(starts) == len(ends) == 1 and starts[0] < ends[0], "missing exact test window")
    require(not any(r.get("Action") in ("fail", "skip") for r in rows), "failed/skipped test window")
    require(sum(r.get("Action") == "pass" and r.get("Package") == package and not r.get("Test") for r in rows) == 1, "missing package pass")
    return starts[0], ends[0]


def summarize(intervals, start, end):
    require(intervals[0]["start_ns"] <= start < end <= intervals[-1]["end_ns"], "window not fully covered")
    # Include intersecting intervals, including boundary samples. These
    # are host-wide measurements, not exclusive phase resource attribution.
    selected = [x for x in intervals if x["start_ns"] < end and x["end_ns"] > start]
    require(len(selected) >= 30 and end-start >= 30*10**9, "window too short for host comparison")
    result = {"intervals": len(selected), "duration_s": (end-start)/10**9,
              "cpu_busy_p95_pct": percentile([x["cpu_busy_pct"] for x in selected],95),
              "cpu_steal_p95_pct": percentile([x["cpu_steal_pct"] for x in selected],95),
              "cpu_iowait_p95_pct": percentile([x["cpu_iowait_pct"] for x in selected],95),
              "min_memory_available_pct": min(x["memory_available_pct"] for x in selected),
              "min_disk_available_pct": min(x["disk_available_pct"] for x in selected)}
    for key in ("swap_in_pages", "swap_out_pages", "oom_kills"):
        result[key] = sum(x[key] for x in selected)
    result["within_proposed_host_limits"] = (
        result["cpu_busy_p95_pct"] <= 80 and result["cpu_steal_p95_pct"] <= 5
        and result["min_memory_available_pct"] >= 25 and result["min_disk_available_pct"] >= 25
        and all(result[k] == 0 for k in ("swap_in_pages","swap_out_pages","oom_kills")))
    return result


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("telemetry", type=pathlib.Path)
    parser.add_argument("go_jsonl", type=pathlib.Path)
    parser.add_argument("--package", required=True)
    parser.add_argument("--test", required=True)
    args = parser.parse_args()
    try:
        header, intervals = load(args.telemetry)
        start, end = window(args.go_jsonl, args.package, args.test)
        result = summarize(intervals, start, end)
    except (ValueError, KeyError, TypeError, OSError, IndexError) as exc:
        print(json.dumps({"formal_verdict":"NOT_EVALUABLE","qualification_pass":False,"error":str(exc)}))
        return 2
    print(json.dumps({"classification":"HOST_DIAGNOSTIC_ONLY","formal_verdict":"NOT_EVALUABLE",
                      "qualification_pass":False,"production_authorized":False,
                      "boot_id":header["boot_id"],"test":args.test,"measurements":result}, indent=2, allow_nan=False))
    return 0 if result["within_proposed_host_limits"] else 1


if __name__ == "__main__":
    sys.exit(main())
