package state

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestOpenNeverResetsQualificationClockOnRestart(t *testing.T) {
	dir := t.TempDir()
	const cid = "W11-05-168H-TEST"

	s1, err := Open(dir, cid, "soak", 168*time.Hour)
	if err != nil {
		t.Fatalf("initial Open failed: %v", err)
	}
	cp1 := s1.Snapshot()
	if cp1.ProcessStarts != 1 {
		t.Fatalf("want processStarts=1, got %d", cp1.ProcessStarts)
	}
	if cp1.EarliestValidEndUTC.Sub(cp1.OfficialStartUTC) != 168*time.Hour {
		t.Fatalf("want exact 168h target window, got %v", cp1.EarliestValidEndUTC.Sub(cp1.OfficialStartUTC))
	}

	time.Sleep(20 * time.Millisecond)
	s2, err := Open(dir, cid, "soak", 168*time.Hour)
	if err != nil {
		t.Fatalf("resume Open failed: %v", err)
	}
	cp2 := s2.Snapshot()
	if !cp2.OfficialStartUTC.Equal(cp1.OfficialStartUTC) {
		t.Fatalf("qualification start clock was illegally reset: before=%v after=%v", cp1.OfficialStartUTC, cp2.OfficialStartUTC)
	}
	if !cp2.EarliestValidEndUTC.Equal(cp1.EarliestValidEndUTC) {
		t.Fatalf("earliest valid end clock was illegally modified: before=%v after=%v", cp1.EarliestValidEndUTC, cp2.OfficialStartUTC)
	}
	if cp2.ProcessStarts != 2 {
		t.Fatalf("want processStarts=2 after restart, got %d", cp2.ProcessStarts)
	}

	raw, err := os.ReadFile(filepath.Join(dir, "interruptions.jsonl"))
	if err != nil || !strings.Contains(string(raw), "process_restart") {
		t.Fatalf("expected process_restart interruption record, err=%v body=%q", err, string(raw))
	}

	if _, err := Open(dir, "DIFFERENT-ID", "soak", 168*time.Hour); err == nil {
		t.Fatal("expected error when opening existing campaign dir with mismatched campaign ID")
	}
}

func TestOpenRefusesTerminalFailedCampaignReuse(t *testing.T) {
	dir := t.TempDir()
	const cid = "W11-05-PILOT-FAILED"
	s, err := Open(dir, cid, "pilot", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Update(func(cp *Checkpoint) {
		cp.Status = StatusPilotFailed
		cp.EmergencyStopped = true
		cp.EmergencyStopReason = "test_stop"
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := Open(dir, cid, "pilot", time.Hour); err == nil || !strings.Contains(err.Error(), "refusing to reuse terminal") {
		t.Fatalf("expected terminal campaign reuse error, got %v", err)
	}
}

func TestLedgerMonotonicSeqAndPersistFailurePropagation(t *testing.T) {
	dir := t.TempDir()
	const cid = "W11-05-LEDGER-TEST"
	s, err := Open(dir, cid, "pilot", time.Hour)
	if err != nil {
		t.Fatal(err)
	}

	seq1, err := s.AppendLedger(LedgerEntry{OpID: "op-1", Phase: "intent", Kind: "record_create", TenantID: "t0"})
	if err != nil || seq1 != 1 {
		t.Fatalf("want seq=1 err=nil, got seq=%d err=%v", seq1, err)
	}
	seq2, err := s.AppendLedger(LedgerEntry{OpID: "op-1", Phase: "ack", Kind: "record_create", TenantID: "t0", EntityID: "e1"})
	if err != nil || seq2 != 2 {
		t.Fatalf("want seq=2 err=nil, got seq=%d err=%v", seq2, err)
	}

	// Simulate ledger persistence failure by replacing ledger.jsonl with a directory
	_ = os.Remove(filepath.Join(dir, "ledger.jsonl"))
	if err := os.Mkdir(filepath.Join(dir, "ledger.jsonl"), 0o750); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AppendLedger(LedgerEntry{OpID: "op-2", Phase: "intent", Kind: "record_create", TenantID: "t0"}); err == nil {
		t.Fatal("expected AppendLedger to fail when ledger.jsonl cannot be opened")
	}
	if got := s.Snapshot().LedgerPersistErrors; got != 1 {
		t.Fatalf("expected LedgerPersistErrors=1, got %d", got)
	}
}

func TestMetricsHandlerAndSHA256ManifestVerification(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir, "W11-05-168H-PROM", "soak", 168*time.Hour)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	_ = s.Update(func(cp *Checkpoint) {
		cp.AttemptedOps = 100
		cp.SuccessfulOps = 99
		cp.HTTPRequestsAttempted = 140
		cp.HTTPRequestsSucceeded = 139
		cp.FailedAppOps = 1
	})

	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	rec := httptest.NewRecorder()
	s.MetricsHandler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("want 200 on /metrics, got %d", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "ruxbase_soak_ops_success_total 99") || !strings.Contains(body, "ruxbase_soak_http_requests_success_total 139") {
		t.Fatalf("missing expected metrics in body: %s", body)
	}

	mPath, count, err := WriteSHA256Manifest(dir)
	if err != nil {
		t.Fatalf("WriteSHA256Manifest: %v", err)
	}
	if count < 1 {
		t.Fatalf("expected >=1 hashed file, got %d", count)
	}
	if _, err := os.Stat(mPath); err != nil {
		t.Fatalf("manifest missing: %v", err)
	}
	ok, mismatches, checked, err := VerifySHA256Manifest(dir)
	if err != nil || !ok || len(mismatches) > 0 || checked != count {
		t.Fatalf("VerifySHA256Manifest failed: ok=%v mismatches=%v checked=%d err=%v", ok, mismatches, checked, err)
	}
}

func TestLatestBackupStatusMatchesCampaign(t *testing.T) {
	dir := t.TempDir()
	validProof := `"restoreExitCode":0,"databaseRestored":true,"storagePayloadsRestored":false,"migrationsCount":15,"restoredItemsCount":100,"rlsEnabled":true,"rolesVerified":true,"ownershipVerified":true,"grantsVerified":true,"policiesVerified":true,"tenantIsolationVerified":true,"dataIntegrityVerified":true,"storageMetadataVerified":true`
	content := "{\"campaignId\":\"OTHER\",\"timestampUtc\":\"2026-11-27T01:00:00Z\"," + validProof + ",\"passed\":true}\n" +
		"{\"campaignId\":\"C1\",\"timestampUtc\":\"2026-11-27T02:00:00Z\"," + validProof + ",\"passed\":false}\n" +
		"{\"campaignId\":\"C1\",\"timestampUtc\":\"2026-11-27T03:00:00Z\"," + validProof + ",\"passed\":true}\n"
	if err := os.WriteFile(filepath.Join(dir, "backups.jsonl"), []byte(content), 0o640); err != nil {
		t.Fatal(err)
	}
	st, ts := LatestBackupStatus(dir, "C1")
	if st != "passed" || ts != "2026-11-27T03:00:00Z" {
		t.Fatalf("unexpected backup status: st=%q ts=%q", st, ts)
	}

	// Incomplete restoration proof with passed=true MUST fail closed.
	incomplete := "{\"campaignId\":\"C1\",\"timestampUtc\":\"2026-11-27T04:00:00Z\",\"passed\":true}\n"
	if err := os.WriteFile(filepath.Join(dir, "backups.jsonl"), []byte(content+incomplete), 0o640); err != nil {
		t.Fatal(err)
	}
	st, ts = LatestBackupStatus(dir, "C1")
	if st != "failed" || ts != "2026-11-27T04:00:00Z" {
		t.Fatalf("incomplete restoration proof must return failed, got st=%q ts=%q", st, ts)
	}
}

func TestLifecycleClockTransitionsAndManifestPostFinalization(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }

	// 1. Initialization phase must not count toward qualifying workload duration
	s, err := OpenWithOptions(dir, OpenOptions{
		CampaignID:         "W11-05-PILOT-CLOCK",
		Mode:               "pilot",
		TargetDuration:     time.Hour,
		DeferWorkloadStart: true,
		Now:                clock,
	})
	if err != nil {
		t.Fatal(err)
	}
	if s.Snapshot().Status != StatusInfrastructurePreparing || !s.Snapshot().OfficialStartUTC.IsZero() {
		t.Fatalf("expected INFRASTRUCTURE_PREPARING with zero OfficialStartUTC, got %+v", s.Snapshot())
	}

	// Simulate 120s infrastructure warmup, then start active workload
	now = now.Add(120 * time.Second)
	if err := s.StartActiveWorkload(time.Hour); err != nil {
		t.Fatal(err)
	}
	cp := s.Snapshot()
	if cp.Status != StatusPilotRunning || !cp.OfficialStartUTC.Equal(now) {
		t.Fatalf("expected PILOT_RUNNING at %v, got status=%s start=%v", now, cp.Status, cp.OfficialStartUTC)
	}

	// Simulate 3600s of active workload heartbeats
	now = now.Add(3600 * time.Second)
	if err := s.RecordWorkloadTick(func(c *Checkpoint) { c.AttemptedOps = 10 }); err != nil {
		t.Fatal(err)
	}
	// Draining and terminal transitions must NOT advance FinalWorkloadHeartbeatUTC
	workloadEnd := now
	now = now.Add(15 * time.Second)
	if err := s.TransitionToDraining(); err != nil {
		t.Fatal(err)
	}
	now = now.Add(5 * time.Second)
	if err := s.FinalizeTerminal(StatusPilotPassed); err != nil {
		t.Fatal(err)
	}
	finalCP := s.Snapshot()
	if finalCP.Status != StatusPilotPassed || !finalCP.FinalWorkloadHeartbeatUTC.Equal(workloadEnd) {
		t.Fatalf("draining/finalization illegally modified FinalWorkloadHeartbeatUTC: got %v want %v", finalCP.FinalWorkloadHeartbeatUTC, workloadEnd)
	}
	if err := s.RecordWorkloadTick(nil); err == nil {
		t.Fatal("expected RecordWorkloadTick to fail after terminal status")
	}

	// 2. Post-finalization extra file detection in VerifySHA256Manifest
	if _, _, err := WriteSHA256Manifest(dir); err != nil {
		t.Fatal(err)
	}
	if ok, mm, _, err := VerifySHA256Manifest(dir); err != nil || !ok || len(mm) != 0 {
		t.Fatalf("expected clean manifest verify, got ok=%v mm=%v err=%v", ok, mm, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "rogue_post_final.jsonl"), []byte("{}"), 0o640); err != nil {
		t.Fatal(err)
	}
	ok, mm, _, err := VerifySHA256Manifest(dir)
	if err != nil || ok || !strings.Contains(strings.Join(mm, ";"), "unmanifested post-finalization artifact: rogue_post_final.jsonl") {
		t.Fatalf("expected post-finalization artifact detection, got ok=%v mm=%v err=%v", ok, mm, err)
	}
}
