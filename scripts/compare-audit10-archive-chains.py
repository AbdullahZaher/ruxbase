#!/usr/bin/env python3
"""Compare archived server facts to independently captured client receipts.

Diagnostic only: no synthetic close, no reconstruction of missing authorization,
and no change to the signed V2 ledger or its verdict.
"""
import collections
import importlib.util
import hashlib
import json
import pathlib
import re
import sys

spec = importlib.util.spec_from_file_location(
    "prefix", pathlib.Path(__file__).with_name("verify-audit10-observer-archive.py"))
prefix = importlib.util.module_from_spec(spec)
spec.loader.exec_module(prefix)
require = prefix.require
MAX_CHAINS = 128
MAX_CHAIN_BYTES = 8 << 20
MAX_TARGET_RECORDS = 100000
MAX_TOTAL_CHAIN_BYTES = 32 << 20
MAX_TARGET_BYTES = 32 << 20


def read_object(path, limit):
    with path.open("rb") as stream:
        raw = stream.read(limit + 1)
    require(0 < len(raw) <= limit, "input size")
    data = json.loads(raw, object_pairs_hook=prefix.unique)
    require(isinstance(data, dict), "input object")
    return data


def key(frame):
    return (frame.get("sseId"), frame.get("name"), frame.get("recordId"), frame.get("op"))


def receipt(frame):
    return (frame.get("SSEID"), frame.get("Name"), frame.get("RecordID"), frame.get("Action"))


def journal_identity(frame):
    # Live frames carry their journal identity in the SSE cursor, while
    # replay frames additionally carry an explicit journalId. Never accept
    # an explicit identity that contradicts the cursor.
    cursor = frame.get("sseId")
    if not isinstance(cursor, str):
        return None
    match = re.fullmatch(r"[0-9]+_j\.(rt\.[a-z0-9]+)", cursor)
    if not match:
        return None
    jid = match.group(1)
    explicit = frame.get("journalId")
    if explicit is not None and explicit != "" and explicit != jid:
        return None
    if frame.get("origin") == "replay" and explicit != jid:
        return None
    if frame.get("origin") not in ("live", "replay"):
        return None
    return jid


def state_history_handoff(filename, data, items):
    """Independent evidence of a crash/control handoff, not of historical delivery."""
    if not filename.endswith("-crash-resync-successor.json") or len(items) != 2:
        return None
    a, b = data["connections"]
    old, new = items
    cursor = a.get("clientCommittedCursor")
    frames = b.get("Client") or []
    if (not isinstance(cursor, str) or not re.fullmatch(r"[0-9]+_j\.rt\.[a-z0-9]+", cursor)
            or cursor != b.get("clientRequestedCursor") or b.get("clientCommittedCursor")
            or a.get("PlannedClose") is not False
            or a["Observation"].get("truncated") or b["Observation"].get("truncated")
            or type(a.get("Generation")) is not int or type(b.get("Generation")) is not int
            or b["Generation"] != a["Generation"] + 1
            or not a.get("clientConnectionId") or not b.get("clientConnectionId")
            or a["clientConnectionId"] == b["clientConnectionId"]
            or a.get("clientReportedId") == b.get("clientReportedId")
            or [f.get("Name") for f in frames] != ["PB_CONNECT", "PB_RESYNC_REQUIRED"]
            or data.get("journalScope") != "independent_retained_prefix_not_connection_close"):
        return None
    prior = [f for f in a.get("Client") or [] if not f.get("Name", "").startswith("PB_")]
    if (not prior or prior[-1].get("SSEID") != cursor
            or old.get("archiveSources") != 1 or old.get("generation") != 1
            or old.get("actualCloseObserved") is not False or old.get("bindingMatched") is not True
            or old.get("applicationReceipts") != len(prior)
            or old.get("matchedWritten") != len(prior) or old.get("journalAuthorizedMatches") != len(prior)
            or any(old.get(k) != 0 for k in ("matchedIntentOnly", "unmatchedOrAmbiguous", "journalUnavailableOrMismatch"))
            or new.get("archiveSources") != 1 or new.get("applicationReceipts") != 0
            or new.get("controlOnlyMatched") is not True):
        return None
    subscriber = data.get("subscriber")
    if type(subscriber) is not int or not 0 <= subscriber < 100000:
        return None
    return dict(subscriberId=f"subscriber-{subscriber}", principalId=data["principal"],
                tenantId=data["tenant"], predecessor=a["clientConnectionId"],
                successor=b["clientConnectionId"], generation=b["Generation"],
                cursorSha256=hashlib.sha256(cursor.encode()).hexdigest())


def adjudicate_state_only(lifecycle, reconciliation, handoffs, unverified_handoffs=0):
    # Only consume the exact hosted DEV reconciliation after its independent
    # signature validation. The existing strict verdict and replay counters stay unchanged.
    result = dict(classification="DIAGNOSTIC_ONLY", stateRecoveryAdjudicated=False,
                  historicalReplayEstablished=False, qualificationPass=False,
                  matchedInvalidations=0)
    report = reconciliation.get("sseRecoveryEvidence") or {}
    links = report.get("historyInvalidations") or []
    if (not re.fullmatch(r"DEV-ONLY-FAULTLAB-s7-soak-evidence-[0-9]+", lifecycle["campaign"])
            or reconciliation.get("campaignId") != lifecycle["campaign"]
            or report.get("campaignId") != lifecycle["campaign"]
            or reconciliation.get("mode") != "dev" or reconciliation.get("nonQualifyingDevMode") is not True
            or reconciliation.get("candidateFrozen") is not True or reconciliation.get("deployedBinaryVerified") is not True
            or any(reconciliation.get(k) != 0 for k in ("integrityViolations", "integrityChecksFailed",
                                                       "crossTenantLeaks", "ledgerPersistErrors", "disqualifyingInterruptions"))
            or report.get("evidenceValid") is not True or report.get("finalized") is not True
            or report.get("schemaVersion") != 2 or report.get("stateRecoveryCandidate") is not True
            or report.get("formalRecoveryCompleted") is not True or report.get("replayCoverageEstablished") is not False
            or not links or len(links) > MAX_CHAINS
            or report.get("unexplainedMissing") != len(links)
            or report.get("unresolvedGenerations") or report.get("interruptedProcesses")
            or report.get("verifiedGenerations") != report.get("generationCount")
            or not report.get("replayWindows", 0) or not report.get("replayFrames", 0)):
        return result
    fields = ("subscriberId", "principalId", "tenantId", "predecessor", "successor", "generation", "cursorSha256")
    expected = [tuple(link[k] for k in fields) for link in links if link.get("recoveryVerified") is True]
    if len(expected) != len(links) or len(set(expected)) != len(expected):
        return result
    # Every signed invalidation needs exactly one independent handoff, and every
    # independent handoff needs exactly one signed invalidation. A crash/resync
    # chain whose handoff failed verification is never silently dropped.
    if (type(unverified_handoffs) is not int or unverified_handoffs != 0
            or not isinstance(handoffs, list)
            or any(not isinstance(h, dict) or any(k not in h for k in fields) for h in handoffs)):
        return result
    actual = [tuple(handoff[k] for k in fields) for handoff in handoffs]
    matches = sum(actual.count(key) == 1 for key in expected)
    result["matchedInvalidations"] = matches
    result["stateRecoveryAdjudicated"] = (
        matches == len(expected) and len(actual) == len(expected)
        and len(set(actual)) == len(actual) and set(actual) == set(expected))
    return result


def compare(lifecycle, archive_dir, chain_dir, reconciliation=None):
    require(lifecycle.get("processInventoryVerified") is True and
            lifecycle.get("recoveryCredit") is False and
            lifecycle.get("qualificationPass") is False, "unverified inventory")
    processes = lifecycle["processes"]
    require(len(processes) == 4, "process count")
    paths = sorted(chain_dir.glob("chain-*.json"))
    require(len(paths) <= MAX_CHAINS, "chain count")
    targets = set()
    chains = []
    chain_bytes = 0
    for path in paths:
        chain_bytes += path.stat().st_size
        require(chain_bytes <= MAX_TOTAL_CHAIN_BYTES, "aggregate chain size")
        data = read_object(path, MAX_CHAIN_BYTES)
        bundles = data["connections"]
        require(isinstance(bundles, list) and 0 < len(bundles) <= 2, "connection count")
        for bundle in bundles:
            observed_id = bundle["Observation"].get("clientId")
            hint = bundle.get("clientReportedId")
            require(not observed_id or not hint or observed_id == hint,
                    "conflicting client identities")
            target = hint or observed_id
            require(isinstance(target, str) and re.fullmatch(r"[A-Za-z0-9_-]{1,128}", target),
                    "missing or malformed client lookup identity")
            targets.add(target)
        chains.append((path.name, data))

    # Retain only records for client IDs named by the independent captures.
    # Each stopped file is validated again against its host-recorded digest.
    by_client = collections.defaultdict(dict)
    kept = 0
    kept_bytes = 0
    seen = set()
    for proc in processes:
        node, generation = proc["node"], proc["generation"]
        require(re.fullmatch(r"fl-[ab](?:-[0-9]+)?", node) and
                type(generation) is int and generation in (1, 2) and
                (node, generation) not in seen, "process identity")
        seen.add((node, generation))
        path = archive_dir / f"{node}-g{generation}.jsonl"
        require(path.is_file() and not path.is_symlink(), "missing archive")
        with path.open("rb") as stream:
            summary = prefix.inspect(stream)
            require(summary["sha256"] == proc["sha256"] and
                    summary["bytes"] == proc["bytes"] and
                    summary["records"] == proc["records"], "archive changed")
            stream.seek(0)
            digest = hashlib.sha256()
            scanned = 0
            while line := stream.readline(prefix.MAX_RECORD + 1):
                scanned += len(line)
                require(len(line) <= prefix.MAX_RECORD and scanned <= prefix.MAX_BYTES, "archive reread bound")
                digest.update(line)
                row = json.loads(line)["record"]
                client = row.get("clientId")
                if client not in targets:
                    continue
                kept += 1
                kept_bytes += len(line)
                require(kept <= MAX_TARGET_RECORDS and kept_bytes <= MAX_TARGET_BYTES, "target record cap")
                records = by_client[client].setdefault((node, generation), [])
                records.append(row)
            require(digest.hexdigest() == summary["sha256"], "archive changed during reread")

    output = []
    handoffs = []
    unverified_handoffs = 0
    for filename, data in chains:
        start = len(output)
        journal = {}
        for fact in data.get("journal") or []:
            row = fact["Row"]
            require(row["ID"] not in journal, "duplicate independent journal row")
            journal[row["ID"]] = fact
        for bundle in data["connections"]:
            client = bundle.get("clientReportedId") or bundle["Observation"].get("clientId")
            sources = by_client.get(client, {})
            item = dict(chain=filename, archiveSources=len(sources),
                        journalScope=data.get("journalScope", "unspecified"),
                        applicationReceipts=0, matchedWritten=0, matchedIntentOnly=0,
                        unmatchedOrAmbiguous=0, journalAuthorizedMatches=0,
                        journalUnavailableOrMismatch=0, bindingMatched=False,
                        journalMismatchKinds={},
                        actualCloseObserved=False, recoveryCredit=False)
            receipts = [x for x in bundle.get("Client") or []
                        if not x.get("Name", "").startswith("PB_")]
            item["applicationReceipts"] = len(receipts)
            if len(sources) != 1:
                item["unmatchedOrAmbiguous"] = len(receipts)
                output.append(item)
                continue
            (node, generation), records = next(iter(sources.items()))
            item.update(node=node, generation=generation)
            bindings = [x["data"] for x in records if x["kind"] == "bind"]
            item["bindingMatched"] = len(bindings) == 1 and all(
                b.get("clientId") == client and type(b.get("bindCount")) is int and b["bindCount"] == 1 and b.get("principalId") == data["principal"]
                and b.get("tenantId") == data["tenant"] and b.get("bound") is True
                and b.get("truncated") is False for b in bindings)
            item["actualCloseObserved"] = any(x["kind"] == "closed" for x in records)
            incomplete = any(x["kind"] in ("evict", "truncated") for x in records) or bundle["Observation"].get("truncated")
            if incomplete:
                item["bindingMatched"] = False
            # Match both actual controls on the successor, not just a client label.
            control_writes = [row["data"] for row in records if row["kind"] == "write_result"]
            parsed = bundle.get("Client") or []
            item["controlOnlyMatched"] = bool(not incomplete and len(parsed) == len(control_writes) == 2
                and [fr.get("Name") for fr in parsed] == ["PB_CONNECT", "PB_RESYNC_REQUIRED"]
                and all(w.get("origin") == "control" and w.get("written") is True and not w.get("writeError")
                        and w.get("name") == c.get("Name") and w.get("sseId") == c.get("SSEID")
                        for w, c in zip(control_writes, parsed)))
            attempts = collections.defaultdict(list)
            writes = collections.defaultdict(list)
            failed = set()
            intents = collections.defaultdict(list)
            queue_order = {}
            write_order = {}
            for row in records:
                if row["kind"] == "queue_intent":
                    frame = row["data"]
                    attempts[key(frame)].append(frame)
                    queue_order[key(frame)] = row["sequence"]
                elif row["kind"] == "write_intent":
                    seq = row["data"]
                    require(type(seq) is int and seq > 0, "invalid write intent sequence")
                    intents[seq].append(row["sequence"])
                elif row["kind"] == "write_result":
                    frame = row["data"]
                    if frame.get("written") is True and not frame.get("writeError"):
                        writes[key(frame)].append(frame)
                        write_order[key(frame)] = row["sequence"]
                    else:
                        failed.add(key(frame))
            frequencies = collections.Counter(receipt(x) for x in receipts)
            for frame in receipts:
                k = receipt(frame)
                candidates = writes[k]
                queued = attempts[k]
                if (not item["bindingMatched"] or frequencies[k] != 1 or k in failed or
                        len(candidates) > 1 or len(queued) > 1 or
                        not all(isinstance(v, str) and v for v in k)):
                    item["unmatchedOrAmbiguous"] += 1
                    continue
                if len(candidates) == 1 and len(queued) == 1 and \
                        all(candidates[0].get(field) == queued[0].get(field)
                            for field in ("seq", "origin", "window", "journalId", "collectionId")):
                    seq = candidates[0].get("seq")
                    if (type(seq) is not int or seq <= 0 or len(intents[seq]) != 1 or
                            not queue_order[k] < intents[seq][0] < write_order[k]):
                        item["unmatchedOrAmbiguous"] += 1
                        continue
                    item["matchedWritten"] += 1
                    observed = candidates[0]
                elif not candidates and len(queued) == 1:
                    item["matchedIntentOnly"] += 1
                    observed = queued[0]
                else:
                    item["unmatchedOrAmbiguous"] += 1
                    continue
                jid = journal_identity(observed)
                fact = journal.get(jid)
                if jid is None:
                    reason = "invalid_or_conflicting_cursor"
                elif fact is None:
                    reason = "journal_row_missing"
                elif fact["Authz"].get("Known") is not True or fact["Authz"].get("Allowed") is not True:
                    reason = "authorization_unknown_or_denied"
                elif (fact["Row"]["CollectionID"], fact["Row"]["RecordID"], fact["Row"]["Op"]) != (
                        observed.get("collectionId"), observed.get("recordId"), observed.get("op")):
                    reason = "journal_identity_mismatch"
                else:
                    reason = ""
                if reason:
                    item["journalUnavailableOrMismatch"] += 1
                    kinds = item["journalMismatchKinds"]
                    kinds[reason] = kinds.get(reason, 0) + 1
                else:
                    item["journalAuthorizedMatches"] += 1
            output.append(item)
        handoff = state_history_handoff(filename, data, output[start:])
        if handoff is not None:
            handoffs.append(handoff)
        elif filename.endswith("-crash-resync-successor.json"):
            unverified_handoffs += 1
    result = dict(classification="DIAGNOSTIC_ONLY", campaign=lifecycle["campaign"],
                  head=lifecycle["head"], chainCount=len(chains), comparisons=output,
                  successorReconciliationEstablished=False, recoveryCredit=False,
                  qualificationPass=False)
    if reconciliation is not None:
        result["stateRecoveryAdjudication"] = adjudicate_state_only(lifecycle, reconciliation, handoffs,
                                                                unverified_handoffs)
    return result


def main():
    try:
        require(len(sys.argv) in (4, 5), "usage")
        reconciliation = read_object(pathlib.Path(sys.argv[4]), MAX_CHAIN_BYTES) if len(sys.argv) == 5 else None
        result = compare(read_object(pathlib.Path(sys.argv[1]), 65536),
                         pathlib.Path(sys.argv[2]), pathlib.Path(sys.argv[3]), reconciliation)
    except (ValueError, TypeError, KeyError, OSError, RecursionError):
        print("archive chain comparison rejected", file=sys.stderr)
        return 1
    print(json.dumps(result, sort_keys=True))
    return 0


if __name__ == "__main__":
    sys.exit(main())
