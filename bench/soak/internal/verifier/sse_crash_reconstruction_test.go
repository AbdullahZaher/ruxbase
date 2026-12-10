package verifier

import (
	"strings"
	"testing"

	"github.com/AbdullahZaher/ruxbase/bench/soak/internal/state"
)

const unavailableInventory = "d2d8789e7a6d1c39586b9062644ac86264a6cf79a7417f7fcb035f47cc47dddb"

// crashLedger signs a: complete planned close, b: crashed (unavailable
// observation, cursor digest), c: observed successor with a complete replay,
// then the crash reconstruction event for b on c. mode injects one defect.
func crashLedger(t *testing.T, mode string) (*SSERecoveryEvidenceReport, error) {
	t.Helper()
	l := newV2Ledger(t, "V2-CRASH-RECONSTRUCTION")
	p := "process-1"
	digest, cursor := strings.Repeat("a", 64), strings.Repeat("c", 64)
	add := func(c, typ string, g uint64, mut func(*state.SSERecoveryEvidenceEvent)) { l.add(p, c, typ, g, mut) }
	complete := func(e *state.SSERecoveryEvidenceEvent) {
		e.Outcome, e.InventorySHA256, e.ReplayWindows, e.ReplayFrames = "complete", digest, 1, 4
	}
	add("a", state.SSERecoveryEvidenceConnectionAttempted, 0, nil)
	add("a", state.SSERecoveryEvidenceConnected, 0, nil)
	add("a", state.SSERecoveryEvidenceSubscribed, 0, nil)
	add("a", state.SSERecoveryEvidenceDisconnected, 0, nil)
	add("a", state.SSERecoveryEvidenceReplayReconciled, 0, func(e *state.SSERecoveryEvidenceEvent) {
		complete(e)
		if mode == "crashed-predecessor-incomplete" {
			e.Outcome, e.UnexplainedMissing = "gap", 1
		}
	})
	add("b", state.SSERecoveryEvidenceConnectionAttempted, 0, nil)
	add("b", state.SSERecoveryEvidenceReconnected, 0, nil)
	add("b", state.SSERecoveryEvidenceSubscribed, 0, nil)
	add("b", state.SSERecoveryEvidenceDisconnected, 0, func(e *state.SSERecoveryEvidenceEvent) { e.Outcome, e.FailureClass = "failed", "transport" })
	add("b", state.SSERecoveryEvidenceReplayReconciled, 0, func(e *state.SSERecoveryEvidenceEvent) {
		e.Outcome, e.InventorySHA256, e.UnexplainedMissing, e.HistoryCursorSHA256 = "ambiguous", unavailableInventory, 1, cursor
		if mode == "crashed-not-unavailable" {
			e.InventorySHA256 = digest
		}
	})
	if mode == "intervening-attempt" {
		add("x", state.SSERecoveryEvidenceConnectionAttempted, 0, nil)
		add("x", state.SSERecoveryEvidenceConnectionFailed, 0, nil)
	}
	add("c", state.SSERecoveryEvidenceConnectionAttempted, 0, nil)
	add("c", state.SSERecoveryEvidenceReconnected, 0, nil)
	add("c", state.SSERecoveryEvidenceSubscribed, 0, nil)
	add("c", state.SSERecoveryEvidenceDisconnected, 0, nil)
	if mode != "successor-unreconciled" {
		add("c", state.SSERecoveryEvidenceReplayReconciled, 0, func(e *state.SSERecoveryEvidenceEvent) {
			complete(e)
			if mode == "successor-incomplete" {
				e.Outcome, e.UnexplainedMissing = "gap", 1
			}
		})
	}
	event := func(e *state.SSERecoveryEvidenceEvent) {
		e.Outcome, e.HistoryPredecessor, e.HistoryCursorSHA256 = "candidate", "b", cursor
		e.InventorySHA256, e.ReconstructedRows = digest, 41
		switch mode {
		case "wrong-cursor":
			e.HistoryCursorSHA256 = digest
		case "wrong-predecessor":
			e.HistoryPredecessor = "a"
		case "unresolved":
			e.Outcome, e.HistoryCursorSHA256, e.InventorySHA256, e.ReconstructedRows, e.ReconstructionReason = "unresolved", "", "", 0, "cursor"
		}
	}
	add("c", state.SSERecoveryEvidenceCrashReceiptReconstructed, 0, event)
	if mode == "duplicate" {
		add("c", state.SSERecoveryEvidenceCrashReceiptReconstructed, 0, event)
	}
	add("c", state.SSERecoveryEvidenceFinalized, 0, nil)
	return l.reconcile()
}

func TestV2CrashReconstructionCandidateIsSeparateFromReplayAndGates(t *testing.T) {
	report, err := crashLedger(t, "valid")
	if err != nil {
		t.Fatal(err)
	}
	if report.CrashReceiptCandidates != 1 || report.CrashReceiptUnresolved != 0 || len(report.CrashReceiptReconstructions) != 1 {
		t.Fatalf("candidate not reported: %+v", report)
	}
	e := report.CrashReceiptReconstructions[0]
	if e.Crashed != "b" || e.Successor != "c" || e.CrashedPredecessor != "a" || e.RequiredRows != 41 || e.HistoryLinked || e.CrashedDisconnectedAtUTC == "" {
		t.Fatalf("candidate binding is wrong: %+v", e)
	}
	// The original ambiguous report stays counted; nothing is credited.
	if report.UnexplainedMissing != 1 || report.ReplayCoverageEstablished || report.StateRecoveryCandidate || report.ReplayFrames != 8 {
		t.Fatalf("crash reconstruction changed strict replay accounting: %+v", report)
	}
	if _, failures := mandatorySSERecoveryEvidenceReasons(report); len(failures) == 0 {
		t.Fatal("a crash reconstruction candidate must not pass the strict formal gate")
	}
}

func TestV2CrashReconstructionUnresolvedIsCountedSeparately(t *testing.T) {
	report, err := crashLedger(t, "unresolved")
	if err != nil {
		t.Fatal(err)
	}
	if report.CrashReceiptCandidates != 0 || report.CrashReceiptUnresolved != 1 || report.CrashReceiptReconstructions[0].Reason != "cursor" {
		t.Fatalf("unresolved outcome not reported faithfully: %+v", report)
	}
}

// Negative controls 2, 3, 4, 7 and 15 at the signed-ledger level.
func TestV2CrashReconstructionLedgerNegativeControls(t *testing.T) {
	for _, mode := range []string{
		"crashed-not-unavailable", // 2: not an unavailable-observation report
		"intervening-attempt",     // 3: intervening attempt between P and S
		"successor-incomplete",    // 7: S outcome not complete
		"successor-unreconciled",  // 7: S has no signed replay outcome
		"wrong-cursor",            // 15: forged cursor digest
		"wrong-predecessor",       // 15: forged adjacency
		"duplicate",               // 15: duplicated classification
	} {
		t.Run(mode, func(t *testing.T) {
			if report, err := crashLedger(t, mode); err == nil {
				t.Fatalf("negative control %q accepted: %+v", mode, report.CrashReceiptReconstructions)
			}
		})
	}
}

// Control 4 (Q not signed complete) is not a forgery: the producer cannot see
// Q's signed outcome. The candidate is counted unresolved; the ledger stays valid.
func TestV2CrashReconstructionIncompleteCrashedPredecessorIsUnresolved(t *testing.T) {
	report, err := crashLedger(t, "crashed-predecessor-incomplete")
	if err != nil {
		t.Fatalf("an ineligible predecessor must not invalidate the ledger: %v", err)
	}
	if report.CrashReceiptCandidates != 0 || report.CrashReceiptUnresolved != 1 || len(report.CrashReceiptReconstructions) != 1 {
		t.Fatalf("want one unresolved classification: %+v", report.CrashReceiptReconstructions)
	}
	e := report.CrashReceiptReconstructions[0]
	if e.Outcome != "unresolved" || e.Reason != "predecessor_report" || e.CursorSHA256 != "" || e.InventorySHA256 != "" || e.RequiredRows != 0 {
		t.Fatalf("unresolved entry carries credit fields: %+v", e)
	}
}
