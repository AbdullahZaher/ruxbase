#!/usr/bin/env python3
"""Verify the exact S2 or S7 process inventory, not delivery or crash recovery."""
import datetime
import json
import pathlib
import re
import sys

CAP = 64 << 20
HEX = re.compile(r"[0-9a-f]{64}")


def require(ok, reason):
    if not ok:
        raise ValueError(reason)


def unique(pairs):
    out = {}
    for k, v in pairs:
        require(k not in out, "duplicate key")
        out[k] = v
    return out


def read(path):
    with path.open("rb") as source:
        raw = source.read(65537)
    require(0 < len(raw) <= 65536, "summary size")
    data = json.loads(raw, object_pairs_hook=unique,
                      parse_constant=lambda _: require(False, "invalid constant"))
    require(isinstance(data, dict), "summary object")
    return data


def stamp(value):
    require(isinstance(value, str) and value.endswith("Z"), "timestamp")
    return datetime.datetime.fromisoformat(value.replace("Z", "+00:00"))


def verify(root, campaign, head, nodes):
    require(len(nodes) == 2 and len(set(nodes)) == 2 and
            all(re.fullmatch(r"fl-[ab](?:-[0-9]+)?", n) for n in nodes),
            "node inventory")
    require(re.fullmatch(r"DEV-ONLY-FAULTLAB-(s7-soak-evidence|s2-kill-replay)-[0-9]+", campaign)
            and re.fullmatch(r"[0-9a-f]{40}", head), "campaign identity")
    last = 3 if "-s2-kill-replay-" in campaign else 2
    expected = {f"archive-{node}-g{g}-{kind}.json"
                for node in nodes for g in range(1, last + 1)
                for kind in ("start", "witness", "prefix")}
    actual = {p.name for p in root.glob("archive-*-g*-*.json")}
    require(expected == actual, "incomplete or extra process inventory")
    total, digests, containers = 0, set(), set()
    processes = []
    for node in nodes:
        old = None
        for generation in range(1, last + 1):
            stem = root / f"archive-{node}-g{generation}"
            start = read(pathlib.Path(str(stem) + "-start.json"))
            witness = read(pathlib.Path(str(stem) + "-witness.json"))
            prefix = read(pathlib.Path(str(stem) + "-prefix.json"))
            require(start.get("classification") == "DIAGNOSTIC_ONLY" and
                    start.get("campaign") == campaign and start.get("head") == head and
                    start.get("node") == node and type(start.get("generation")) is int and
                    start["generation"] == generation and
                    isinstance(start.get("containerId"), str) and HEX.fullmatch(start["containerId"]) and
                    type(start.get("pid")) is int and start["pid"] > 0,
                    "process identity")
            require(all(witness.get(k) == v for k, v in start.items()) and
                    prefix.get("witness") == witness, "unbound witness")
            require(witness.get("observedTermination") is True and
                    witness.get("oomKilled") is False and
                    witness.get("recoveryCredit") is False and
                    witness.get("qualificationPass") is False and
                    witness.get("terminationMode") == ("SIGKILL" if generation < last else "POST_CAMPAIGN_STOP") and
                    type(witness.get("exitCode")) is int and
                    witness["exitCode"] == (137 if generation < last else 0),
                    "termination classification")
            started, finished = stamp(start["startedAt"]), stamp(witness["finishedAt"])
            require(started < finished, "invalid process interval")
            if old is None:
                require(start["containerId"] not in containers, "duplicate node container")
                containers.add(start["containerId"])
            else:
                require(start["containerId"] == old[0] and old[1] < started,
                        "invalid restart continuity")
            old = (start["containerId"], finished)
            require(prefix.get("classification") == "DIAGNOSTIC_ONLY" and
                    prefix.get("prefixIntegrityVerified") is True and
                    prefix.get("archiveEndObserved") is (generation == last) and
                    prefix.get("tailCompletenessEstablished") is False and
                    prefix.get("recoveryCredit") is False and
                    prefix.get("qualificationPass") is False,
                    "invalid prefix classification")
            size, count = prefix.get("bytes"), prefix.get("records")
            digest = prefix.get("sha256")
            require(type(size) is int and 0 < size <= CAP and type(count) is int and count > 0 and
                    isinstance(digest, str) and HEX.fullmatch(digest) and digest not in digests and
                    isinstance(prefix.get("lastRecordSHA256"), str) and HEX.fullmatch(prefix["lastRecordSHA256"]),
                    "invalid archive digest or bound")
            kinds = prefix.get("kinds")
            require(isinstance(kinds, dict) and all(type(v) is int and v > 0 for v in kinds.values()) and
                    sum(kinds.values()) == count and kinds.get("archive_start") == 1 and
                    kinds.get("archive_end", 0) == (generation == last) and
                    not kinds.get("truncated") and not kinds.get("evict"),
                    "invalid or incomplete archive inventory")
            if generation < last:
                require(all(kinds.get(k, 0) > 0 for k in ("bind", "queue_intent", "write_result")),
                        "no initial process traffic evidence")
            total += size
            digests.add(digest)
            processes.append(dict(node=node, generation=generation, sha256=digest,
                                  bytes=size, records=count))
    require(total <= 2 * last * CAP, "aggregate bound exceeded")
    return dict(classification="DIAGNOSTIC_ONLY", campaign=campaign, head=head,
                processInventoryVerified=True, processCount=len(processes),
                totalBytes=total, processes=processes,
                tailCompletenessEstablished=False, successorReconciliationEstablished=False,
                recoveryCredit=False, qualificationPass=False)


def main():
    try:
        require(len(sys.argv) == 6, "usage")
        result = verify(pathlib.Path(sys.argv[1]), sys.argv[2], sys.argv[3], sys.argv[4:])
    except (ValueError, TypeError, KeyError, OSError, RecursionError):
        print("archive lifecycle rejected", file=sys.stderr)
        return 1
    print(json.dumps(result, sort_keys=True))
    return 0


if __name__ == "__main__":
    sys.exit(main())
