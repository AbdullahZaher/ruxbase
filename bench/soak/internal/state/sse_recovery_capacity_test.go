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
	case SSERecoveryEvidenceRecoveryVerified:
		e.Outcome, e.BaselineSHA256 = "verified", strings.Repeat("e", 64)
	case SSERecoveryEvidenceReplayReconciled:
		e.Outcome, e.InventorySHA256, e.ReplayWindows, e.ReplayFrames = "complete", strings.Repeat("a", 64), 1, 100
	case SSERecoveryEvidenceProcessStarted:
		e.SubscriberID, e.PrincipalID, e.TenantID, e.ConnectionID = ProcessScopeID, ProcessScopeID, ProcessScopeID, ProcessScopeID
		e.Outcome, e.PredecessorProcess, e.PredecessorSeq = "continuity_verified", "process-"+strings.Repeat("b", 32), 249999
		e.PredecessorHash, e.RestoredStateSHA256 = strings.Repeat("d", 64), strings.Repeat("9", 64)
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

// TestSSERecoveryEvidenceCapacityCoversApprovedWorkload derives the ledger demand of the approved
// 168h workload from the actual reconnect schedule (12 subscribers, 5m base TTL, stagger idx%4 * TTL/5)
// and from the MEASURED signed size of every V2 event type, for three per-connection lifecycles:
// a clean reconnect (the expected case), and two pathological ones where EVERY connection is
// resynchronized, one verified and one unresolved. It never raises a limit: it proves the existing
// caps still hold with the V2 schema, or fails.
func TestSSERecoveryEvidenceCapacityCoversApprovedWorkload(t *testing.T) {
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	identity := testSSERecoveryIdentity(t, "W11-05-168H-20261201T000000Z", publicKey)
	identity.SchemaVersion = SSERecoveryEvidenceSchemaV2
	store, err := Open(t.TempDir(), identity.CampaignID, "soak", 168*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	all := []string{
		SSERecoveryEvidenceConnectionAttempted, SSERecoveryEvidenceConnected, SSERecoveryEvidenceSubscribed,
		SSERecoveryEvidenceResyncRequired, SSERecoveryEvidenceVerificationStarted, SSERecoveryEvidenceVerificationResult,
		SSERecoveryEvidenceRecoveryVerified, SSERecoveryEvidenceTimedOut, SSERecoveryEvidenceUnresolved,
		SSERecoveryEvidenceDisconnected, SSERecoveryEvidenceReplayReconciled, SSERecoveryEvidenceFinalized,
		SSERecoveryEvidenceProcessStarted,
	}
	size := map[string]int64{}
	for _, typ := range all {
		before := store.Snapshot().SSERecoveryEvidenceSeq
		if err := store.AppendSSERecoveryEvidence(worstRealisticSSERecoveryEvent(identity, typ, 1), privateKey); err != nil {
			t.Fatalf("append %s: %v", typ, err)
		}
		_ = before
	}
	f, err := os.Open(filepath.Join(store.dir, sseRecoveryEvidenceFilename))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1024), int(SSERecoveryEvidenceMaxRecordBytes)+1)
	for i := 0; sc.Scan() && i < len(all); i++ {
		size[all[i]] = int64(len(sc.Bytes())) + 1
		if size[all[i]] > SSERecoveryEvidenceMaxRecordBytes {
			t.Fatalf("%s exceeds the per-record bound", all[i])
		}
	}

	const horizon = 168 * time.Hour
	base := 5 * time.Minute
	var cycles int64
	for idx := range 12 {
		ttl := base + time.Duration(idx%4)*(base/5)
		cycles += int64(horizon / ttl)
	}
	if cycles != 19188 {
		t.Fatalf("reconnect schedule changed (%d cycles); re-derive the ledger budget", cycles)
	}
	clean := []string{SSERecoveryEvidenceConnectionAttempted, SSERecoveryEvidenceConnected, SSERecoveryEvidenceSubscribed,
		SSERecoveryEvidenceDisconnected, SSERecoveryEvidenceReplayReconciled}
	scenarios := map[string][]string{
		"clean reconnect (expected)": clean,
		"every connection resynchronized and verified": append(append([]string{}, clean...),
			SSERecoveryEvidenceResyncRequired, SSERecoveryEvidenceVerificationStarted, SSERecoveryEvidenceVerificationResult, SSERecoveryEvidenceRecoveryVerified),
		"every connection resynchronized, timed out and unresolved": append(append([]string{}, clean...),
			SSERecoveryEvidenceResyncRequired, SSERecoveryEvidenceVerificationStarted, SSERecoveryEvidenceVerificationResult,
			SSERecoveryEvidenceTimedOut, SSERecoveryEvidenceUnresolved),
	}
	const restarts = 20 // headroom for process_started records of restarts within the 300s eligibility rule
	for name, cycle := range scenarios {
		events, bytes := int64(0), int64(0)
		for _, typ := range cycle {
			events += cycles
			bytes += cycles * size[typ]
		}
		for _, typ := range []string{SSERecoveryEvidenceUnresolved, SSERecoveryEvidenceFinalized} { // closing events per subscriber
			events += 12
			bytes += 12 * size[typ]
		}
		events += restarts
		bytes += restarts * size[SSERecoveryEvidenceProcessStarted]
		t.Logf("%-62s events=%d (%.0f%% of %d) bytes=%d (%.0f%% of %d)", name, events,
			100*float64(events)/float64(SSERecoveryEvidenceMaxEvents), SSERecoveryEvidenceMaxEvents,
			bytes, 100*float64(bytes)/float64(SSERecoveryEvidenceMaxLedgerBytes), SSERecoveryEvidenceMaxLedgerBytes)
		// 15% headroom on both limits for jitter, failed connection attempts and unmodelled restarts.
		if events*100 > SSERecoveryEvidenceMaxEvents*85 || bytes*100 > SSERecoveryEvidenceMaxLedgerBytes*85 {
			t.Fatalf("%s: the existing ledger caps leave less than 15%% headroom for the V2 schema", name)
		}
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
