package state

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func testSSERecoveryIdentity(t *testing.T, campaignID string, publicKey ed25519.PublicKey) SSERecoveryEvidenceIdentity {
	t.Helper()
	return SSERecoveryEvidenceIdentity{
		CampaignID:       campaignID,
		AppRevision:      strings.Repeat("a", 40),
		AppBinarySHA256:  strings.Repeat("b", 64),
		ToolRevision:     strings.Repeat("c", 40),
		ToolBinarySHA256: strings.Repeat("d", 64),
		SignerKeySHA256:  SSERecoveryEvidencePublicKeyHash(publicKey),
	}
}

func testSSERecoveryEvent(identity SSERecoveryEvidenceIdentity) SSERecoveryEvidenceEvent {
	return SSERecoveryEvidenceEvent{
		EventType:       SSERecoveryEvidenceConnected,
		Identity:        identity,
		SubscriberID:    "subscriber-0",
		PrincipalID:     "usr000000000001",
		TenantID:        "ten000000000001",
		ProcessInstance: "process-1",
		ConnectionID:    "connection-1",
		Generation:      0,
	}
}

func TestSSERecoveryEvidenceAppendReadAndRestart(t *testing.T) {
	dir := t.TempDir()
	const campaignID = "SSE-EVIDENCE-TEST"
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	identity := testSSERecoveryIdentity(t, campaignID, publicKey)
	store, err := Open(dir, campaignID, "pilot", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "sse-recovery.jsonl")); !os.IsNotExist(err) {
		t.Fatalf("default-off state created an SSE ledger: stat err=%v", err)
	}

	first := testSSERecoveryEvent(identity)
	if err := store.AppendSSERecoveryEvidence(first, privateKey); err != nil {
		t.Fatalf("append first signed event: %v", err)
	}
	first = testSSERecoveryEvent(identity)
	first.EventType = SSERecoveryEvidenceResyncRequired
	first.Generation = 1
	if err := store.AppendSSERecoveryEvidence(first, privateKey); err != nil {
		t.Fatalf("append second signed event: %v", err)
	}

	cp := store.Snapshot()
	events, err := ReadSSERecoveryEvidence(dir, identity, publicKey, cp.SSERecoveryEvidenceSeq, cp.SSERecoveryEvidenceHash)
	if err != nil {
		t.Fatalf("read signed event chain: %v", err)
	}
	if len(events) != 2 || events[0].Sequence != 1 || events[1].Sequence != 2 ||
		events[0].PreviousHash != "" || events[1].PreviousHash != events[0].Hash {
		t.Fatalf("unexpected event chain: %+v", events)
	}

	restarted, err := Open(dir, campaignID, "pilot", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	third := testSSERecoveryEvent(identity)
	third.EventType = SSERecoveryEvidenceDisconnected
	third.Generation = 1
	third.ProcessInstance = "process-2"
	third.ConnectionID = "connection-2"
	if err := restarted.AppendSSERecoveryEvidence(third, privateKey); err != nil {
		t.Fatalf("continue signed chain after restart: %v", err)
	}
	cp = restarted.Snapshot()
	events, err = ReadSSERecoveryEvidence(dir, identity, publicKey, cp.SSERecoveryEvidenceSeq, cp.SSERecoveryEvidenceHash)
	if err != nil || len(events) != 3 || events[2].Sequence != 3 {
		t.Fatalf("restart continuation failed: events=%d err=%v", len(events), err)
	}
}

func TestSSERecoveryEvidenceRejectsTamperingAndScopeMismatch(t *testing.T) {
	dir := t.TempDir()
	const campaignID = "SSE-EVIDENCE-TAMPER"
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	identity := testSSERecoveryIdentity(t, campaignID, publicKey)
	store, err := Open(dir, campaignID, "pilot", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AppendSSERecoveryEvidence(testSSERecoveryEvent(identity), privateKey); err != nil {
		t.Fatal(err)
	}
	cp := store.Snapshot()

	path := filepath.Join(dir, "sse-recovery.jsonl")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var event SSERecoveryEvidenceEvent
	if err := json.Unmarshal(raw[:len(raw)-1], &event); err != nil {
		t.Fatal(err)
	}
	event.TenantID = "ten000000000002"
	tampered, err := json.Marshal(event)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(tampered, '\n'), 0o640); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadSSERecoveryEvidence(dir, identity, publicKey, cp.SSERecoveryEvidenceSeq, cp.SSERecoveryEvidenceHash); err == nil {
		t.Fatal("tampered event was accepted")
	}
	if err := os.WriteFile(path, raw, 0o640); err != nil {
		t.Fatal(err)
	}

	wrongScope := identity
	wrongScope.CampaignID = "OTHER-CAMPAIGN"
	if _, err := ReadSSERecoveryEvidence(dir, wrongScope, publicKey, cp.SSERecoveryEvidenceSeq, cp.SSERecoveryEvidenceHash); err == nil {
		t.Fatal("cross-campaign evidence was accepted")
	}
	if _, err := ReadSSERecoveryEvidence(dir, identity, publicKey, cp.SSERecoveryEvidenceSeq+1, cp.SSERecoveryEvidenceHash); err == nil {
		t.Fatal("checkpoint sequence mismatch was accepted")
	}
}

func TestSSERecoveryEvidenceRejectsFreeFormOutcomeAndFailure(t *testing.T) {
	dir := t.TempDir()
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	identity := testSSERecoveryIdentity(t, "SSE-EVIDENCE-NO-SECRETS", publicKey)
	store, err := Open(dir, identity.CampaignID, "pilot", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	event := testSSERecoveryEvent(identity)
	event.Outcome = "token=do-not-persist"
	if err := store.AppendSSERecoveryEvidence(event, privateKey); err == nil {
		t.Fatal("free-form outcome was accepted")
	}
	event = testSSERecoveryEvent(identity)
	event.FailureClass = "password=do-not-persist"
	if err := store.AppendSSERecoveryEvidence(event, privateKey); err == nil {
		t.Fatal("free-form failure class was accepted")
	}
	if got := store.Snapshot().SSERecoveryEvidenceSeq; got != 0 {
		t.Fatalf("invalid events advanced checkpoint anchor: %d", got)
	}
}

func TestSSERecoveryEvidenceRequiresVersionOne(t *testing.T) {
	dir := t.TempDir()
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	identity := testSSERecoveryIdentity(t, "SSE-EVIDENCE-VERSION", publicKey)
	store, err := Open(dir, identity.CampaignID, "pilot", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	// Append overwrites the version, so exercise validation directly.
	event := testSSERecoveryEvent(identity)
	event.Version = 0
	if err := validateSSERecoveryEvent(event, identity); err == nil {
		t.Fatal("version 0 event was accepted")
	}
	event.Version = 1
	if err := validateSSERecoveryEvent(event, identity); err != nil {
		t.Fatalf("version 1 event was rejected: %v", err)
	}
	if err := store.AppendSSERecoveryEvidence(testSSERecoveryEvent(identity), privateKey); err != nil {
		t.Fatal(err)
	}
}

func TestSSERecoveryEvidenceRejectsTruncatedAndOversizedLedgers(t *testing.T) {
	dir := t.TempDir()
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	identity := testSSERecoveryIdentity(t, "SSE-EVIDENCE-LIMITS", publicKey)
	store, err := Open(dir, identity.CampaignID, "pilot", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AppendSSERecoveryEvidence(testSSERecoveryEvent(identity), privateKey); err != nil {
		t.Fatal(err)
	}
	cp := store.Snapshot()
	path := filepath.Join(dir, "sse-recovery.jsonl")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw[:len(raw)-1], 0o640); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadSSERecoveryEvidence(dir, identity, publicKey, cp.SSERecoveryEvidenceSeq, cp.SSERecoveryEvidenceHash); err == nil {
		t.Fatal("truncated final record was accepted")
	}
	if err := os.WriteFile(path, []byte(strings.Repeat("x", int(SSERecoveryEvidenceMaxRecordBytes)+1)+"\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadSSERecoveryEvidence(dir, identity, publicKey, 0, ""); err == nil {
		t.Fatal("oversized record was accepted")
	}
}

func TestSSERecoveryEvidenceAppendFailureAndCheckpointFailureFailClosed(t *testing.T) {
	dir := t.TempDir()
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	identity := testSSERecoveryIdentity(t, "SSE-EVIDENCE-FAILURE", publicKey)
	store, err := Open(dir, identity.CampaignID, "pilot", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "sse-recovery.jsonl")
	if err := os.Mkdir(path, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := store.AppendSSERecoveryEvidence(testSSERecoveryEvent(identity), privateKey); err == nil {
		t.Fatal("append to directory unexpectedly succeeded")
	}
	_ = os.Remove(path)

	if err := store.AppendSSERecoveryEvidence(testSSERecoveryEvent(identity), privateKey); err != nil {
		t.Fatalf("append after recoverable pre-write error: %v", err)
	}
	checkpointPath := filepath.Join(dir, "state.json")
	if err := os.Rename(checkpointPath, checkpointPath+".saved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(checkpointPath, 0o750); err != nil {
		t.Fatal(err)
	}
	next := testSSERecoveryEvent(identity)
	next.EventType = SSERecoveryEvidenceDisconnected
	if err := store.AppendSSERecoveryEvidence(next, privateKey); err == nil {
		t.Fatal("checkpoint anchor failure unexpectedly succeeded")
	}
	if err := store.AppendSSERecoveryEvidence(next, privateKey); err == nil {
		t.Fatal("poisoned evidence store accepted another append")
	}
}

func TestSSERecoveryEvidenceEnforcesCountAndByteBounds(t *testing.T) {
	dir := t.TempDir()
	publicKey, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	identity := testSSERecoveryIdentity(t, "SSE-EVIDENCE-BOUND", publicKey)
	path := filepath.Join(dir, "sse-recovery.jsonl")

	if err := os.WriteFile(path, []byte(strings.Repeat("\n", int(SSERecoveryEvidenceMaxEvents)+1)), 0o640); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadSSERecoveryEvidence(dir, identity, publicKey, 0, ""); err == nil {
		t.Fatal("event count over the bound was accepted")
	}
	if err := os.Truncate(path, 0); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(path, SSERecoveryEvidenceMaxLedgerBytes+1); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadSSERecoveryEvidence(dir, identity, publicKey, 0, ""); err == nil {
		t.Fatal("ledger size over the bound was accepted")
	}
}
