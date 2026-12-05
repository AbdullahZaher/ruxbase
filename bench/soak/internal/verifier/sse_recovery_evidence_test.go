package verifier

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/bench/soak/internal/state"
)

type testSSERecoveryEvent struct {
	process string
	conn    string
	typ     string
	gen     uint64
	outcome string
	hash    string
}

func verifierTestIdentity(t *testing.T, campaign string, publicKey ed25519.PublicKey) state.SSERecoveryEvidenceIdentity {
	t.Helper()
	return state.SSERecoveryEvidenceIdentity{
		CampaignID:       campaign,
		AppRevision:      strings.Repeat("a", 40),
		AppBinarySHA256:  strings.Repeat("b", 64),
		ToolRevision:     strings.Repeat("c", 40),
		ToolBinarySHA256: strings.Repeat("d", 64),
		SignerKeySHA256:  state.SSERecoveryEvidencePublicKeyHash(publicKey),
	}
}

func verifierTestRecoveryEvents(process, connection string, includeVerification bool) []testSSERecoveryEvent {
	events := []testSSERecoveryEvent{
		{process: process, conn: connection, typ: state.SSERecoveryEvidenceConnectionAttempted},
		{process: process, conn: connection, typ: state.SSERecoveryEvidenceConnected},
		{process: process, conn: connection, typ: state.SSERecoveryEvidenceSubscribed},
		{process: process, conn: connection, typ: state.SSERecoveryEvidenceResyncRequired, gen: 1},
	}
	if includeVerification {
		events = append(events,
			testSSERecoveryEvent{process: process, conn: connection, typ: state.SSERecoveryEvidenceVerificationStarted, gen: 1},
			testSSERecoveryEvent{process: process, conn: connection, typ: state.SSERecoveryEvidenceVerificationResult, gen: 1, outcome: "ok", hash: strings.Repeat("e", 64)},
		)
	}
	return append(events,
		testSSERecoveryEvent{process: process, conn: connection, typ: state.SSERecoveryEvidenceUnresolved, gen: 1, outcome: "unresolved"},
		testSSERecoveryEvent{process: process, conn: connection, typ: state.SSERecoveryEvidenceDisconnected, gen: 1},
		testSSERecoveryEvent{process: process, conn: connection, typ: state.SSERecoveryEvidenceFinalized, gen: 1, outcome: "ok"},
	)
}

func writeVerifierEvidence(t *testing.T, dir, campaign string, events []testSSERecoveryEvent) (state.SSERecoveryEvidenceIdentity, ed25519.PublicKey, state.Checkpoint) {
	t.Helper()
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	identity := verifierTestIdentity(t, campaign, publicKey)
	store, err := state.Open(dir, campaign, "pilot", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	resyncs := int64(0)
	for _, item := range events {
		event := state.SSERecoveryEvidenceEvent{
			EventType:       item.typ,
			Identity:        identity,
			SubscriberID:    "subscriber-0",
			PrincipalID:     "user-000000000001",
			TenantID:        "tenant-000000000001",
			ProcessInstance: item.process,
			ConnectionID:    item.conn,
			Generation:      item.gen,
			Outcome:         item.outcome,
			BaselineSHA256:  item.hash,
		}
		if item.typ == state.SSERecoveryEvidenceResyncRequired {
			resyncs++
		}
		if err := store.AppendSSERecoveryEvidence(event, privateKey); err != nil {
			t.Fatalf("append test evidence event %s: %v", item.typ, err)
		}
	}
	if err := store.Update(func(cp *state.Checkpoint) {
		cp.SSEResyncRequests = resyncs
		cp.ExpectedSSEClients = 1
	}); err != nil {
		t.Fatal(err)
	}
	return identity, publicKey, store.Snapshot()
}

func TestReconcileSSERecoveryEvidenceValidRestartAndDiagnosticBaseline(t *testing.T) {
	dir := t.TempDir()
	events := verifierTestRecoveryEvents("process-1", "connection-1", true)
	events = append(events, verifierTestRecoveryEvents("process-2", "connection-2", false)...)
	identity, publicKey, checkpoint := writeVerifierEvidence(t, dir, "VERIFY-SSE-VALID", events)

	report, err := ReconcileSSERecoveryEvidence(SSERecoveryEvidenceReconcileOptions{
		EvidenceDir:         dir,
		Identity:            identity,
		PublicKey:           publicKey,
		Checkpoint:          checkpoint,
		ExpectedSubscribers: 1,
	})
	if err != nil {
		t.Fatalf("valid signed restart evidence was rejected: %v", err)
	}
	if !report.EvidenceValid || !report.Finalized || report.EventCount != len(events) ||
		report.ProcessCount != 2 || report.ConnectionCount != 2 || report.GenerationCount != 2 ||
		report.DiagnosticVerifications != 1 || len(report.UnresolvedGenerations) != 2 {
		t.Fatalf("unexpected independent recovery report: %+v", report)
	}
	if report.FormalRecoveryCompleted || report.ReplayCoverageEstablished {
		t.Fatalf("diagnostic evidence promoted into formal counters: %+v", report)
	}
}

func TestCampaignReportIncludesOptInEvidenceWithoutChangingFormalVerdict(t *testing.T) {
	dir := t.TempDir()
	events := verifierTestRecoveryEvents("process-1", "connection-1", false)
	identity, publicKey, _ := writeVerifierEvidence(t, dir, "VERIFY-SSE-REPORT", events)

	withoutEvidenceInputs, err := ReconcileWithOptions(dir, ReconcileOptions{RequiredSeconds: state.PilotRequiredSeconds})
	if err != nil {
		t.Fatal(err)
	}
	withEvidenceInputs, err := ReconcileWithOptions(dir, ReconcileOptions{
		RequiredSeconds:              state.PilotRequiredSeconds,
		SSERecoveryEvidenceIdentity:  &identity,
		SSERecoveryEvidencePublicKey: publicKey,
	})
	if err != nil {
		t.Fatal(err)
	}
	if withEvidenceInputs.SSERecoveryEvidence == nil || !withEvidenceInputs.SSERecoveryEvidence.EvidenceValid {
		t.Fatalf("opt-in evidence report missing or invalid: %+v", withEvidenceInputs.SSERecoveryEvidence)
	}
	if withoutEvidenceInputs.Verdict != withEvidenceInputs.Verdict {
		t.Fatalf("diagnostic evidence changed formal verdict: without=%s with=%s", withoutEvidenceInputs.Verdict, withEvidenceInputs.Verdict)
	}
	if withoutEvidenceInputs.SSERecoveryEvidence == nil || withoutEvidenceInputs.SSERecoveryEvidence.EvidenceValid {
		t.Fatalf("missing external trust input should fail only the diagnostic subreport: %+v", withoutEvidenceInputs)
	}
}

func TestReconcileSSERecoveryEvidenceAcceptsEstablishedConnectionFailure(t *testing.T) {
	dir := t.TempDir()
	events := []testSSERecoveryEvent{
		{process: "process-1", conn: "connection-1", typ: state.SSERecoveryEvidenceConnectionAttempted},
		{process: "process-1", conn: "connection-1", typ: state.SSERecoveryEvidenceConnected},
		{process: "process-1", conn: "connection-1", typ: state.SSERecoveryEvidenceSubscribed},
		{process: "process-1", conn: "connection-1", typ: state.SSERecoveryEvidenceResyncRequired, gen: 1},
		{process: "process-1", conn: "connection-1", typ: state.SSERecoveryEvidenceUnresolved, gen: 1, outcome: "unresolved"},
		{process: "process-1", conn: "connection-1", typ: state.SSERecoveryEvidenceDisconnected, gen: 1, outcome: "failed"},
		{process: "process-1", conn: "connection-1", typ: state.SSERecoveryEvidenceFinalized, gen: 1, outcome: "ok"},
	}
	identity, publicKey, checkpoint := writeVerifierEvidence(t, dir, "VERIFY-SSE-MIDSTREAM", events)

	report, err := ReconcileSSERecoveryEvidence(SSERecoveryEvidenceReconcileOptions{
		EvidenceDir:         dir,
		Identity:            identity,
		PublicKey:           publicKey,
		Checkpoint:          checkpoint,
		ExpectedSubscribers: 1,
	})
	if err != nil || !report.EvidenceValid || !report.Finalized {
		t.Fatalf("established connection failure was not reconcilable: report=%+v err=%v", report, err)
	}
}

func TestReconcileSSERecoveryEvidenceAcceptsClosedSupersededGeneration(t *testing.T) {
	dir := t.TempDir()
	events := []testSSERecoveryEvent{
		{process: "process-1", conn: "connection-1", typ: state.SSERecoveryEvidenceConnectionAttempted},
		{process: "process-1", conn: "connection-1", typ: state.SSERecoveryEvidenceConnected},
		{process: "process-1", conn: "connection-1", typ: state.SSERecoveryEvidenceSubscribed},
		{process: "process-1", conn: "connection-1", typ: state.SSERecoveryEvidenceResyncRequired, gen: 1},
		{process: "process-1", conn: "connection-1", typ: state.SSERecoveryEvidenceUnresolved, gen: 1, outcome: "unresolved"},
		{process: "process-1", conn: "connection-1", typ: state.SSERecoveryEvidenceResyncRequired, gen: 2},
		{process: "process-1", conn: "connection-1", typ: state.SSERecoveryEvidenceUnresolved, gen: 2, outcome: "unresolved"},
		{process: "process-1", conn: "connection-1", typ: state.SSERecoveryEvidenceDisconnected, gen: 2, outcome: "ok"},
		{process: "process-1", conn: "connection-1", typ: state.SSERecoveryEvidenceFinalized, gen: 2, outcome: "ok"},
	}
	identity, publicKey, checkpoint := writeVerifierEvidence(t, dir, "VERIFY-SSE-SUPERSEDED", events)

	report, err := ReconcileSSERecoveryEvidence(SSERecoveryEvidenceReconcileOptions{
		EvidenceDir:         dir,
		Identity:            identity,
		PublicKey:           publicKey,
		Checkpoint:          checkpoint,
		ExpectedSubscribers: 1,
	})
	if err != nil || !report.EvidenceValid || !report.Finalized {
		t.Fatalf("closed superseded generation was not reconcilable: report=%+v err=%v", report, err)
	}
	if report.GenerationCount != 2 || len(report.UnresolvedGenerations) != 2 {
		t.Fatalf("superseded generation accounting is wrong: %+v", report)
	}
}

func TestReconcileSSERecoveryEvidenceRejectsInvalidTransitionsAndIncompleteFinalization(t *testing.T) {
	valid := verifierTestRecoveryEvents("process-1", "connection-1", false)
	tests := []struct {
		name   string
		events []testSSERecoveryEvent
	}{
		{
			name: "connected_without_attempt",
			events: []testSSERecoveryEvent{
				{process: "process-1", conn: "connection-1", typ: state.SSERecoveryEvidenceConnected},
			},
		},
		{
			name: "generation_skips",
			events: []testSSERecoveryEvent{
				{process: "process-1", conn: "connection-1", typ: state.SSERecoveryEvidenceConnectionAttempted},
				{process: "process-1", conn: "connection-1", typ: state.SSERecoveryEvidenceConnected},
				{process: "process-1", conn: "connection-1", typ: state.SSERecoveryEvidenceResyncRequired, gen: 2},
			},
		},
		{
			name: "duplicate_generation",
			events: []testSSERecoveryEvent{
				{process: "process-1", conn: "connection-1", typ: state.SSERecoveryEvidenceConnectionAttempted},
				{process: "process-1", conn: "connection-1", typ: state.SSERecoveryEvidenceConnected},
				{process: "process-1", conn: "connection-1", typ: state.SSERecoveryEvidenceResyncRequired, gen: 1},
				{process: "process-1", conn: "connection-1", typ: state.SSERecoveryEvidenceResyncRequired, gen: 1},
			},
		},
		{
			name: "verification_result_without_attempt",
			events: []testSSERecoveryEvent{
				{process: "process-1", conn: "connection-1", typ: state.SSERecoveryEvidenceConnectionAttempted},
				{process: "process-1", conn: "connection-1", typ: state.SSERecoveryEvidenceConnected},
				{process: "process-1", conn: "connection-1", typ: state.SSERecoveryEvidenceResyncRequired, gen: 1},
				{process: "process-1", conn: "connection-1", typ: state.SSERecoveryEvidenceVerificationResult, gen: 1, outcome: "ok", hash: strings.Repeat("e", 64)},
			},
		},
		{
			name: "connection_failed_after_connected",
			events: []testSSERecoveryEvent{
				{process: "process-1", conn: "connection-1", typ: state.SSERecoveryEvidenceConnectionAttempted},
				{process: "process-1", conn: "connection-1", typ: state.SSERecoveryEvidenceConnected},
				{process: "process-1", conn: "connection-1", typ: state.SSERecoveryEvidenceConnectionFailed, outcome: "failed"},
			},
		},
		{
			name: "verification_result_after_disconnect",
			events: []testSSERecoveryEvent{
				{process: "process-1", conn: "connection-1", typ: state.SSERecoveryEvidenceConnectionAttempted},
				{process: "process-1", conn: "connection-1", typ: state.SSERecoveryEvidenceConnected},
				{process: "process-1", conn: "connection-1", typ: state.SSERecoveryEvidenceSubscribed},
				{process: "process-1", conn: "connection-1", typ: state.SSERecoveryEvidenceResyncRequired, gen: 1},
				{process: "process-1", conn: "connection-1", typ: state.SSERecoveryEvidenceVerificationStarted, gen: 1},
				{process: "process-1", conn: "connection-1", typ: state.SSERecoveryEvidenceDisconnected, gen: 1},
				{process: "process-1", conn: "connection-1", typ: state.SSERecoveryEvidenceVerificationResult, gen: 1, outcome: "ok", hash: strings.Repeat("e", 64)},
			},
		},
		{
			name:   "missing_finalization",
			events: valid[:len(valid)-1],
		},
		{
			name:   "missing_expected_subscriber",
			events: valid,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			identity, publicKey, checkpoint := writeVerifierEvidence(t, dir, "VERIFY-SSE-"+tt.name, tt.events)
			expectedSubscribers := 1
			if tt.name == "missing_expected_subscriber" {
				expectedSubscribers = 2
			}
			report, err := ReconcileSSERecoveryEvidence(SSERecoveryEvidenceReconcileOptions{
				EvidenceDir:         dir,
				Identity:            identity,
				PublicKey:           publicKey,
				Checkpoint:          checkpoint,
				ExpectedSubscribers: expectedSubscribers,
			})
			if err == nil || report == nil || report.EvidenceValid {
				t.Fatalf("invalid evidence was not rejected: report=%+v err=%v", report, err)
			}
		})
	}
}

func TestReconcileSSERecoveryEvidenceRejectsReorderedEventsAndCounterMismatch(t *testing.T) {
	dir := t.TempDir()
	events := verifierTestRecoveryEvents("process-1", "connection-1", false)
	identity, publicKey, checkpoint := writeVerifierEvidence(t, dir, "VERIFY-SSE-ORDER", events)
	path := filepath.Join(dir, "sse-recovery.jsonl")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.SplitAfter(string(raw), "\n")
	lines[0], lines[1] = lines[1], lines[0]
	if err := os.WriteFile(path, []byte(strings.Join(lines, "")), 0o640); err != nil {
		t.Fatal(err)
	}
	options := SSERecoveryEvidenceReconcileOptions{
		EvidenceDir:         dir,
		Identity:            identity,
		PublicKey:           publicKey,
		Checkpoint:          checkpoint,
		ExpectedSubscribers: 1,
	}
	if report, err := ReconcileSSERecoveryEvidence(options); err == nil || report == nil {
		t.Fatalf("reordered signed events were accepted: report=%+v", report)
	}
	if err := os.WriteFile(path, raw, 0o640); err != nil {
		t.Fatal(err)
	}
	options.Checkpoint.SSEResyncRequests++
	if report, err := ReconcileSSERecoveryEvidence(options); err == nil || report == nil {
		t.Fatalf("checkpoint counter mismatch was accepted: report=%+v", report)
	}
}

func TestReconcileSSERecoveryEvidenceRejectsTamperedTruncatedAndCrossCampaignEvidence(t *testing.T) {
	dir := t.TempDir()
	events := verifierTestRecoveryEvents("process-1", "connection-1", false)
	identity, publicKey, checkpoint := writeVerifierEvidence(t, dir, "VERIFY-SSE-TAMPER", events)
	path := filepath.Join(dir, "sse-recovery.jsonl")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	var first state.SSERecoveryEvidenceEvent
	lineEnd := strings.IndexByte(string(raw), '\n')
	if err := json.Unmarshal(raw[:lineEnd], &first); err != nil {
		t.Fatal(err)
	}
	first.TenantID = "tenant-000000000002"
	tampered, err := json.Marshal(first)
	if err != nil {
		t.Fatal(err)
	}
	tampered = append(tampered, '\n')
	if err := os.WriteFile(path, append(tampered, raw[lineEnd+1:]...), 0o640); err != nil {
		t.Fatal(err)
	}
	options := SSERecoveryEvidenceReconcileOptions{
		EvidenceDir:         dir,
		Identity:            identity,
		PublicKey:           publicKey,
		Checkpoint:          checkpoint,
		ExpectedSubscribers: 1,
	}
	if report, err := ReconcileSSERecoveryEvidence(options); err == nil || report == nil {
		t.Fatalf("tampered evidence was accepted: report=%+v", report)
	}

	if err := os.WriteFile(path, raw[:len(raw)-1], 0o640); err != nil {
		t.Fatal(err)
	}
	if report, err := ReconcileSSERecoveryEvidence(options); err == nil || report == nil {
		t.Fatalf("truncated evidence was accepted: report=%+v", report)
	}

	if err := os.WriteFile(path, raw, 0o640); err != nil {
		t.Fatal(err)
	}
	options.Identity.CampaignID = "OTHER-CAMPAIGN"
	if report, err := ReconcileSSERecoveryEvidence(options); err == nil || report == nil {
		t.Fatalf("cross-campaign evidence was accepted: report=%+v", report)
	}
}
