package state

// Durable recovery state and process-continuity binding (evidence schema V2).
//
// The state file lets a restarted process resume replay cursors and know which recovery
// generations were outstanding. It is NOT evidence: it is accepted only if its anchor is an
// ancestor of the verified signed ledger and its own digest is intact. Restoration never
// manufactures completion or finalization for an earlier process; the successor records
// its own signed process_started event naming the predecessor's exact ledger tail.

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
)

func bytesReader(b []byte) *bytes.Reader { return bytes.NewReader(b) }

const sseRecoveryStateFilename = "sse-recovery-state.json"

// SSERecoverySubscriberState is one subscriber's restorable recovery state.
type SSERecoverySubscriberState struct {
	SubscriberID           string   `json:"subscriberId"`
	PrincipalID            string   `json:"principalId"`
	TenantID               string   `json:"tenantId"`
	LastEventID            string   `json:"lastEventId,omitempty"` // replay cursor of the last client-confirmed frame
	HighestGeneration      uint64   `json:"highestGeneration"`
	OutstandingGenerations []uint64 `json:"outstandingGenerations,omitempty"`
}

// SSERecoveryState is the persisted state of one process at one ledger anchor.
type SSERecoveryState struct {
	Version         int                          `json:"version"`
	CampaignID      string                       `json:"campaignId"`
	ProcessInstance string                       `json:"processInstance"`
	LedgerSeq       int64                        `json:"ledgerSeq"`
	LedgerHash      string                       `json:"ledgerHash"`
	Subscribers     []SSERecoverySubscriberState `json:"subscribers"`
	SHA256          string                       `json:"sha256"`
}

func (st SSERecoveryState) digest() string {
	st.SHA256 = ""
	sort.Slice(st.Subscribers, func(i, j int) bool { return st.Subscribers[i].SubscriberID < st.Subscribers[j].SubscriberID })
	raw, _ := json.Marshal(st)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// WriteSSERecoveryState atomically persists st (temp file, fsync, rename, directory fsync).
func WriteSSERecoveryState(dir string, st SSERecoveryState) error {
	st.Version = 1
	sort.Slice(st.Subscribers, func(i, j int) bool { return st.Subscribers[i].SubscriberID < st.Subscribers[j].SubscriberID })
	st.SHA256 = st.digest()
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, sseRecoveryStateFilename+".tmp*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(raw); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), filepath.Join(dir, sseRecoveryStateFilename)); err != nil {
		return err
	}
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}

// ReadSSERecoveryState reads and integrity-checks the persisted state.
func ReadSSERecoveryState(dir string) (SSERecoveryState, error) {
	raw, err := os.ReadFile(filepath.Join(dir, sseRecoveryStateFilename))
	if err != nil {
		return SSERecoveryState{}, fmt.Errorf("read recovery state: %w", err)
	}
	var st SSERecoveryState
	dec := json.NewDecoder(bytesReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&st); err != nil {
		return SSERecoveryState{}, fmt.Errorf("decode recovery state: %w", err)
	}
	if st.Version != 1 || st.SHA256 == "" || st.SHA256 != st.digest() {
		return SSERecoveryState{}, errors.New("recovery state digest mismatch")
	}
	seen := map[string]bool{}
	for _, sub := range st.Subscribers {
		if sub.SubscriberID == "" || seen[sub.SubscriberID] {
			return SSERecoveryState{}, errors.New("recovery state has a missing or duplicate subscriber")
		}
		seen[sub.SubscriberID] = true
	}
	return st, nil
}

// VerifyRestoredSSERecoveryState accepts st only if it belongs to the campaign and its anchor is
// an ancestor of the verified ledger (a stale state is safe; a state from the future is a rewind).
func VerifyRestoredSSERecoveryState(st SSERecoveryState, campaignID string, events []SSERecoveryEvidenceEvent) error {
	switch {
	case st.CampaignID != campaignID:
		return errors.New("recovery state belongs to a different campaign")
	case st.LedgerSeq < 1 || st.LedgerSeq > int64(len(events)):
		return fmt.Errorf("recovery state anchor %d is outside the verified ledger (%d events): rewound or foreign state", st.LedgerSeq, len(events))
	case events[st.LedgerSeq-1].Hash != st.LedgerHash:
		return errors.New("recovery state anchor does not match the verified ledger")
	}
	return nil
}

// StartSSERecoveryProcess records this process's continuity with the existing ledger. For the
// first process of a campaign (empty ledger) it records nothing and returns a nil state. Otherwise
// it validates the ledger and the persisted state and appends a signed process_started event:
// "continuity_verified" naming the predecessor's exact tail, or "continuity_unverified" when the
// state is missing, corrupt, foreign or rewound. An unverified restart is never repaired here;
// the reconciler fails the evidence closed.
func (s *Store) StartSSERecoveryProcess(identity SSERecoveryEvidenceIdentity, processInstance string, privateKey ed25519.PrivateKey) (*SSERecoveryState, string, error) {
	cp := s.Snapshot()
	if cp.SSERecoveryEvidenceSeq == 0 {
		return nil, "first_process", nil
	}
	publicKey := privateKey.Public().(ed25519.PublicKey)
	events, err := ReadSSERecoveryEvidence(s.dir, identity, publicKey, cp.SSERecoveryEvidenceSeq, cp.SSERecoveryEvidenceHash)
	if err != nil {
		return nil, "", fmt.Errorf("existing ledger is invalid; restart cannot be recorded: %w", err)
	}
	tail := events[len(events)-1]
	if tail.ProcessInstance == processInstance {
		return nil, "", errors.New("process instance already present in the ledger")
	}
	event := SSERecoveryEvidenceEvent{
		EventType: SSERecoveryEvidenceProcessStarted, Identity: identity, SubscriberID: ProcessScopeID,
		PrincipalID: ProcessScopeID, TenantID: ProcessScopeID, ProcessInstance: processInstance, ConnectionID: ProcessScopeID,
		Outcome: "continuity_unverified",
	}
	st, rerr := ReadSSERecoveryState(s.dir)
	if rerr == nil {
		rerr = VerifyRestoredSSERecoveryState(st, identity.CampaignID, events)
	}
	var restored *SSERecoveryState
	if rerr == nil {
		event.Outcome = "continuity_verified"
		event.PredecessorProcess, event.PredecessorSeq, event.PredecessorHash = tail.ProcessInstance, tail.Sequence, tail.Hash
		event.RestoredStateSHA256 = st.SHA256
		restored = &st
	}
	if err := s.AppendSSERecoveryEvidence(event, privateKey); err != nil {
		return nil, "", err
	}
	return restored, event.Outcome, nil
}
