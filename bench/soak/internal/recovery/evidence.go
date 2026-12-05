package recovery

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"

	"github.com/AbdullahZaher/ruxbase/bench/soak/internal/state"
)

// ReplayEvent converts a chain reconciliation into a schema-V2 replay_reconciled event. base carries
// the subscriber/connection identity. Only a "complete" verdict can later earn replay credit; every
// other verdict is recorded faithfully so the evidence shows the gap instead of hiding it.
func (r ChainReport) ReplayEvent(base state.SSERecoveryEvidenceEvent) state.SSERecoveryEvidenceEvent {
	base.EventType = state.SSERecoveryEvidenceReplayReconciled
	base.Outcome = r.Verdict
	base.InventorySHA256 = r.InventorySHA256
	base.ReplayWindows, base.ReplayFrames = r.ReplayWindows, r.ReplayFrames
	base.UnexplainedMissing = r.UnexplainedMissing
	if r.Verdict != VerdictComplete && r.UnexplainedMissing == 0 {
		base.UnexplainedMissing = len(r.MissingRows) // a non-complete chain never reports zero loss by omission
		if base.UnexplainedMissing == 0 {
			base.UnexplainedMissing = 1
		}
	}
	return base
}

// BoundaryDigest is the SHA-256 of the canonical baseline and independently read final state.
func BoundaryDigest(in BoundaryInput) string {
	h := sha256.New()
	for _, part := range []struct {
		name string
		m    map[string]RecordVersion
	}{{"baseline", in.Baseline}, {"final", in.Final}} {
		ids := make([]string, 0, len(part.m))
		for id := range part.m {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		fmt.Fprintf(h, "%s:%d\n", part.name, len(ids))
		for _, id := range ids {
			fmt.Fprintf(h, "%s|%s|%s\n", id, part.m[id].Version, part.m[id].Digest)
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

// RecoveryEvent converts a boundary verification into a schema-V2 recovery_verified event for the
// given generation. The digest is present exactly when the recovery is verified.
func (b BoundaryReport) RecoveryEvent(base state.SSERecoveryEvidenceEvent, generation uint64, in BoundaryInput) state.SSERecoveryEvidenceEvent {
	base.EventType = state.SSERecoveryEvidenceRecoveryVerified
	base.Generation = generation
	base.BaselineSHA256 = ""
	switch b.Verdict {
	case BoundaryVerified:
		base.Outcome, base.BaselineSHA256 = "verified", BoundaryDigest(in)
	case BoundaryAmbiguous:
		base.Outcome = "ambiguous"
	default:
		base.Outcome = "unresolved"
	}
	return base
}
