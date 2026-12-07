package recovery

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/bench/soak/internal/state"
)

// pendingChain builds a two-connection chain in which connection 0 queued the frame of
// journal row r2 but ended before writing it. Connection 1 replays from r1 (the last row
// connection 0 parsed). mutate adjusts the chain to model a defect.
func pendingChain(t *testing.T, mutate func(*ChainInput, map[string]JournalRow)) ChainInput {
	t.Helper()
	base := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	rows := map[string]JournalRow{}
	for i, id := range []string{"rt.r0", "rt.r1", "rt.r2", "rt.r3"} {
		rows[id] = JournalRow{
			Created: base.Add(time.Duration(i) * time.Second).Format("2006-01-02 15:04:05.000000+00"),
			Xid:     fmt.Sprint(100 + i), ID: id, CollectionID: "col", RecordID: "rec-" + id, Op: "create",
		}
	}
	pos := func(id string) ObsJournalPosition {
		r := rows[id]
		return ObsJournalPosition{Created: r.Created, ID: r.ID, Xid: r.Xid}
	}
	sse := func(id string) string {
		ts, _ := time.Parse("2006-01-02 15:04:05.000000+00", rows[id].Created)
		return fmt.Sprintf("%d_j.%s", ts.UnixMilli(), id)
	}
	frame := func(seq int64, id, origin, window string, written bool) ObsFrame {
		r := rows[id]
		f := ObsFrame{Seq: seq, SSEID: sse(id), Name: "col/*", Origin: origin, Window: window, CollectionID: "col", RecordID: r.RecordID, Op: "create", Enqueued: true, Written: written}
		if written {
			f.WriteSeq = seq
		}
		if origin == originReplay {
			f.JournalID = id
		}
		return f
	}
	control := func(sseid string) ObsFrame {
		return ObsFrame{Seq: 1, SSEID: sseid, Name: "PB_CONNECT", Origin: originControl, Enqueued: true, Written: true, WriteSeq: 1}
	}
	client := func(id string) ClientFrame {
		return ClientFrame{SSEID: sse(id), Name: "col/*", RecordID: rows[id].RecordID, Action: "create"}
	}

	conn0 := ConnectionBundle{Observation: Observation{
		ClientID: "c0", PrincipalID: "user", TenantID: "tenant", Bound: true, BindCount: 1, Closed: true,
		BindJournal: pos("rt.r0"), JournalAtClose: pos("rt.r2"),
		Frames: []ObsFrame{control("cid0"), frame(2, "rt.r1", originLive, "", true), frame(3, "rt.r2", originLive, "", false)},
	}, Client: []ClientFrame{{SSEID: "cid0", Name: "PB_CONNECT"}, client("rt.r1")}, Generation: 1, PlannedClose: true}
	conn1 := ConnectionBundle{Observation: Observation{
		ClientID: "c1", PrincipalID: "user", TenantID: "tenant", Bound: true, BindCount: 1, Closed: true,
		BindJournal: pos("rt.r2"), JournalAtClose: pos("rt.r3"),
		Replay: []ObsReplayWindow{{Window: "w1", Cursor: sse("rt.r1"), Decision: "complete",
			Candidates: []ObsReplayCandidate{{JournalID: "rt.r2", CollectionID: "col", RecordID: rows["rt.r2"].RecordID, Op: "create", Disposition: "sent"}}}},
		Frames: []ObsFrame{control("cid1"), frame(2, "rt.r2", originReplay, "w1", true), frame(3, "rt.r3", originLive, "", true)},
	}, Client: []ClientFrame{{SSEID: "cid1", Name: "PB_CONNECT"}, client("rt.r2"), client("rt.r3")}, Generation: 1}

	in := ChainInput{
		Principal: "user", Tenant: "tenant", Connections: []ConnectionBundle{conn0, conn1},
		Journal:   []JournalRow{rows["rt.r0"], rows["rt.r1"], rows["rt.r2"], rows["rt.r3"]},
		Authorize: func(JournalRow) Authz { return Authz{Known: true, Allowed: true} },
	}
	if mutate != nil {
		mutate(&in, rows)
	}
	return in
}

func hasReason(r ChainReport, sub string) bool {
	for _, reason := range r.Reasons {
		if strings.Contains(reason, sub) {
			return true
		}
	}
	return false
}

func TestConnectionCloseGapResolvedByNextConnectionReplayIsPreservedAndCredited(t *testing.T) {
	r := ReconcileChain(pendingChain(t, nil))
	if r.Verdict != VerdictComplete || !r.ReplayCredit {
		t.Fatalf("a queued-but-unwritten frame resolved by the next replay must complete: %+v", r)
	}
	if len(r.ConnectionCloseGaps) != 1 {
		t.Fatalf("the original connection-level gap must be preserved: %+v", r.ConnectionCloseGaps)
	}
	g := r.ConnectionCloseGaps[0]
	if g.Connection != 0 || g.JournalID != "rt.r2" || g.Disposition != DispositionResolvedByReplay || g.ResolvedBy != 1 {
		t.Fatalf("unexpected disposition: %+v", g)
	}
	if len(r.Notes) != 1 || !strings.Contains(r.Notes[0], "resolved by connection 1") {
		t.Fatalf("the disposition must be recorded: %v", r.Notes)
	}
	// The disposition is bound into the evidence inventory digest.
	other := ReconcileChain(pendingChain(t, func(in *ChainInput, _ map[string]JournalRow) {
		in.Connections[0].Observation.Frames[2].Written = true
		in.Connections[0].Observation.Frames[2].WriteSeq = 3
	}))
	if other.InventorySHA256 == r.InventorySHA256 {
		t.Fatal("the inventory digest must change with the preserved gap")
	}
	ev := r.ReplayEvent(baseEvent())
	if ev.Outcome != "complete" || ev.ConnectionCloseGaps != 1 || ev.ConnectionCloseGapsResolved != 1 {
		t.Fatalf("the signed event must carry the gap counters: %+v", ev)
	}
}

func TestConnectionCloseGapForWrittenUnconfirmedTailRequiresReplayReceipt(t *testing.T) {
	in := pendingChain(t, func(in *ChainInput, _ map[string]JournalRow) {
		f := &in.Connections[0].Observation.Frames[2]
		f.Written, f.WriteSeq = true, 3
	})
	r := ReconcileChain(in)
	if !r.ReplayCredit || len(r.ConnectionCloseGaps) != 1 || !r.ConnectionCloseGaps[0].Written ||
		r.ConnectionCloseGaps[0].Disposition != DispositionResolvedByReplay {
		t.Fatalf("the immediate successor did not reconcile the written but unconfirmed frame: %+v", r)
	}
	in.Connections[1].Client = in.Connections[1].Client[:1]
	r = ReconcileChain(in)
	if r.ReplayCredit || r.ReplayFrames != 0 || r.ConnectionCloseGaps[0].Disposition != DispositionUnresolved {
		t.Fatalf("a server write without client receipt must not settle or count as replay: %+v", r)
	}
}

func TestConnectionCloseGapCannotPassWhenUnresolvedMissingAmbiguousOrUnauthorized(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*ChainInput, map[string]JournalRow)
		want   string
		verdic string
	}{
		{"the last connection has no successor", func(in *ChainInput, _ map[string]JournalRow) {
			in.Connections = in.Connections[:1]
		}, "there is no successor", VerdictGap},
		{"the next connection never delivers the event", func(in *ChainInput, _ map[string]JournalRow) {
			c := &in.Connections[1]
			c.Observation.Frames = []ObsFrame{c.Observation.Frames[0], c.Observation.Frames[2]}
			c.Observation.Frames[1].WriteSeq = 2
			c.Observation.Replay[0].Candidates[0].Disposition = "skipped_no_record"
			c.Client = []ClientFrame{c.Client[0], c.Client[2]}
		}, "the successor did not confirm replay", VerdictGap},
		{"the next connection did not confirm receipt", func(in *ChainInput, _ map[string]JournalRow) {
			in.Connections[1].Client = in.Connections[1].Client[:1] // the server wrote it, the client never parsed it
		}, "the successor did not confirm replay", VerdictGap},
		{"the record is not authorized for the subscriber", func(in *ChainInput, _ map[string]JournalRow) {
			in.Authorize = func(r JournalRow) Authz { return Authz{Known: true, Allowed: r.ID != "rt.r2"} }
		}, "", VerdictViolation},
		{"authorization of the row is unknown", func(in *ChainInput, _ map[string]JournalRow) {
			in.Authorize = func(r JournalRow) Authz { return Authz{Known: r.ID != "rt.r2", Allowed: true} }
		}, "", VerdictAmbiguous},
		{"the queued frame names a different record than the journal row", func(in *ChainInput, _ map[string]JournalRow) {
			in.Connections[0].Observation.Frames[2].RecordID = "someone-else"
		}, "does not match", VerdictAmbiguous},
		{"the successor uses a newer generation", func(in *ChainInput, _ map[string]JournalRow) {
			in.Connections[1].Generation++
		}, "different recovery generation", VerdictGap},
		{"the successor uses an older generation", func(in *ChainInput, _ map[string]JournalRow) {
			in.Connections[0].Generation++
		}, "different recovery generation", VerdictGap},
		{"the successor replays on a different topic", func(in *ChainInput, _ map[string]JournalRow) {
			in.Connections[1].Observation.Frames[1].Name = "col"
			in.Connections[1].Client[1].Name = "col"
		}, "the successor did not confirm replay", VerdictGap},
		{"the successor only delivers live", func(in *ChainInput, _ map[string]JournalRow) {
			c := &in.Connections[1]
			c.Observation.Frames[1].Origin = originLive
			c.Observation.Frames[1].Window, c.Observation.Frames[1].JournalID = "", ""
			c.Observation.Replay = nil
		}, "the successor did not confirm replay", VerdictGap},
		{"a later connection replays but the immediate successor does not", func(in *ChainInput, _ map[string]JournalRow) {
			next := in.Connections[1]
			next.Observation.ClientID = "intermediate"
			next.Observation.Frames = next.Observation.Frames[:1]
			next.Observation.Replay = nil
			next.Client = next.Client[:1]
			in.Connections = []ConnectionBundle{in.Connections[0], next, in.Connections[1]}
		}, "the successor did not confirm replay", VerdictGap},
		{"unplanned close", func(in *ChainInput, _ map[string]JournalRow) {
			in.Connections[0].PlannedClose = false
		}, "did not close for a planned reconnect", VerdictGap},
		{"the queued frame has no exact journal identity", func(in *ChainInput, _ map[string]JournalRow) {
			in.Connections[0].Observation.Frames[2].SSEID = "1796500000000_j.missing.abc"
		}, "no exact journal identity", VerdictGap},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := ReconcileChain(pendingChain(t, c.mutate))
			if r.Verdict != c.verdic || r.ReplayCredit {
				t.Fatalf("expected %s without credit, got %s: %+v", c.verdic, r.Verdict, r.Reasons)
			}
			if c.want != "" && !hasReason(r, c.want) {
				t.Fatalf("expected a reason containing %q: %v", c.want, r.Reasons)
			}
			if len(r.ConnectionCloseGaps) == 0 || (c.verdic == VerdictGap && r.ConnectionCloseGaps[0].Disposition != DispositionUnresolved) {
				t.Fatalf("the original gap must stay recorded as unresolved: %+v", r.ConnectionCloseGaps)
			}
			if ev := r.ReplayEvent(baseEvent()); ev.Outcome == "complete" {
				t.Fatalf("the event must not claim completion: %+v", ev)
			}
		})
	}
}

func baseEvent() state.SSERecoveryEvidenceEvent { return state.SSERecoveryEvidenceEvent{} }

func TestTrailingConnectionCloseGapCanBeDeferredToTheNextChainButNeverCredited(t *testing.T) {
	in := pendingChain(t, func(in *ChainInput, _ map[string]JournalRow) { in.Connections = in.Connections[:1] })
	in.DeferTrailingGaps = true
	r := ReconcileChain(in)
	if r.Verdict != VerdictComplete || len(r.ConnectionCloseGaps) != 1 || r.ConnectionCloseGaps[0].Disposition != DispositionPendingSuccessor {
		t.Fatalf("a deferred trailing gap is recorded, not resolved: %+v %v", r.ConnectionCloseGaps, r.Reasons)
	}
	if ev := r.ReplayEvent(baseEvent()); ev.ConnectionCloseGaps != 0 || ev.ConnectionCloseGapsResolved != 0 {
		t.Fatalf("a deferred gap must not be counted by this chain's event: %+v", ev)
	}
	// Without a deferral (the subscriber is ending) the same gap fails the chain.
	in.DeferTrailingGaps = false
	if r := ReconcileChain(in); r.Verdict != VerdictGap {
		t.Fatalf("an undeferred trailing gap must fail: %+v", r)
	}
}

func TestReplayEvidenceRejectsAmbiguousWindowAndCandidateIdentity(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*ChainInput)
	}{
		{"duplicate window", func(in *ChainInput) {
			o := &in.Connections[1].Observation
			o.Replay = append(o.Replay, o.Replay[0])
		}},
		{"duplicate candidate", func(in *ChainInput) {
			w := &in.Connections[1].Observation.Replay[0]
			w.Candidates = append(w.Candidates, w.Candidates[0])
		}},
		{"mismatched candidate", func(in *ChainInput) {
			in.Connections[1].Observation.Replay[0].Candidates[0].RecordID = "different-record"
		}},
		{"receipt outside window", func(in *ChainInput) {
			in.Connections[1].Observation.Replay[0].Cursor = in.Connections[1].Client[1].SSEID
		}},
		{"unknown authorization before first bind", func(in *ChainInput) {
			in.Connections[0].Observation.BindJournal = in.Connections[1].Observation.BindJournal
			in.Authorize = func(r JournalRow) Authz {
				return Authz{Known: r.ID != "rt.r2", Allowed: true}
			}
		}},
		{"crash with no closed observation", func(in *ChainInput) {
			in.Connections[0].Observation.Closed = false
			in.Connections[0].PlannedClose = false
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := pendingChain(t, nil)
			tc.mutate(&in)
			r := ReconcileChain(in)
			if r.Verdict == VerdictComplete || r.ReplayCredit || r.ReplayEvent(baseEvent()).Outcome == "complete" {
				t.Fatalf("ambiguous evidence received credit: %+v", r)
			}
		})
	}
}

func TestReplayEvidenceCountsOnlyConfirmedAuthorizedCompleteWindowReceipts(t *testing.T) {
	in := pendingChain(t, nil)
	if r := ReconcileChain(in); !r.ReplayCredit || r.ReplayFrames != 1 {
		t.Fatalf("valid replay rejected: %+v", r)
	}
	in.Connections[1].Observation.Replay[0].Decision = "pending"
	if r := ReconcileChain(in); r.ReplayCredit || r.ReplayFrames != 0 {
		t.Fatalf("incomplete window received frame credit: %+v", r)
	}
}

func TestReplayEvidenceInWindowCandidateContradictionIsGap(t *testing.T) {
	for _, remove := range []bool{false, true} {
		in := pendingChain(t, nil)
		w := &in.Connections[1].Observation.Replay[0]
		if remove {
			w.Candidates = nil
		} else {
			w.Candidates[0].Disposition = "skipped_unauthorized"
		}
		r := ReconcileChain(in)
		if r.Verdict != VerdictGap || r.ReplayCredit || r.ReplayFrames != 0 {
			t.Fatalf("candidate contradiction must remain a gap without replay credit: %+v", r)
		}
	}
}

func TestReplayRejectsConflictingClientHandoff(t *testing.T) {
	for _, name := range []string{"server identity", "repeated identity", "requested cursor", "predecessor cursor"} {
		t.Run(name, func(t *testing.T) {
			in := pendingChain(t, nil)
			first, next := &in.Connections[0], &in.Connections[1]
			first.ClientConnectionID, next.ClientConnectionID = "attempt-a", "attempt-b"
			first.ClientReportedID, next.ClientReportedID = first.Observation.ClientID, next.Observation.ClientID
			next.ClientRequestedCursor = next.Observation.Replay[0].Cursor
			first.ClientCommittedCursor = next.ClientRequestedCursor
			if r := ReconcileChain(in); r.Verdict != VerdictComplete || !r.ReplayCredit {
				t.Fatalf("valid handoff rejected: %+v", r)
			}
			switch name {
			case "server identity":
				next.ClientReportedID = "wrong"
			case "repeated identity":
				next.Observation.ClientID, next.ClientReportedID = first.Observation.ClientID, first.Observation.ClientID
			case "requested cursor":
				next.ClientRequestedCursor = "123_j.rt.other"
				first.ClientCommittedCursor = next.ClientRequestedCursor
			case "predecessor cursor":
				first.ClientCommittedCursor = "123_j.rt.other"
			}
			if r := ReconcileChain(in); r.Verdict == VerdictComplete || r.ReplayCredit {
				t.Fatalf("conflicting handoff credited: %+v", r)
			}
		})
	}
}
