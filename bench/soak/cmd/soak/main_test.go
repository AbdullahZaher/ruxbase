package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/bench/soak/internal/state"
	"github.com/AbdullahZaher/ruxbase/bench/soak/internal/verifier"
)

func validBackupProofLine(cid string) string {
	return `{"campaignId":"` + cid + `","timestampUtc":"2026-11-23T00:00:00Z","restoreExitCode":0,"recoveryScope":"DATABASE_AND_STORAGE_METADATA_ONLY_EXCLUDES_OBJECT_PAYLOADS","databaseRestored":true,"storagePayloadsRestored":false,"migrationsCount":15,"restoredItemsCount":100,"rlsEnabled":true,"rolesVerified":true,"ownershipVerified":true,"grantsVerified":true,"policiesVerified":true,"tenantIsolationVerified":true,"dataIntegrityVerified":true,"storageMetadataVerified":true,"passed":true}` + "\n"
}

func TestCmdReconcileManifestMatchesAllWrittenFiles(t *testing.T) {
	dir := t.TempDir()
	start := time.Date(2026, 11, 16, 0, 0, 0, 0, time.UTC)
	end := start.Add(168*time.Hour + 2*time.Minute)
	const cid = "W11-05-168H-CMD-TEST"

	if err := state.WriteJSON(filepath.Join(dir, "state.json"), state.Checkpoint{
		CampaignID:                cid,
		Mode:                      "soak",
		Status:                    state.StatusSoakCompletedPendingAudit,
		InitializedAtUTC:          start.Add(-1 * time.Minute),
		OfficialStartUTC:          start,
		EarliestValidEndUTC:       start.Add(168 * time.Hour),
		TargetDurationSec:         (168 * time.Hour).Seconds(),
		FinalWorkloadHeartbeatUTC: end,
		LastHeartbeatUTC:          end,
		AttemptedOps:              1000,
		SuccessfulOps:             1000,
		HTTPRequestsAttempted:     1200,
		HTTPRequestsSucceeded:     1200,
		MutationsAttempted:        200,
		MutationsCommitted:        200,
	}); err != nil {
		t.Fatal(err)
	}
	if err := state.WriteJSON(filepath.Join(dir, "candidate-manifest.json"), state.CandidateManifest{
		CampaignID:             cid,
		GitCommitSHA:           "d7b9a3dc",
		LinuxBinarySHA256:      "deadbeef",
		DeployedBinarySHA256:   "deadbeef",
		DeployedBinaryVerified: true,
		PostgresVersion:        "18.7",
		AppliedMigrationsCount: 15,
		IsolationPassed:        true,
	}); err != nil {
		t.Fatal(err)
	}
	if err := state.WriteJSON(filepath.Join(dir, "worker-heartbeat.json"), state.WorkerHeartbeat{
		CampaignID:       cid,
		PID:              1,
		StartedAtUTC:     start.Format(time.RFC3339),
		LastHeartbeatUTC: end.Format(time.RFC3339),
	}); err != nil {
		t.Fatal(err)
	}

	fMet, _ := os.Create(filepath.Join(dir, "metrics.jsonl"))
	fWork, _ := os.Create(filepath.Join(dir, "workload.jsonl"))
	for i := range int(168*60) + 1 {
		ts := start.Add(time.Duration(i) * time.Minute).Format(time.RFC3339)
		_, _ = fMet.WriteString(`{"timestampUtc":"` + ts + `","elapsedSec":60,"healthReadyOk":true,"ruxbaseOps":{"runtime":{"goroutines":20,"heapAllocBytes":8388608,"liveHeapBytes":8388608}},"postgres":{"serverVersion":"18.7"},"host":{"diskFreePct":50}}` + "\n")
		_, _ = fWork.WriteString(`{"timestampUtc":"` + ts + `","success":100}` + "\n")
	}
	_ = fMet.Close()
	_ = fWork.Close()

	_ = os.WriteFile(filepath.Join(dir, "integrity.jsonl"), []byte(`{"timestampUtc":"`+end.Format(time.RFC3339)+`","campaignId":"`+cid+`","fullReconcile":true,"passed":true}`+"\n"), 0o640)
	_ = os.WriteFile(filepath.Join(dir, "backups.jsonl"), []byte(validBackupProofLine(cid)), 0o640)
	_ = os.WriteFile(filepath.Join(dir, "faults.jsonl"), []byte("{\"drill\":\"hour24_worker_kill\",\"passed\":true}\n{\"drill\":\"hour72_pg_disconnect\",\"passed\":true}\n{\"drill\":\"hour120_backup_restore\",\"passed\":true}\n"), 0o640)

	if err := cmdReconcile([]string{"--evidence-dir", dir, "--required-hours", "168"}); err != nil {
		t.Fatalf("cmdReconcile failed: %v", err)
	}
	if err := cmdAudit([]string{"--evidence-dir", dir, "--required-hours", "168"}); err != nil {
		t.Fatalf("cmdAudit failed after cmdReconcile: %v", err)
	}

	// Verify VerifySHA256Manifest passes with 0 mismatches (unlike v1.0.0 self-invalidation bug)
	ok, mismatches, checked, err := state.VerifySHA256Manifest(dir)
	if err != nil || !ok || len(mismatches) > 0 || checked < 6 {
		t.Fatalf("manifest verification failed: ok=%v mismatches=%v checked=%d err=%v", ok, mismatches, checked, err)
	}
	// Verify verifier.AuditCampaign independent check too
	av, err := verifier.AuditCampaign(dir, 168.0)
	if err != nil || av.Verdict != "W11-05_VERIFIED" {
		t.Fatalf("expected W11-05_VERIFIED, got %+v err=%v", av, err)
	}
}

func seedPilotCLIArtifacts(t *testing.T, dir, cid string, start, end time.Time, status state.CampaignStatus) {
	t.Helper()
	if err := state.WriteJSON(filepath.Join(dir, "state.json"), state.Checkpoint{
		CampaignID:                cid,
		Mode:                      "pilot",
		Status:                    status,
		InitializedAtUTC:          start.Add(-30 * time.Second),
		OfficialStartUTC:          start,
		EarliestValidEndUTC:       start.Add(time.Hour),
		TargetDurationSec:         3600,
		FinalWorkloadHeartbeatUTC: end,
		LastHeartbeatUTC:          end,
		AttemptedOps:              1000,
		SuccessfulOps:             1000,
		HTTPRequestsAttempted:     1200,
		HTTPRequestsSucceeded:     1200,
		MutationsAttempted:        200,
		MutationsCommitted:        200,
	}); err != nil {
		t.Fatal(err)
	}
	if err := state.WriteJSON(filepath.Join(dir, "candidate-manifest.json"), state.CandidateManifest{
		CampaignID:             cid,
		GitCommitSHA:           "5a9ed546b6df3cb4a6977a5bfc35f4e870777522",
		LinuxBinarySHA256:      "deadbeef",
		DeployedBinarySHA256:   "deadbeef",
		DeployedBinaryVerified: true,
		PostgresVersion:        "18.7",
		AppliedMigrationsCount: 15,
		IsolationPassed:        true,
	}); err != nil {
		t.Fatal(err)
	}
	if err := state.WriteJSON(filepath.Join(dir, "worker-heartbeat.json"), state.WorkerHeartbeat{
		CampaignID:       cid,
		PID:              1,
		StartedAtUTC:     start.Format(time.RFC3339),
		LastHeartbeatUTC: end.Format(time.RFC3339),
	}); err != nil {
		t.Fatal(err)
	}
	fMet, _ := os.Create(filepath.Join(dir, "metrics.jsonl"))
	fWork, _ := os.Create(filepath.Join(dir, "workload.jsonl"))
	for i := range 61 {
		ts := start.Add(time.Duration(i) * time.Minute).Format(time.RFC3339)
		_, _ = fMet.WriteString(`{"timestampUtc":"` + ts + `","elapsedSec":60,"healthReadyOk":true,"ruxbaseOps":{"runtime":{"goroutines":20,"heapAllocBytes":8388608,"liveHeapBytes":8388608}},"postgres":{"serverVersion":"18.7"},"host":{"diskFreePct":50}}` + "\n")
		_, _ = fWork.WriteString(`{"timestampUtc":"` + ts + `","success":100}` + "\n")
	}
	_ = fMet.Close()
	_ = fWork.Close()
	_ = os.WriteFile(filepath.Join(dir, "integrity.jsonl"), []byte(`{"timestampUtc":"`+end.Format(time.RFC3339)+`","campaignId":"`+cid+`","fullReconcile":true,"passed":true}`+"\n"), 0o640)
	_ = os.WriteFile(filepath.Join(dir, "backups.jsonl"), []byte(validBackupProofLine(cid)), 0o640)
}

func TestPilotExitGateExact3600sAndFreezeConsistency(t *testing.T) {
	start := time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC)

	// 1. Shortened 3528s (0.98h) pilot MUST be rejected by reconcile, audit, and freeze
	dirShort := filepath.Join(t.TempDir(), "W11-05-PILOT-SHORT")
	seedPilotCLIArtifacts(t, dirShort, "W11-05-PILOT-SHORT", start, start.Add(3528*time.Second), state.StatusPilotPassed)
	if err := cmdReconcile([]string{"--evidence-dir", dirShort, "--mode", "pilot", "--required-seconds", "3600"}); err == nil {
		t.Fatal("expected 3528s pilot reconcile to fail")
	}
	if err := cmdAudit([]string{"--evidence-dir", dirShort, "--mode", "pilot", "--required-seconds", "3600"}); err == nil {
		t.Fatal("expected 3528s pilot audit to fail")
	}
	if err := cmdFreeze([]string{"--pilot-dir", dirShort, "--evidence-dir", t.TempDir(), "--deployed-container=", "--postgres-container=", "--allow-unisolated"}); err == nil {
		t.Fatal("expected cmdFreeze to reject 3528s pilot")
	}

	// 2. Exact 3600s pilot -> reconcile PASS, audit returns PILOT_VERIFIED (never W11-05_VERIFIED), soak audit rejects
	dirOK := filepath.Join(t.TempDir(), "W11-05-PILOT-OK")
	seedPilotCLIArtifacts(t, dirOK, "W11-05-PILOT-OK", start, start.Add(3600*time.Second), state.StatusPilotPassed)
	if err := cmdReconcile([]string{"--evidence-dir", dirOK, "--mode", "pilot", "--required-seconds", "3600"}); err != nil {
		t.Fatalf("expected 3600s pilot reconcile to pass, got: %v", err)
	}
	if err := cmdAudit([]string{"--evidence-dir", dirOK, "--mode", "pilot", "--required-seconds", "3600"}); err != nil {
		t.Fatalf("expected 3600s pilot audit to return PILOT_VERIFIED, got: %v", err)
	}
	if err := cmdAudit([]string{"--evidence-dir", dirOK, "--mode", "soak", "--required-hours", "168"}); err == nil {
		t.Fatal("expected formal soak cmdAudit to reject pilot evidence")
	}

	// 3. Tampering finalized pilot manifest must block cmdFreeze even if reconcile had passed earlier
	_ = os.WriteFile(filepath.Join(dirOK, "rogue.jsonl"), []byte("tamper\n"), 0o640)
	if err := cmdFreeze([]string{"--pilot-dir", dirOK, "--evidence-dir", t.TempDir(), "--deployed-container=", "--postgres-container=", "--allow-unisolated"}); err == nil {
		t.Fatal("expected cmdFreeze to refuse pilot with unmanifested post-finalization artifact")
	}
}
