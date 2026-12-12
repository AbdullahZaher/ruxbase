package recovery

import (
	"testing"
)

// R03 crash-observation regressions. A SIGKILLed node destroys the node-local
// observation of every connection it served. These tests pin the demonstrated
// paths from fault-lab run 48483358310 (PG17 6db6579b, PG18 6bd3909c) and keep
// the strict contract fail-closed: a successor's own replay credit never
// transfers to an unobserved predecessor, and a connection without application
// receipts gets no exception.

// crashChain turns connection 0 of pendingChain into a crashed connection: its
// client receipts survive, its server observation does not.
func crashChain(t *testing.T, receipts bool) ChainInput {
	t.Helper()
	in := pendingChain(t, nil)
	first, next := &in.Connections[0], &in.Connections[1]
	first.ClientConnectionID, next.ClientConnectionID = "attempt-a", "attempt-b"
	first.ClientReportedID, next.ClientReportedID = first.Observation.ClientID, next.Observation.ClientID
	cursor := next.Observation.Replay[0].Cursor
	first.ClientCommittedCursor, next.ClientRequestedCursor = cursor, cursor
	if !receipts {
		// Inherited cursor, PB_CONNECT only (the PG18 6bd3909c shape).
		first.ClientRequestedCursor = cursor
		first.Client = first.Client[:1]
	}
	first.Observation, first.PlannedClose = Observation{}, false
	return in
}

func standaloneSuccessor(in ChainInput) ChainInput {
	in.Connections = in.Connections[1:]
	return in
}

func requireNoCredit(t *testing.T, r ChainReport) {
	t.Helper()
	if r.Verdict == VerdictComplete || r.ReplayCredit || r.ReplayEvent(baseEvent()).Outcome == "complete" {
		t.Fatalf("crash history received replay credit: %+v", r)
	}
}

func TestR03CrashFollowedByVerifiedSuccessorReplayKeepsPredecessorUnresolved(t *testing.T) {
	in := crashChain(t, true)
	requireNoCredit(t, ReconcileChain(in))
	if r := ReconcileChain(in); r.Verdict != VerdictAmbiguous || !hasReason(r, "missing or repeated server connection identity") {
		t.Fatalf("unobserved crashed connection must stay ambiguous: %+v", r)
	}
	// The successor's own replay window is independently verifiable...
	succ := ReconcileChain(standaloneSuccessor(in))
	if succ.Verdict != VerdictComplete || !succ.ReplayCredit || succ.ReplayFrames != 1 {
		t.Fatalf("observed successor replay must reconcile on its own: %+v", succ)
	}
	// ...but its credit is a separate outcome and never repairs the predecessor.
	if again := ReconcileChain(in); again.ReplayCredit || again.Verdict == VerdictComplete {
		t.Fatalf("successor credit transferred to the crashed predecessor: %+v", again)
	}
}

func TestR03CrashFollowedByExplicitResyncGetsNoReplayCredit(t *testing.T) {
	in := crashChain(t, true)
	in.Connections[1].Observation.Replay[0].Decision = "resync:cursor_unavailable"
	in.Connections[1].Observation.Replay[0].Candidates = nil
	in.Connections[1].Observation.Frames = in.Connections[1].Observation.Frames[:1]
	in.Connections[1].Client = in.Connections[1].Client[:1]
	requireNoCredit(t, ReconcileChain(in))
	succ := ReconcileChain(standaloneSuccessor(in))
	if succ.Verdict != VerdictGap || succ.ReplayCredit || succ.ReplayFrames != 0 ||
		!hasReason(succ, "resynchronization remains required") {
		t.Fatalf("a resync decision must stay an unresolved replay gap: %+v", succ)
	}
}

func TestR03CrashBeforeApplicationReceiptWithInheritedCursorGetsNoException(t *testing.T) {
	in := crashChain(t, false)
	first := in.Connections[0]
	if len(first.Client) != 1 || first.ClientRequestedCursor != first.ClientCommittedCursor {
		t.Fatalf("fixture is not the inherited-cursor shape: %+v", first)
	}
	requireNoCredit(t, ReconcileChain(in))
	// Even with no authorized journal row after the cursor, the missing
	// observation is not waived for zero-receipt connections.
	in.Authorize = func(r JournalRow) Authz { return Authz{Known: true, Allowed: r.ID == "rt.r0" || r.ID == "rt.r1"} }
	requireNoCredit(t, ReconcileChain(in))
}

func TestR03UnavailableOrIncompleteIndependentObservationFailsClosed(t *testing.T) {
	cases := map[string]func(*ChainInput){
		"successor observation truncated": func(in *ChainInput) { in.Connections[0].Observation.Truncated = true },
		"successor never closed":          func(in *ChainInput) { in.Connections[0].Observation.Closed = false },
		"successor close position lost":   func(in *ChainInput) { in.Connections[0].Observation.JournalAtClose = ObsJournalPosition{Empty: true} },
		"independent journal unavailable": func(in *ChainInput) { in.Journal = nil },
		"independent authorizer missing":  func(in *ChainInput) { in.Authorize = nil },
		"authorization unknown":           func(in *ChainInput) { in.Authorize = func(JournalRow) Authz { return Authz{} } },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			in := standaloneSuccessor(crashChain(t, true))
			mutate(&in)
			requireNoCredit(t, ReconcileChain(in))
		})
	}
}

func TestR03MissingSuccessorEvidenceLeavesCrashUnresolved(t *testing.T) {
	in := crashChain(t, true)
	in.Connections = in.Connections[:1]
	in.DeferTrailingGaps = true
	r := ReconcileChain(in)
	requireNoCredit(t, r)
	if r.Verdict != VerdictAmbiguous {
		t.Fatalf("crash without any successor must stay ambiguous: %+v", r)
	}
}

func TestR03InterruptedSuccessorReplayGetsNoCredit(t *testing.T) {
	for _, decision := range []string{"pending", "started", ""} {
		t.Run(decision, func(t *testing.T) {
			in := standaloneSuccessor(crashChain(t, true))
			in.Connections[0].Observation.Replay[0].Decision = decision
			requireNoCredit(t, ReconcileChain(in))
		})
	}
	// An interrupted successor that itself crashed is unobserved as well.
	in := crashChain(t, true)
	in.Connections[1].Observation = Observation{}
	requireNoCredit(t, ReconcileChain(in))
}

func TestR03WrongCursorOrAuthorizationScopeIsRejected(t *testing.T) {
	cases := map[string]func(*ChainInput){
		"successor requested another cursor": func(in *ChainInput) { in.Connections[0].ClientRequestedCursor = "123_j.rt.other" },
		"replay window from another cursor": func(in *ChainInput) {
			in.Connections[0].Observation.Replay[0].Cursor = in.Connections[0].Client[1].SSEID
		},
		"successor bound to another tenant": func(in *ChainInput) { in.Connections[0].Observation.TenantID = "other-tenant" },
		"successor bound to another user":   func(in *ChainInput) { in.Connections[0].Observation.PrincipalID = "other-user" },
		"unauthorized row replayed": func(in *ChainInput) {
			in.Authorize = func(r JournalRow) Authz { return Authz{Known: true, Allowed: r.ID != "rt.r2"} }
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			in := standaloneSuccessor(crashChain(t, true))
			mutate(&in)
			requireNoCredit(t, ReconcileChain(in))
		})
	}
}

func TestR03GenuineMissingAuthorizedEventIsAnUnexplainedGap(t *testing.T) {
	in := standaloneSuccessor(crashChain(t, true))
	succ := &in.Connections[0]
	// The authorized live row r3 never reaches the client.
	succ.Observation.Frames = succ.Observation.Frames[:2]
	succ.Client = succ.Client[:2]
	r := ReconcileChain(in)
	if r.Verdict != VerdictGap || r.UnexplainedMissing != 1 || len(r.MissingRows) != 1 || r.MissingRows[0].ID != "rt.r3" {
		t.Fatalf("a genuinely missing authorized event must be an unexplained gap: %+v", r)
	}
	requireNoCredit(t, r)
	// Negative control: the same chain with the row delivered is complete.
	if ok := ReconcileChain(standaloneSuccessor(crashChain(t, true))); ok.Verdict != VerdictComplete {
		t.Fatalf("negative control failed: %+v", ok)
	}
}
