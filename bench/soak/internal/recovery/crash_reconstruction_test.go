package recovery

import (
	"fmt"
	"testing"
	"time"
)

// reconstructionInput models the PG17 6db6579b shape on the pendingChain
// fixture: P (crashed, unobserved) parsed r1 after resuming from r0; its
// observed successor S replays r2 from r1 (bind r2) and then receives r3 live.
func reconstructionInput(t *testing.T) CrashReconstructionInput {
	t.Helper()
	in := crashChain(t, true)
	p, s := in.Connections[0], in.Connections[1]
	r0 := in.Journal[0]
	ts, err := time.Parse("2006-01-02 15:04:05.000000+00", r0.Created)
	if err != nil {
		t.Fatal(err)
	}
	p.ClientRequestedCursor = fmt.Sprintf("%d_j.%s", ts.UnixMilli(), r0.ID)
	return CrashReconstructionInput{
		Principal: in.Principal, Tenant: in.Tenant,
		Crashed: p, CrashedReasons: []string{"ambiguous: independent inputs unavailable: observation"},
		Successor: s, SuccessorComplete: true,
		Journal: in.Journal, Authorize: in.Authorize,
	}
}

func TestCrashReconstructionCandidateForCompleteReceiptCoverage(t *testing.T) {
	r := EvaluateCrashReconstruction(reconstructionInput(t))
	if r.Outcome != CrashReconstructionCandidate || r.Reason != "" || r.RequiredRows != 2 ||
		r.CrashedReceipts != 1 || r.SuccessorReceipts != 1 || r.InventorySHA256 == "" || r.CommittedCursorSHA256 == "" {
		t.Fatalf("complete independent receipt coverage must be a candidate: %+v", r)
	}
	again := EvaluateCrashReconstruction(reconstructionInput(t))
	if again.InventorySHA256 != r.InventorySHA256 {
		t.Fatal("inventory digest is not deterministic")
	}
}

// Every mandatory negative control evaluated by the producer resolves to
// unresolved with its own reason. Control numbers follow the contract (§6).
func TestCrashReconstructionNegativeControls(t *testing.T) {
	cases := []struct {
		control string
		reason  string
		mutate  func(*CrashReconstructionInput)
	}{
		{"2 extra ambiguity reason", CrashReasonPredecessorReport, func(in *CrashReconstructionInput) {
			in.CrashedReasons = append(in.CrashedReasons, "gap: something else")
		}},
		{"2 predecessor actually observed", CrashReasonPredecessorReport, func(in *CrashReconstructionInput) {
			in.Crashed.Observation = in.Successor.Observation
		}},
		{"2 planned close", CrashReasonPredecessorReport, func(in *CrashReconstructionInput) { in.Crashed.PlannedClose = true }},
		{"3 successor bound to another tenant", CrashReasonScope, func(in *CrashReconstructionInput) { in.Successor.Observation.TenantID = "other" }},
		{"3 successor bound to another principal", CrashReasonScope, func(in *CrashReconstructionInput) { in.Successor.Observation.PrincipalID = "other" }},
		{"3 generation change", CrashReasonScope, func(in *CrashReconstructionInput) { in.Successor.Generation++ }},
		{"3 repeated attempt identity", CrashReasonScope, func(in *CrashReconstructionInput) {
			in.Successor.ClientConnectionID = in.Crashed.ClientConnectionID
		}},
		{"5 inherited cursor without receipt", CrashReasonCursor, func(in *CrashReconstructionInput) {
			in.Crashed.Client = in.Crashed.Client[:1]
			in.Crashed.ClientCommittedCursor = in.Crashed.ClientRequestedCursor
			in.Successor.ClientRequestedCursor = in.Crashed.ClientRequestedCursor
		}},
		{"6 committed cursor is not the last receipt", CrashReasonCursor, func(in *CrashReconstructionInput) {
			// S consistently resumes from the earlier cursor, so only the
			// last-receipt predicate can reject it.
			in.Crashed.ClientCommittedCursor = in.Crashed.ClientRequestedCursor
			in.Successor.ClientRequestedCursor = in.Crashed.ClientRequestedCursor
			in.Successor.Observation.Replay[0].Cursor = in.Crashed.ClientRequestedCursor
		}},
		{"6 committed cursor not in the journal", CrashReasonCursor, func(in *CrashReconstructionInput) {
			in.Crashed.Client[1].SSEID = "1796883270838_j.rt.unknown"
			in.Crashed.ClientCommittedCursor = in.Crashed.Client[1].SSEID
			in.Successor.ClientRequestedCursor = in.Crashed.ClientCommittedCursor
		}},
		{"4 missing lower bound", CrashReasonCursor, func(in *CrashReconstructionInput) { in.Crashed.ClientRequestedCursor = "" }},
		{"7 successor unobserved", CrashReasonSuccessor, func(in *CrashReconstructionInput) { in.Successor.Observation = Observation{} }},
		{"7 successor truncated", CrashReasonSuccessor, func(in *CrashReconstructionInput) { in.Successor.Observation.Truncated = true }},
		{"7 successor bound twice", CrashReasonSuccessor, func(in *CrashReconstructionInput) { in.Successor.Observation.BindCount = 2 }},
		{"7 successor not closed", CrashReasonSuccessor, func(in *CrashReconstructionInput) { in.Successor.Observation.Closed = false }},
		{"7 window resync", CrashReasonSuccessor, func(in *CrashReconstructionInput) {
			in.Successor.Observation.Replay[0].Decision = "resync:cursor_unavailable"
		}},
		{"7 window pending", CrashReasonSuccessor, func(in *CrashReconstructionInput) { in.Successor.Observation.Replay[0].Decision = "pending" }},
		{"7 no replay window", CrashReasonSuccessor, func(in *CrashReconstructionInput) { in.Successor.Observation.Replay = nil }},
		{"7 two replay windows", CrashReasonSuccessor, func(in *CrashReconstructionInput) {
			o := &in.Successor.Observation
			o.Replay = append(o.Replay, o.Replay[0])
		}},
		{"7 successor resync control", CrashReasonSuccessor, func(in *CrashReconstructionInput) {
			in.Successor.Client = append(in.Successor.Client, ClientFrame{SSEID: "x", Name: "PB_RESYNC_REQUIRED"})
		}},
		{"7 successor outcome not complete", CrashReasonSuccessor, func(in *CrashReconstructionInput) { in.SuccessorComplete = false }},
		{"8 successor requested another cursor", CrashReasonCursor, func(in *CrashReconstructionInput) {
			in.Successor.ClientRequestedCursor = in.Crashed.ClientRequestedCursor
		}},
		{"8 window from another cursor", CrashReasonSuccessor, func(in *CrashReconstructionInput) {
			in.Successor.Observation.Replay[0].Cursor = in.Crashed.ClientRequestedCursor
		}},
		{"9 required row without receipt", CrashReasonCoverage, func(in *CrashReconstructionInput) {
			in.Successor.Client = append(in.Successor.Client[:1:1], in.Successor.Client[2:]...)
		}},
		{"10 duplicate receipt", CrashReasonReceipts, func(in *CrashReconstructionInput) {
			in.Successor.Client = append(in.Successor.Client, in.Successor.Client[1])
		}},
		{"10 unauthorized receipt", CrashReasonReceipts, func(in *CrashReconstructionInput) {
			in.Authorize = func(r JournalRow) Authz { return Authz{Known: true, Allowed: r.ID != "rt.r1"} }
		}},
		{"10 unknown authorization in interval", CrashReasonReceipts, func(in *CrashReconstructionInput) {
			in.Authorize = func(r JournalRow) Authz { return Authz{Known: r.ID != "rt.r2", Allowed: true} }
		}},
		{"10 receipt identity mismatch", CrashReasonReceipts, func(in *CrashReconstructionInput) {
			in.Crashed.Client[1].RecordID = "different"
		}},
		{"10 successor receipt not written by the successor", CrashReasonReceipts, func(in *CrashReconstructionInput) {
			in.Successor.Observation.Frames = in.Successor.Observation.Frames[:1]
		}},
		{"11 crashed capture truncated", CrashReasonPredecessorReport, func(in *CrashReconstructionInput) {
			in.Crashed.Observation.Truncated = true
		}},
		{"13 upper bound unavailable", CrashReasonBounds, func(in *CrashReconstructionInput) {
			in.Successor.Observation.BindJournal = ObsJournalPosition{Empty: true}
		}},
		{"13 successor bind outside the independent journal", CrashReasonBounds, func(in *CrashReconstructionInput) {
			in.Journal = in.Journal[:2]
		}},
		{"14 empty obligation", CrashReasonNoObligation, func(in *CrashReconstructionInput) {
			// Authorized receipts whose records are gone are not required rows.
			in.Authorize = func(JournalRow) Authz { return Authz{Known: true, Allowed: true, RecordGone: true} }
		}},
		{"journal unavailable", CrashReasonInputs, func(in *CrashReconstructionInput) { in.Journal = nil }},
		{"authorizer unavailable", CrashReasonInputs, func(in *CrashReconstructionInput) { in.Authorize = nil }},
	}
	for _, tc := range cases {
		t.Run(tc.control, func(t *testing.T) {
			in := reconstructionInput(t)
			tc.mutate(&in)
			r := EvaluateCrashReconstruction(in)
			if r.Outcome != CrashReconstructionUnresolved || r.RequiredRows != 0 {
				t.Fatalf("negative control %q was not unresolved: %+v", tc.control, r)
			}
			if r.Reason != tc.reason {
				t.Fatalf("negative control %q failed for %q, want %q", tc.control, r.Reason, tc.reason)
			}
		})
	}
}

func TestCrashReconstructionNeverMutatesItsInput(t *testing.T) {
	in := reconstructionInput(t)
	before := fmt.Sprintf("%+v", in.Crashed) + fmt.Sprintf("%+v", in.Successor) + fmt.Sprintf("%+v", in.Journal)
	EvaluateCrashReconstruction(in)
	if after := fmt.Sprintf("%+v", in.Crashed) + fmt.Sprintf("%+v", in.Successor) + fmt.Sprintf("%+v", in.Journal); after != before {
		t.Fatal("evaluator mutated its input")
	}
}
