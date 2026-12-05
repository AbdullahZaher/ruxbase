package verifier

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/AbdullahZaher/ruxbase/bench/soak/internal/state"
)

func TestMandatorySSERecoveryEvidenceNeverYieldsFormalSuccessWhenAbsentOrInvalid(t *testing.T) {
	publicKey, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name   string
		setup  func(t *testing.T, dir string)
		inputs bool
	}{
		{name: "no external trust inputs", setup: func(*testing.T, string) {}},
		{name: "trust inputs but no ledger", setup: func(*testing.T, string) {}, inputs: true},
		{
			name:   "ledger that does not validate against the checkpoint anchor",
			inputs: true,
			setup: func(t *testing.T, dir string) {
				if err := os.WriteFile(filepath.Join(dir, "sse-recovery.jsonl"), []byte("{\"not\":\"signed\"}\n"), 0o640); err != nil {
					t.Fatal(err)
				}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := seedCampaignDir(t, 168.05, 1.5, 0, true)
			tc.setup(t, dir)
			opts := ReconcileOptions{RequiredHours: 168, RequireSSERecoveryEvidence: true}
			if tc.inputs {
				identity := verifierTestIdentity(t, "W11-05-168H-UNIT", publicKey)
				opts.SSERecoveryEvidenceIdentity = &identity
				opts.SSERecoveryEvidencePublicKey = publicKey
			}

			// Control: the same campaign passes when the evidence is diagnostic only.
			diagnostic := opts
			diagnostic.RequireSSERecoveryEvidence = false
			rep, err := ReconcileWithOptions(dir, diagnostic)
			if err != nil || rep.Verdict != "PASS" || rep.SSERecoveryEvidenceRole != SSERecoveryEvidenceRoleDiagnostic {
				t.Fatalf("diagnostic control must stay verdict-neutral: %v %+v", err, rep)
			}

			rep, err = ReconcileWithOptions(dir, opts)
			if err != nil {
				t.Fatal(err)
			}
			if rep.Verdict == "PASS" || rep.SSERecoveryEvidenceRole != SSERecoveryEvidenceRoleMandatory {
				t.Fatalf("mandatory evidence was not enforced: verdict=%s role=%s", rep.Verdict, rep.SSERecoveryEvidenceRole)
			}
			if len(rep.MissingEvidence) == 0 {
				t.Fatalf("missing mandatory evidence was not reported: %+v", rep)
			}

			if _, _, err := state.WriteSHA256Manifest(dir); err != nil {
				t.Fatal(err)
			}
			av, err := AuditCampaignWithOptions(dir, opts)
			if err != nil {
				t.Fatal(err)
			}
			if av.Verdict != "W11-05_INCOMPLETE_EVIDENCE" || av.Dimensions["sse_recovery_evidence"] != "NOT_VERIFIED" {
				t.Fatalf("audit certified without mandatory evidence: verdict=%s dims=%v", av.Verdict, av.Dimensions)
			}
		})
	}
}

func TestMandatorySSERecoveryEvidenceGate(t *testing.T) {
	valid := SSERecoveryEvidenceReport{EvidenceValid: true, Finalized: true}
	unfinalized := SSERecoveryEvidenceReport{EvidenceValid: true}
	failed := SSERecoveryEvidenceReport{FailureReasons: []string{"validate signed SSE recovery evidence: tampered"}}
	unresolved := valid
	unresolved.UnresolvedGenerations = []SSERecoveryUnresolvedGeneration{{Generation: 1, DiagnosticVerified: true}}
	promoted := valid
	promoted.FormalRecoveryCompleted = true

	for _, tc := range []struct {
		name                  string
		report                *SSERecoveryEvidenceReport
		wantMissing, wantFail bool
	}{
		{"absent", nil, true, false},
		{"invalid", &failed, true, false},
		{"incomplete finalization", &unfinalized, true, false},
		{"unresolved generation stays pending even when diagnostically verified", &unresolved, false, true},
		{"diagnostic report cannot carry formal completion", &promoted, false, true},
		{"valid finalized evidence with nothing to recover", &valid, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			missing, failures := mandatorySSERecoveryEvidenceReasons(tc.report)
			if (len(missing) > 0) != tc.wantMissing || (len(failures) > 0) != tc.wantFail {
				t.Fatalf("missing=%v failures=%v", missing, failures)
			}
		})
	}
}

func TestReconciliationReportMarksEvidenceRole(t *testing.T) {
	dir := seedCampaignDir(t, 168.05, 1.5, 0, true)
	rep, err := Reconcile(dir, 168)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(rep)
	if rep.SSERecoveryEvidenceRole != SSERecoveryEvidenceRoleDiagnostic || !json.Valid(raw) {
		t.Fatalf("default role must be diagnostic: %q", rep.SSERecoveryEvidenceRole)
	}
}

// A ledger that stopped at its capacity bound is a valid signed prefix without finalization.
// It must be reported incomplete, and mandatory acceptance must treat it as missing evidence.
func TestReconcileSSERecoveryEvidenceExhaustedPrefixIsIncompleteAndNotAcceptable(t *testing.T) {
	events := verifierTestRecoveryEvents("process-1", "connection-1", true)
	dir := t.TempDir()
	identity, publicKey, checkpoint := writeVerifierEvidence(t, dir, "VERIFY-SSE-EXHAUSTED", events[:len(events)-2])

	report, err := ReconcileSSERecoveryEvidence(SSERecoveryEvidenceReconcileOptions{
		EvidenceDir: dir, Identity: identity, PublicKey: publicKey, Checkpoint: checkpoint, ExpectedSubscribers: 1,
	})
	if err == nil || report.EvidenceValid || report.Finalized || len(report.FailureReasons) == 0 {
		t.Fatalf("truncated ledger was accepted: err=%v report=%+v", err, report)
	}
	if missing, _ := mandatorySSERecoveryEvidenceReasons(report); len(missing) == 0 {
		t.Fatal("mandatory acceptance accepted an incomplete ledger")
	}
}
