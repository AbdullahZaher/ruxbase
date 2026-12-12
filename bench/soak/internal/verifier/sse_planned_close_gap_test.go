package verifier

import (
	"strings"
	"testing"

	"github.com/AbdullahZaher/ruxbase/bench/soak/internal/state"
)

// plannedCloseGapLedger mirrors the PG17 S7 subscriber-0 lifecycle of run
// 48406597262 (sequences 35-67): a planned close (b) with a deferred trailing
// gap, a control-only cursor successor (c) opening generation 1, the preserved
// gap report, and a later fresh connection (d) with a verified boundary.
func plannedCloseGapLedger(t *testing.T, mode string) (*SSERecoveryEvidenceReport, error) {
	t.Helper()
	l := newV2Ledger(t, "V2-PLANNED-CLOSE-GAP")
	p := "process-1"
	cursor, gapDigest, inventory := strings.Repeat("c", 64), strings.Repeat("9", 64), strings.Repeat("a", 64)
	add := func(c, typ string, g uint64, mut func(*state.SSERecoveryEvidenceEvent)) { l.add(p, c, typ, g, mut) }

	add("b", state.SSERecoveryEvidenceConnectionAttempted, 0, nil)
	add("b", state.SSERecoveryEvidenceConnected, 0, nil)
	add("b", state.SSERecoveryEvidenceSubscribed, 0, nil)
	add("b", state.SSERecoveryEvidenceDisconnected, 0, nil)
	add("b", state.SSERecoveryEvidenceReplayReconciled, 0, func(e *state.SSERecoveryEvidenceEvent) {
		e.Outcome, e.InventorySHA256, e.ReplayWindows, e.ReplayFrames = "complete", inventory, 1, 6
	})
	if mode == "replayed" {
		// The successor replayed the trailing event: resolved, credited, no link.
		add("c", state.SSERecoveryEvidenceConnectionAttempted, 0, nil)
		add("c", state.SSERecoveryEvidenceReconnected, 0, nil)
		add("c", state.SSERecoveryEvidenceSubscribed, 0, nil)
		add("c", state.SSERecoveryEvidenceDisconnected, 0, nil)
		add("c", state.SSERecoveryEvidenceReplayReconciled, 0, func(e *state.SSERecoveryEvidenceEvent) {
			e.Outcome, e.InventorySHA256, e.ReplayWindows, e.ReplayFrames = "complete", inventory, 1, 1
			e.ConnectionCloseGaps, e.ConnectionCloseGapsResolved = 1, 1
		})
		add("c", state.SSERecoveryEvidenceFinalized, 0, nil)
		if err := l.store.Update(func(cp *state.Checkpoint) { cp.SSEResyncRequests = 0; cp.ExpectedSSEClients = 1 }); err != nil {
			t.Fatal(err)
		}
		return l.reconcile()
	}
	if mode == "intervening-attempt" {
		add("failed", state.SSERecoveryEvidenceConnectionAttempted, 0, nil)
		add("failed", state.SSERecoveryEvidenceConnectionFailed, 0, nil)
	}
	if mode != "terminal" {
		add("c", state.SSERecoveryEvidenceConnectionAttempted, 0, nil)
		add("c", state.SSERecoveryEvidenceReconnected, 0, nil)
		add("c", state.SSERecoveryEvidenceResyncRequired, 1, nil)
		add("c", state.SSERecoveryEvidenceUnresolved, 1, func(e *state.SSERecoveryEvidenceEvent) { e.Outcome = "unresolved" })
		add("c", state.SSERecoveryEvidenceDisconnected, 1, func(e *state.SSERecoveryEvidenceEvent) { e.Outcome = "canceled" })
	}
	add("b", state.SSERecoveryEvidenceReplayReconciled, 0, func(e *state.SSERecoveryEvidenceEvent) {
		e.Outcome, e.InventorySHA256, e.ReplayWindows, e.ReplayFrames = "gap", strings.Repeat("d", 64), 1, 6
		e.UnexplainedMissing, e.ConnectionCloseGaps = 1, 1
		if mode != "terminal" && mode != "unbound-report" {
			e.HistoryCursorSHA256, e.HistoryGapSHA256 = cursor, gapDigest
		}
	})
	if mode == "terminal" {
		add("b", state.SSERecoveryEvidenceFinalized, 0, nil)
		if err := l.store.Update(func(cp *state.Checkpoint) { cp.SSEResyncRequests = 0; cp.ExpectedSSEClients = 1 }); err != nil {
			t.Fatal(err)
		}
		return l.reconcile()
	}
	link := func(mut func(*state.SSERecoveryEvidenceEvent)) {
		add("c", state.SSERecoveryEvidenceHistoryInvalidated, 1, func(e *state.SSERecoveryEvidenceEvent) {
			e.Outcome, e.HistoryPredecessor, e.HistoryCursorSHA256, e.HistoryGapSHA256 = "unresolved", "b", cursor, gapDigest
			if mut != nil {
				mut(e)
			}
		})
	}
	switch mode {
	case "no-link":
	case "wrong-cursor":
		link(func(e *state.SSERecoveryEvidenceEvent) { e.HistoryCursorSHA256 = strings.Repeat("e", 64) })
	case "wrong-gap":
		link(func(e *state.SSERecoveryEvidenceEvent) { e.HistoryGapSHA256 = strings.Repeat("e", 64) })
	case "gap-digest-missing":
		link(func(e *state.SSERecoveryEvidenceEvent) { e.HistoryGapSHA256 = "" })
	case "wrong-predecessor":
		link(func(e *state.SSERecoveryEvidenceEvent) { e.HistoryPredecessor = "x" })
	case "wrong-subscriber":
		link(func(e *state.SSERecoveryEvidenceEvent) { e.SubscriberID = "subscriber-1" })
	case "wrong-principal":
		link(func(e *state.SSERecoveryEvidenceEvent) { e.PrincipalID = "user-000000000002" })
	case "wrong-tenant":
		link(func(e *state.SSERecoveryEvidenceEvent) { e.TenantID = "tenant-000000000002" })
	case "wrong-generation":
		link(func(e *state.SSERecoveryEvidenceEvent) { e.Generation = 2 })
	case "duplicate-link":
		link(nil)
		link(nil)
	default:
		link(nil)
	}
	// Fresh recovery connection for generation 1.
	recoveryConn := "d"
	if mode == "recovery-on-control-connection" {
		recoveryConn = ""
		add("c", state.SSERecoveryEvidenceRecoveryVerified, 1, func(e *state.SSERecoveryEvidenceEvent) { e.Outcome, e.BaselineSHA256 = "verified", inventory })
	}
	if recoveryConn != "" {
		add("d", state.SSERecoveryEvidenceConnectionAttempted, 1, nil)
		add("d", state.SSERecoveryEvidenceReconnected, 1, nil)
		add("d", state.SSERecoveryEvidenceSubscribed, 1, nil)
		add("d", state.SSERecoveryEvidenceUnresolved, 1, func(e *state.SSERecoveryEvidenceEvent) { e.Outcome = "unresolved" })
		verified := func() {
			add("d", state.SSERecoveryEvidenceRecoveryVerified, 1, func(e *state.SSERecoveryEvidenceEvent) { e.Outcome, e.BaselineSHA256 = "verified", inventory })
		}
		switch mode {
		case "no-recovery":
			add("d", state.SSERecoveryEvidenceDisconnected, 1, nil)
			add("d", state.SSERecoveryEvidenceRecoveryVerified, 1, func(e *state.SSERecoveryEvidenceEvent) { e.Outcome = "unresolved" })
		case "interrupted-recovery":
			// Verified before the connection's boundary closed: not a complete state boundary.
			verified()
			add("d", state.SSERecoveryEvidenceDisconnected, 1, nil)
		case "missing-recovery":
			add("d", state.SSERecoveryEvidenceDisconnected, 1, nil)
		case "duplicate-recovery":
			add("d", state.SSERecoveryEvidenceDisconnected, 1, nil)
			verified()
			verified()
		default:
			add("d", state.SSERecoveryEvidenceDisconnected, 1, nil)
			verified()
		}
		add("d", state.SSERecoveryEvidenceFinalized, 1, nil)
	} else {
		add("c", state.SSERecoveryEvidenceFinalized, 1, nil)
	}
	if err := l.store.Update(func(cp *state.Checkpoint) { cp.SSEResyncRequests = 1; cp.ExpectedSSEClients = 1 }); err != nil {
		t.Fatal(err)
	}
	return l.reconcile()
}

func assertStrictReplayUnchanged(t *testing.T, r *SSERecoveryEvidenceReport) {
	t.Helper()
	if r.ReplayCoverageEstablished || r.UnexplainedMissing != 1 || r.ConnectionCloseGaps != 1 || r.ConnectionCloseGapsResolved != 0 ||
		r.ReplayWindows != 2 || r.ReplayFrames != 12 || r.StateRecoveryCandidate {
		t.Fatalf("the original historical replay outcome was altered or credited: %+v", r)
	}
	if _, failures := mandatorySSERecoveryEvidenceReasons(r); len(failures) == 0 {
		t.Fatal("a planned-close gap must not pass the existing strict formal gate")
	}
}

// RED before the correction: the signed gap could not be bound to the
// explicit invalidation, so outcome 2 was indistinguishable from outcome 3.
func TestV2PlannedCloseGapInvalidatedWithVerifiedStateRecovery(t *testing.T) {
	r, err := plannedCloseGapLedger(t, "valid")
	if err != nil {
		t.Fatal(err)
	}
	assertStrictReplayUnchanged(t, r)
	if len(r.HistoryInvalidations) != 1 {
		t.Fatalf("expected one planned-close invalidation: %+v", r)
	}
	link := r.HistoryInvalidations[0]
	if link.Kind != SSEHistoryPlannedCloseGap || !link.RecoveryVerified || link.Predecessor != "b" || link.Successor != "c" ||
		link.Generation != 1 || link.CloseGaps != 1 || link.GapSHA256 != strings.Repeat("9", 64) ||
		r.InvalidatedCloseGapsStateVerified != 1 || !r.FormalRecoveryCompleted {
		t.Fatalf("planned-close invalidation is not bound to its verified state boundary: %+v", r)
	}
}

func TestV2PlannedCloseGapOutcomesStayDistinct(t *testing.T) {
	t.Run("replayed", func(t *testing.T) {
		r, err := plannedCloseGapLedger(t, "replayed")
		if err != nil || !r.ReplayCoverageEstablished || len(r.HistoryInvalidations) != 0 || r.InvalidatedCloseGapsStateVerified != 0 {
			t.Fatalf("replayed trailing event must stay historical replay credit only: %v %+v", err, r)
		}
	})
	for _, mode := range []string{"terminal", "no-link"} {
		t.Run(mode, func(t *testing.T) {
			r, err := plannedCloseGapLedger(t, mode)
			if err != nil {
				t.Fatal(err)
			}
			assertStrictReplayUnchanged(t, r)
			if len(r.HistoryInvalidations) != 0 || r.InvalidatedCloseGapsStateVerified != 0 {
				t.Fatalf("unresolved close gap was classified as invalidated: %+v", r)
			}
		})
	}
	for _, mode := range []string{"no-recovery", "interrupted-recovery", "missing-recovery", "recovery-on-control-connection"} {
		t.Run(mode, func(t *testing.T) {
			r, err := plannedCloseGapLedger(t, mode)
			if err != nil {
				t.Fatal(err)
			}
			if mode == "missing-recovery" && (r.FormalRecoveryCompleted || len(r.UnresolvedGenerations) != 1) {
				t.Fatalf("missing recovery evidence did not leave the generation unresolved: %+v", r)
			}
			assertStrictReplayUnchanged(t, r)
			if len(r.HistoryInvalidations) != 1 || r.HistoryInvalidations[0].RecoveryVerified || r.InvalidatedCloseGapsStateVerified != 0 {
				t.Fatalf("resync without a verified independent boundary established recovery: %+v", r)
			}
		})
	}
}

func TestV2PlannedCloseGapLinkRejectsContradictions(t *testing.T) {
	for _, mode := range []string{"wrong-cursor", "wrong-gap", "gap-digest-missing", "wrong-predecessor", "wrong-subscriber",
		"wrong-principal", "wrong-tenant", "wrong-generation", "duplicate-link", "intervening-attempt", "unbound-report",
		"duplicate-recovery"} {
		t.Run(mode, func(t *testing.T) {
			if r, err := plannedCloseGapLedger(t, mode); err == nil {
				t.Fatalf("contradictory planned-close link accepted: %+v", r)
			}
		})
	}
}

func TestV2HistoryGapDigestIsRejectedOutsideAnUnresolvedPlannedCloseReport(t *testing.T) {
	digest := strings.Repeat("9", 64)
	cases := map[string]func(*state.SSERecoveryEvidenceEvent){
		"ambiguous": func(e *state.SSERecoveryEvidenceEvent) {
			e.Outcome, e.UnexplainedMissing, e.ReplayWindows, e.ReplayFrames = "ambiguous", 1, 0, 0
		},
		"complete":         func(e *state.SSERecoveryEvidenceEvent) { e.Outcome, e.UnexplainedMissing = "complete", 0 },
		"resolved gap":     func(e *state.SSERecoveryEvidenceEvent) { e.ConnectionCloseGapsResolved = 1 },
		"extra missing":    func(e *state.SSERecoveryEvidenceEvent) { e.UnexplainedMissing = 2 },
		"no close gap":     func(e *state.SSERecoveryEvidenceEvent) { e.ConnectionCloseGaps, e.UnexplainedMissing = 0, 0 },
		"no cursor digest": func(e *state.SSERecoveryEvidenceEvent) { e.HistoryCursorSHA256 = "" },
		"violation":        func(e *state.SSERecoveryEvidenceEvent) { e.Outcome = "violation" },
	}
	for name, mut := range cases {
		t.Run(name, func(t *testing.T) {
			l := newV2Ledger(t, "V2-GAP-DIGEST")
			l.add("p", "b", state.SSERecoveryEvidenceConnectionAttempted, 0, nil)
			l.add("p", "b", state.SSERecoveryEvidenceConnected, 0, nil)
			l.add("p", "b", state.SSERecoveryEvidenceDisconnected, 0, nil)
			e := state.SSERecoveryEvidenceEvent{
				EventType: state.SSERecoveryEvidenceReplayReconciled, Identity: l.identity, SubscriberID: "subscriber-0",
				PrincipalID: "user-000000000001", TenantID: "tenant-000000000001", ProcessInstance: "p", ConnectionID: "b",
				Outcome: "gap", InventorySHA256: strings.Repeat("a", 64), ReplayWindows: 1, ReplayFrames: 6,
				UnexplainedMissing: 1, ConnectionCloseGaps: 1, HistoryCursorSHA256: digest, HistoryGapSHA256: digest,
			}
			if err := l.store.AppendSSERecoveryEvidence(e, l.priv); err != nil {
				t.Fatalf("the exact planned-close gap report must be signable: %v", err)
			}
			mut(&e)
			if err := l.store.AppendSSERecoveryEvidence(e, l.priv); err == nil {
				t.Fatal("history gap digest accepted outside an unresolved planned-close gap report")
			}
		})
	}
	t.Run("lifecycle event", func(t *testing.T) {
		l := newV2Ledger(t, "V2-GAP-DIGEST")
		l.add("p", "b", state.SSERecoveryEvidenceConnectionAttempted, 0, nil)
		e := state.SSERecoveryEvidenceEvent{
			EventType: state.SSERecoveryEvidenceConnected, Identity: l.identity, SubscriberID: "subscriber-0",
			PrincipalID: "user-000000000001", TenantID: "tenant-000000000001", ProcessInstance: "p", ConnectionID: "b",
			HistoryCursorSHA256: digest, HistoryGapSHA256: digest,
		}
		if err := l.store.AppendSSERecoveryEvidence(e, l.priv); err == nil {
			t.Fatal("history gap digest accepted on a lifecycle event")
		}
	})
}

// A connection verifies one boundary at most once per generation; a repeated
// signed outcome cannot stand in for a distinct independent recovery.
func TestV2DuplicateRecoveryOutcomeOnOneConnectionIsRejected(t *testing.T) {
	l := newV2Ledger(t, "V2-DUP-RECOVERY")
	l.lifecycle("process-1", "c1", "complete", strp("verified"), false)
	l.add("process-1", "c1", state.SSERecoveryEvidenceRecoveryVerified, 1, func(e *state.SSERecoveryEvidenceEvent) {
		e.Outcome, e.BaselineSHA256 = "verified", strings.Repeat("e", 64)
	})
	l.add("process-1", "c1", state.SSERecoveryEvidenceFinalized, 0, func(e *state.SSERecoveryEvidenceEvent) { e.Outcome = "ok" })
	if err := l.store.Update(func(cp *state.Checkpoint) { cp.SSEResyncRequests = 1; cp.ExpectedSSEClients = 1 }); err != nil {
		t.Fatal(err)
	}
	if r, err := l.reconcile(); err == nil {
		t.Fatalf("duplicate recovery outcome accepted: %+v", r)
	}
}
