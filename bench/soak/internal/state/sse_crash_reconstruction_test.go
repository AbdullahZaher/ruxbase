package state

import (
	"crypto/ed25519"
	"crypto/rand"
	"strings"
	"testing"
)

func TestCrashReconstructionEventSchemaRejectsCreditFields(t *testing.T) {
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	identity := testSSERecoveryIdentity(t, "CRASH-SCHEMA", pub)
	identity.SchemaVersion = SSERecoveryEvidenceSchemaV2
	ok := SSERecoveryEvidenceEvent{Version: 1, Identity: identity,
		EventType: SSERecoveryEvidenceCrashReceiptReconstructed, SubscriberID: "subscriber-0", PrincipalID: "u", TenantID: "t",
		ProcessInstance: "p", ConnectionID: "c", Outcome: "candidate", HistoryPredecessor: "b",
		HistoryCursorSHA256: strings.Repeat("c", 64), InventorySHA256: strings.Repeat("a", 64), ReconstructedRows: 1,
	}
	for name, mutate := range map[string]func(*SSERecoveryEvidenceEvent){
		"replay frames":       func(e *SSERecoveryEvidenceEvent) { e.ReplayFrames = 1 },
		"replay windows":      func(e *SSERecoveryEvidenceEvent) { e.ReplayWindows = 1 },
		"unexplained missing": func(e *SSERecoveryEvidenceEvent) { e.UnexplainedMissing = 1 },
		"baseline":            func(e *SSERecoveryEvidenceEvent) { e.BaselineSHA256 = strings.Repeat("e", 64) },
		"self predecessor":    func(e *SSERecoveryEvidenceEvent) { e.HistoryPredecessor = "c" },
		"zero rows":           func(e *SSERecoveryEvidenceEvent) { e.ReconstructedRows = 0 },
		"candidate reason":    func(e *SSERecoveryEvidenceEvent) { e.ReconstructionReason = "cursor" },
		"unknown reason": func(e *SSERecoveryEvidenceEvent) {
			e.Outcome, e.ReconstructedRows, e.InventorySHA256, e.ReconstructionReason = "unresolved", 0, "", "maybe"
		},
		"complete outcome":    func(e *SSERecoveryEvidenceEvent) { e.Outcome = "complete" },
		"candidate elsewhere": func(e *SSERecoveryEvidenceEvent) { e.EventType = SSERecoveryEvidenceReplayReconciled },
	} {
		t.Run(name, func(t *testing.T) {
			if err := validateSSERecoveryEvent(ok, identity); err != nil {
				t.Fatalf("valid control rejected: %v", err)
			}
			e := ok
			mutate(&e)
			if err := validateSSERecoveryEvent(e, identity); err == nil {
				t.Fatalf("schema accepted %s", name)
			}
		})
	}
}
