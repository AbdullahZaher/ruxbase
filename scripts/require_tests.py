#!/usr/bin/env python3
"""Check a `go test -json` log: no failure, and every named test passed.

A skipped, renamed or filtered out test cannot count as qualification evidence.
"""

import argparse
import json
import sys
from pathlib import Path


class EvidenceError(Exception):
    pass


def check(lines, required):
    passed, failed = set(), []
    for line in lines:
        try:
            event = json.loads(line)
        except ValueError:
            continue  # build output is not JSON; a build failure has its own fail event
        if not isinstance(event, dict):
            continue
        action = event.get("Action")
        name = event.get("Test") or event.get("Package") or event.get("ImportPath")
        if action == "pass" and event.get("Test"):
            passed.add(event["Test"])
        elif action in ("fail", "build-fail"):
            failed.append(name)
    if failed:
        raise EvidenceError("failed: " + ", ".join(sorted(set(map(str, failed)))))
    missing = sorted(set(required) - passed)
    if missing:
        raise EvidenceError("required tests did not pass: " + ", ".join(missing))
    return len(passed)


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("log", type=Path)
    parser.add_argument("required", nargs="+")
    args = parser.parse_args(argv)
    try:
        count = check(args.log.read_text().splitlines(), args.required)
    except (EvidenceError, OSError) as err:
        print(f"qualification evidence rejected: {err}", file=sys.stderr)
        return 1
    print(f"{count} tests passed, {len(args.required)} required tests present")
    return 0


if __name__ == "__main__":
    sys.exit(main())
