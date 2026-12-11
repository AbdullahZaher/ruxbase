import importlib.util
import pathlib
import unittest

spec = importlib.util.spec_from_file_location(
    "proof", pathlib.Path(__file__).with_name("verify-audit10-s2-replay.py"))
proof = importlib.util.module_from_spec(spec)
spec.loader.exec_module(proof)


def fixture():
    cursor = "122_j.rt.anchor"
    fact = dict(id="rt.row", collectionId="c", recordId="r", op="create", tenant="t", createdMs=123)
    receipts, attempts, sources = [], [], {}
    for i in (1, 2):
        client = f"client-{i}"
        attempt = dict(number=i, clientId=client, connection=i, httpStatus=200,
                       requestedCursor=cursor, priorCursor=cursor,
                       committedCursor=cursor if i == 1 else "123_j.rt.row",
                       bindAcknowledged=i == 2, resync=False, finished=True)
        rec = dict(sseId="123_j.rt.row", recordId="r", action="create", topic="soak_items",
                   attempt=i, connection=i, applied=i == 2,
                   bindAcknowledged=i == 2, boundAtReceipt=False)
        frame = dict(seq=1, sseId=rec["sseId"], name="soak_items", recordId="r",
                     op="create", origin="replay", window="w", journalId="rt.row", collectionId="c")
        rows = [
            ("bind", dict(clientId=client, principalId="p", tenantId="t", bound=True,
                          bindCount=1, truncated=False, subscriptions=["soak_items"])),
            ("replay_start", dict(window="w", cursor=cursor)),
            ("replay_candidate", dict(Window="w", Candidate=dict(journalId="rt.row",
                collectionId="c", recordId="r", op="create"))),
            ("queue_intent", frame),
            ("replay_disposition", dict(Window="w", JournalID="rt.row", Disposition="sent")),
            ("write_intent", 1),
            ("write_result", dict(frame, written=True)),
        ]
        if i == 2:
            rows.append(("replay_finish", "w"))
        sources[client] = {("fl-a", i): [dict(sequence=n, kind=k, data=v)
                           for n, (k, v) in enumerate(rows, 1)]}
        receipts.append(rec)
        attempts.append(attempt)
    sub = dict(tenant="t", principal="p", duplicateJournalFacts={"rt.row": fact}, attempts=attempts)
    return sub, receipts, sources


class ProofTest(unittest.TestCase):
    def test_valid_pair(self):
        sub, receipts, sources = fixture()
        proof.prove_pair(sub, "rt.row", receipts, sources)

    def test_reject_conflicting_or_missing_proof(self):
        for case in ("double_apply", "wrong_tenant", "wrong_cursor", "missing_intent",
                     "missing_candidate", "wrong_origin", "missing_finish", "wrong_process",
                     "unknown_journal", "truncated", "incomplete_attempt"):
            with self.subTest(case=case):
                sub, receipts, sources = fixture()
                rows = sources["client-2"][("fl-a", 2)]
                if case == "double_apply":
                    receipts[0]["applied"] = True
                elif case == "wrong_tenant":
                    sub["duplicateJournalFacts"]["rt.row"]["tenant"] = "other"
                elif case == "wrong_cursor":
                    sub["attempts"][1]["requestedCursor"] = "other"
                elif case == "missing_intent":
                    rows[:] = [x for x in rows if x["kind"] != "write_intent"]
                elif case == "missing_candidate":
                    rows[:] = [x for x in rows if x["kind"] != "replay_candidate"]
                elif case == "wrong_origin":
                    rows[3]["data"]["origin"] = "live"
                elif case == "missing_finish":
                    rows.pop()
                elif case == "wrong_process":
                    sources["client-1"][("fl-a", 3)] = sources["client-1"].pop(("fl-a", 1))
                elif case == "unknown_journal":
                    sub["duplicateJournalFacts"].clear()
                elif case == "truncated":
                    rows.append(dict(kind="truncated", data=None, sequence=99))
                elif case == "incomplete_attempt":
                    sub["attempts"][0]["finished"] = False
                with self.assertRaises((ValueError, KeyError)):
                    proof.prove_pair(sub, "rt.row", receipts, sources)

    def test_intervening_failed_get(self):
        sub, receipts, sources = fixture()
        cursor = sub["attempts"][0]["requestedCursor"]
        sub["attempts"].insert(1, dict(number=2, httpStatus=503, requestedCursor=cursor,
            priorCursor=cursor, committedCursor=cursor, finished=True, bindAcknowledged=False, resync=False))
        sub["attempts"][2]["number"] = receipts[1]["attempt"] = 3
        proof.prove_pair(sub, "rt.row", receipts, sources)
        sub["attempts"][1]["httpStatus"] = 200
        with self.assertRaises(ValueError):
            proof.prove_pair(sub, "rt.row", receipts, sources)


if __name__ == "__main__":
    unittest.main()
