package journeys

import (
	"context"

	"github.com/AbdullahZaher/ruxbase/bench/soak/internal/recovery"
	"github.com/AbdullahZaher/ruxbase/bench/soak/internal/state"
)

// recordCrashReconstruction signs the DEV-only crash_receipt_reconstructed
// diagnostic for the observed direct successor of a crashed connection. It
// never changes the crashed connection's signed ambiguous report, never adds
// replay credit and never affects a gate. The crash witness, archive prefix
// and predecessor handoff are adjudicated later by the hosted comparator.
func (p *SSEPool) recordCrashReconstruction(ctx context.Context, src SSEEvidenceSource, pred *diagnosticPredecessor,
	successor recovery.ConnectionBundle, successorReport recovery.ChainReport, base state.SSERecoveryEvidenceEvent) {
	if pred == nil || pred.historyCursorSHA256 == "" {
		return // the crashed report was not signed as a linkable unavailable observation
	}
	in := recovery.CrashReconstructionInput{
		Principal: base.PrincipalID, Tenant: base.TenantID,
		Crashed: pred.bundle, CrashedReasons: pred.reasons,
		Successor:         successor,
		SuccessorComplete: successorReport.Verdict == recovery.VerdictComplete && len(successorReport.Reasons) == 0,
	}
	bind := successor.Observation.BindJournal
	if !bind.Empty && bind.ID != "" {
		// The independent journal is read through the successor's bind only;
		// a diagnostic head is never used as the upper bound.
		if rows, authorize, err := src.Journal(ctx, base.TenantID, bind, bind); err == nil {
			in.Journal, in.Authorize = rows, authorize
		}
	}
	p.recordFormal(crashReconstructionEvent(recovery.EvaluateCrashReconstruction(in), pred, base))
}

func crashReconstructionEvent(r recovery.CrashReconstructionReport, pred *diagnosticPredecessor, base state.SSERecoveryEvidenceEvent) state.SSERecoveryEvidenceEvent {
	e := base
	e.EventType = state.SSERecoveryEvidenceCrashReceiptReconstructed
	e.HistoryPredecessor = pred.bundle.ClientConnectionID
	e.Outcome = r.Outcome
	if r.Outcome == recovery.CrashReconstructionCandidate && r.CommittedCursorSHA256 == pred.historyCursorSHA256 {
		e.HistoryCursorSHA256, e.InventorySHA256, e.ReconstructedRows = r.CommittedCursorSHA256, r.InventorySHA256, r.RequiredRows
		return e
	}
	e.Outcome, e.ReconstructionReason = recovery.CrashReconstructionUnresolved, r.Reason
	if e.ReconstructionReason == "" {
		e.ReconstructionReason = recovery.CrashReasonCursor // the signed cursor digest disagrees
	}
	return e
}
