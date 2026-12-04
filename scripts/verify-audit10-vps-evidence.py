import json
import pathlib
import sys

root = pathlib.Path(sys.argv[1])

def require(condition, message):
    if not condition:
        raise ValueError(message)

def metrics(name, marker):
    result = []
    for line in (root / (name + ".jsonl")).read_text().splitlines():
        row = json.loads(line)
        if row.get("Action") == "output" and marker in row.get("Output", ""):
            fields = row["Output"].split(marker, 1)[1].strip().split()
            result.append(dict(part.split("=", 1) for part in fields))
    return result

capture = metrics("capture", "matched_perf_metric ")
expected = {(str(c), str(r), a) for c in (1, 8) for r in (1, 2) for a in ("control", "capture")}
require(len(capture) == 8 and {(x["workers"], x["round"], x["arm"]) for x in capture} == expected, "evidence invariant 1")
for x in capture:
    require(x["samples"] == "16384" and x["errors"] == "0" and x["source_rows"] == "16400", "evidence invariant 2")
    require(x["journal_rows"] == ("16400" if x["arm"] == "capture" else "0"), "evidence invariant 3")
fanout = {}
for arm in ("baseline", "candidate"):
    for round_ in (1, 2):
        name = f"fanout-{arm}-{round_}"
        rows = metrics(name, "matched_fanout_metric ")
        require(len(rows) == 1, "evidence invariant 4")
        x = rows[0]
        require(x["events"] == "2048" and x["delivered"] == "32768", "evidence invariant 5")
        require(x["missing"] == x["unexpected"] == "0", "evidence invariant 6")
        fanout[name] = x
crash = metrics("crash", "physical_crash_observation ")
promotion = metrics("promotion", "standby_promotion_observation ")
require(len(crash) == len(promotion) == 1, "evidence invariant 7")
for x in crash + promotion:
    require(x["acknowledged_source_losses"] == x["uncommitted_source_survivors"] == "0", "evidence invariant 8")
require(promotion[0]["old_primary_removed"] == promotion[0]["epoch_rotated"] == "true", "evidence invariant 9")
require(crash[0]["ack_state_verified"] == "true", "durable ACK not verified")
(root / "observations.json").write_text(json.dumps({
    "classification": "DIAGNOSTIC_ONLY", "capture": capture, "fanout": fanout,
    "crash": crash, "promotion": promotion, "approved_budgets": None,
    "qualification_pass": False
}, indent=2) + "\n")
