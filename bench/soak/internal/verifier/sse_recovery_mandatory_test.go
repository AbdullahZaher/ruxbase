package verifier

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/bench/soak/internal/state"
)

func TestMandatorySSERecoveryEvidenceNeverYieldsFormalSuccessWhenAbsentOrInvalid(t *testing.T) {
	cases := []struct {
		name  string
		setup func(t *testing.T, dir string)
		trust bool
	}{
		{name: "no external trust inputs", setup: func(*testing.T, string) {}},
		{name: "trust inputs but the ledger is gone", trust: true, setup: func(t *testing.T, dir string) {
			if err := os.Remove(filepath.Join(dir, "sse-recovery.jsonl")); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "ledger that does not validate against the checkpoint anchor", trust: true, setup: func(t *testing.T, dir string) {
			if err := os.WriteFile(filepath.Join(dir, "sse-recovery.jsonl"), []byte("{\"not\":\"signed\"}\n"), 0o640); err != nil {
				t.Fatal(err)
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// Control: the same formal campaign with its genuine signed V2 evidence passes, so any
			// failure below is caused by the evidence and by nothing else.
			control := seedCampaignDir(t, 168.05, 1.5, 0, true)
			if rep, err := reconcileT(control, 168); err != nil || rep.Verdict != "PASS" || rep.FormalProfile == nil || len(rep.FormalProfile.Evaluated) != len(rep.FormalProfile.Required) {
				t.Fatalf("control formal campaign must pass with every profile dimension evaluated: %v %+v", err, rep)
			}

			dir := seedCampaignDir(t, 168.05, 1.5, 0, true)
			tc.setup(t, dir)
			opts := ReconcileOptions{RequiredHours: 168} // the mandatory flag is NOT set: the profile must force it
			if tc.trust {
				opts = withSeedTrust(dir, opts)
			}
			rep, err := ReconcileWithOptions(dir, opts)
			if err != nil {
				t.Fatal(err)
			}
			if rep.Verdict == "PASS" || rep.SSERecoveryEvidenceRole != SSERecoveryEvidenceRoleMandatory {
				t.Fatalf("a formal campaign passed without valid mandatory evidence (flag omitted): verdict=%s role=%s", rep.Verdict, rep.SSERecoveryEvidenceRole)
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
			if av.Verdict == "W11-05_VERIFIED" || av.Dimensions["sse_recovery_evidence"] == "VERIFIED" {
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
	rep, err := reconcileT(dir, 168)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(rep)
	if rep.SSERecoveryEvidenceRole != SSERecoveryEvidenceRoleMandatory || !json.Valid(raw) {
		t.Fatalf("a formal campaign must run the mandatory path without any flag: %q", rep.SSERecoveryEvidenceRole)
	}
	// Genuinely non-qualifying execution keeps the verdict-neutral diagnostic default.
	dev := seedCampaignDirWithOpts(t, campaignSeedOpts{Mode: "soak", Elapsed: 5 * time.Minute, TargetDuration: 5 * time.Minute, NonQualifyingDevMode: true})
	devRep, err := Reconcile(dev, 168)
	if err != nil || devRep.SSERecoveryEvidenceRole != SSERecoveryEvidenceRoleDiagnostic || devRep.FormalProfile != nil {
		t.Fatalf("non-qualifying campaigns must keep diagnostic defaults and no formal profile: %v role=%q", err, devRep.SSERecoveryEvidenceRole)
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
