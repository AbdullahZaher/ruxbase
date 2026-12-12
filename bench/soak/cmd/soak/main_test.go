package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/bench/soak/internal/formalfixture"
	"github.com/AbdullahZaher/ruxbase/bench/soak/internal/state"
	"github.com/AbdullahZaher/ruxbase/bench/soak/internal/verifier"
)

func TestSSERecoveryPrivateKeyRequiresExplicitValidEnvironmentValue(t *testing.T) {
	t.Setenv("TEST_SSE_RECOVERY_KEY", "")
	if _, err := readSSERecoveryPrivateKey("TEST_SSE_RECOVERY_KEY"); err == nil {
		t.Fatal("missing opt-in signing key was accepted")
	}
	t.Setenv("TEST_SSE_RECOVERY_KEY", "not-base64")
	if _, err := readSSERecoveryPrivateKey("TEST_SSE_RECOVERY_KEY"); err == nil {
		t.Fatal("invalid signing key encoding was accepted")
	}
	t.Setenv("TEST_SSE_RECOVERY_KEY", base64.StdEncoding.EncodeToString(make([]byte, ed25519.PrivateKeySize)))
	if _, err := readSSERecoveryPrivateKey("TEST_SSE_RECOVERY_KEY"); err == nil {
		t.Fatal("inconsistent Ed25519 private key was accepted")
	}
	_, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TEST_SSE_RECOVERY_KEY", base64.StdEncoding.EncodeToString(privateKey))
	got, err := readSSERecoveryPrivateKey("TEST_SSE_RECOVERY_KEY")
	if err != nil || !got.Equal(privateKey) {
		t.Fatalf("valid signing key not loaded: err=%v", err)
	}
}

func TestSSERecoveryPrivateKeyFileRejectsSharedNonregularAndOversizeFiles(t *testing.T) {
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "signer.key")
	encoded := base64.StdEncoding.EncodeToString(key) + "\n"
	if err := os.WriteFile(path, []byte(encoded), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := readSSERecoveryPrivateKeyFile(path)
	if err != nil || !got.Equal(key) {
		t.Fatalf("owner-only key not loaded: %v", err)
	}
	if err := os.Chmod(path, 0o640); err != nil {
		t.Fatal(err)
	}
	if _, err := readSSERecoveryPrivateKeyFile(path); err == nil {
		t.Fatal("accepted a group-readable key file")
	}
	if _, err := readSSERecoveryPrivateKeyFile(dir); err == nil {
		t.Fatal("accepted a directory as a key file")
	}
	big := filepath.Join(dir, "oversize.key")
	if err := os.WriteFile(big, []byte(strings.Repeat(" ", 129)+encoded), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readSSERecoveryPrivateKeyFile(big); err == nil {
		t.Fatal("accepted an oversized key file")
	}
}

func TestSSERecoveryPrivateKeyIsRemovedFromChildProcessEnvironment(t *testing.T) {
	_, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TEST_SSE_RECOVERY_KEY", base64.StdEncoding.EncodeToString(privateKey))
	got, err := consumeSSERecoveryPrivateKey("TEST_SSE_RECOVERY_KEY")
	if err != nil || !got.Equal(privateKey) {
		t.Fatalf("valid signing key not consumed: err=%v", err)
	}
	if _, exists := os.LookupEnv("TEST_SSE_RECOVERY_KEY"); exists {
		t.Fatal("private signing key remains in the child process environment")
	}
}

func TestCmdRunCampaignKeepsSSERecoveryEvidenceDisabledByDefault(t *testing.T) {
	evidenceRoot := t.TempDir()
	campaignID := "SSE-DEFAULT-OFF"
	t.Setenv("RUXBASE_SSE_RECOVERY_PRIVATE_KEY", "")
	err := cmdRunCampaign([]string{
		"--campaign-id", campaignID,
		"--evidence-dir", evidenceRoot,
		"--data-dir", t.TempDir(),
		"--superuser-email", "soak-test@example.invalid",
		"--superuser-password", "unused-test-password",
		"--db", "invalid-dsn",
		"--duration", "1s",
		"--dev-non-qualifying",
		"--metrics-addr", "",
	}, true)
	if err == nil || strings.Contains(err.Error(), "SSE recovery") {
		t.Fatalf("default CLI path unexpectedly entered SSE recovery opt-in: %v", err)
	}

	campaignDir := filepath.Join(evidenceRoot, campaignID)
	raw, err := os.ReadFile(filepath.Join(campaignDir, "state.json"))
	if err != nil {
		t.Fatalf("legacy campaign state was not initialized: %v", err)
	}
	var checkpoint state.Checkpoint
	if err := json.Unmarshal(raw, &checkpoint); err != nil {
		t.Fatal(err)
	}
	if checkpoint.SSERecoveryEvidenceSeq != 0 || checkpoint.SSERecoveryEvidenceHash != "" {
		t.Fatalf("default campaign checkpoint changed SSE evidence anchor: %+v", checkpoint)
	}
	if _, err := os.Stat(filepath.Join(campaignDir, "sse-recovery.jsonl")); !os.IsNotExist(err) {
		t.Fatalf("default campaign unexpectedly created SSE evidence: %v", err)
	}
	if _, err := os.Stat(filepath.Join(campaignDir, "sse-recovery-trust.json")); !os.IsNotExist(err) {
		t.Fatalf("default campaign unexpectedly created an in-campaign trust file: %v", err)
	}
}

func TestSSERecoveryIdentityRequiresFrozenCandidateAndCleanMatchingTool(t *testing.T) {
	campaignDir := t.TempDir()
	repoDir := filepath.Join(t.TempDir(), "tool")
	if err := os.Mkdir(repoDir, 0o750); err != nil {
		t.Fatal(err)
	}
	runGit := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repoDir}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	runGit("init", "-q")
	runGit("config", "user.email", "soak-test@example.invalid")
	runGit("config", "user.name", "Soak Test")
	if err := os.WriteFile(filepath.Join(repoDir, "tool.go"), []byte("package tool\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	runGit("add", "tool.go")
	runGit("commit", "-q", "-m", "tool")
	revision := runGit("rev-parse", "HEAD")
	binaryPath := filepath.Join(t.TempDir(), "soak")
	if err := os.WriteFile(binaryPath, []byte("test binary"), 0o750); err != nil {
		t.Fatal(err)
	}
	_, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	const campaignID = "W11-05-SSE-TOOL-IDENTITY"
	if _, err := buildSSERecoveryEvidenceIdentity(campaignID, campaignDir, repoDir, binaryPath, revision, "false", privateKey, false, false); err == nil {
		t.Fatal("missing candidate manifest was accepted")
	}
	appBinaryHash, err := state.FileSHA256(binaryPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := state.WriteJSON(filepath.Join(campaignDir, "candidate-manifest.json"), state.CandidateManifest{
		CampaignID:        campaignID,
		GitCommitSHA:      strings.Repeat("a", 40),
		LinuxBinarySHA256: appBinaryHash,
	}); err != nil {
		t.Fatal(err)
	}
	identity, err := buildSSERecoveryEvidenceIdentity(campaignID, campaignDir, repoDir, binaryPath, revision, "false", privateKey, false, false)
	if err != nil {
		t.Fatalf("clean matching tooling identity rejected: %v", err)
	}
	if identity.CampaignID != campaignID || identity.ToolRevision != revision || identity.AppBinarySHA256 != appBinaryHash {
		t.Fatalf("unexpected provenance identity: %+v", identity)
	}
	if _, err := buildSSERecoveryEvidenceIdentity(campaignID, campaignDir, repoDir, binaryPath, strings.Repeat("0", 40), "false", privateKey, false, false); err == nil {
		t.Fatal("tool binary revision mismatch was accepted")
	}
	// Formal campaigns: the frozen candidate must carry the tool's compiled-in qualification profile.
	if _, err := buildSSERecoveryEvidenceIdentity(campaignID, campaignDir, repoDir, binaryPath, revision, "false", privateKey, true, false); err == nil {
		t.Fatal("a candidate frozen without the qualification profile was accepted for a formal campaign")
	}
	bound := state.CurrentProfileBinding()
	for name, m := range map[string]state.CandidateManifest{
		"wrong profile id":   {QualificationProfileID: "OTHER", QualificationProfileSHA256: bound.SHA256},
		"wrong profile hash": {QualificationProfileID: bound.ID, QualificationProfileSHA256: strings.Repeat("0", 64)},
	} {
		m.CampaignID, m.GitCommitSHA, m.LinuxBinarySHA256 = campaignID, strings.Repeat("a", 40), appBinaryHash
		if err := state.WriteJSON(filepath.Join(campaignDir, "candidate-manifest.json"), m); err != nil {
			t.Fatal(err)
		}
		if _, err := buildSSERecoveryEvidenceIdentity(campaignID, campaignDir, repoDir, binaryPath, revision, "false", privateKey, true, false); err == nil {
			t.Fatalf("%s was accepted for a formal campaign", name)
		}
	}
	if err := state.WriteJSON(filepath.Join(campaignDir, "candidate-manifest.json"), state.CandidateManifest{
		CampaignID: campaignID, GitCommitSHA: strings.Repeat("a", 40), LinuxBinarySHA256: appBinaryHash,
		QualificationProfileID: bound.ID, QualificationProfileSHA256: bound.SHA256,
	}); err != nil {
		t.Fatal(err)
	}
	formalIdentity, err := buildSSERecoveryEvidenceIdentity(campaignID, campaignDir, repoDir, binaryPath, revision, "false", privateKey, true, false)
	if err != nil || formalIdentity.SchemaVersion != state.SSERecoveryEvidenceSchemaV2 {
		t.Fatalf("a profile-bound candidate must yield a V2 evidence identity: %v %+v", err, formalIdentity)
	}
	if identity.SchemaVersion != 0 {
		t.Fatal("diagnostic identity must stay schema V1")
	}
	if err := os.WriteFile(filepath.Join(repoDir, "untracked"), []byte("dirty"), 0o640); err != nil {
		t.Fatal(err)
	}
	if _, err := buildSSERecoveryEvidenceIdentity(campaignID, campaignDir, repoDir, binaryPath, revision, "false", privateKey, false, false); err == nil {
		t.Fatal("dirty tooling checkout was accepted")
	}
}

func TestSSERecoveryTrustFileIsExternalPublicIdentityOnly(t *testing.T) {
	dir := t.TempDir()
	evidenceDir := filepath.Join(dir, "campaign")
	if err := os.Mkdir(evidenceDir, 0o750); err != nil {
		t.Fatal(err)
	}
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	identity := state.SSERecoveryEvidenceIdentity{
		CampaignID:       "TRUST-FILE-CAMPAIGN",
		AppRevision:      strings.Repeat("a", 40),
		AppBinarySHA256:  strings.Repeat("b", 64),
		ToolRevision:     strings.Repeat("c", 40),
		ToolBinarySHA256: strings.Repeat("d", 64),
		SignerKeySHA256:  state.SSERecoveryEvidencePublicKeyHash(publicKey),
	}
	trustPath := filepath.Join(dir, "sse-recovery-trust.json")
	if err := writeSSERecoveryTrustFile(trustPath, evidenceDir, identity, publicKey); err != nil {
		t.Fatal(err)
	}
	gotIdentity, gotPublicKey, err := readSSERecoveryTrustFile(trustPath, evidenceDir)
	if err != nil || gotIdentity != identity || !gotPublicKey.Equal(publicKey) {
		t.Fatalf("external trust identity mismatch: identity=%+v err=%v", gotIdentity, err)
	}
	raw, err := os.ReadFile(trustPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), base64.StdEncoding.EncodeToString(privateKey)) {
		t.Fatal("private signing key was written to trust file")
	}
	if err := writeSSERecoveryTrustFile(trustPath, evidenceDir, identity, publicKey); err != nil {
		t.Fatalf("same pinned signer could not reuse external trust file after restart: %v", err)
	}
	changedIdentity := identity
	changedIdentity.AppRevision = strings.Repeat("e", 40)
	if err := writeSSERecoveryTrustFile(trustPath, evidenceDir, changedIdentity, publicKey); err == nil {
		t.Fatal("trust output accepted an existing file with a different identity")
	}
	if err := writeSSERecoveryTrustFile(filepath.Join(evidenceDir, "trust.json"), evidenceDir, identity, publicKey); err == nil {
		t.Fatal("trust output inside the evidence directory was accepted")
	}
}

func TestCmdReconcileAddsTrustedSSERecoverySubreport(t *testing.T) {
	dir := t.TempDir()
	const campaignID = "RECONCILE-SSE-TRUSTED"
	store, err := state.Open(dir, campaignID, "pilot", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	identity := state.SSERecoveryEvidenceIdentity{
		CampaignID:       campaignID,
		AppRevision:      strings.Repeat("a", 40),
		AppBinarySHA256:  strings.Repeat("b", 64),
		ToolRevision:     strings.Repeat("c", 40),
		ToolBinarySHA256: strings.Repeat("d", 64),
		SignerKeySHA256:  state.SSERecoveryEvidencePublicKeyHash(publicKey),
	}
	connection := "connection-1"
	for _, eventType := range []string{
		state.SSERecoveryEvidenceConnectionAttempted,
		state.SSERecoveryEvidenceConnected,
		state.SSERecoveryEvidenceSubscribed,
		state.SSERecoveryEvidenceResyncRequired,
		state.SSERecoveryEvidenceUnresolved,
		state.SSERecoveryEvidenceDisconnected,
		state.SSERecoveryEvidenceFinalized,
	} {
		generation := uint64(0)
		outcome := ""
		if eventType == state.SSERecoveryEvidenceResyncRequired || eventType == state.SSERecoveryEvidenceUnresolved {
			generation = 1
		}
		if eventType == state.SSERecoveryEvidenceUnresolved {
			outcome = "unresolved"
		}
		if eventType == state.SSERecoveryEvidenceFinalized {
			generation = 1
			outcome = "ok"
		}
		if err := store.AppendSSERecoveryEvidence(state.SSERecoveryEvidenceEvent{
			EventType:       eventType,
			Identity:        identity,
			SubscriberID:    "subscriber-0",
			PrincipalID:     "user-000000000001",
			TenantID:        "tenant-000000000001",
			ProcessInstance: "process-1",
			ConnectionID:    connection,
			Generation:      generation,
			Outcome:         outcome,
		}, privateKey); err != nil {
			t.Fatalf("append %s: %v", eventType, err)
		}
	}
	if err := store.Update(func(cp *state.Checkpoint) {
		cp.ExpectedSSEClients = 1
		cp.SSEResyncRequests = 1
	}); err != nil {
		t.Fatal(err)
	}
	trustPath := filepath.Join(t.TempDir(), "sse-recovery-trust.json")
	if err := writeSSERecoveryTrustFile(trustPath, dir, identity, publicKey); err != nil {
		t.Fatal(err)
	}

	// The diagnostic is valid, but the pilot's ordinary formal evidence remains incomplete.
	if err := cmdReconcile([]string{
		"--evidence-dir", dir,
		"--mode", "pilot",
		"--required-seconds", "1",
		"--sse-recovery-trust-file", trustPath,
	}); err == nil {
		t.Fatal("incomplete pilot should retain its ordinary non-PASS exit status")
	}
	raw, err := os.ReadFile(filepath.Join(dir, "final-reconciliation.json"))
	if err != nil {
		t.Fatal(err)
	}
	var report verifier.ReconciliationReport
	if err := json.Unmarshal(raw, &report); err != nil {
		t.Fatal(err)
	}
	if report.SSERecoveryEvidence == nil || !report.SSERecoveryEvidence.EvidenceValid ||
		report.SSERecoveryEvidence.FormalRecoveryCompleted || report.SSERecoveryEvidence.ReplayCoverageEstablished {
		t.Fatalf("trusted opt-in subreport missing or promoted: %+v", report.SSERecoveryEvidence)
	}
}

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
		GitCommitSHA:           "d7b9a3dcd55ea14beadeeecaec065b23eeb5f345",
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

	// the official campaign is bound to the formal profile with signed V2 evidence and an external trust file
	trust := formalfixture.Formalize(t, dir)
	trustPath := filepath.Join(t.TempDir(), "sse-trust.json")
	if err := writeSSERecoveryTrustFile(trustPath, dir, trust.Identity, trust.Pub); err != nil {
		t.Fatal(err)
	}
	if err := cmdReconcile([]string{"--evidence-dir", dir, "--required-hours", "168", "--sse-recovery-trust-file", trustPath}); err != nil {
		t.Fatalf("cmdReconcile failed: %v", err)
	}
	if err := cmdAudit([]string{"--evidence-dir", dir, "--required-hours", "168", "--sse-recovery-trust-file", trustPath}); err != nil {
		t.Fatalf("cmdAudit failed after cmdReconcile: %v", err)
	}

	// Verify VerifySHA256Manifest passes with 0 mismatches (unlike v1.0.0 self-invalidation bug)
	ok, mismatches, checked, err := state.VerifySHA256Manifest(dir)
	if err != nil || !ok || len(mismatches) > 0 || checked < 6 {
		t.Fatalf("manifest verification failed: ok=%v mismatches=%v checked=%d err=%v", ok, mismatches, checked, err)
	}
	// Verify verifier.AuditCampaign independent check too
	av, err := verifier.AuditCampaignWithOptions(dir, verifier.ReconcileOptions{
		RequiredHours: 168.0, SSERecoveryEvidenceIdentity: &trust.Identity, SSERecoveryEvidencePublicKey: trust.Pub,
	})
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
	// A qualifying pilot is bound to the formal profile and carries signed V2 evidence; its trust file is
	// external to the evidence directory.
	trust := formalfixture.Formalize(t, dirOK)
	trustPath := filepath.Join(t.TempDir(), "sse-trust.json")
	if err := writeSSERecoveryTrustFile(trustPath, dirOK, trust.Identity, trust.Pub); err != nil {
		t.Fatal(err)
	}
	if err := cmdReconcile([]string{"--evidence-dir", dirOK, "--mode", "pilot", "--required-seconds", "3600"}); err == nil {
		t.Fatal("a formal pilot passed reconciliation without its external trust file")
	}
	if err := cmdReconcile([]string{"--evidence-dir", dirOK, "--mode", "pilot", "--required-seconds", "3600", "--sse-recovery-trust-file", trustPath}); err != nil {
		t.Fatalf("expected 3600s pilot reconcile to pass, got: %v", err)
	}
	if err := cmdAudit([]string{"--evidence-dir", dirOK, "--mode", "pilot", "--required-seconds", "3600", "--sse-recovery-trust-file", trustPath}); err != nil {
		t.Fatalf("expected 3600s pilot audit to return PILOT_VERIFIED, got: %v", err)
	}
	if err := cmdAudit([]string{"--evidence-dir", dirOK, "--mode", "soak", "--required-hours", "168", "--sse-recovery-trust-file", trustPath}); err == nil {
		t.Fatal("expected formal soak cmdAudit to reject pilot evidence")
	}

	// 3. Tampering finalized pilot manifest must block cmdFreeze even if reconcile had passed earlier
	_ = os.WriteFile(filepath.Join(dirOK, "rogue.jsonl"), []byte("tamper\n"), 0o640)
	if err := cmdFreeze([]string{"--pilot-dir", dirOK, "--evidence-dir", t.TempDir(), "--deployed-container=", "--postgres-container=", "--allow-unisolated", "--sse-recovery-trust-file", trustPath, "--require-sse-recovery-evidence"}); err == nil {
		t.Fatal("expected cmdFreeze to refuse pilot with unmanifested post-finalization artifact")
	}
}

func TestMandatorySSERecoveryEvidenceRequiresExternalTrustInputs(t *testing.T) {
	if _, _, err := loadSSERecoveryVerificationInputs("", true, t.TempDir()); err == nil {
		t.Fatal("mandatory evidence without a trust file was accepted")
	}
	identity, key, err := loadSSERecoveryVerificationInputs("", false, t.TempDir())
	if err != nil || identity != nil || key != nil {
		t.Fatalf("diagnostic mode must not require trust inputs: %v", err)
	}
	for _, run := range []func([]string) error{cmdReconcile, cmdAudit} {
		if err := run([]string{"--evidence-dir", t.TempDir(), "--require-sse-recovery-evidence"}); err == nil {
			t.Fatal("reconcile/audit accepted mandatory evidence without a trust file")
		}
	}
}
