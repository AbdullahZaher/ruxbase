package state

import (
	"bufio"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	SSERecoveryEvidenceMaxRecordBytes int64 = 16 * 1024
	// Sized for the documented 168h staging run at 12 subscribers and a 5-8m
	// planned reconnect TTL (~19k connections, ~96k-173k events for 5-9 events
	// per connection) with headroom; typical signed records are ~1 KB.
	SSERecoveryEvidenceMaxLedgerBytes int64 = 256 * 1024 * 1024
	SSERecoveryEvidenceMaxEvents      int64 = 250_000
	sseRecoveryEvidenceFilename             = "sse-recovery.jsonl"
)

// SSERecoveryEvidenceIdentity binds diagnostic events to exact campaign and binary provenance.
// SignerKeySHA256 is a public-key digest; it is safe to persist in evidence.
type SSERecoveryEvidenceIdentity struct {
	CampaignID       string `json:"campaignId"`
	AppRevision      string `json:"appRevision"`
	AppBinarySHA256  string `json:"appBinarySha256"`
	ToolRevision     string `json:"toolRevision"`
	ToolBinarySHA256 string `json:"toolBinarySha256"`
	SignerKeySHA256  string `json:"signerKeySha256"`
	// SchemaVersion is 0 for the diagnostic V1 ledger and 2 for the formal V2 schema.
	SchemaVersion int `json:"schemaVersion,omitempty"`
}

// SSERecoveryEvidenceEvent is a bounded, secret-free observation from one SSE subscriber generation.
type SSERecoveryEvidenceEvent struct {
	Version         int                         `json:"version"`
	Sequence        int64                       `json:"sequence"`
	EventType       string                      `json:"eventType"`
	AtUTC           string                      `json:"atUtc"`
	Identity        SSERecoveryEvidenceIdentity `json:"identity"`
	SubscriberID    string                      `json:"subscriberId"`
	PrincipalID     string                      `json:"principalId"`
	TenantID        string                      `json:"tenantId"`
	ProcessInstance string                      `json:"processInstance"`
	ConnectionID    string                      `json:"connectionId"`
	Generation      uint64                      `json:"generation"`
	Outcome         string                      `json:"outcome,omitempty"`
	FailureClass    string                      `json:"failureClass,omitempty"`
	BaselineSHA256  string                      `json:"baselineSha256,omitempty"`
	// V2 fields (all omitted by V1 events).
	InventorySHA256    string `json:"inventorySha256,omitempty"`
	ReplayWindows      int    `json:"replayWindows,omitempty"`
	ReplayFrames       int    `json:"replayFrames,omitempty"`
	UnexplainedMissing int    `json:"unexplainedMissing,omitempty"`
	// Connection-close gaps (frames queued but never written when a connection ended) and how
	// many a later connection's replay resolved with a client-confirmed exact event.
	ConnectionCloseGaps         int `json:"connectionCloseGaps,omitempty"`
	ConnectionCloseGapsResolved int `json:"connectionCloseGapsResolved,omitempty"`
	// process_started: binds a successor process to the exact ledger tail of its predecessor.
	PredecessorProcess  string `json:"predecessorProcess,omitempty"`
	PredecessorSeq      int64  `json:"predecessorSeq,omitempty"`
	PredecessorHash     string `json:"predecessorHash,omitempty"`
	RestoredStateSHA256 string `json:"restoredStateSha256,omitempty"`

	// History links preserve an invalidated interval; they are never replay credit.
	HistoryPredecessor  string `json:"historyPredecessor,omitempty"`
	HistoryCursorSHA256 string `json:"historyCursorSha256,omitempty"`
	// Binds the exact unresolved connection-close gap set of a planned close to
	// its invalidation link. It never resolves or credits the gap itself.
	HistoryGapSHA256 string `json:"historyGapSha256,omitempty"`
	// crash_receipt_reconstructed (DEV-only diagnostic): the number of required
	// journal rows covered by client receipts, or the first failed predicate.
	// Never replay credit.
	ReconstructedRows    int    `json:"reconstructedRows,omitempty"`
	ReconstructionReason string `json:"reconstructionReason,omitempty"`

	PreviousHash string `json:"previousHash,omitempty"`
	Hash         string `json:"hash"`
	Signature    string `json:"signature"`
}

const (
	SSERecoveryEvidenceConnectionAttempted = "connection_attempted"
	SSERecoveryEvidenceConnectionFailed    = "connection_failed"
	SSERecoveryEvidenceConnected           = "connected"
	SSERecoveryEvidenceReconnected         = "reconnected"
	SSERecoveryEvidenceSubscribed          = "subscribed"
	SSERecoveryEvidenceResyncRequired      = "resync_required"
	SSERecoveryEvidenceVerificationStarted = "verification_started"
	SSERecoveryEvidenceVerificationResult  = "verification_result"
	SSERecoveryEvidenceDisconnected        = "disconnected"
	SSERecoveryEvidenceCanceled            = "canceled"
	SSERecoveryEvidenceTimedOut            = "timed_out"
	SSERecoveryEvidenceUnresolved          = "unresolved"
	SSERecoveryEvidenceFinalized           = "finalized"

	// Evidence schema V2: positive, independently reconciled outcomes and process continuity.
	SSERecoveryEvidenceReplayReconciled   = "replay_reconciled"
	SSERecoveryEvidenceRecoveryVerified   = "recovery_verified"
	SSERecoveryEvidenceHistoryInvalidated = "history_invalidated"
	SSERecoveryEvidenceProcessStarted     = "process_started"
	// DEV-only diagnostic classification of a crashed connection's receipts.
	SSERecoveryEvidenceCrashReceiptReconstructed = "crash_receipt_reconstructed"

	// SSERecoveryEvidenceSchemaV2 is required by the formal qualification profile.
	SSERecoveryEvidenceSchemaV2 = 2
	// ProcessScopeID is the subscriber/principal/tenant/connection placeholder of process-level events.
	ProcessScopeID = "process"
)

// SSERecoveryEvidencePublicKeyHash returns the stable public identity of an Ed25519 key.
func SSERecoveryEvidencePublicKeyHash(publicKey ed25519.PublicKey) string {
	sum := sha256.Sum256(publicKey)
	return hex.EncodeToString(sum[:])
}

// AppendSSERecoveryEvidence durably appends one signed event and then advances its checkpoint anchor.
// A log/checkpoint split poisons this Store instance and is rejected on restart by anchor validation.
func (s *Store) AppendSSERecoveryEvidence(event SSERecoveryEvidenceEvent, privateKey ed25519.PrivateKey) error {
	if len(privateKey) != ed25519.PrivateKeySize {
		return errors.New("invalid SSE recovery evidence signing key")
	}
	publicKey := privateKey.Public().(ed25519.PublicKey)
	if event.Identity.SignerKeySHA256 != SSERecoveryEvidencePublicKeyHash(publicKey) {
		return errors.New("SSE recovery evidence signing key does not match identity")
	}
	event.Version = 1
	if err := validateSSERecoveryEvent(event, event.Identity); err != nil {
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sseEvidencePoisoned {
		return errors.New("SSE recovery evidence store is poisoned after a persistence failure")
	}
	if event.Identity.CampaignID != s.checkpoint.CampaignID {
		return errors.New("SSE recovery evidence campaign does not match checkpoint")
	}
	path := filepath.Join(s.dir, sseRecoveryEvidenceFilename)
	if !s.sseEvidenceInitialized {
		previous, err := readSSERecoveryEvidence(
			s.dir,
			event.Identity,
			publicKey,
			s.checkpoint.SSERecoveryEvidenceSeq,
			s.checkpoint.SSERecoveryEvidenceHash,
		)
		if err != nil {
			return fmt.Errorf("validate existing SSE recovery evidence: %w", err)
		}
		if int64(len(previous)) >= s.maxSSEEvidenceEvents() {
			return fmt.Errorf("SSE recovery evidence exceeds %d events", s.maxSSEEvidenceEvents())
		}
		if info, err := os.Stat(path); err == nil {
			s.sseEvidenceSize = info.Size()
		} else if !os.IsNotExist(err) {
			return fmt.Errorf("stat existing SSE recovery evidence: %w", err)
		}
		s.sseEvidenceIdentity = event.Identity
		s.sseEvidenceSequence = s.checkpoint.SSERecoveryEvidenceSeq
		s.sseEvidenceHash = s.checkpoint.SSERecoveryEvidenceHash
		s.sseEvidenceInitialized = true
	} else {
		if s.sseEvidenceIdentity != event.Identity {
			return errors.New("SSE recovery evidence identity changed within a store")
		}
		if s.checkpoint.SSERecoveryEvidenceSeq != s.sseEvidenceSequence ||
			s.checkpoint.SSERecoveryEvidenceHash != s.sseEvidenceHash {
			return errors.New("SSE recovery evidence checkpoint anchor changed outside this store")
		}
		if info, err := os.Stat(path); err == nil {
			if info.Size() != s.sseEvidenceSize {
				return errors.New("SSE recovery evidence changed outside this store")
			}
		} else if !os.IsNotExist(err) || s.sseEvidenceSize != 0 {
			return fmt.Errorf("stat existing SSE recovery evidence: %w", err)
		}
		if s.checkpoint.SSERecoveryEvidenceSeq >= s.maxSSEEvidenceEvents() {
			return fmt.Errorf("SSE recovery evidence exceeds %d events", s.maxSSEEvidenceEvents())
		}
	}
	if s.checkpoint.SSERecoveryEvidenceSeq >= s.maxSSEEvidenceEvents() {
		return fmt.Errorf("SSE recovery evidence exceeds %d events", s.maxSSEEvidenceEvents())
	}

	event.Sequence = s.checkpoint.SSERecoveryEvidenceSeq + 1
	event.PreviousHash = s.checkpoint.SSERecoveryEvidenceHash
	if event.AtUTC == "" {
		event.AtUTC = s.now().Format(time.RFC3339Nano)
	}
	if err := validateSSERecoveryEvent(event, event.Identity); err != nil {
		return err
	}
	unsigned, err := sseRecoveryEvidenceSigningBytes(event)
	if err != nil {
		return err
	}
	hash := sha256.Sum256(unsigned)
	event.Hash = hex.EncodeToString(hash[:])
	event.Signature = hex.EncodeToString(ed25519.Sign(privateKey, hash[:]))
	raw, err := json.Marshal(event)
	if err != nil {
		return err
	}
	if int64(len(raw))+1 > SSERecoveryEvidenceMaxRecordBytes {
		return fmt.Errorf("SSE recovery evidence record exceeds %d bytes", SSERecoveryEvidenceMaxRecordBytes)
	}
	info, err := os.Stat(path)
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("stat SSE recovery evidence: %w", err)
	}
	size := int64(0)
	if info != nil {
		size = info.Size()
	}
	if size+int64(len(raw))+1 > s.maxSSEEvidenceBytes() {
		return fmt.Errorf("SSE recovery evidence exceeds %d bytes", s.maxSSEEvidenceBytes())
	}

	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o640)
	if err != nil {
		return fmt.Errorf("open SSE recovery evidence: %w", err)
	}
	line := append(raw, '\n')
	n, writeErr := f.Write(line)
	if writeErr == nil && n != len(line) {
		writeErr = io.ErrShortWrite
	}
	if writeErr == nil {
		writeErr = f.Sync()
	}
	closeErr := f.Close()
	if writeErr != nil || closeErr != nil {
		s.sseEvidencePoisoned = true
		return fmt.Errorf("persist SSE recovery evidence: write=%v close=%v", writeErr, closeErr)
	}

	oldCheckpoint := s.checkpoint
	s.checkpoint.SSERecoveryEvidenceSeq = event.Sequence
	s.checkpoint.SSERecoveryEvidenceHash = event.Hash
	if err := s.saveLocked(); err != nil {
		s.checkpoint = oldCheckpoint
		s.sseEvidencePoisoned = true
		return fmt.Errorf("persist SSE recovery evidence checkpoint anchor: %w", err)
	}
	s.sseEvidenceSize += int64(len(line))
	s.sseEvidenceSequence = event.Sequence
	s.sseEvidenceHash = event.Hash
	return nil
}

func (s *Store) maxSSEEvidenceEvents() int64 {
	if s.sseEvidenceMaxEvents > 0 {
		return s.sseEvidenceMaxEvents
	}
	return SSERecoveryEvidenceMaxEvents
}

func (s *Store) maxSSEEvidenceBytes() int64 {
	if s.sseEvidenceMaxBytes > 0 {
		return s.sseEvidenceMaxBytes
	}
	return SSERecoveryEvidenceMaxLedgerBytes
}

// ReadSSERecoveryEvidence validates the complete signed event chain against the expected identity,
// externally trusted public key, and checkpoint anchor.
func ReadSSERecoveryEvidence(
	dir string,
	identity SSERecoveryEvidenceIdentity,
	publicKey ed25519.PublicKey,
	checkpointSequence int64,
	checkpointHash string,
) ([]SSERecoveryEvidenceEvent, error) {
	if len(publicKey) != ed25519.PublicKeySize {
		return nil, errors.New("invalid SSE recovery evidence public key")
	}
	if identity.SignerKeySHA256 != SSERecoveryEvidencePublicKeyHash(publicKey) {
		return nil, errors.New("trusted SSE recovery evidence key does not match expected identity")
	}
	return readSSERecoveryEvidence(dir, identity, publicKey, checkpointSequence, checkpointHash)
}

func readSSERecoveryEvidence(
	dir string,
	identity SSERecoveryEvidenceIdentity,
	publicKey ed25519.PublicKey,
	checkpointSequence int64,
	checkpointHash string,
) ([]SSERecoveryEvidenceEvent, error) {
	if checkpointSequence < 0 {
		return nil, errors.New("negative SSE recovery evidence checkpoint sequence")
	}
	if err := validateSSERecoveryIdentity(identity); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, sseRecoveryEvidenceFilename)
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) && checkpointSequence == 0 && checkpointHash == "" {
			return nil, nil
		}
		return nil, fmt.Errorf("open SSE recovery evidence: %w", err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("stat SSE recovery evidence: %w", err)
	}
	if info.Size() > SSERecoveryEvidenceMaxLedgerBytes {
		return nil, fmt.Errorf("SSE recovery evidence exceeds %d bytes", SSERecoveryEvidenceMaxLedgerBytes)
	}
	if info.Size() == 0 {
		if checkpointSequence != 0 || checkpointHash != "" {
			return nil, errors.New("empty SSE recovery evidence does not match checkpoint anchor")
		}
		return nil, nil
	}
	last := []byte{0}
	if _, err := f.ReadAt(last, info.Size()-1); err != nil {
		return nil, fmt.Errorf("read SSE recovery evidence terminator: %w", err)
	}
	if last[0] != '\n' {
		return nil, errors.New("truncated SSE recovery evidence: final record has no newline")
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}

	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 1024), int(SSERecoveryEvidenceMaxRecordBytes)+1)
	events := make([]SSERecoveryEvidenceEvent, 0, int(min(checkpointSequence, 1024)))
	var sequence int64
	previousHash := ""
	for scanner.Scan() {
		if int64(len(scanner.Bytes()))+1 > SSERecoveryEvidenceMaxRecordBytes {
			return nil, fmt.Errorf("SSE recovery evidence record exceeds %d bytes", SSERecoveryEvidenceMaxRecordBytes)
		}
		sequence++
		if sequence > SSERecoveryEvidenceMaxEvents {
			return nil, fmt.Errorf("SSE recovery evidence exceeds %d events", SSERecoveryEvidenceMaxEvents)
		}
		if len(scanner.Bytes()) == 0 {
			return nil, fmt.Errorf("empty SSE recovery evidence record at sequence %d", sequence)
		}
		var event SSERecoveryEvidenceEvent
		decoder := json.NewDecoder(strings.NewReader(string(scanner.Bytes())))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&event); err != nil {
			return nil, fmt.Errorf("decode SSE recovery evidence sequence %d: %w", sequence, err)
		}
		if err := decoder.Decode(new(any)); err != io.EOF {
			return nil, fmt.Errorf("SSE recovery evidence sequence %d contains trailing data", sequence)
		}
		if event.Sequence != sequence {
			return nil, fmt.Errorf("SSE recovery evidence sequence mismatch: got %d want %d", event.Sequence, sequence)
		}
		if event.PreviousHash != previousHash {
			return nil, fmt.Errorf("SSE recovery evidence previous hash mismatch at sequence %d", sequence)
		}
		if err := validateSSERecoveryEvent(event, identity); err != nil {
			return nil, fmt.Errorf("invalid SSE recovery evidence sequence %d: %w", sequence, err)
		}
		unsigned, err := sseRecoveryEvidenceSigningBytes(event)
		if err != nil {
			return nil, err
		}
		hash := sha256.Sum256(unsigned)
		if event.Hash != hex.EncodeToString(hash[:]) {
			return nil, fmt.Errorf("SSE recovery evidence hash mismatch at sequence %d", sequence)
		}
		signature, err := hex.DecodeString(event.Signature)
		if err != nil || !ed25519.Verify(publicKey, hash[:], signature) {
			return nil, fmt.Errorf("SSE recovery evidence signature invalid at sequence %d", sequence)
		}
		previousHash = event.Hash
		events = append(events, event)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("scan SSE recovery evidence: %w", err)
	}
	if sequence != checkpointSequence || previousHash != checkpointHash {
		return nil, fmt.Errorf(
			"SSE recovery evidence checkpoint anchor mismatch: ledger=(%d,%q) checkpoint=(%d,%q)",
			sequence,
			previousHash,
			checkpointSequence,
			checkpointHash,
		)
	}
	return events, nil
}

func validateSSERecoveryEvent(event SSERecoveryEvidenceEvent, expected SSERecoveryEvidenceIdentity) error {
	if event.Version != 1 {
		return fmt.Errorf("unsupported SSE recovery evidence version %d", event.Version)
	}
	if err := validateSSERecoveryIdentity(event.Identity); err != nil {
		return err
	}
	if event.Identity != expected {
		return errors.New("SSE recovery evidence identity mismatch")
	}
	switch event.EventType {
	case SSERecoveryEvidenceConnectionAttempted,
		SSERecoveryEvidenceConnectionFailed,
		SSERecoveryEvidenceConnected,
		SSERecoveryEvidenceReconnected,
		SSERecoveryEvidenceSubscribed,
		SSERecoveryEvidenceResyncRequired,
		SSERecoveryEvidenceVerificationStarted,
		SSERecoveryEvidenceVerificationResult,
		SSERecoveryEvidenceDisconnected,
		SSERecoveryEvidenceCanceled,
		SSERecoveryEvidenceTimedOut,
		SSERecoveryEvidenceUnresolved,
		SSERecoveryEvidenceFinalized:
	case SSERecoveryEvidenceReplayReconciled, SSERecoveryEvidenceRecoveryVerified, SSERecoveryEvidenceProcessStarted, SSERecoveryEvidenceHistoryInvalidated,
		SSERecoveryEvidenceCrashReceiptReconstructed:
		if event.Identity.SchemaVersion != SSERecoveryEvidenceSchemaV2 {
			return fmt.Errorf("event %q requires evidence schema V2", event.EventType)
		}
	default:
		return fmt.Errorf("unknown SSE recovery evidence event type %q", event.EventType)
	}
	for name, value := range map[string]string{
		"subscriberId":    event.SubscriberID,
		"principalId":     event.PrincipalID,
		"tenantId":        event.TenantID,
		"processInstance": event.ProcessInstance,
		"connectionId":    event.ConnectionID,
	} {
		if value == "" || len(value) > 256 || strings.ContainsAny(value, "\r\n\x00") {
			return fmt.Errorf("invalid SSE recovery evidence %s", name)
		}
	}
	if event.AtUTC != "" {
		if _, err := time.Parse(time.RFC3339Nano, event.AtUTC); err != nil {
			return fmt.Errorf("invalid SSE recovery evidence timestamp: %w", err)
		}
	}
	switch event.Outcome {
	case "", "ok", "failed", "canceled", "timeout", "unresolved",
		// V2 outcomes
		"complete", "gap", "ambiguous", "violation", "verified", "continuity_verified", "continuity_unverified",
		"candidate":
	default:
		return errors.New("invalid SSE recovery evidence outcome")
	}
	switch event.FailureClass {
	case "", "transport", "authorization", "baseline_mismatch", "canceled", "timeout", "persistence", "other":
	default:
		return errors.New("invalid SSE recovery evidence failure class")
	}
	if event.Sequence < 0 {
		return errors.New("negative SSE recovery evidence sequence")
	}
	if event.EventType == SSERecoveryEvidenceResyncRequired && event.Generation == 0 {
		return errors.New("resync event requires a nonzero generation")
	}
	if event.BaselineSHA256 != "" && !isHexDigest(event.BaselineSHA256, 32) {
		return errors.New("invalid SSE recovery baseline digest")
	}
	for _, d := range []string{event.InventorySHA256, event.PredecessorHash, event.RestoredStateSHA256, event.HistoryCursorSHA256, event.HistoryGapSHA256} {
		if d != "" && !isHexDigest(d, 32) {
			return errors.New("invalid SSE recovery V2 digest")
		}
	}
	if event.ReplayWindows < 0 || event.ReplayFrames < 0 || event.UnexplainedMissing < 0 || event.PredecessorSeq < 0 ||
		event.ConnectionCloseGaps < 0 || event.ConnectionCloseGapsResolved < 0 || event.ConnectionCloseGapsResolved > event.ConnectionCloseGaps {
		return errors.New("invalid SSE recovery V2 counter")
	}
	crash := event.EventType == SSERecoveryEvidenceCrashReceiptReconstructed
	if (event.ReconstructedRows != 0 || event.ReconstructionReason != "" || event.Outcome == "candidate") && !crash {
		return errors.New("crash reconstruction fields are only valid on a crash reconstruction")
	}
	if event.HistoryPredecessor != "" && event.EventType != SSERecoveryEvidenceHistoryInvalidated && !crash {
		return errors.New("history predecessor is only valid on an invalidation")
	}
	if event.HistoryCursorSHA256 != "" && event.EventType != SSERecoveryEvidenceReplayReconciled && event.EventType != SSERecoveryEvidenceHistoryInvalidated && !crash {
		return errors.New("history cursor digest is not valid for this event")
	}
	if event.HistoryGapSHA256 != "" && (event.HistoryCursorSHA256 == "" ||
		(event.EventType != SSERecoveryEvidenceReplayReconciled && event.EventType != SSERecoveryEvidenceHistoryInvalidated)) {
		return errors.New("history gap digest is not valid for this event")
	}
	switch event.EventType {
	case SSERecoveryEvidenceReplayReconciled:
		if event.HistoryGapSHA256 != "" {
			// A planned-close report whose only loss is its unresolved trailing close gaps.
			if event.Outcome != "gap" || event.ConnectionCloseGaps < 1 || event.ConnectionCloseGapsResolved != 0 || event.UnexplainedMissing != event.ConnectionCloseGaps {
				return errors.New("history gap digest may mark only an unresolved planned-close gap report")
			}
		} else if event.HistoryCursorSHA256 != "" && (event.Outcome != "ambiguous" || event.UnexplainedMissing != 1 || event.ReplayWindows != 0 || event.ReplayFrames != 0 || event.ConnectionCloseGaps != 0) {
			return errors.New("history cursor may mark only an unavailable-observation report")
		}
		if event.InventorySHA256 == "" || (event.Outcome != "complete" && event.Outcome != "gap" && event.Outcome != "ambiguous" && event.Outcome != "violation") {
			return errors.New("replay_reconciled requires an inventory digest and a reconciliation outcome")
		}
	case SSERecoveryEvidenceHistoryInvalidated:
		if event.Generation == 0 || event.Outcome != "unresolved" || event.HistoryPredecessor == "" || len(event.HistoryPredecessor) > 256 || strings.ContainsAny(event.HistoryPredecessor, "\r\n\x00") || event.HistoryPredecessor == event.ConnectionID || event.HistoryCursorSHA256 == "" || event.InventorySHA256 != "" || event.BaselineSHA256 != "" || event.ReplayWindows != 0 || event.ReplayFrames != 0 || event.UnexplainedMissing != 0 || event.ConnectionCloseGaps != 0 {
			return errors.New("invalid history invalidation link")
		}
	case SSERecoveryEvidenceCrashReceiptReconstructed:
		if err := validateCrashReconstruction(event); err != nil {
			return err
		}
	case SSERecoveryEvidenceRecoveryVerified:
		if event.Generation == 0 || (event.Outcome != "verified" && event.Outcome != "unresolved" && event.Outcome != "ambiguous") ||
			(event.Outcome == "verified") != (event.BaselineSHA256 != "") {
			return errors.New("recovery_verified requires a generation, an outcome and a digest exactly when verified")
		}
	case SSERecoveryEvidenceProcessStarted:
		if event.Outcome != "continuity_verified" && event.Outcome != "continuity_unverified" {
			return errors.New("process_started requires a continuity outcome")
		}
		if event.Outcome == "continuity_verified" && (event.PredecessorProcess == "" || event.PredecessorSeq <= 0 || event.PredecessorHash == "" || event.RestoredStateSHA256 == "") {
			return errors.New("verified continuity must name the predecessor tail and the restored state digest")
		}
	}
	return nil
}

func validateSSERecoveryIdentity(identity SSERecoveryEvidenceIdentity) error {
	if identity.CampaignID == "" || len(identity.CampaignID) > 128 ||
		identity.AppRevision == "" || identity.ToolRevision == "" {
		return errors.New("incomplete SSE recovery evidence identity")
	}
	if !isGitRevision(identity.AppRevision) || !isGitRevision(identity.ToolRevision) {
		return errors.New("invalid SSE recovery evidence revision")
	}
	if !isHexDigest(identity.AppBinarySHA256, 32) ||
		!isHexDigest(identity.ToolBinarySHA256, 32) ||
		!isHexDigest(identity.SignerKeySHA256, 32) {
		return errors.New("invalid SSE recovery evidence SHA-256 identity")
	}
	return nil
}

func isGitRevision(value string) bool {
	return (len(value) == 40 || len(value) == 64) && isHex(value)
}

func isHexDigest(value string, bytes int) bool {
	return len(value) == bytes*2 && isHex(value)
}

func isHex(value string) bool {
	_, err := hex.DecodeString(value)
	return err == nil
}

func sseRecoveryEvidenceSigningBytes(event SSERecoveryEvidenceEvent) ([]byte, error) {
	event.Hash = ""
	event.Signature = ""
	return json.Marshal(event)
}

var crashReconstructionReasons = map[string]bool{
	"independent_inputs": true, "predecessor_report": true, "scope": true, "cursor": true, "successor": true,
	"bounds": true, "receipts": true, "coverage": true, "no_obligation": true,
}

// A crash reconstruction names a different predecessor and carries no replay,
// recovery or gap counters. A candidate binds the signed cursor digest, the
// coverage inventory and a positive row count; an unresolved outcome names
// its first failed predicate and nothing else.
func validateCrashReconstruction(event SSERecoveryEvidenceEvent) error {
	if event.HistoryPredecessor == "" || len(event.HistoryPredecessor) > 256 || strings.ContainsAny(event.HistoryPredecessor, "\r\n\x00") ||
		event.HistoryPredecessor == event.ConnectionID || event.BaselineSHA256 != "" || event.HistoryGapSHA256 != "" ||
		event.ReplayWindows != 0 || event.ReplayFrames != 0 || event.UnexplainedMissing != 0 ||
		event.ConnectionCloseGaps != 0 || event.ConnectionCloseGapsResolved != 0 || event.ReconstructedRows < 0 {
		return errors.New("invalid crash receipt reconstruction")
	}
	switch event.Outcome {
	case "candidate":
		if event.HistoryCursorSHA256 == "" || event.InventorySHA256 == "" || event.ReconstructedRows < 1 || event.ReconstructionReason != "" {
			return errors.New("crash reconstruction candidate requires cursor and inventory digests and covered rows")
		}
	case "unresolved":
		if !crashReconstructionReasons[event.ReconstructionReason] || event.ReconstructedRows != 0 || event.InventorySHA256 != "" {
			return errors.New("unresolved crash reconstruction requires exactly one known reason")
		}
	default:
		return errors.New("crash reconstruction outcome must be candidate or unresolved")
	}
	return nil
}
