package recovery

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"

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
	for _, g := range r.ConnectionCloseGaps {
		if g.Disposition == DispositionPendingSuccessor {
			continue // counted by the chain that resolves or fails it
		}
		base.ConnectionCloseGaps++
		if g.Disposition == DispositionResolvedByReplay {
			base.ConnectionCloseGapsResolved++
		}
	}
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

// projectedFields are the soak_items application fields that make up a record's digest.
var projectedFields = []string{"amount", "attachment", "body", "category", "checksum", "op_id", "owner", "seq", "tenant_id", "title"}

// RecordDigest is the digest of a record's authorized application fields. Every source of record
// state (the SSE frame, the REST baseline and the independent database read) uses it, so equal
// states always compare equal and a difference in any projected field is detected.
func RecordDigest(fields map[string]any) string {
	h := sha256.New()
	for _, name := range projectedFields {
		var text string
		switch v := fields[name].(type) {
		case nil:
		case string:
			text = v
		case float64:
			text = strconv.FormatFloat(v, 'g', -1, 64)
		case int64:
			text = strconv.FormatFloat(float64(v), 'g', -1, 64)
		default:
			text = fmt.Sprint(v)
		}
		fmt.Fprintf(h, "%s=%d:%s\n", name, len(text), text)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// ProjectRecord extracts the id and state token of a record from its JSON form (a frame's
// "record" object or a REST list item).
func ProjectRecord(raw []byte) (string, RecordVersion, error) {
	var fields map[string]any
	if err := json.Unmarshal(raw, &fields); err != nil {
		return "", RecordVersion{}, err
	}
	id, _ := fields["id"].(string)
	updated, _ := fields["updated"].(string)
	if id == "" {
		return "", RecordVersion{}, errors.New("record without id")
	}
	return id, RecordVersion{Version: updated, Digest: RecordDigest(fields)}, nil
}
