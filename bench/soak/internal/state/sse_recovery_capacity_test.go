package state

import (
	"bufio"
	"crypto/ed25519"
	"crypto/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// worstRealisticSSERecoveryEvent returns the largest event shapes the SSEPool emits:
// 15-character record IDs, "process-"+32 hex, 32 hex connection IDs, a baseline digest
// and a sub-second timestamp.
func worstRealisticSSERecoveryEvent(identity SSERecoveryEvidenceIdentity, eventType string, generation uint64) SSERecoveryEvidenceEvent {
	e := SSERecoveryEvidenceEvent{
		EventType:       eventType,
		Identity:        identity,
		SubscriberID:    "subscriber-11",
		PrincipalID:     "usr000000000001",
		TenantID:        "ten000000000001",
		ProcessInstance: "process-" + strings.Repeat("a", 32),
		ConnectionID:    strings.Repeat("c", 32),
		Generation:      generation,
		AtUTC:           "2026-12-01T00:00:00.123456789Z",
	}
	switch eventType {
	case SSERecoveryEvidenceVerificationResult:
		e.Outcome, e.BaselineSHA256 = "ok", strings.Repeat("e", 64)
	case SSERecoveryEvidenceUnresolved:
		e.Outcome = "unresolved"
	case SSERecoveryEvidenceFinalized:
		e.Outcome = "ok"
	case SSERecoveryEvidenceTimedOut:
		e.Outcome, e.FailureClass = "timeout", "timeout"
	}
	return e
}

// TestSSERecoveryEvidenceCapacityCoversApprovedWorkload derives the ledger budget from the
// actual reconnect schedule (12 subscribers, 5m base TTL staggered by idx%4 * TTL/5, 168h)
// and measured signed record sizes, assuming the worst per-connection lifecycle: every
// connection is resynchronized and diagnostically verified.
func TestSSERecoveryEvidenceCapacityCoversApprovedWorkload(t *testing.T) {
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	identity := testSSERecoveryIdentity(t, "W11-05-168H-20261201T000000Z", publicKey)
	store, err := Open(t.TempDir(), identity.CampaignID, "soak", 168*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	// The worst realistic connection cycle: 9 events; plus finalization.
	cycle := []string{
		SSERecoveryEvidenceConnectionAttempted, SSERecoveryEvidenceConnected, SSERecoveryEvidenceSubscribed,
		SSERecoveryEvidenceResyncRequired, SSERecoveryEvidenceVerificationStarted, SSERecoveryEvidenceVerificationResult,
		SSERecoveryEvidenceTimedOut, SSERecoveryEvidenceUnresolved, SSERecoveryEvidenceDisconnected,
	}
	var maxRecord int64
	for i, typ := range append(cycle, SSERecoveryEvidenceFinalized) {
		if err := store.AppendSSERecoveryEvidence(worstRealisticSSERecoveryEvent(identity, typ, 1), privateKey); err != nil {
			t.Fatalf("append %s (%d): %v", typ, i, err)
		}
	}
	f, err := os.Open(filepath.Join(store.dir, sseRecoveryEvidenceFilename))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1024), int(SSERecoveryEvidenceMaxRecordBytes)+1)
	for sc.Scan() {
		maxRecord = max(maxRecord, int64(len(sc.Bytes()))+1)
	}

	const horizon = 168 * time.Hour
	base := 5 * time.Minute
	var cycles int64
	for idx := range 12 {
		ttl := base + time.Duration(idx%4)*(base/5)
		cycles += int64(horizon / ttl)
	}
	events := cycles*int64(len(cycle)) + 12*2 // final unresolved/finalized per subscriber
	bytes := events * maxRecord
	t.Logf("cycles=%d events=%d (cap %d) maxRecord=%dB bytes=%d (cap %d)", cycles, events, SSERecoveryEvidenceMaxEvents, maxRecord, bytes, SSERecoveryEvidenceMaxLedgerBytes)

	if cycles != 19188 {
		t.Fatalf("reconnect schedule changed (%d cycles); re-derive the ledger budget", cycles)
	}
	if maxRecord > 1280 {
		t.Fatalf("worst realistic signed record grew to %d bytes; re-derive the ledger budget", maxRecord)
	}
	// 15% headroom on both limits for jitter, restarts and failed connection attempts.
	if events*100 > SSERecoveryEvidenceMaxEvents*85 || bytes*100 > SSERecoveryEvidenceMaxLedgerBytes*85 {
		t.Fatalf("ledger cap leaves less than 15%% headroom for the approved workload: events=%d bytes=%d", events, bytes)
	}
	// Pathological repeated resynchronization: each extra generation on a connection costs
	// at most resync_required + unresolved(previous) + verification start/result = 4 events.
	// The byte cap binds first; it must still absorb a large flood before exhausting.
	byLimit := min(SSERecoveryEvidenceMaxEvents-events, (SSERecoveryEvidenceMaxLedgerBytes-bytes)/maxRecord)
	if extra := byLimit / 4; extra < 10_000 {
		t.Fatalf("only %d extra resync generations fit after the approved workload", extra)
	}
}

// TestSSERecoveryEvidenceExhaustionFailsClosedAndLeavesValidPrefix proves that reaching either
// bound rejects the append without corrupting the ledger or the checkpoint anchor, that the
// rejection is stable, and that the prefix still verifies but carries no finalization.
func TestSSERecoveryEvidenceExhaustionFailsClosedAndLeavesValidPrefix(t *testing.T) {
	for _, tc := range []struct {
		name  string
		limit func(s *Store, record int64)
	}{
		{"event count", func(s *Store, _ int64) { s.sseEvidenceMaxEvents = 3 }},
		{"ledger bytes", func(s *Store, record int64) { s.sseEvidenceMaxBytes = record*3 + record/2 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
			if err != nil {
				t.Fatal(err)
			}
			identity := testSSERecoveryIdentity(t, "SSE-EXHAUST", publicKey)
			dir := t.TempDir()
			store, err := Open(dir, identity.CampaignID, "soak", time.Hour)
			if err != nil {
				t.Fatal(err)
			}
			types := []string{
				SSERecoveryEvidenceConnectionAttempted, SSERecoveryEvidenceConnected, SSERecoveryEvidenceSubscribed,
				SSERecoveryEvidenceDisconnected, SSERecoveryEvidenceFinalized,
			}
			if err := store.AppendSSERecoveryEvidence(worstRealisticSSERecoveryEvent(identity, types[0], 0), privateKey); err != nil {
				t.Fatal(err)
			}
			info, err := os.Stat(filepath.Join(dir, sseRecoveryEvidenceFilename))
			if err != nil {
				t.Fatal(err)
			}
			tc.limit(store, info.Size())

			var accepted int
			for _, typ := range types[1:] {
				if err := store.AppendSSERecoveryEvidence(worstRealisticSSERecoveryEvent(identity, typ, 0), privateKey); err != nil {
					if !strings.Contains(err.Error(), "exceeds") {
						t.Fatalf("unexpected rejection: %v", err)
					}
					break
				}
				accepted++
			}
			if accepted != 2 {
				t.Fatalf("expected exactly 2 further appends before exhaustion, got %d", accepted)
			}
			anchor := store.Snapshot()
			for range 3 { // stable rejection, no poisoning side effects on the anchor
				if err := store.AppendSSERecoveryEvidence(worstRealisticSSERecoveryEvent(identity, SSERecoveryEvidenceFinalized, 0), privateKey); err == nil {
					t.Fatal("append succeeded after exhaustion")
				}
			}
			if after := store.Snapshot(); after.SSERecoveryEvidenceSeq != anchor.SSERecoveryEvidenceSeq || after.SSERecoveryEvidenceHash != anchor.SSERecoveryEvidenceHash {
				t.Fatal("rejected append moved the checkpoint anchor")
			}
			events, err := ReadSSERecoveryEvidence(dir, identity, publicKey, anchor.SSERecoveryEvidenceSeq, anchor.SSERecoveryEvidenceHash)
			if err != nil || len(events) != 3 {
				t.Fatalf("prefix must remain a valid signed chain: len=%d err=%v", len(events), err)
			}
			for _, e := range events {
				if e.EventType == SSERecoveryEvidenceFinalized {
					t.Fatal("exhausted ledger unexpectedly contains finalization")
				}
			}
		})
	}
}
