#!/usr/bin/env python3
"""Evaluate diagnostic inputs against proposed limits. Never issue qualification."""
import argparse
import hashlib
import json
import math
import pathlib
import re
import shutil
import statistics
import subprocess
import sys
import tempfile

HERE = pathlib.Path(__file__).resolve().parent
BUDGET = json.loads((HERE / "audit10-scope-a-budget-v1.json").read_text())
TESTS = {
    "capture": ("core", "TestPostgreSQL_SyncJournalMatchedPerformance"),
    "crash": ("core", "TestPostgreSQL_SyncJournalPhysicalCrash"),
    "promotion": ("core", "TestPostgreSQL_SyncJournalStandbyPromotion"),
    "concurrent-fanout": ("apis", "TestRealtimeConcurrentTenantFanout"),
    **{f"fanout-{arm}-{n}": ("apis", "TestRealtimeMatchedAuthenticatedFanout")
       for arm in ("baseline", "candidate") for n in (1, 2)},
}
PACKAGE = "github.com/AbdullahZaher/ruxbase/"
IMAGES = {
    "17": "sha256:89947206f52eac3a9df9b663df7e76987cbdc623be6576b3a524953d568700d7",
    "18": "sha256:ab49524d18df7200b74ac9a475e1db6297fc1eb57da4c214c63d10ecc4b754fa",
}


def require(ok, reason):
    if not ok:
        raise ValueError(reason)


def unique_object(pairs):
    result = {}
    for k, v in pairs:
        require(k not in result, "duplicate JSON key")
        result[k] = v
    return result


def read_json(text):
    def bad_constant(_):
        raise ValueError("nonfinite JSON")
    return json.loads(text, object_pairs_hook=unique_object, parse_constant=bad_constant)


def digest(path):
    h = hashlib.sha256()
    with path.open("rb") as stream:
        for chunk in iter(lambda: stream.read(1024 * 1024), b""):
            h.update(chunk)
    return h.hexdigest()


def checked_files(root):
    require(root.is_dir() and not root.is_symlink(), "invalid evidence directory")
    manifest = root / "SHA256SUMS.txt"
    require(manifest.is_file() and not manifest.is_symlink(), "missing checksum manifest")
    files = {}
    for line in manifest.read_text().splitlines():
        m = re.fullmatch(r"([a-f0-9]{64})  \./([A-Za-z0-9][A-Za-z0-9_.-]*)", line)
        require(m is not None, "unsafe checksum entry")
        hash_, name = m.groups()
        require(name not in files and name != manifest.name, "duplicate checksum entry")
        file = root / name
        require(file.is_file() and not file.is_symlink(), "nonregular evidence")
        require(digest(file) == hash_, f"checksum mismatch: {name}")
        files[name] = hash_
    actual = {p.name for p in root.iterdir() if p.name != manifest.name}
    require(actual == set(files), "unlisted evidence or missing files")
    require({"environment.txt", "status.txt", "observations.json", *[n + ".jsonl" for n in TESTS]} <= set(files),
            "incomplete evidence inventory")
    return files, digest(manifest)


def fields(text, keys):
    out = {}
    for line in text.splitlines():
        key, sep, value = line.partition("=")
        if sep and key in keys:
            require(key not in out, f"duplicate metadata: {key}")
            out[key] = value
    require(set(out) == set(keys), "missing metadata")
    return out


def validate_test(path, package, test):
    passed = package_passed = 0
    started = 0
    ended = False
    for line in path.read_text().splitlines():
        row = read_json(line)
        require(isinstance(row, dict) and row.get("Package") == PACKAGE + package, "unexpected test package")
        require(not ended, "output after package completion")
        action, name = row.get("Action"), row.get("Test")
        require(action not in ("fail", "skip"), "failed or skipped test")
        require("RECOVERED FROM PANIC:" not in row.get("Output", ""), "recovered panic")
        if name is not None:
            require(name == test or name.startswith(test + "/"), "unexpected test name")
        if action == "run" and name == test:
            started += 1
        if action == "pass" and name == test:
            passed += 1
        if action == "pass" and name is None:
            package_passed += 1
            ended = True
    require(started == passed == package_passed == 1, f"missing exact test/package pass: {test}")


def read_run(root):
    files, manifest_hash = checked_files(root)
    status = fields((root / "status.txt").read_text(), {"exit_code", "classification", "production_authorized"})
    require(status == {"exit_code": "0", "classification": "DIAGNOSTIC_ONLY", "production_authorized": "false"}, "invalid runner status")
    env_text = (root / "environment.txt").read_text()
    meta = fields(env_text, {"candidate", "candidate_tree", "baseline", "baseline_tree", "major", "profile", "capture_transactions_per_phase", "fanout_events_per_arm", "classification"})
    for k in ("candidate", "candidate_tree", "baseline", "baseline_tree"):
        require(meta[k] == BUDGET[k], f"identity mismatch: {k}")
    require(meta["major"] in IMAGES and meta["profile"] == "extended"
            and meta["capture_transactions_per_phase"] == str(BUDGET["transactions"])
            and meta["fanout_events_per_arm"] == str(BUDGET["events"])
            and meta["classification"] == "DIAGNOSTIC_ONLY", "wrong major/profile")
    require(env_text.count("imageID=" + IMAGES[meta["major"]] + " ") == 1, "image identity missing")
    for name, (package, test) in TESTS.items():
        validate_test(root / (name + ".jsonl"), package, test)
    # Re-derive observations from the checksummed raw logs in an isolated
    # temporary directory. The original evidence is never written to.
    with tempfile.TemporaryDirectory() as tmp:
        scratch = pathlib.Path(tmp)
        for name in TESTS:
            shutil.copyfile(root / (name + ".jsonl"), scratch / (name + ".jsonl"))
            require(digest(scratch / (name + ".jsonl")) == files[name + ".jsonl"], "evidence changed")
        result = subprocess.run(
            [sys.executable, "-I", str(HERE / "verify-audit10-vps-evidence.py"), tmp,
             str(BUDGET["transactions"]), str(BUDGET["events"])],
            capture_output=True, text=True, timeout=120)
        require(result.returncode == 0, "raw diagnostic validator failed: " + result.stderr[-500:])
        observed = read_json((scratch / "observations.json").read_text())
    require(read_json((root / "observations.json").read_text()) == observed, "observations differ from raw evidence")
    require(observed["classification"] == "DIAGNOSTIC_ONLY"
            and observed["approved_budgets"] is None and observed["qualification_pass"] is False, "invalid diagnostic classification")
    require(checked_files(root) == (files, manifest_hash), "evidence changed during evaluation")
    return meta["major"], manifest_hash, observed


def number(row, key):
    value = float(row[key])
    require(math.isfinite(value) and value > 0, f"invalid numeric value: {key}")
    return value


def evaluate(roots):
    require(len(roots) == 6, "three extended runs per major required")
    runs = {"17": [], "18": []}
    seen = set()
    for root in roots:
        major, identity, observations = read_run(root)
        require(identity not in seen, "duplicate evidence manifest")
        seen.add(identity)
        runs[major].append(observations)
    require(all(len(r) == BUDGET["runs_per_major"] for r in runs.values()), "wrong run count per major")
    limits = BUDGET["limits"]
    results = []
    def record(major, metric, values, limit, minimum=False, paired=False):
        require(len(values) > 0 and all(math.isfinite(v) for v in values), "invalid metric series")
        ok = [v >= limit if minimum else v <= limit for v in values]
        median = statistics.median(values)
        median_ok = median >= limit if minimum else median <= limit
        passed = (len(values) == BUDGET["pairs_per_major"] and sum(ok) >= BUDGET["minimum_pairs_within"] and median_ok) if paired else all(ok)
        results.append({"major": major, "metric": metric, "limit": limit,
                        "direction": "min" if minimum else "max", "values": values,
                        "median": median, "within": sum(ok), "result": "WITHIN_PROPOSED_LIMIT" if passed else "OUTSIDE_PROPOSED_LIMIT"})
    for major, observations in runs.items():
        for workers in ("1", "8"):
            pairs = []
            for obs in observations:
                phases = {(x["workers"], x["round"], x["arm"]): x for x in obs["capture"]}
                for r in ("1", "2"):
                    pairs.append((phases[(workers, r, "capture")], phases[(workers, r, "control")]))
            for metric, field, limit, minimum in (
                ("B02_tps", "tps", limits["B02_min_tps_ratio"], True),
                ("B03_relative_p99", "p99_us", limits["B03_max_p99_ratio"], False),
                ("B04_cpu", "cpu_usage_us", limits["B04_max_cpu_ratio"], False),
                ("B05_wal", "wal_bytes", limits["B05_max_wal_ratio"], False),
            ):
                # Each phase has the same verified sample count.
                record(major, metric + "_C" + workers, [number(a, field)/number(b, field) for a, b in pairs], limit, minimum, True)
            record(major, "B03_absolute_p99_C" + workers, [number(a, "p99_us") for a, _ in pairs], limits["B03_max_p99_us"][workers])
        fanout = [o["fanout"][f"fanout-candidate-{r}"] for o in observations for r in (1, 2)]
        for field, limit, minimum in (("active_events_per_second", limits["B06_min_events_s"], True),
                                       ("p95_us", limits["B06_max_p95_us"], False),
                                       ("p99_us", limits["B06_max_p99_us"], False)):
            record(major, "B06_" + field, [number(x, field) for x in fanout], limit, minimum)
        record(major, "B10_crash_ms", [number(o["crash"][0], "crash_to_reconciled_ms") for o in observations], limits["B10_max_ms"])
        record(major, "B11_promotion_ms", [number(o["promotion"][0], "fence_to_reconciled_ms") for o in observations], limits["B11_max_ms"])
    outside = any(r["result"] == "OUTSIDE_PROPOSED_LIMIT" for r in results)
    return {"budget": BUDGET["id"], "budget_state": "PROPOSED", "candidate": BUDGET["candidate"],
            "classification": "DIAGNOSTIC_COMPARISON_ONLY", "qualification_pass": False,
            "production_authorized": False, "formal_verdict": "NOT_EVALUABLE",
            "diagnostic_comparison": "OUTSIDE_PROPOSED_LIMITS" if outside else "WITHIN_PROPOSED_LIMITS",
            "missing_formal_evidence": ["independent_approval", "approved_budgets", "trusted_run_provenance",
                                         "formal_B01_inventory", *BUDGET["required_unmeasured"]],
            "manifest_sha256": sorted(seen), "metrics": results}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("evidence", nargs=6, type=pathlib.Path)
    args = parser.parse_args()
    try:
        report = evaluate(args.evidence)
    except (ValueError, KeyError, TypeError, OSError, subprocess.SubprocessError) as exc:
        print(json.dumps({"classification": "INVALID_OR_INCOMPLETE_EVIDENCE", "qualification_pass": False,
                          "formal_verdict": "NOT_EVALUABLE", "error": str(exc)}))
        return 2
    print(json.dumps(report, indent=2, allow_nan=False))
    return 1 if report["diagnostic_comparison"] == "OUTSIDE_PROPOSED_LIMITS" else 0


if __name__ == "__main__":
    sys.exit(main())
