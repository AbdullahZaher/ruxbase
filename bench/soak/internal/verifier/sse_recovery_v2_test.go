package verifier

import (
	"crypto/ed25519"
	"crypto/rand"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/bench/soak/internal/state"
)

// v2Ledger builds real signed V2 ledgers through the production Store.
type v2Ledger struct {
	t        *testing.T
	dir      string
	campaign string
	identity state.SSERecoveryEvidenceIdentity
	pub      ed25519.PublicKey
	priv     ed25519.PrivateKey
	store    *state.Store
}

func newV2Ledger(t *testing.T, campaign string) *v2Ledger {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	id := verifierTestIdentity(t, campaign, pub)
	id.SchemaVersion = state.SSERecoveryEvidenceSchemaV2
	dir := t.TempDir()
	st, err := state.Open(dir, campaign, "pilot", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	return &v2Ledger{t: t, dir: dir, campaign: campaign, identity: id, pub: pub, priv: priv, store: st}
}

func (l *v2Ledger) add(process, conn, typ string, gen uint64, mut func(*state.SSERecoveryEvidenceEvent)) {
	l.t.Helper()
	e := state.SSERecoveryEvidenceEvent{
		EventType: typ, Identity: l.identity, SubscriberID: "subscriber-0", PrincipalID: "user-000000000001",
		TenantID: "tenant-000000000001", ProcessInstance: process, ConnectionID: conn, Generation: gen,
	}
	if mut != nil {
		mut(&e)
	}
	if err := l.store.AppendSSERecoveryEvidence(e, l.priv); err != nil {
		l.t.Fatalf("append %s: %v", typ, err)
	}
}

// lifecycle appends one clean connection with an optional resync generation.
// recovered: nil = no resync; otherwise the recovery_verified outcome for generation 1.
func (l *v2Ledger) lifecycle(process, conn string, replay string, recovered *string, finalize bool) {
	l.add(process, conn, state.SSERecoveryEvidenceConnectionAttempted, 0, nil)
	l.add(process, conn, state.SSERecoveryEvidenceConnected, 0, nil)
	if l.store.Snapshot().SSERecoveryEvidenceSeq > 3 { // reconnect naming for later connections
		_ = 0
	}
	l.add(process, conn, state.SSERecoveryEvidenceSubscribed, 0, nil)
	if recovered != nil {
		l.add(process, conn, state.SSERecoveryEvidenceResyncRequired, 1, nil)
		outcome, digest := *recovered, ""
		if outcome == "verified" {
			digest = strings.Repeat("e", 64)
		}
		l.add(process, conn, state.SSERecoveryEvidenceRecoveryVerified, 1, func(e *state.SSERecoveryEvidenceEvent) {
			e.Outcome, e.BaselineSHA256 = outcome, digest
		})
	}
	l.add(process, conn, state.SSERecoveryEvidenceDisconnected, 0, nil)
	if replay != "" {
		l.add(process, conn, state.SSERecoveryEvidenceReplayReconciled, 0, func(e *state.SSERecoveryEvidenceEvent) {
			e.Outcome, e.InventorySHA256, e.ReplayWindows, e.ReplayFrames = replay, strings.Repeat("a", 64), 1, 4
			if replay == "gap" {
				e.UnexplainedMissing = 1
			}
		})
	}
	if finalize {
		l.add(process, conn, state.SSERecoveryEvidenceFinalized, 0, func(e *state.SSERecoveryEvidenceEvent) { e.Outcome = "ok" })
	}
}

func (l *v2Ledger) reconcile() (*SSERecoveryEvidenceReport, error) {
	return ReconcileSSERecoveryEvidence(SSERecoveryEvidenceReconcileOptions{
		EvidenceDir: l.dir, Identity: l.identity, PublicKey: l.pub, Checkpoint: l.store.Snapshot(), ExpectedSubscribers: 1,
	})
}

// reconcile2 reconciles with a chosen expected subscriber count.
func (l *v2Ledger) reconcile2(subscribers int) (*SSERecoveryEvidenceReport, error) {
	return ReconcileSSERecoveryEvidence(SSERecoveryEvidenceReconcileOptions{
		EvidenceDir: l.dir, Identity: l.identity, PublicKey: l.pub, Checkpoint: l.store.Snapshot(), ExpectedSubscribers: subscribers,
	})
}

func strp(s string) *string { return &s }

func TestV2PositiveCreditComesOnlyFromSignedReconciledOutcomes(t *testing.T) {
	l := newV2Ledger(t, "V2-POSITIVE")
	l.lifecycle("process-1", "c1", "complete", strp("verified"), true)
	_ = l.store.Update(func(cp *state.Checkpoint) { cp.SSEResyncRequests = 1; cp.ExpectedSSEClients = 1 })
	r, err := l.reconcile()
	if err != nil || !r.EvidenceValid || !r.ReplayCoverageEstablished || !r.FormalRecoveryCompleted || r.VerifiedGenerations != 1 || len(r.UnresolvedGenerations) != 0 {
		t.Fatalf("V2 evidence with reconciled replay and verified recovery must be credited: err=%v %+v", err, r)
	}
	if missing, fail := mandatorySSERecoveryEvidenceReasons(r); len(missing)+len(fail) != 0 {
		t.Fatalf("mandatory gate rejected complete V2 evidence: %v %v", missing, fail)
	}
}

func TestV2WithholdsCreditForEveryIncompleteOrUnreconciledOutcome(t *testing.T) {
	cases := []struct {
		name                     string
		replay                   string
		recovered                *string
		wantReplay, wantRecovery bool
	}{
		{"replay gap with unexplained loss", "gap", strp("verified"), false, true},
		{"replay ambiguous", "ambiguous", strp("verified"), false, true},
		{"replay violation", "violation", strp("verified"), false, true},
		{"no replay evidence at all", "", strp("verified"), false, true},
		{"recovery unresolved", "complete", strp("unresolved"), true, false},
		{"recovery ambiguous", "complete", strp("ambiguous"), true, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			l := newV2Ledger(t, "V2-NEG")
			l.lifecycle("process-1", "c1", tc.replay, tc.recovered, true)
			if tc.recovered != nil && *tc.recovered != "verified" {
				// a generation without a verified outcome must be closed as unresolved before finalization
				// (appended before finalized by rebuilding the ledger tail is not possible; use a fresh one)
				l = newV2Ledger(t, "V2-NEG")
				l.add("process-1", "c1", state.SSERecoveryEvidenceConnectionAttempted, 0, nil)
				l.add("process-1", "c1", state.SSERecoveryEvidenceConnected, 0, nil)
				l.add("process-1", "c1", state.SSERecoveryEvidenceSubscribed, 0, nil)
				l.add("process-1", "c1", state.SSERecoveryEvidenceResyncRequired, 1, nil)
				l.add("process-1", "c1", state.SSERecoveryEvidenceRecoveryVerified, 1, func(e *state.SSERecoveryEvidenceEvent) { e.Outcome = *tc.recovered })
				l.add("process-1", "c1", state.SSERecoveryEvidenceUnresolved, 1, func(e *state.SSERecoveryEvidenceEvent) { e.Outcome = "unresolved" })
				l.add("process-1", "c1", state.SSERecoveryEvidenceDisconnected, 0, nil)
				l.add("process-1", "c1", state.SSERecoveryEvidenceReplayReconciled, 0, func(e *state.SSERecoveryEvidenceEvent) {
					e.Outcome, e.InventorySHA256, e.ReplayWindows, e.ReplayFrames = "complete", strings.Repeat("a", 64), 1, 4
				})
				l.add("process-1", "c1", state.SSERecoveryEvidenceFinalized, 0, func(e *state.SSERecoveryEvidenceEvent) { e.Outcome = "ok" })
			}
			resyncs := int64(0)
			if tc.recovered != nil {
				resyncs = 1
			}
			_ = l.store.Update(func(cp *state.Checkpoint) { cp.SSEResyncRequests = resyncs; cp.ExpectedSSEClients = 1 })
			r, err := l.reconcile()
			if err != nil {
				t.Fatalf("structurally valid evidence was rejected: %v", err)
			}
			if r.ReplayCoverageEstablished != tc.wantReplay || r.FormalRecoveryCompleted != tc.wantRecovery {
				t.Fatalf("credit mismatch: replay=%v recovery=%v %+v", r.ReplayCoverageEstablished, r.FormalRecoveryCompleted, r)
			}
			if missing, fail := mandatorySSERecoveryEvidenceReasons(r); len(missing)+len(fail) == 0 {
				t.Fatal("mandatory gate accepted evidence without full credit")
			}
		})
	}
}

func TestV2EventsAreRejectedInADiagnosticV1Ledger(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	id := verifierTestIdentity(t, "V1-REJECT", pub) // SchemaVersion 0
	st, _ := state.Open(t.TempDir(), "V1-REJECT", "pilot", time.Hour)
	err := st.AppendSSERecoveryEvidence(state.SSERecoveryEvidenceEvent{
		EventType: state.SSERecoveryEvidenceReplayReconciled, Identity: id, SubscriberID: "subscriber-0", PrincipalID: "u",
		TenantID: "t", ProcessInstance: "p", ConnectionID: "c", Outcome: "complete", InventorySHA256: strings.Repeat("a", 64),
	}, priv)
	if err == nil {
		t.Fatal("a V1 ledger accepted a V2 positive-credit event")
	}
}

// restartedProcess simulates a crash of process-1 followed by a new process using the production restart path.
func restart(t *testing.T, l *v2Ledger, process string) (*state.SSERecoveryState, string) {
	t.Helper()
	st, err := state.Open(l.dir, l.campaign, "pilot", time.Hour) // a new process opens the same campaign
	if err != nil {
		t.Fatal(err)
	}
	l.store = st
	restored, outcome, err := st.StartSSERecoveryProcess(l.identity, process, l.priv)
	if err != nil {
		t.Fatalf("StartSSERecoveryProcess: %v", err)
	}
	return restored, outcome
}

func persistedState(t *testing.T, l *v2Ledger, process string, mutate func(*state.SSERecoveryState)) {
	t.Helper()
	cp := l.store.Snapshot()
	st := state.SSERecoveryState{
		CampaignID: l.campaign, ProcessInstance: process, LedgerSeq: cp.SSERecoveryEvidenceSeq, LedgerHash: cp.SSERecoveryEvidenceHash,
		Subscribers: []state.SSERecoverySubscriberState{{SubscriberID: "subscriber-0", PrincipalID: "user-000000000001", TenantID: "tenant-000000000001", LastEventID: "1796488000000_cursor", HighestGeneration: 1, OutstandingGenerations: []uint64{1}}},
	}
	if mutate != nil {
		mutate(&st)
	}
	if err := state.WriteSSERecoveryState(l.dir, st); err != nil {
		t.Fatal(err)
	}
}

// crashedFirstProcess leaves process-1 mid-recovery with no finalization (an abrupt termination).
func crashedFirstProcess(t *testing.T, campaign string) *v2Ledger {
	l := newV2Ledger(t, campaign)
	l.add("process-1", "c1", state.SSERecoveryEvidenceConnectionAttempted, 0, nil)
	l.add("process-1", "c1", state.SSERecoveryEvidenceConnected, 0, nil)
	l.add("process-1", "c1", state.SSERecoveryEvidenceSubscribed, 0, nil)
	l.add("process-1", "c1", state.SSERecoveryEvidenceResyncRequired, 1, nil)
	return l
}

func TestRestartContinuityIsVerifiedWithoutManufacturingCompletion(t *testing.T) {
	l := crashedFirstProcess(t, "V2-CRASH-OK")
	persistedState(t, l, "process-1", nil)
	restored, outcome := restart(t, l, "process-2")
	if outcome != "continuity_verified" || restored == nil || restored.Subscribers[0].LastEventID == "" || len(restored.Subscribers[0].OutstandingGenerations) != 1 {
		t.Fatalf("durable recovery state was not restored: %s %+v", outcome, restored)
	}
	l.lifecycle("process-2", "c2", "complete", nil, true)
	_ = l.store.Update(func(cp *state.Checkpoint) { cp.SSEResyncRequests = 1; cp.ExpectedSSEClients = 1 })
	r, err := l.reconcile()
	if err != nil || !r.EvidenceValid || r.ContinuityVerified != 1 || len(r.InterruptedProcesses) != 1 || r.InterruptedProcesses[0] != "process-1" {
		t.Fatalf("verified continuity must keep the evidence valid and report the interruption: err=%v %+v", err, r)
	}
	if r.FormalRecoveryCompleted || len(r.UnresolvedGenerations) != 1 || r.VerifiedGenerations != 0 {
		t.Fatalf("the crashed process's outstanding generation must stay unresolved, never completed on its behalf: %+v", r)
	}
	if _, fail := mandatorySSERecoveryEvidenceReasons(r); len(fail) == 0 {
		t.Fatal("mandatory gate credited a run whose recovery was left unresolved by the crash")
	}
	// Replay credit for the successor's own reconciled chain is still legitimate.
	if !r.ReplayCoverageEstablished {
		t.Fatalf("successor's reconciled replay must stand on its own signed outcome: %+v", r)
	}
}

func TestRestartContinuityFailsClosed(t *testing.T) {
	cases := []struct {
		name    string
		prepare func(t *testing.T, l *v2Ledger)
		want    string // outcome of StartSSERecoveryProcess
	}{
		{"persisted state missing", func(t *testing.T, l *v2Ledger) {}, "continuity_unverified"},
		{"persisted state corrupted", func(t *testing.T, l *v2Ledger) {
			persistedState(t, l, "process-1", nil)
			p := filepath.Join(l.dir, "sse-recovery-state.json")
			raw, _ := os.ReadFile(p)
			_ = os.WriteFile(p, []byte(strings.Replace(string(raw), "1796488000000_cursor", "1796488999999_forged!", 1)), 0o640)
		}, "continuity_unverified"},
		{"state anchor beyond the ledger (rewound or from the future)", func(t *testing.T, l *v2Ledger) {
			persistedState(t, l, "process-1", func(s *state.SSERecoveryState) { s.LedgerSeq += 5 })
		}, "continuity_unverified"},
		{"state anchor hash mismatch", func(t *testing.T, l *v2Ledger) {
			persistedState(t, l, "process-1", func(s *state.SSERecoveryState) { s.LedgerHash = strings.Repeat("0", 64) })
		}, "continuity_unverified"},
		{"state from a different campaign", func(t *testing.T, l *v2Ledger) {
			persistedState(t, l, "process-1", func(s *state.SSERecoveryState) { s.CampaignID = "OTHER-CAMPAIGN" })
		}, "continuity_unverified"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			l := crashedFirstProcess(t, "V2-CRASH-BAD")
			tc.prepare(t, l)
			_, outcome := restart(t, l, "process-2")
			if outcome != tc.want {
				t.Fatalf("outcome %q, want %q", outcome, tc.want)
			}
			l.lifecycle("process-2", "c2", "complete", nil, true)
			_ = l.store.Update(func(cp *state.Checkpoint) { cp.SSEResyncRequests = 1; cp.ExpectedSSEClients = 1 })
			r, err := l.reconcile()
			if err == nil || r.EvidenceValid || r.ReplayCoverageEstablished || r.FormalRecoveryCompleted {
				t.Fatalf("unverifiable continuity must invalidate the evidence: err=%v %+v", err, r)
			}
			if missing, _ := mandatorySSERecoveryEvidenceReasons(r); len(missing) == 0 {
				t.Fatal("mandatory gate accepted evidence with unverifiable continuity")
			}
		})
	}
}

func TestStaleButAncestorStateIsAcceptedAndNothingElse(t *testing.T) {
	l := crashedFirstProcess(t, "V2-STALE")
	persistedState(t, l, "process-1", nil) // anchored at the tail now
	l.add("process-1", "c1", state.SSERecoveryEvidenceVerificationStarted, 1, nil)
	// the state is now older than the ledger tail: stale but an ancestor, hence safe
	if _, outcome := restart(t, l, "process-2"); outcome != "continuity_verified" {
		t.Fatalf("a stale ancestor state must be accepted, got %q", outcome)
	}
}

func TestProcessContinuityRulesRejectForgedZombieAndDuplicateProcesses(t *testing.T) {
	t.Run("a process that begins without a signed continuity record", func(t *testing.T) {
		l := crashedFirstProcess(t, "V2-NOSTART")
		l.add("process-2", "c2", state.SSERecoveryEvidenceConnectionAttempted, 0, nil)
		_ = l.store.Update(func(cp *state.Checkpoint) { cp.ExpectedSSEClients = 1 })
		if _, err := l.reconcile(); err == nil || !strings.Contains(err.Error(), "continuity") {
			t.Fatalf("expected a continuity failure: %v", err)
		}
	})
	t.Run("process_started naming the wrong predecessor tail", func(t *testing.T) {
		l := crashedFirstProcess(t, "V2-FORGED")
		cp := l.store.Snapshot()
		l.add("process-2", "process", state.SSERecoveryEvidenceProcessStarted, 0, func(e *state.SSERecoveryEvidenceEvent) {
			e.SubscriberID, e.PrincipalID, e.TenantID = state.ProcessScopeID, state.ProcessScopeID, state.ProcessScopeID
			e.Outcome, e.PredecessorProcess, e.PredecessorSeq, e.PredecessorHash = "continuity_verified", "process-1", cp.SSERecoveryEvidenceSeq-1, cp.SSERecoveryEvidenceHash
			e.RestoredStateSHA256 = strings.Repeat("b", 64)
		})
		_ = l.store.Update(func(cp *state.Checkpoint) { cp.ExpectedSSEClients = 1 })
		if _, err := l.reconcile(); err == nil || !strings.Contains(err.Error(), "exact ledger tail") {
			t.Fatalf("forged predecessor tail accepted: %v", err)
		}
	})
	t.Run("events appended for the predecessor after a successor started", func(t *testing.T) {
		l := crashedFirstProcess(t, "V2-ZOMBIE")
		persistedState(t, l, "process-1", nil)
		restart(t, l, "process-2")
		l.add("process-1", "c1", state.SSERecoveryEvidenceDisconnected, 0, nil) // a zombie writes for the old process
		_ = l.store.Update(func(cp *state.Checkpoint) { cp.ExpectedSSEClients = 1 })
		if _, err := l.reconcile(); err == nil || !strings.Contains(err.Error(), "after a successor started") {
			t.Fatalf("zombie process accepted: %v", err)
		}
	})
	t.Run("duplicate process instance", func(t *testing.T) {
		l := crashedFirstProcess(t, "V2-DUP")
		persistedState(t, l, "process-1", nil)
		st, _ := state.Open(l.dir, l.campaign, "pilot", time.Hour)
		if _, _, err := st.StartSSERecoveryProcess(l.identity, "process-1", l.priv); err == nil {
			t.Fatal("a successor reusing the predecessor's process instance was accepted")
		}
	})
	t.Run("ledger restarts must match the checkpoint's recorded process starts", func(t *testing.T) {
		build := func(processStarts int) *SSERecoveryEvidenceReport {
			l := crashedFirstProcess(t, fmt.Sprintf("V2-HIDDEN-%d", processStarts))
			persistedState(t, l, "process-1", nil)
			restart(t, l, "process-2")
			l.lifecycle("process-2", "c2", "complete", nil, true)
			_ = l.store.Update(func(cp *state.Checkpoint) {
				cp.SSEResyncRequests, cp.ExpectedSSEClients, cp.ProcessStarts = 1, 1, processStarts
			})
			rep, err := ReconcileWithOptions(l.dir, ReconcileOptions{
				RequiredSeconds: state.PilotRequiredSeconds, SSERecoveryEvidenceIdentity: &l.identity, SSERecoveryEvidencePublicKey: l.pub,
			})
			if err != nil || rep.SSERecoveryEvidence == nil {
				t.Fatalf("campaign reconciliation did not evaluate the ledger: %v", err)
			}
			return rep.SSERecoveryEvidence
		}
		if honest := build(2); !honest.EvidenceValid { // two process starts = one restart = one continuity record
			t.Fatalf("a ledger matching the recorded restart was rejected: %+v", honest.FailureReasons)
		}
		if forged := build(1); forged.EvidenceValid || !strings.Contains(strings.Join(forged.FailureReasons, ";"), "checkpoint records") {
			t.Fatalf("a hidden/forged process instance was accepted: %+v", forged)
		}
	})
}

func TestInterruptedLedgerWriteAndStaleCheckpointAreRejected(t *testing.T) {
	l := crashedFirstProcess(t, "V2-TORN")
	persistedState(t, l, "process-1", nil)
	p := filepath.Join(l.dir, "sse-recovery.jsonl")
	raw, _ := os.ReadFile(p)
	if err := os.WriteFile(p, raw[:len(raw)-1], 0o640); err != nil { // a torn last record (no terminator)
		t.Fatal(err)
	}
	st, _ := state.Open(l.dir, l.campaign, "pilot", time.Hour)
	if _, _, err := st.StartSSERecoveryProcess(l.identity, "process-2", l.priv); err == nil {
		t.Fatal("a restart over a torn ledger write was recorded")
	}
	// stale checkpoint: the ledger is ahead of the checkpoint anchor
	l2 := crashedFirstProcess(t, "V2-STALECP")
	cp := l2.store.Snapshot()
	l2.add("process-1", "c1", state.SSERecoveryEvidenceVerificationStarted, 1, nil)
	_ = cp
	_ = l2.store.Update(func(c *state.Checkpoint) {
		c.SSERecoveryEvidenceSeq, c.SSERecoveryEvidenceHash = cp.SSERecoveryEvidenceSeq, cp.SSERecoveryEvidenceHash
	})
	st2, _ := state.Open(l2.dir, l2.campaign, "pilot", time.Hour)
	if _, _, err := st2.StartSSERecoveryProcess(l2.identity, "process-2", l2.priv); err == nil {
		t.Fatal("a stale checkpoint anchor was accepted")
	}
}

func TestV2ConnectionCloseGapsNeedAResolvingReplayAndCannotBeForged(t *testing.T) {
	build := func(gaps, resolved int) (*SSERecoveryEvidenceReport, error) {
		l := newV2Ledger(t, "V2-CCGAP")
		l.add("process-1", "c1", state.SSERecoveryEvidenceConnectionAttempted, 0, nil)
		l.add("process-1", "c1", state.SSERecoveryEvidenceConnected, 0, nil)
		l.add("process-1", "c1", state.SSERecoveryEvidenceSubscribed, 0, nil)
		l.add("process-1", "c1", state.SSERecoveryEvidenceDisconnected, 0, nil)
		var appendErr error
		func() {
			defer func() { _ = recover() }()
			e := state.SSERecoveryEvidenceEvent{
				EventType: state.SSERecoveryEvidenceReplayReconciled, Identity: l.identity, SubscriberID: "subscriber-0", PrincipalID: "user-000000000001",
				TenantID: "tenant-000000000001", ProcessInstance: "process-1", ConnectionID: "c1", Outcome: "complete", InventorySHA256: strings.Repeat("a", 64),
				ReplayWindows: 1, ReplayFrames: 4, ConnectionCloseGaps: gaps, ConnectionCloseGapsResolved: resolved,
			}
			appendErr = l.store.AppendSSERecoveryEvidence(e, l.priv)
		}()
		if appendErr != nil {
			return nil, appendErr
		}
		l.add("process-1", "c1", state.SSERecoveryEvidenceFinalized, 0, func(e *state.SSERecoveryEvidenceEvent) { e.Outcome = "ok" })
		_ = l.store.Update(func(cp *state.Checkpoint) { cp.SSEResyncRequests, cp.ExpectedSSEClients = 0, 1 })
		return l.reconcile()
	}
	if r, err := build(2, 2); err != nil || !r.ReplayCoverageEstablished || r.ConnectionCloseGaps != 2 || r.ConnectionCloseGapsResolved != 2 {
		t.Fatalf("resolved connection-close gaps must keep replay credit and stay recorded: %v %+v", err, r)
	}
	// A signed "complete" event that admits an unresolved gap never earns credit.
	if r, err := build(2, 1); err != nil || r.ReplayCoverageEstablished {
		t.Fatalf("an unresolved connection-close gap must withhold credit: %v %+v", err, r)
	}
	// More resolutions than gaps is not a valid event.
	if _, err := build(1, 2); err == nil {
		t.Fatal("resolved > gaps must be rejected")
	}
}

// State-only classification must preserve the original negative report and strict replay verdict.
func TestV2StateRecoveryHistoryLink(t *testing.T) {
	for _, mode := range []string{"valid", "wrong-cursor", "no-link", "no-recovery", "gap", "intervening-attempt"} {
		t.Run(mode, func(t *testing.T) {
			l := newV2Ledger(t, "V2-STATE-ONLY")
			p := "process-1"
			add := func(c, typ string, g uint64, mut func(*state.SSERecoveryEvidenceEvent)) {
				l.add(p, c, typ, g, mut)
			}
			digest := strings.Repeat("a", 64)
			add("a", state.SSERecoveryEvidenceConnectionAttempted, 0, nil)
			add("a", state.SSERecoveryEvidenceConnected, 0, nil)
			add("a", state.SSERecoveryEvidenceSubscribed, 0, nil)
			add("a", state.SSERecoveryEvidenceDisconnected, 0, nil)
			add("a", state.SSERecoveryEvidenceReplayReconciled, 0, func(e *state.SSERecoveryEvidenceEvent) {
				e.Outcome, e.InventorySHA256, e.ReplayWindows, e.ReplayFrames = "complete", digest, 1, 4
			})
			add("b", state.SSERecoveryEvidenceConnectionAttempted, 0, nil)
			add("b", state.SSERecoveryEvidenceReconnected, 0, nil)
			add("b", state.SSERecoveryEvidenceSubscribed, 0, nil)
			add("b", state.SSERecoveryEvidenceDisconnected, 0, nil)
			add("b", state.SSERecoveryEvidenceReplayReconciled, 0, func(e *state.SSERecoveryEvidenceEvent) {
				e.Outcome, e.InventorySHA256, e.UnexplainedMissing = "ambiguous", "d2d8789e7a6d1c39586b9062644ac86264a6cf79a7417f7fcb035f47cc47dddb", 1
				e.HistoryCursorSHA256 = digest
				if mode == "gap" {
					e.Outcome, e.HistoryCursorSHA256 = "gap", ""
				}
			})
			if mode == "intervening-attempt" {
				add("failed", state.SSERecoveryEvidenceConnectionAttempted, 0, nil)
				add("failed", state.SSERecoveryEvidenceConnectionFailed, 0, nil)
			}
			add("c", state.SSERecoveryEvidenceConnectionAttempted, 0, nil)
			add("c", state.SSERecoveryEvidenceReconnected, 0, nil)
			add("c", state.SSERecoveryEvidenceResyncRequired, 1, nil)
			add("c", state.SSERecoveryEvidenceDisconnected, 1, nil)
			if mode != "no-link" && mode != "gap" {
				add("c", state.SSERecoveryEvidenceHistoryInvalidated, 1, func(e *state.SSERecoveryEvidenceEvent) {
					e.Outcome, e.HistoryPredecessor, e.HistoryCursorSHA256 = "unresolved", "b", digest
					if mode == "wrong-cursor" {
						e.HistoryCursorSHA256 = strings.Repeat("b", 64)
					}
				})
			}
			add("d", state.SSERecoveryEvidenceConnectionAttempted, 1, nil)
			add("d", state.SSERecoveryEvidenceReconnected, 1, nil)
			add("d", state.SSERecoveryEvidenceSubscribed, 1, nil)
			add("d", state.SSERecoveryEvidenceDisconnected, 1, nil)
			if mode == "no-recovery" {
				add("d", state.SSERecoveryEvidenceUnresolved, 1, func(e *state.SSERecoveryEvidenceEvent) { e.Outcome = "unresolved" })
			} else {
				add("d", state.SSERecoveryEvidenceRecoveryVerified, 1, func(e *state.SSERecoveryEvidenceEvent) { e.Outcome, e.BaselineSHA256 = "verified", digest })
			}
			add("d", state.SSERecoveryEvidenceFinalized, 1, nil)
			if err := l.store.Update(func(cp *state.Checkpoint) { cp.SSEResyncRequests = 1; cp.ExpectedSSEClients = 1 }); err != nil {
				t.Fatal(err)
			}
			report, err := l.reconcile()
			if mode == "wrong-cursor" || mode == "intervening-attempt" {
				if err == nil {
					t.Fatal("accepted contradictory history link")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if report.ReplayCoverageEstablished || report.UnexplainedMissing != 1 || report.StateRecoveryCandidate != (mode == "valid") {
				t.Fatalf("incorrect state-only classification: %+v", report)
			}
			if _, failures := mandatorySSERecoveryEvidenceReasons(report); len(failures) == 0 {
				t.Fatal("state-only candidate must not pass existing strict formal gate")
			}
		})
	}
}
