package state

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
)

// FormalRealtimeProfileID identifies the approved formal realtime qualification profile.
const FormalRealtimeProfileID = "W11-05-FORMAL-REALTIME-V1"

// Required evaluation dimensions of the formal profile. A qualifying verdict must show that each
// one was actually evaluated (not merely absent from the failure list).
const (
	DimSSECoverage      = "sse_coverage"
	DimReplayEvidence   = "replay_evidence"
	DimRecoveryEvidence = "recovery_evidence"
	DimSignedLedger     = "signed_ledger_v2"
)

// QualificationProfile is the single authoritative statement of what a formal qualifying campaign
// must evidence. It is compiled into the tool; it is NOT read from the evidence directory, so editing
// a checkpoint or manifest cannot weaken it. Thresholds, workloads and durations are not restated
// here: they remain the approved values enforced by the verifier and are unchanged.
type QualificationProfile struct {
	ID                    string   `json:"id"`
	Version               int      `json:"version"`
	EvidenceSchemaVersion int      `json:"evidenceSchemaVersion"`
	Dimensions            []string `json:"dimensions"`
}

// FormalRealtimeProfile returns the approved profile.
func FormalRealtimeProfile() QualificationProfile {
	return QualificationProfile{
		ID: FormalRealtimeProfileID, Version: 1, EvidenceSchemaVersion: SSERecoveryEvidenceSchemaV2,
		Dimensions: []string{DimSSECoverage, DimReplayEvidence, DimRecoveryEvidence, DimSignedLedger},
	}
}

// Digest is the SHA-256 of the canonical profile encoding.
func (p QualificationProfile) Digest() string {
	raw, _ := json.Marshal(p)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// BoundProfile is the binding recorded in the candidate manifest and the checkpoint.
type BoundProfile struct {
	ID     string `json:"qualificationProfileId,omitempty"`
	SHA256 string `json:"qualificationProfileSha256,omitempty"`
}

// CurrentProfileBinding returns the binding of the profile compiled into this tool.
func CurrentProfileBinding() BoundProfile {
	p := FormalRealtimeProfile()
	return BoundProfile{ID: p.ID, SHA256: p.Digest()}
}
