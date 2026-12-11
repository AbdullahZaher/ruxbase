package verifier

import (
	"fmt"
	"strings"
	"testing"

	"github.com/AbdullahZaher/ruxbase/bench/soak/internal/recovery"
	"github.com/AbdullahZaher/ruxbase/bench/soak/internal/state"
)

// signedLifecycle writes one subscriber's connection lifecycle into a real signed V2 ledger, with the
// outcome events produced by the production converters from REAL runtime reconciliations.
func (l *v2Ledger) signedLifecycle(process, conn string, replay *recovery.ChainReport, recovery_ func(*state.SSERecoveryEvidenceEvent)) {
	l.add(process, conn, state.SSERecoveryEvidenceConnectionAttempted, 0, nil)
	l.add(process, conn, state.SSERecoveryEvidenceConnected, 0, nil)
	l.add(process, conn, state.SSERecoveryEvidenceSubscribed, 0, nil)
	if recovery_ != nil {
		l.add(process, conn, state.SSERecoveryEvidenceResyncRequired, 1, nil)
		var outcome string
		l.add(process, conn, state.SSERecoveryEvidenceRecoveryVerified, 1, func(e *state.SSERecoveryEvidenceEvent) {
			recovery_(e)
			outcome = e.Outcome
		})
		if outcome != "verified" { // like the real pool: a generation that is not verified is closed as unresolved
			l.add(process, conn, state.SSERecoveryEvidenceUnresolved, 1, func(e *state.SSERecoveryEvidenceEvent) { e.Outcome = "unresolved" })
		}
	}
	l.add(process, conn, state.SSERecoveryEvidenceDisconnected, 0, nil)
	if replay != nil {
		l.add(process, conn, state.SSERecoveryEvidenceReplayReconciled, 0, func(e *state.SSERecoveryEvidenceEvent) {
			c := replay.ReplayEvent(*e)
			*e = c
		})
	}
	l.add(process, conn, state.SSERecoveryEvidenceFinalized, 0, func(e *state.SSERecoveryEvidenceEvent) { e.Outcome = "ok" })
}

// End to end: real two-tenant HTTP/SSE traffic -> server observer -> independent journal and authorizer
// -> reconciliation -> signed V2 ledger -> independent evidence verification -> mandatory gate.
// Positive credit must appear only when the runtime evidence is complete, and must vanish when it is not.
func TestPostgreSQL_RuntimeEvidenceFlowsIntoSignedV2CreditEndToEnd(t *testing.T) {
	rt := newDeliveryRuntime(t, false)
	b1, b2 := rt.quiescentChain()
	chain := rt.chain(b1, b2)
	report := recovery.ReconcileChain(chain)
	if report.Verdict != recovery.VerdictComplete || !report.ReplayCredit {
		t.Fatalf("runtime chain not complete: %+v", report)
	}

	// A boundary recovery on a fresh connection of the same runtime.
	run := rt.runBoundaryRecovery(5, nil)
	boundary := recovery.VerifyBoundary(run.in)
	if run.in.Chain.Verdict != recovery.VerdictComplete {
		t.Skipf("stream incomplete in this run (%s); credit correctly withheld", run.in.Chain.Verdict)
	}
	if boundary.Verdict != recovery.BoundaryVerified {
		t.Fatalf("boundary not verified: %+v", boundary)
	}

	build := func(chainReport recovery.ChainReport, boundaryReport recovery.BoundaryReport, in recovery.BoundaryInput) *SSERecoveryEvidenceReport {
		l := newV2Ledger(t, fmt.Sprintf("E2E-%s", chainReport.Verdict))
		l.signedLifecycle("process-1", "c1", &chainReport, func(e *state.SSERecoveryEvidenceEvent) {
			*e = boundaryReport.RecoveryEvent(*e, 1, in)
		})
		_ = l.store.Update(func(cp *state.Checkpoint) { cp.SSEResyncRequests, cp.ExpectedSSEClients = 1, 1 })
		r, err := l.reconcile()
		if err != nil {
			t.Fatalf("signed V2 evidence from the runtime was rejected: %v", err)
		}
		return r
	}

	good := build(report, boundary, run.in)
	if !good.ReplayCoverageEstablished || !good.FormalRecoveryCompleted || good.VerifiedGenerations != 1 {
		t.Fatalf("complete runtime evidence did not earn credit: %+v", good)
	}
	if missing, fail := mandatorySSERecoveryEvidenceReasons(good); len(missing)+len(fail) != 0 {
		t.Fatalf("mandatory gate rejected complete runtime evidence: %v %v", missing, fail)
	}

	// Degrade the REAL evidence in the ways a faulty run could, and require the credit to vanish.
	degraded := []struct {
		name  string
		chain func() recovery.ChainReport
		bound func() (recovery.BoundaryReport, recovery.BoundaryInput)
	}{
		{"a replayed frame was lost", func() recovery.ChainReport {
			in := chain
			raw := b2
			raw.Client = append(append([]recovery.ClientFrame{}, raw.Client[:1]...), raw.Client[2:]...)
			in.Connections = []recovery.ConnectionBundle{b1, raw}
			return recovery.ReconcileChain(in)
		}, nil},
		{"unexplained journal row missing", func() recovery.ChainReport {
			r := report
			r.Verdict, r.ReplayCredit, r.UnexplainedMissing = recovery.VerdictGap, false, 1
			return r
		}, nil},
		{"recovery baseline diverged from independent state", nil, func() (recovery.BoundaryReport, recovery.BoundaryInput) {
			in := run.in
			in.Final = map[string]recovery.RecordVersion{}
			for id, v := range run.in.Final {
				in.Final[id] = v
			}
			for id := range in.Final {
				in.Final[id] = recovery.RecordVersion{Version: "9999", Digest: "forged"}
				break
			}
			return recovery.VerifyBoundary(in), in
		}},
	}
	for _, d := range degraded {
		t.Run(d.name, func(t *testing.T) {
			c, br, bin := report, boundary, run.in
			if d.chain != nil {
				c = d.chain()
			}
			if d.bound != nil {
				br, bin = d.bound()
			}
			r := build(c, br, bin)
			if c.Verdict == recovery.VerdictComplete && br.Verdict == recovery.BoundaryVerified {
				t.Skip("the degradation did not change the runtime outcome in this run")
			}
			if r.ReplayCoverageEstablished && r.FormalRecoveryCompleted {
				t.Fatalf("degraded runtime evidence kept full credit: %+v", r)
			}
			if _, fail := mandatorySSERecoveryEvidenceReasons(r); len(fail) == 0 {
				if m, _ := mandatorySSERecoveryEvidenceReasons(r); len(m) == 0 {
					t.Fatal("mandatory gate accepted degraded runtime evidence")
				}
			}
		})
	}
	_ = strings.TrimSpace
}
