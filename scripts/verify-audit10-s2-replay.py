#!/usr/bin/env python3
"""Independent S2 ambiguous-bind candidate proof; never rewrite the driver verdict."""
import collections
import hashlib
import importlib.util
import json
import pathlib
import re
import sys

spec = importlib.util.spec_from_file_location(
    "prefix", pathlib.Path(__file__).with_name("verify-audit10-observer-archive.py"))
prefix = importlib.util.module_from_spec(spec)
spec.loader.exec_module(prefix)
require = prefix.require
MAX_REPORT = 16 << 20
MAX_SELECTED = 32 << 20


def read(path, bound):
    with path.open("rb") as stream:
        raw = stream.read(bound + 1)
    require(0 < len(raw) <= bound, "input size")
    return json.loads(raw, object_pairs_hook=prefix.unique,
                      parse_constant=lambda _: require(False, "nonfinite value"))


def matching(rows, kind, predicate=lambda _: True):
    return [r for r in rows if r["kind"] == kind and predicate(r["data"])]


def one(rows, kind, predicate=lambda _: True):
    found = matching(rows, kind, predicate)
    require(len(found) == 1, "missing or repeated " + kind)
    return found[0]


def prove_receipt(rows, attempt, receipt, fact, sub, successor):
    require(not matching(rows, "evict") and not matching(rows, "truncated"), "incomplete connection")
    b = one(rows, "bind")
    bind = b["data"]
    require(bind["clientId"] == attempt["clientId"] and bind["principalId"] == sub["principal"]
            and bind["tenantId"] == sub["tenant"] and bind["bound"] is True
            and type(bind["bindCount"]) is int and bind["bindCount"] == 1
            and bind["truncated"] is False and bind["subscriptions"] == ["soak_items"],
            "binding mismatch")
    w = one(rows, "replay_start")
    window = w["data"]["window"]
    require(w["data"]["cursor"] == attempt["requestedCursor"], "request cursor mismatch")
    cd = one(rows, "replay_candidate", lambda x: x["Window"] == window and x["Candidate"]["journalId"] == fact["id"])
    candidate = cd["data"]["Candidate"]
    require(all(candidate[k] == fact[k] for k in ("collectionId", "recordId", "op")), "candidate mismatch")
    disposition = one(rows, "replay_disposition", lambda x: x["Window"] == window and x["JournalID"] == fact["id"])
    require(disposition["data"]["Disposition"] == "sent", "candidate not sent")
    def same(x):
        return (x.get("sseId") == receipt["sseId"] and x.get("name") == receipt["topic"]
                and x.get("recordId") == fact["recordId"] and x.get("op") == fact["op"])
    q = one(rows, "queue_intent", same)
    frame = q["data"]
    require(frame["origin"] == "replay" and frame["window"] == window
            and frame["journalId"] == fact["id"] and frame["collectionId"] == fact["collectionId"],
            "replay provenance mismatch")
    seq = frame["seq"]
    require(type(seq) is int and seq > 0, "invalid frame sequence")
    intent = one(rows, "write_intent", lambda x: x == seq)
    result = one(rows, "write_result", same)
    require(result["data"]["written"] is True and not result["data"].get("writeError")
            and all(result["data"].get(k) == frame.get(k) for k in
                    ("seq", "origin", "window", "journalId", "collectionId")),
            "write result mismatch")
    require(b["sequence"] < w["sequence"] < cd["sequence"] < q["sequence"]
            < intent["sequence"] < result["sequence"], "causal order mismatch")
    require(not matching(rows, "replay_decision"), "explicit noncomplete replay decision")
    if successor:
        one(rows, "replay_finish", lambda x: x == window)


def prove_pair(sub, jid, receipts, sources):
    require(len(receipts) == 2, "not an exact pair")
    first, second = receipts
    require(first["applied"] is False and second["applied"] is True
            and first["bindAcknowledged"] is False and second["bindAcknowledged"] is True
            and first["boundAtReceipt"] is False and second["boundAtReceipt"] is False,
            "ambiguous client application")
    require(not sub.get("attemptOverflow") and not sub.get("receiptOverflow")
            and not sub.get("revoked") and not sub.get("isolationViolations")
            and not sub.get("receiptMismatches") and not sub.get("malformedFrames"),
            "invalid client inventory")
    fact = sub["duplicateJournalFacts"][jid]
    require(fact["id"] == jid and fact["tenant"] == sub["tenant"] and fact["collectionId"]
            and re.fullmatch(r"rt\.[a-z0-9]+", jid)
            and type(fact["createdMs"]) is int and fact["createdMs"] > 0, "independent journal mismatch")
    for rec in receipts:
        require(rec["sseId"] == f'{fact["createdMs"]}_j.{jid}' and rec["recordId"] == fact["recordId"]
                and rec["action"] == fact["op"] and rec["topic"] == "soak_items", "receipt mismatch")
    attempts = sub["attempts"]
    require(len(attempts) <= 2048 and all(a["number"] == i and a["finished"] is True
                for i, a in enumerate(attempts, 1)), "incomplete attempt history")
    x, y = first["attempt"], second["attempt"]
    require(type(x) is int and type(y) is int and 1 <= x < y <= len(attempts), "attempt ordinal")
    a, b = attempts[x-1], attempts[y-1]
    cursor = a.get("requestedCursor")
    require(isinstance(cursor, str) and cursor and cursor == b.get("requestedCursor")
            and a.get("priorCursor") == cursor and a.get("committedCursor") == cursor
            and a["httpStatus"] == b["httpStatus"] == 200
            and a["connection"] == first["connection"] and b["connection"] == second["connection"]
            and a["bindAcknowledged"] is False and b["bindAcknowledged"] is True
            and a["resync"] is False and b["resync"] is False, "attempt transition")
    # Only failed GETs can intervene in this restricted proof. An established
    # intermediary stream needs a separately proven history, never a waiver.
    for mid in attempts[x:y-1]:
        require(mid["httpStatus"] != 200 and not mid.get("connection") and not mid.get("clientId")
                and mid["bindAcknowledged"] is False and mid["resync"] is False
                and mid.get("requestedCursor") == mid.get("priorCursor") == mid.get("committedCursor") == cursor,
                "unproven intervening attempt")
    require(a["clientId"] != b["clientId"], "reused server connection")
    for attempt, rec, successor in ((a, first, False), (b, second, True)):
        by_proc = sources.get(attempt["clientId"], {})
        require(len(by_proc) == 1, "missing or ambiguous process identity")
        process, rows = next(iter(by_proc.items()))
        if not successor:
            require(process[1] < 3, "predecessor not externally witnessed killed")
        prove_receipt(rows, attempt, rec, fact, sub, successor)


def verify(lifecycle, archive_dir, report):
    require(lifecycle["processInventoryVerified"] is True and lifecycle["recoveryCredit"] is False
            and lifecycle["qualificationPass"] is False and "-s2-kill-replay-" in lifecycle["campaign"],
            "invalid lifecycle")
    require(len(lifecycle["processes"]) == 6, "process count")
    require(len(report["subscribers"]) == 4, "subscriber count")
    targets = set()
    for sub in report["subscribers"]:
        for receipts in sub.get("duplicateJournalReceipts", {}).values():
            for rec in receipts:
                index = rec["attempt"]
                require(type(index) is int and 1 <= index <= len(sub["attempts"]), "attempt index")
                client = sub["attempts"][index-1].get("clientId")
                require(isinstance(client, str) and re.fullmatch(r"[A-Za-z0-9_-]{1,128}", client), "client identity")
                targets.add(client)
    sources = collections.defaultdict(dict)
    selected = 0
    seen = set()
    for p in lifecycle["processes"]:
        node, gen = p["node"], p["generation"]
        require(re.fullmatch(r"fl-[ab](?:-[0-9]+)?", node) and type(gen) is int and gen in (1, 2, 3)
                and (node, gen) not in seen, "process identity")
        seen.add((node, gen))
        path = archive_dir / f"{node}-g{gen}.jsonl"
        require(path.is_file() and not path.is_symlink(), "archive unavailable")
        with path.open("rb") as stream:
            summary = prefix.inspect(stream)
            require(all(summary[k] == p[k] for k in ("sha256", "bytes", "records"))
                    and summary["archiveEndObserved"] is (gen == 3), "archive identity mismatch")
            stream.seek(0)
            digest = hashlib.sha256()
            while raw := stream.readline(prefix.MAX_RECORD + 1):
                require(len(raw) <= prefix.MAX_RECORD, "record bound")
                digest.update(raw)
                row = json.loads(raw)["record"]
                if row.get("clientId") in targets:
                    selected += len(raw)
                    require(selected <= MAX_SELECTED, "selected evidence bound")
                    sources[row["clientId"]].setdefault((node, gen), []).append(row)
            require(digest.hexdigest() == p["sha256"], "archive changed")
    proven, rejected, total = 0, collections.Counter(), 0
    for sub in report["subscribers"]:
        repeats = sub.get("duplicateJournalReceipts", {})
        require(sum(len(v)-1 for v in repeats.values()) == sub["duplicateDeliveries"], "duplicate inventory count")
        for jid, receipts in repeats.items():
            total += 1
            try:
                prove_pair(sub, jid, receipts, sources)
            except (KeyError, TypeError, ValueError, IndexError):
                rejected["incomplete_or_conflicting_proof"] += 1
            else:
                proven += 1
    return dict(classification="DIAGNOSTIC_ONLY", campaign=lifecycle["campaign"], head=lifecycle["head"],
                repeatedJournalIDs=total, independentlyCorrelated=proven, rejected=dict(rejected),
                allPairsCorrelated=total > 0 and proven == total, rawDrivePass=report["pass"],
                recoveryCredit=False, qualificationPass=False)


def main():
    try:
        require(len(sys.argv) == 4, "usage")
        result = verify(read(pathlib.Path(sys.argv[1]), 65536), pathlib.Path(sys.argv[2]),
                        read(pathlib.Path(sys.argv[3]), MAX_REPORT))
    except (KeyError, TypeError, ValueError, OSError, RecursionError, IndexError):
        print("S2 replay proof rejected", file=sys.stderr)
        return 1
    print(json.dumps(result, sort_keys=True))
    return 0


if __name__ == "__main__":
    sys.exit(main())
