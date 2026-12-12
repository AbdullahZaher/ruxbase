#!/usr/bin/env python3
"""Compare archived server facts to independently captured client receipts.

Diagnostic only: no synthetic close, no reconstruction of missing authorization,
and no change to the signed V2 ledger or its verdict.
"""
import collections
import datetime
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


CRASH_STATEMENT = ("Diagnostic eligibility only: not S7 closure, not merge approval, "
                   "not VPS qualification and not production authorization.")
CURSOR = re.compile(r"[0-9]+_j\.rt\.[a-z0-9]+")


def stamp(value):
    import datetime
    match = re.fullmatch(r"(\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d)(?:\.(\d{1,9}))?Z", value or "")
    require(match is not None, "timestamp")
    base = datetime.datetime.strptime(match.group(1), "%Y-%m-%dT%H:%M:%S").replace(tzinfo=datetime.timezone.utc)
    return base.timestamp() + int((match.group(2) or "0").ljust(9, "0")) / 1e9


def app_frames(bundle):
    return [f for f in bundle.get("Client") or [] if not f.get("Name", "").startswith("PB_")]


def crash_candidate_failure(entry, lifecycle, chains, items, witness_dir):
    """Return None when C1-C9 hold for one signed candidate, else the failed predicate."""
    sub = re.fullmatch(r"subscriber-([0-9]{1,5})", entry.get("subscriberId") or "")
    if entry.get("outcome") != "candidate" or entry.get("historyLinked") is not False or sub is None:
        return "signed_outcome"
    crashed, successor, before = entry.get("crashed"), entry.get("successor"), entry.get("crashedPredecessor")
    pair_name = f"chain-subscriber-{sub.group(1)}-{successor}-crash-successor.json"
    own_name = f"chain-subscriber-{sub.group(1)}-{crashed}.json"
    pair, own = chains.get(pair_name), chains.get(own_name)
    if pair is None or own is None:
        return "missing_chain"
    for data in (pair, own):
        if data.get("principal") != entry.get("principalId") or data.get("tenant") != entry.get("tenantId"):
            return "scope"
    if len(pair["connections"]) != 2 or len(own["connections"]) != 2:
        return "handoff"
    p, s = pair["connections"]
    q, p_own = own["connections"]
    if (p.get("clientConnectionId") != crashed or s.get("clientConnectionId") != successor
            or p_own.get("clientConnectionId") != crashed or q.get("clientConnectionId") != before
            or p_own.get("clientRequestedCursor") != p.get("clientRequestedCursor")
            or p_own.get("clientCommittedCursor") != p.get("clientCommittedCursor")):
        return "handoff"
    committed = p.get("clientCommittedCursor")
    frames = app_frames(p)
    if (not isinstance(committed, str) or not CURSOR.fullmatch(committed) or not frames
            or frames[-1].get("SSEID") != committed or s.get("clientRequestedCursor") != committed
            or hashlib.sha256(committed.encode()).hexdigest() != entry.get("cursorSha256")):
        return "cursor"
    qo = q["Observation"]
    if (not CURSOR.fullmatch(p.get("clientRequestedCursor") or "") or q.get("clientCommittedCursor") != p.get("clientRequestedCursor")
            or qo.get("bound") is not True or qo.get("closed") is not True or qo.get("truncated")):
        return "predecessor_handoff"
    compared = items.get(pair_name, [])
    if len(compared) != 2:
        return "archive"
    a = compared[0]  # comparisons follow the pair order: crashed connection first
    if (a.get("applicationReceipts") != len(frames) or a.get("archiveSources") != 1 or a.get("bindingMatched") is not True or a.get("actualCloseObserved") is not False
            or a.get("matchedWritten") != len(frames) or a.get("journalAuthorizedMatches") != len(frames)
            or any(a.get(k) != 0 for k in ("matchedIntentOnly", "unmatchedOrAmbiguous", "journalUnavailableOrMismatch"))):
        return "archive"
    node, generation = a.get("node"), a.get("generation")
    if not isinstance(node, str) or not re.fullmatch(r"fl-[ab](?:-[0-9]+)?", node) or type(generation) is not int:
        return "witness"
    path = witness_dir / f"archive-{node}-g{generation}-witness.json" if witness_dir is not None else None
    if path is None or not path.is_file() or path.is_symlink():
        return "witness"
    witness = read_object(path, 65536)
    if (witness.get("terminationMode") != "SIGKILL" or witness.get("observedTermination") is not True
            or witness.get("exitCode") != 137 or witness.get("node") != node or witness.get("generation") != generation
            or witness.get("campaign") != lifecycle["campaign"] or witness.get("head") != lifecycle["head"]):
        return "witness"
    at = stamp(entry.get("crashedDisconnectedAtUtc"))
    if not stamp(witness["startedAt"]) <= at <= stamp(witness["finishedAt"]) + 1.0:
        return "witness"
    return None


def matched_state_links(reconciliation, handoffs):
    fields = ("subscriberId", "principalId", "tenantId", "predecessor", "successor", "generation", "cursorSha256")
    links = (reconciliation.get("sseRecoveryEvidence") or {}).get("historyInvalidations") or []
    actual = [tuple(h[k] for k in fields) for h in handoffs]
    return sum(1 for link in links if link.get("recoveryVerified") is True
               and link.get("kind") == "unavailable_observation"
               and actual.count(tuple(link.get(k) for k in fields)) == 1)


def adjudicate_crash_receipts(lifecycle, reconciliation, chains, items, handoffs, witness_dir):
    """DEV-only crash_receipt_reconstruction adjudication. Separate from replay
    credit and state recovery; never changes the strict verdict or any gate."""
    result = dict(classification="DIAGNOSTIC_ONLY", statement=CRASH_STATEMENT, crashReplayReconstructed=0,
                  ambiguousNotReconstructed=0, failures={}, devLabel=None, s7Closed=False,
                  historicalReplayEstablished=False, qualificationPass=False)
    report = reconciliation.get("sseRecoveryEvidence") or {}
    entries = report.get("crashReceiptReconstructions") or []
    if (reconciliation.get("campaignId") != lifecycle["campaign"] or report.get("campaignId") != lifecycle["campaign"]
            or report.get("evidenceValid") is not True or report.get("finalized") is not True
            or report.get("schemaVersion") != 2 or not isinstance(entries, list) or len(entries) > MAX_CHAINS):
        result["failures"] = {"evidence": 1}
        return result
    failures = collections.Counter()
    for entry in entries:
        try:
            reason = crash_candidate_failure(entry, lifecycle, chains, items, witness_dir) if isinstance(entry, dict) else "entry"
        except (ValueError, TypeError, KeyError, AttributeError):
            reason = "malformed"
        if reason is None:
            result["crashReplayReconstructed"] += 1
        else:
            producer = isinstance(entry, dict) and entry.get("outcome") == "unresolved"
            failures["producer:" + str(entry.get("reason")) if producer else reason] += 1
    ambiguous = report.get("unexplainedMissing")
    result["ambiguousNotReconstructed"] = (ambiguous if type(ambiguous) is int else 0) - result["crashReplayReconstructed"]
    result["failures"] = dict(sorted(failures.items()))
    state_links = matched_state_links(reconciliation, handoffs)
    result["stateRecoveryVerifiedLinks"] = state_links
    if (reconciliation.get("mode") == "dev" and reconciliation.get("nonQualifyingDevMode") is True
            and reconciliation.get("candidateFrozen") is True and reconciliation.get("deployedBinaryVerified") is True
            and all(reconciliation.get(k) == 0 for k in ("integrityViolations", "integrityChecksFailed", "crossTenantLeaks",
                                                       "ledgerPersistErrors", "disqualifyingInterruptions"))
            and type(ambiguous) is int and ambiguous > 0
            and ambiguous == result["crashReplayReconstructed"] + state_links
            and not report.get("unresolvedGenerations") and not report.get("interruptedProcesses")
            and report.get("verifiedGenerations") == report.get("generationCount")
            and report.get("connectionCloseGaps", 0) == report.get("connectionCloseGapsResolved", 0)
            and report.get("replayCoverageEstablished") is False):
        result["devLabel"] = "DEV_CRASH_RECONSTRUCTION_ONLY"
    return result


PLANNED_SUFFIX = "-planned-close-resync-successor.json"
ACCEPTANCE_LABEL = "DEV_STATE_RECOVERY_ACCEPTED"
ACCEPTANCE_STATEMENT = ("DEV state-recovery acceptance only: historical replay remains unverified; not strict S7 PASS, "
                        "not merge approval, not VPS qualification and not production authorization.")
COVERED_KINDS = ("unavailable_observation", "planned_close_gap")
# The planned-close interval accounting rests on the server archive, except one
# residual: an authorized row the server never queued is detected only through the
# harness's journal read (FINAL-RECOVERY-CONTRACT-CLOSURE.md). Under the owner's
# instruction to leave an outcome unresolved when the required evidence cannot be
# established, planned-close links stay unresolved until the owner explicitly
# accepts that residual. Only an owner-authorized change may set this to True.
PLANNED_CLOSE_JOURNAL_RESIDUAL_ACCEPTED = False


def archive_admissions(item, attempts, queue_order, writes, failed, journal):
    """Every application frame the server archive shows it queued to this client,
    in queue order, with whether the archive shows it written. Server-retained
    evidence, independent of the harness's journal fetch."""
    if item.get("archiveSources") != 1 or item.get("bindingMatched") is not True:
        return None
    for k, frames in writes.items():
        if any(w.get("origin") in ("live", "replay") for w in frames) and not attempts.get(k):
            return None  # an application write the archive never shows queued
    out = []
    for k, frames in attempts.items():
        if not frames or frames[0].get("origin") not in ("live", "replay"):
            continue
        if len(frames) != 1 or len(writes.get(k, [])) > 1:
            return None
        jid = journal_identity(frames[0])
        if jid is None:
            return None
        fact = journal.get(jid)
        # The queued frame must be the journal row it names, authorized.
        authorized = bool(fact and fact["Authz"].get("Known") is True and fact["Authz"].get("Allowed") is True
                          and (fact["Row"]["CollectionID"], fact["Row"]["RecordID"], fact["Row"]["Op"])
                          == (frames[0].get("collectionId"), frames[0].get("recordId"), frames[0].get("op")))
        out.append(dict(journalId=jid, sseId=frames[0].get("sseId"), order=queue_order[k],
                        written=bool(writes.get(k)) and k not in failed, authorized=authorized))
    out.sort(key=lambda d: d["order"])
    if len({d["journalId"] for d in out}) != len(out):
        return None
    return out


def planned_close_handoff(filename, data, items):
    """Independent evidence of a planned close whose written-but-unconfirmed tail
    was invalidated by a control-only successor. State handoff only."""
    if not filename.endswith(PLANNED_SUFFIX) or len(items) != 2 or len(data.get("connections") or []) != 2:
        return None
    a, b = data["connections"]
    old, new = items
    cursor = a.get("clientCommittedCursor")
    ao = a.get("Observation") or {}
    prior = [f for f in a.get("Client") or [] if not f.get("Name", "").startswith("PB_")]
    if (a.get("PlannedClose") is not True or ao.get("bound") is not True or ao.get("bindCount") != 1
            or ao.get("closed") is not True or ao.get("truncated") or (b.get("Observation") or {}).get("truncated")
            or not isinstance(cursor, str) or not CURSOR.fullmatch(cursor) or not prior or prior[-1].get("SSEID") != cursor
            or b.get("clientRequestedCursor") != cursor or b.get("clientCommittedCursor")
            or type(a.get("Generation")) is not int or type(b.get("Generation")) is not int or b["Generation"] != a["Generation"] + 1
            or not a.get("clientConnectionId") or not b.get("clientConnectionId") or a["clientConnectionId"] == b["clientConnectionId"]
            or not a.get("clientReportedId") or a.get("clientReportedId") == b.get("clientReportedId")
            or [f.get("Name") for f in b.get("Client") or []] != ["PB_CONNECT", "PB_RESYNC_REQUIRED"]):
        return None
    if (old.get("archiveSources") != 1 or old.get("bindingMatched") is not True or old.get("actualCloseObserved") is not True
            or old.get("applicationReceipts") != len(prior) or old.get("matchedWritten") != len(prior)
            or old.get("journalAuthorizedMatches") != len(prior)
            or any(old.get(k) != 0 for k in ("matchedIntentOnly", "unmatchedOrAmbiguous", "journalUnavailableOrMismatch"))
            or new.get("archiveSources") != 1 or new.get("bindingMatched") is not True
            or new.get("applicationReceipts") != 0 or new.get("controlOnlyMatched") is not True):
        return None
    # Gap set from the dumped journal facts (connection bounds). These facts are
    # fetched by the harness from the database and are producer-attested: they
    # are not signed. They are corroborated against the archive below.
    if data.get("journalScope") != "connection_bounds":
        return None
    facts = data.get("journal") or []
    rows = [f.get("Row") or {} for f in facts]
    ids = [r.get("ID") for r in rows]
    order = [journal_position(r) for r in rows]
    if any(o is None for o in order):
        return None
    # The dump must end exactly at the server archive's own close position.
    close = old.get("archiveClosePosition")
    at_close = ao.get("journalAtClose") or {}
    if (not isinstance(close, dict) or close.get("empty") or not rows
            or any(close.get(f) != at_close.get(f) for f in ("id", "created", "xid"))
            or journal_position(dict(Xid=close.get("xid"), Created=close.get("created"), ID=close.get("id"))) != max(order)):
        return None
    cursor_id = cursor.split("_j.", 1)[1]
    bind_id = (ao.get("bindJournal") or {}).get("id")
    # The bind position is the server archive's, not the producer's dump.
    if not bind_id or bind_id != old.get("archiveBindJournal"):
        return None
    if (len(set(ids)) != len(ids) or ids.count(cursor_id) != 1 or ids.count(bind_id) != 1
            or order != sorted(order) or ids.index(bind_id) >= ids.index(cursor_id)):
        return None
    receipt_ids = []
    for f in prior:
        m = re.fullmatch(r"[0-9]+_j\.(rt\.[a-z0-9]+)", f.get("SSEID") or "")
        if not m:
            return None
        receipt_ids.append(m.group(1))
    prefix, derived = [], set()
    for k, fact in enumerate(facts):
        if k <= ids.index(bind_id):
            continue
        if (fact.get("Authz") or {}).get("Known") is not True:
            return None
        if (fact.get("Authz") or {}).get("Allowed") is not True:
            continue
        (prefix.append(ids[k]) if k <= ids.index(cursor_id) else derived.add(ids[k]))
    # Prefix completeness: every authorized row in (bind, cursor] was received
    # exactly once, in order, and nothing else was.
    if receipt_ids != prefix:
        return None
    report_gaps = (data.get("report") or {}).get("ConnectionCloseGaps") or []
    if not derived:
        return None
    claimed = [g.get("JournalID") for g in ((data.get("report") or {}).get("ConnectionCloseGaps") or [])]
    if len(claimed) != len(set(claimed)) or set(claimed) != derived:
        return None
    # Interval accounting from the server archive (independent of the journal
    # fetch): the frames queued to this client up to and including the cursor
    # are exactly the receipts, in order; the frames queued after it are exactly
    # the claimed gaps, each with the archive's own written/unwritten state.
    admissions = old.get("archiveAdmissions")
    if not isinstance(admissions, list):
        return None
    admitted = [d["journalId"] for d in admissions]
    if admitted.count(cursor_id) != 1:
        return None
    cut = admitted.index(cursor_id) + 1
    if admitted[:cut] != receipt_ids or [d["sseId"] for d in admissions[:cut]] != [f.get("SSEID") for f in prior]:
        return None
    tail = admissions[cut:]
    if any(d.get("authorized") is not True for d in tail):
        return None
    # Same journal rows and the same written/unwritten state as the claimed gaps.
    if {d["journalId"]: d["written"] for d in tail} != {g.get("JournalID"): g.get("Written") for g in report_gaps}:
        return None
    digest = close_gap_digest(data.get("report") or {})
    if digest is None:
        return None
    subscriber = data.get("subscriber")
    if type(subscriber) is not int or not 0 <= subscriber < 100000:
        return None
    return dict(subscriberId=f"subscriber-{subscriber}", principalId=data["principal"], tenantId=data["tenant"],
                predecessor=a["clientConnectionId"], successor=b["clientConnectionId"], generation=b["Generation"],
                cursorSha256=hashlib.sha256(cursor.encode()).hexdigest(), closeGaps=len(claimed),
                gapSha256=digest)


def journal_position(row):
    """The canonical journal order of recovery/delivery.go position.after:
    commit fence (xid, empty = 0), then created time, then row id."""
    xid, created, rid = str(row.get("Xid") or ""), row.get("Created"), row.get("ID")
    if (xid and not re.fullmatch(r"[0-9]+", xid)) or not isinstance(created, str) or not isinstance(rid, str):
        return None
    # Go layouts "...Z07" and "...Z07:00": +hh or +hh:mm (colon required), or Z.
    m = re.fullmatch(r"([0-9]{4}-[0-9]{2}-[0-9]{2} [0-9]{2}:[0-9]{2}:[0-9]{2})(?:\.([0-9]{1,9}))?"
                     r"(?:(Z)|([+-])([0-9]{2})(?::([0-9]{2}))?)", created)
    if not m:
        return None
    base = datetime.datetime.strptime(m.group(1), "%Y-%m-%d %H:%M:%S")
    sign = -1 if m.group(4) == "-" else 1
    offset = 0 if m.group(3) else sign * (int(m.group(5)) * 3600 + int(m.group(6) or 0) * 60)
    nanos = int((m.group(2) or "0").ljust(9, "0"))
    epoch = int((base - datetime.datetime(1970, 1, 1)).total_seconds()) - offset
    return (int(xid or 0), epoch * 1_000_000_000 + nanos, rid)


def close_gap_digest(report):
    """Recompute the signed gap digest from the dumped report (same format as the
    producer's closeGapSetDigest), binding the dump to the signed link."""
    inv, rows, gaps = report.get("InventorySHA256"), report.get("MissingRows") or [], report.get("ConnectionCloseGaps") or []
    if not isinstance(inv, str) or not inv or not gaps or len(rows) != len(gaps):
        return None
    by_id = {g.get("JournalID"): g for g in gaps}
    if len(by_id) != len(gaps):
        return None
    parts = []
    for m in rows:
        g = by_id.get(m.get("ID"))
        if g is None or (g.get("CollectionID"), g.get("RecordID"), g.get("Op")) != (m.get("CollectionID"), m.get("RecordID"), m.get("Op")) \
                or type(g.get("Written")) is not bool:
            return None
        parts.append("|".join([m["ID"], m["CollectionID"], m["RecordID"], m["Op"], g.get("SSEID") or "",
                               "true" if g["Written"] else "false"]))
    parts.sort()
    return hashlib.sha256((inv + "\n" + "\n".join(parts)).encode()).hexdigest()


def adjudicate_state_recovery_acceptance(lifecycle, reconciliation, handoffs, unverified_handoffs,
                                         planned_handoffs, unverified_planned):
    """DEV_STATE_RECOVERY_ACCEPTED (A11 design APPROVED_WITH_CONDITIONS). Separate from
    strict S7; never changes a counter, outcome, gate or qualificationPass. Fails closed."""
    report = reconciliation.get("sseRecoveryEvidence") if isinstance(reconciliation, dict) else None
    report = report if isinstance(report, dict) else {}
    result = dict(classification="DIAGNOSTIC_ONLY", statement=ACCEPTANCE_STATEMENT, label=None, failedPredicate=None,
                  coveredLinks={k: 0 for k in COVERED_KINDS}, strictS7="FAIL",
                  unexplainedMissing=report.get("unexplainedMissing"),
                  replayCoverageEstablished=report.get("replayCoverageEstablished"), qualificationPass=False)
    try:
        failed = _acceptance_failure(lifecycle, reconciliation, report, handoffs, unverified_handoffs,
                                     planned_handoffs, unverified_planned, result)
    except (ValueError, TypeError, KeyError, AttributeError):
        failed = "malformed"
    result["failedPredicate"] = failed
    if failed is None:
        result["label"] = ACCEPTANCE_LABEL
    return result


def _acceptance_failure(lifecycle, rec, report, handoffs, unverified_handoffs, planned_handoffs, unverified_planned,
                        result):
    campaign = lifecycle["campaign"]
    # A1 evidence
    if (not re.fullmatch(r"DEV-ONLY-FAULTLAB-s7-soak-evidence-[0-9]+", campaign or "")
            or rec.get("campaignId") != campaign or report.get("campaignId") != campaign
            or report.get("schemaVersion") != 2 or report.get("evidenceValid") is not True or report.get("finalized") is not True
            or rec.get("mode") != "dev" or rec.get("nonQualifyingDevMode") is not True
            or rec.get("candidateFrozen") is not True or rec.get("deployedBinaryVerified") is not True):
        return "A1_evidence"
    # A2 integrity: necessary, never sufficient
    if (any(rec.get(k) != 0 for k in ("integrityViolations", "integrityChecksFailed", "crossTenantLeaks",
                                       "ledgerPersistErrors", "disqualifyingInterruptions"))
            or any(rec.get(k, 0) != 0 for k in ("httpCrossTenantLeaks", "sseCrossTenantLeaks"))):
        return "A2_integrity"
    links = report.get("historyInvalidations") or []
    if not isinstance(links, list) or not links or any(not isinstance(l, dict) for l in links):
        return "A3_accounting"
    if any(l.get("kind") not in COVERED_KINDS for l in links):
        return "A3_accounting"
    unavailable = [l for l in links if l["kind"] == "unavailable_observation"]
    planned = [l for l in links if l["kind"] == "planned_close_gap"]
    gaps = 0
    for l in planned:
        if type(l.get("closeGaps")) is not int or l["closeGaps"] < 1:
            return "A3_accounting"
        gaps += l["closeGaps"]
    resolved = report.get("connectionCloseGapsResolved") or 0
    # A3 exact one-to-one interval accounting
    if (type(report.get("unexplainedMissing")) is not int or report["unexplainedMissing"] != len(unavailable) + gaps
            or (report.get("connectionCloseGaps") or 0) != resolved + (report.get("invalidatedCloseGapsStateVerified") or 0)
            or (report.get("invalidatedCloseGapsStateVerified") or 0) != gaps
            or report.get("unresolvedGenerations") or report.get("interruptedProcesses")
            or report.get("verifiedGenerations") != report.get("generationCount")
            or (report.get("crashReceiptCandidates") or 0) != 0):
        return "A3_accounting"
    # A4 verified state per link
    if any(l.get("recoveryVerified") is not True for l in links):
        return "A4_verified_state"
    # A5 independent handoff per link, one-to-one, field by field
    if unverified_handoffs != 0 or unverified_planned != 0:
        return "A5_handoff"
    fields = ("subscriberId", "principalId", "tenantId", "predecessor", "successor", "generation", "cursorSha256")
    for kind_links, kind_handoffs, extra in ((unavailable, handoffs, ()), (planned, planned_handoffs, ("closeGaps", "gapSha256"))):
        want = sorted(tuple(l.get(k) for k in fields + extra) for l in kind_links)
        have = sorted(tuple(h.get(k) for k in fields + extra) for h in kind_handoffs)
        if want != have or len(set(have)) != len(have):
            return "A5_handoff"
    result["coveredLinks"] = {"unavailable_observation": len(unavailable), "planned_close_gap": len(planned)}
    if planned and not PLANNED_CLOSE_JOURNAL_RESIDUAL_ACCEPTED:
        return "A5_planned_close_unresolved"
    # A6 current state: complete verified baselines and a passing final integrity reconciliation
    if (type(rec.get("integrityChecksPassed")) is not int or rec["integrityChecksPassed"] < 1
            or report.get("formalRecoveryCompleted") is not True
            or (report.get("verificationAttempts") or 0) != (report.get("diagnosticVerifications") or 0)):
        return "A6_current_state"
    # A7 (all other DEV requirements) needs the exported scenario statuses and
    # S7 artifacts; only finalize_acceptance can decide it.
    return "A7_pending_scenario_status"


def parse_scenario_status(text):
    status = {}
    for line in text.splitlines():
        if not line.strip():
            continue
        name, code = line.split("\t")
        require(re.fullmatch(r"[a-z0-9]{1,16}", name) is not None and name not in status, "scenario status")
        status[name] = int(code)
    return status


EXPECTED_SCENARIOS = ("bootstrap", "s1", "s2", "s3", "s4", "s5", "s6", "s8", "s10", "n1", "s7", "s9", "s11", "upgrade")
TOLERATED_S7_REASONS = (
    "shortened/development duration cannot earn formal pilot or W11-05 certification",
    "development-duration campaign status cannot qualify for formal certification",
    "mandatory staging host isolation not satisfied (",
    "SSE replay coverage is not established by independently reconciled evidence",
)
TOLERATED_S7_MISSING = ("exact qualifying workload duration ", "worker-heartbeat.json (", "backups.jsonl (",
                        "fault drill hour24_worker_kill", "fault drill hour72_pg_disconnect",
                        "fault drill hour120_backup_restore")
MAX_LEDGER_BYTES = 64 << 20


def _tolerated(items, allowed):
    """Formal-only items and the single replay-coverage reason. A prefix entry
    ending in '(' or ' ' matches by prefix; every other entry must be exact."""
    return isinstance(items, list) and all(
        isinstance(x, str) and any(x == a or (a[-1] in "( " and x.startswith(a)) for a in allowed) for x in items)


def _ledger_failure(rec, ledger_lines, head):
    """A1 head binding, A6 per-outcome state and ledger/reconciliation agreement,
    from the exported signed ledger (already validated by the verifier)."""
    report = rec["sseRecoveryEvidence"]
    links = report["historyInvalidations"]
    covered = {(l["subscriberId"], l["generation"]) for l in links}
    signed_links = set()
    outcomes = {k: [] for k in covered}
    checks = {k: [] for k in covered}
    for line in ledger_lines:
        if not line.strip():
            continue
        e = json.loads(line)
        ident = e["identity"]
        if (ident.get("campaignId") != rec["campaignId"] or ident.get("appRevision") != head
                or ident.get("toolRevision") != head):
            return "A1_evidence"
        key = (e.get("subscriberId"), e.get("generation"))
        if e["eventType"] == "history_invalidated":
            signed_links.add((e.get("subscriberId"), e.get("historyPredecessor"), e.get("connectionId"),
                              e.get("generation"), e.get("historyCursorSha256")))
        elif e["eventType"] == "recovery_verified" and key in outcomes:
            outcomes[key].append(e.get("outcome"))
        elif e["eventType"] == "verification_result" and key in checks:
            checks[key].append(e.get("outcome"))
    want = {(l["subscriberId"], l["predecessor"], l["successor"], l["generation"], l["cursorSha256"]) for l in links}
    if signed_links != want or len(want) != len(links):
        return "A7_ledger_summary"
    for key in covered:
        if not outcomes[key] or any(o != "verified" for o in outcomes[key]) or any(c != "ok" for c in checks[key]):
            return "A6_current_state"
    return None


def finalize_acceptance(export_dir, verify_checksums=False):
    """A1 head, A2 export files, A6 per outcome and A7, applied after the lab to
    the hosted comparator's A1-A6 result. Fails closed: any missing, partial or
    malformed input yields label null. Never changes a counter, outcome, gate,
    exit code or qualificationPass."""
    root = pathlib.Path(export_dir)
    out = dict(classification="DIAGNOSTIC_ONLY", statement=ACCEPTANCE_STATEMENT, label=None,
               failedPredicate="malformed", strictS7="FAIL", qualificationPass=False)
    try:
        sums = None
        if verify_checksums:
            sums = {}
            for line in (root / "EXPORT-SHA256SUMS.txt").read_text().splitlines():
                digest, name = line.split(None, 1)
                sums[name.lstrip("*").removeprefix("./")] = digest

        def read(rel, limit=MAX_CHAIN_BYTES):
            path = root / rel
            require(path.is_file() and not path.is_symlink() and path.stat().st_size <= limit, f"missing {rel}")
            raw = path.read_bytes()
            require(sums is None or sums.get(rel) == hashlib.sha256(raw).hexdigest(), f"export checksum {rel}")
            return raw
        out["failedPredicate"] = _finalize_failure(read, out)
        if out["failedPredicate"] is None:
            out["label"] = ACCEPTANCE_LABEL
    except (ValueError, TypeError, KeyError, AttributeError, OSError, UnicodeDecodeError, IndexError):
        out["label"], out["failedPredicate"] = None, "malformed"
    return out


def _finalize_failure(read, out):
    status = parse_scenario_status(read("scenario-status.tsv").decode())
    out["scenarioStatus"] = status
    out["strictS7"] = "PASS" if status.get("s7") == 0 else "FAIL"
    prior = json.loads(read("s7-soak-evidence/archive-chain-comparison.json")).get("stateRecoveryAcceptance")
    if not isinstance(prior, dict):
        return "missing_acceptance"
    out.update(coveredLinks=prior.get("coveredLinks"), unexplainedMissing=prior.get("unexplainedMissing"),
               replayCoverageEstablished=prior.get("replayCoverageEstablished"))
    if prior.get("failedPredicate") != "A7_pending_scenario_status":
        return prior.get("failedPredicate") or "missing_acceptance"
    # A7: the exact scenario matrix ran, each once; every scenario but S7 passed.
    if sorted(status) != sorted(EXPECTED_SCENARIOS) or any(c != 0 for n, c in status.items() if n != "s7"):
        return "A7_other_requirements"
    # The label exists only for a strict S7 failure; it never accompanies a PASS.
    if status["s7"] == 0:
        return "strict_s7_passed"
    for name in ("missing-integrity-checks.json", "missing-mutation-evidence.json"):
        if json.loads(read(f"s7-soak-evidence/{name}")) != []:
            return "A2_integrity"
    # Bind the reconciliation and the signed ledger to the campaign manifest the
    # verifier produced (S7 exports no audit.json when its evidence gate fails).
    manifest = {}
    for line in read("s7-soak-evidence/SHA256SUMS.txt").decode().splitlines():
        digest, name = line.split(None, 1)
        manifest[name.lstrip("*").removeprefix("./")] = digest
    rec_raw = read("s7-soak-evidence/final-reconciliation.json")
    ledger_raw = read("s7-soak-evidence/sse-recovery.jsonl", MAX_LEDGER_BYTES)
    if (manifest.get("final-reconciliation.json") != hashlib.sha256(rec_raw).hexdigest()
            or manifest.get("sse-recovery.jsonl") != hashlib.sha256(ledger_raw).hexdigest()):
        return "A1_evidence"
    rec = json.loads(rec_raw)
    # A7: S7 failed only for formal-only reasons and the replay-coverage reason.
    if (not _tolerated(rec.get("failureReasons"), TOLERATED_S7_REASONS)
            or not _tolerated(rec.get("missingEvidence"), TOLERATED_S7_MISSING)
            or rec.get("sseCoverageChecked") is not True or rec.get("sseCoveragePassed") is not True
            or read("s7-soak-evidence/runner.exit").decode().strip() != "0"
            or read("s7-soak-evidence/verification.exit").decode().split() != ["reconcile=1", "audit=1"]):
        return "A7_other_requirements"
    # A1 head binding across identity, archive lifecycle and every signed event.
    identity = dict(line.split("=", 1) for line in read("identity.txt").decode().splitlines()
                    if "=" in line and " " not in line.split("=", 1)[0])
    head = identity.get("head")
    lifecycle = json.loads(read("s7-soak-evidence/archive-lifecycle.json"))
    if not head or not re.fullmatch(r"[0-9a-f]{40}", head) or lifecycle.get("head") != head \
            or lifecycle.get("campaign") != rec.get("campaignId"):
        return "A1_evidence"
    return _ledger_failure(rec, ledger_raw.decode().splitlines(), head)


def compare(lifecycle, archive_dir, chain_dir, reconciliation=None, witness_dir=None):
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
    planned_handoffs = []
    unverified_planned = 0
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
            closes = [x["data"] for x in records if x["kind"] == "closed"]
            item["archiveClosePosition"] = closes[0] if len(closes) == 1 and isinstance(closes[0], dict) else None
            item["archiveBindJournal"] = ((bindings[0].get("bindJournal") or {}).get("id")
                                          if len(bindings) == 1 and isinstance(bindings[0], dict) else None)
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
            item["archiveAdmissions"] = archive_admissions(item, attempts, queue_order, writes, failed, journal)
            output.append(item)
        handoff = state_history_handoff(filename, data, output[start:])
        if handoff is not None:
            handoffs.append(handoff)
        elif filename.endswith("-crash-resync-successor.json"):
            unverified_handoffs += 1
        if filename.endswith(PLANNED_SUFFIX):
            planned = planned_close_handoff(filename, data, output[start:])
            if planned is not None:
                planned_handoffs.append(planned)
            else:
                unverified_planned += 1
    result = dict(classification="DIAGNOSTIC_ONLY", campaign=lifecycle["campaign"],
                  head=lifecycle["head"], chainCount=len(chains), comparisons=output,
                  successorReconciliationEstablished=False, recoveryCredit=False,
                  qualificationPass=False)
    if reconciliation is not None:
        result["stateRecoveryAdjudication"] = adjudicate_state_only(lifecycle, reconciliation, handoffs,
                                                                unverified_handoffs)
        by_chain = collections.defaultdict(list)
        for item in output:
            by_chain[item["chain"]].append(item)
        result["crashReceiptAdjudication"] = adjudicate_crash_receipts(
            lifecycle, reconciliation, dict(chains), by_chain, handoffs, witness_dir)
        result["stateRecoveryAcceptance"] = adjudicate_state_recovery_acceptance(
            lifecycle, reconciliation, handoffs, unverified_handoffs, planned_handoffs, unverified_planned)
    return result


def main():
    try:
        require(len(sys.argv) in (4, 5), "usage")
        reconciliation = read_object(pathlib.Path(sys.argv[4]), MAX_CHAIN_BYTES) if len(sys.argv) == 5 else None
        lifecycle_path = pathlib.Path(sys.argv[1])
        result = compare(read_object(lifecycle_path, 65536),
                         pathlib.Path(sys.argv[2]), pathlib.Path(sys.argv[3]), reconciliation,
                         lifecycle_path.parent)
    except (ValueError, TypeError, KeyError, OSError, RecursionError):
        print("archive chain comparison rejected", file=sys.stderr)
        return 1
    print(json.dumps(result, sort_keys=True))
    return 0


if __name__ == "__main__":
    sys.exit(main())
