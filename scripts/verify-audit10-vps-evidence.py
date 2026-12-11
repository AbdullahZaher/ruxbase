import json
import math
import pathlib
import sys

root = pathlib.Path(sys.argv[1])
transactions, events = map(int, sys.argv[2:4])
if (transactions, events) not in ((256, 64), (16384, 2048)):
    raise ValueError("unknown diagnostic profile")
(root / "observations.json").unlink(missing_ok=True)

def require(condition, message):
    if not condition:
        raise ValueError(message)

def metrics(name, marker):
    result = []
    for line in (root / (name + ".jsonl")).read_text().splitlines():
        row = json.loads(line)
        if row.get("Action") == "output" and marker in row.get("Output", ""):
            fields = row["Output"].split(marker, 1)[1].strip().split()
            pairs = [part.split("=", 1) for part in fields]
            data = dict(pairs)
            require(len(data) == len(pairs), "duplicate metric key")
            result.append(data)
    return result

def validate_latency(x, rate, elapsed):
    latency = [int(x[k]) for k in ("p50_us", "p95_us", "p99_us", "max_us")]
    require(latency == sorted(latency) and latency[0] >= 0 and latency[-1] > 0, "invalid latency")
    value = float(x[rate])
    require(math.isfinite(value) and value > 0 and int(x[elapsed]) > 0, "invalid rate or duration")

def unique_json_object(pairs):
    result = {}
    for key, value in pairs:
        require(key not in result, "duplicate profile key: " + key)
        result[key] = value
    return result

def profile_integer(value, name):
    require(type(value) is int and value >= 0, "invalid profile integer: " + name)
    return value

def concurrent_profile(event_count):
    marker = "concurrent_fanout_profile "
    found = []
    for line in (root / "concurrent-fanout.jsonl").read_text().splitlines():
        row = json.loads(line)
        if row.get("Action") == "output" and marker in row.get("Output", ""):
            require(row.get("Test") == "TestRealtimeConcurrentTenantFanout",
                    "profile emitted outside intended test")
            found.append(json.loads(row["Output"].split(marker, 1)[1],
                                    object_pairs_hook=unique_json_object))
    require(len(found) == 1, "missing or duplicate concurrent profile")
    p = found[0]
    latencies = ("enqueueToSaveUs", "saveUs", "saveStartToAllBrokerReceiptsUs", "postSaveDrainUs")
    counters = {"horizonFallbacks", "blockedPolls", "loopErrors", "steps", "emptySteps",
                "rows", "horizonMs", "rowsQueryMs", "loadMs", "prepareMs", "fanoutMs"}
    require(isinstance(p, dict) and set(p) == {
        "classification", "profile", "events", "authorizedClients", "forbiddenClients",
        "writers", "dbPoolWaitCount", "dbPoolWaitUs", "frontierCounterDelta",
        "maxBatchBefore", "maxBatchAfter", *latencies
    }, "concurrent profile schema mismatch")
    require(p["classification"] == "DIAGNOSTIC_ONLY" and
            p["profile"] == ("preflight" if event_count == 40 else "extended"),
            "concurrent profile classification or workload mismatch")
    for key, expected in (("events", event_count), ("authorizedClients", 8),
                          ("forbiddenClients", 4), ("writers", 4)):
        require(profile_integer(p[key], key) == expected, "profile workload mismatch: " + key)
    for key in latencies:
        value = p[key]
        order = ("p50", "p95", "p99", "max")
        require(isinstance(value, dict) and set(value) == set(order),
                "missing or extra profile percentiles: " + key)
        samples = [profile_integer(value[k], key + "." + k) for k in order]
        require(samples == sorted(samples), "nonmonotone profile percentiles: " + key)
        if key in ("saveUs", "saveStartToAllBrokerReceiptsUs"):
            require(samples[-1] > 0, "empty timing measurement: " + key)
    for key in ("dbPoolWaitCount", "dbPoolWaitUs", "maxBatchBefore", "maxBatchAfter"):
        profile_integer(p[key], key)
    require(p["maxBatchAfter"] >= p["maxBatchBefore"] and p["maxBatchAfter"] > 0,
            "invalid cumulative batch high-water marks")
    phase = p["frontierCounterDelta"]
    require(isinstance(phase, dict) and set(phase) == counters, "frontier counter schema mismatch")
    for key, value in phase.items():
        profile_integer(value, key)
    require(phase["steps"] >= phase["emptySteps"] and phase["steps"] > 0 and
            phase["rows"] >= event_count, "inconsistent frontier workload counters")
    # Nonzero stalls/errors are observations, not permission to hide them.
    # Keep all measured counters; this report never evaluates acceptance budgets.
    return p

capture = metrics("capture", "matched_perf_metric ")
expected = {(str(c), str(r), a) for c in (1, 8) for r in (1, 2) for a in ("control", "capture")}
require(len(capture) == 8 and {(x["workers"], x["round"], x["arm"]) for x in capture} == expected, "evidence invariant 1")
for x in capture:
    validate_latency(x, "tps", "elapsed_us")
    require(all(int(x[k]) > 0 for k in ("wal_bytes", "cpu_usage_us", "memory_before_bytes", "memory_after_bytes", "container_lifetime_peak_bytes")), "invalid resource counters")
    require(int(x["samples"]) == transactions and x["errors"] == "0" and int(x["source_rows"]) == transactions + 16, "evidence invariant 2")
    require(int(x["journal_rows"]) == (transactions + 16 if x["arm"] == "capture" else 0), "evidence invariant 3")
fanout = {}
for arm in ("baseline", "candidate"):
    for round_ in (1, 2):
        name = f"fanout-{arm}-{round_}"
        rows = metrics(name, "matched_fanout_metric ")
        require(len(rows) == 1, "evidence invariant 4")
        x = rows[0]
        validate_latency(x, "active_events_per_second", "active_elapsed_us")
        require(int(x["events"]) == events and int(x["delivered"]) == events * 16 and x["authorized_clients"] == "16" and x["forbidden_clients"] == "8", "evidence invariant 5")
        require(x["missing"] == x["unexpected"] == "0", "evidence invariant 6")
        fanout[name] = x
crash = metrics("crash", "physical_crash_observation ")
promotion = metrics("promotion", "standby_promotion_observation ")
require(len(crash) == len(promotion) == 1, "evidence invariant 7")
for x in crash + promotion:
    require(x["acknowledged_source_losses"] == x["uncommitted_source_survivors"] == "0", "evidence invariant 8")
require(promotion[0]["old_primary_removed"] == promotion[0]["epoch_rotated"] == "true", "evidence invariant 9")
require(crash[0]["ack_state_verified"] == "true", "durable ACK not verified")
for x in crash + promotion:
    require(x["legacy_durability_verified"] == "true", "legacy replay and receipt durability not verified")
concurrent = metrics("concurrent-fanout", "concurrent_fanout_observation ")
require(len(concurrent) == 1, "missing concurrent fanout evidence")
x = concurrent[0]
concurrent_events = 40 if events == 64 else 1200
require(int(x["events"]) == concurrent_events and int(x["delivered"]) == concurrent_events * 8, "concurrent delivery cardinality")
require(x["authorized_clients"] == "8" and x["forbidden_clients"] == "4" and x["writers"] == "4", "concurrent workload mismatch")
require(x["missing"] == x["unexpected"] == "0" and int(x["elapsed_ms"]) >= concurrent_events * 50, "concurrent delivery or duration invalid")
profile = concurrent_profile(concurrent_events)
(root / "observations.json").write_text(json.dumps({
    "classification": "DIAGNOSTIC_ONLY", "capture": capture, "fanout": fanout,
    "crash": crash, "promotion": promotion, "concurrent": concurrent,
    "concurrent_profile": profile, "approved_budgets": None,
    "qualification_pass": False
}, indent=2) + "\n")
