#!/usr/bin/env python3
"""Verify a stopped process's archive prefix. Never award recovery credit."""
import collections
import hashlib
import json
import re
import sys

MAX_BYTES = 64 << 20
MAX_RECORD = 2 << 20
ENVELOPE = re.compile(rb'\{"record":(\{.*\}),"sha256":"([0-9a-f]{64})"\}\n')
KINDS = {
    "archive_start", "archive_end", "bind", "queue_intent", "admitted",
    "write_intent", "untagged_write_intent", "write_result", "leaving",
    "closed", "release", "evict", "truncated", "replay_start",
    "replay_candidate", "replay_disposition", "replay_decision", "replay_finish",
}


def require(ok, message):
    if not ok:
        raise ValueError(message)


def unique(pairs):
    result = {}
    for k, v in pairs:
        require(k not in result, "duplicate JSON key")
        result[k] = v
    return result


def inspect(stream):
    count = 0
    total = 0
    previous = ""
    kinds = collections.Counter()
    digest = hashlib.sha256()
    while line := stream.readline(MAX_RECORD + 1):
        total += len(line)
        require(total <= MAX_BYTES and len(line) <= MAX_RECORD, "archive bound exceeded")
        match = ENVELOPE.fullmatch(line)
        require(match is not None, "incomplete or invalid envelope")
        raw, claimed = match.groups()
        actual = hashlib.sha256(raw).hexdigest()
        require(claimed.decode("ascii") == actual, "record hash mismatch")
        record = json.loads(raw, object_pairs_hook=unique,
                            parse_constant=lambda _: require(False, "invalid JSON constant"))
        require(isinstance(record, dict) and
                set(record) in ({"version", "sequence", "previous", "kind", "data"},
                                {"version", "sequence", "previous", "kind", "clientId", "data"}),
                "record schema mismatch")
        count += 1
        require(type(record["version"]) is int and record["version"] == 1 and
                type(record["sequence"]) is int and record["sequence"] == count and
                record["previous"] == previous, "record sequence or link mismatch")
        kind = record["kind"]
        require(isinstance(kind, str) and kind in KINDS, "unknown record kind")
        require((kind == "archive_start") == (count == 1), "invalid archive start")
        require(not kinds["archive_end"], "record after archive end")
        if kind in ("archive_start", "archive_end"):
            require("clientId" not in record and record["data"] is None, "invalid lifecycle record")
        else:
            require(isinstance(record.get("clientId"), str) and record["clientId"],
                    "missing client identity")
        kinds[kind] += 1
        previous = actual
        digest.update(line)
    require(count > 0, "empty archive")
    return {
        "classification": "DIAGNOSTIC_ONLY",
        "prefixIntegrityVerified": True,
        "archiveEndObserved": bool(kinds["archive_end"]),
        "records": count, "bytes": total,
        "sha256": digest.hexdigest(), "lastRecordSHA256": previous,
        "kinds": dict(kinds),
        "tailCompletenessEstablished": False,
        "recoveryCredit": False,
        "qualificationPass": False,
    }


def main():
    try:
        result = inspect(sys.stdin.buffer)
    except (ValueError, TypeError, UnicodeError, RecursionError):
        # Do not log raw archive material.
        print("archive prefix rejected", file=sys.stderr)
        return 1
    print(json.dumps(result, sort_keys=True))
    return 0


if __name__ == "__main__":
    sys.exit(main())
