package journeys

import (
	"github.com/AbdullahZaher/ruxbase/bench/soak/internal/recovery"
	"github.com/AbdullahZaher/ruxbase/bench/soak/internal/state"
)

// Test-only hooks for the external R03 positive-path integration test, which
// must import the verifier (the verifier imports this package).

type FormalStateForTest = formalSubscriberState

func NewFormalPoolForTest(src SSEEvidenceSource, identity state.SSERecoveryEvidenceIdentity, process string,
	record func(state.SSERecoveryEvidenceEvent) error) *SSEPool {
	return &SSEPool{formalSource: src, evidenceIdentity: identity, evidenceProcess: process, evidenceRecorder: record}
}

func NewFormalCaptureForTest(serverID, requested, committed string, frames []recovery.ClientFrame) *formalCapture {
	return &formalCapture{clientID: serverID, usedCursor: requested != "", requestedCursor: requested,
		committedCursor: committed, subscribed: true, frames: frames}
}

func (p *SSEPool) EndFormalConnectionForTest(idx int, user SyntheticUser, connectionID string, generation uint64,
	fc *formalCapture, st *FormalStateForTest) {
	p.formalConnectionEnded(idx, user, connectionID, generation, false, fc, st)
}
