package journeys

import (
	"context"
	"strings"
	"testing"

	"github.com/AbdullahZaher/ruxbase/bench/soak/internal/recovery"
	"github.com/AbdullahZaher/ruxbase/bench/soak/internal/state"
)

func crashProducerFixture() (*diagnosticPredecessor, state.SSERecoveryEvidenceEvent) {
	pred := &diagnosticPredecessor{
		bundle:              recovery.ConnectionBundle{ClientConnectionID: "crashed"},
		historyCursorSHA256: strings.Repeat("a", 64),
	}
	base := state.SSERecoveryEvidenceEvent{EventType: state.SSERecoveryEvidenceReplayReconciled,
		ConnectionID: "successor", PrincipalID: "p", TenantID: "t"}
	return pred, base
}

func TestCrashReconstructionEventPassesOnlyMatchingCandidate(t *testing.T) {
	pred, base := crashProducerFixture()
	report := recovery.CrashReconstructionReport{Outcome: recovery.CrashReconstructionCandidate,
		RequiredRows: 3, CommittedCursorSHA256: pred.historyCursorSHA256, InventorySHA256: strings.Repeat("b", 64)}

	got := crashReconstructionEvent(report, pred, base)

	if got.EventType != state.SSERecoveryEvidenceCrashReceiptReconstructed || got.Outcome != recovery.CrashReconstructionCandidate ||
		got.HistoryPredecessor != "crashed" || got.ReconstructedRows != 3 || got.ReconstructionReason != "" ||
		got.HistoryCursorSHA256 != pred.historyCursorSHA256 || got.InventorySHA256 != report.InventorySHA256 {
		t.Fatalf("candidate event = %+v", got)
	}
	if base.EventType != state.SSERecoveryEvidenceReplayReconciled {
		t.Fatal("base event was mutated")
	}
}

func TestCrashReconstructionEventDowngradesCursorMismatchAndUnresolved(t *testing.T) {
	pred, base := crashProducerFixture()
	cases := map[string]struct {
		report recovery.CrashReconstructionReport
		reason string
	}{
		"signed cursor differs": {recovery.CrashReconstructionReport{Outcome: recovery.CrashReconstructionCandidate,
			RequiredRows: 3, CommittedCursorSHA256: strings.Repeat("c", 64), InventorySHA256: strings.Repeat("b", 64)},
			recovery.CrashReasonCursor},
		"evaluator unresolved": {recovery.CrashReconstructionReport{Outcome: recovery.CrashReconstructionUnresolved,
			Reason: recovery.CrashReasonCoverage}, recovery.CrashReasonCoverage},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got := crashReconstructionEvent(tc.report, pred, base)
			if got.Outcome != recovery.CrashReconstructionUnresolved || got.ReconstructionReason != tc.reason ||
				got.ReconstructedRows != 0 || got.InventorySHA256 != "" || got.HistoryCursorSHA256 != "" {
				t.Fatalf("event = %+v, want unresolved %s with no credit fields", got, tc.reason)
			}
		})
	}
}

func TestRecordCrashReconstructionSkipsUnlinkablePredecessor(t *testing.T) {
	_, base := crashProducerFixture()
	p := &SSEPool{}
	// Neither call may sign anything or touch the evidence source: a nil
	// predecessor or one without a signed cursor digest is not linkable.
	p.recordCrashReconstruction(context.Background(), nil, nil, recovery.ConnectionBundle{}, recovery.ChainReport{}, base)
	p.recordCrashReconstruction(context.Background(), nil, &diagnosticPredecessor{}, recovery.ConnectionBundle{}, recovery.ChainReport{}, base)
}
