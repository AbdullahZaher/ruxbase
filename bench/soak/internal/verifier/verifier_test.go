package verifier

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/bench/soak/internal/journeys"
	"github.com/AbdullahZaher/ruxbase/bench/soak/internal/state"
	"github.com/AbdullahZaher/ruxbase/bench/soak/internal/telemetry"
)

type campaignSeedOpts struct {
	Mode                 string
	Status               state.CampaignStatus
	Elapsed              time.Duration
	WorkloadElapsed      *time.Duration
	TargetDuration       time.Duration
	LiveHeapDriftMiB     float64
	CrossTenantLeaks     int64
	IncludeFaults        bool
	NonQualifyingDevMode bool
	ClockShiftWorkload   time.Duration
	ClockShiftStart      time.Duration
	OmitFinalWorkloadHB  bool
	DisqualifyingInt     bool
}

func seedCampaignDir(t *testing.T, elapsedHours float64, liveHeapDriftMiB float64, leaks int64, includeFaults bool) string {
	t.Helper()
	return seedCampaignDirWithOpts(t, campaignSeedOpts{
		Mode:             "soak",
		Status:           state.StatusSoakCompletedPendingAudit,
		Elapsed:          time.Duration(elapsedHours * float64(time.Hour)),
		TargetDuration:   168 * time.Hour,
		LiveHeapDriftMiB: liveHeapDriftMiB,
		CrossTenantLeaks: leaks,
		IncludeFaults:    includeFaults,
	})
}

func seedCampaignDirWithOpts(t *testing.T, o campaignSeedOpts) string {
	t.Helper()
	dir := t.TempDir()
	mode := o.Mode
	if mode == "" {
		mode = "soak"
	}
	target := o.TargetDuration
	if target == 0 {
		if mode == "pilot" {
			target = time.Hour
		} else {
			target = 168 * time.Hour
		}
	}
	status := o.Status
	if status == "" {
		if mode == "pilot" {
			status = state.StatusPilotPassed
		} else {
			status = state.StatusSoakCompletedPendingAudit
		}
	}

	initTime := time.Date(2026, 11, 15, 23, 55, 0, 0, time.UTC)
	start := time.Date(2026, 11, 16, 0, 0, 0, 0, time.UTC).Add(o.ClockShiftStart)
	workloadElapsed := o.Elapsed
	if o.WorkloadElapsed != nil {
		workloadElapsed = *o.WorkloadElapsed
	}
	workloadEnd := start.Add(workloadElapsed).Add(o.ClockShiftWorkload)
	end := start.Add(o.Elapsed)

	cid := "W11-05-168H-UNIT"
	if mode == "pilot" {
		cid = "W11-05-PILOT-UNIT"
	}

	cp := state.Checkpoint{
		CampaignID:            cid,
		Mode:                  mode,
		Status:                status,
		NonQualifyingDevMode:  o.NonQualifyingDevMode,
		InitializedAtUTC:      initTime,
		OfficialStartUTC:      start,
		EarliestValidEndUTC:   start.Add(target),
		TargetDurationSec:     target.Seconds(),
		LastHeartbeatUTC:      end,
		DrainingStartedAtUTC:  end,
		CompletedAtUTC:        end.Add(2 * time.Second),
		ProcessStarts:         1,
		AttemptedOps:          500000,
		SuccessfulOps:         499900,
		HTTPRequestsAttempted: 620000,
		HTTPRequestsSucceeded: 619900,
		MutationsAttempted:    120000,
		MutationsCommitted:    120000,
		FailedAppOps:          100,
		CrossTenantChecks:     25000,
		CrossTenantLeaks:      o.CrossTenantLeaks,
	}
	if !o.OmitFinalWorkloadHB {
		cp.FinalWorkloadHeartbeatUTC = workloadEnd
	}
	if err := state.WriteJSON(filepath.Join(dir, "state.json"), cp); err != nil {
		t.Fatal(err)
	}
	if err := state.WriteJSON(filepath.Join(dir, "candidate-manifest.json"), state.CandidateManifest{
		CampaignID:             cid,
		GitCommitSHA:           "d7b9a3dcd55ea14beadeeecaec065b23eeb5f345",
		LinuxBinarySHA256:      "abc123",
		DeployedBinarySHA256:   "abc123",
		DeployedBinaryVerified: true,
		PostgresVersion:        "18.7",
		AppliedMigrationsCount: 15,
		IsolationPassed:        true,
	}); err != nil {
		t.Fatal(err)
	}
	if err := state.WriteJSON(filepath.Join(dir, "worker-heartbeat.json"), state.WorkerHeartbeat{
		CampaignID:       cid,
		PID:              101,
		StartedAtUTC:     start.Format(time.RFC3339),
		LastHeartbeatUTC: end.Format(time.RFC3339),
		JobsCompleted:    1000,
	}); err != nil {
		t.Fatal(err)
	}

	totalSamples := max(int(o.Elapsed.Minutes()), 20)
	sampleStep := max(o.Elapsed/time.Duration(totalSamples), time.Second)
	fMet, err := os.Create(filepath.Join(dir, "metrics.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	fWork, err := os.Create(filepath.Join(dir, "workload.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	for i := range totalSamples {
		frac := float64(i) / float64(max(totalSamples-1, 1))
		liveBytes := uint64((100.0 + o.LiveHeapDriftMiB*frac) * 1024 * 1024)
		// Deliberately inject 30% GC sawtooth oscillation in HeapAllocBytes while LiveHeapBytes stays steady
		sawtooth := uint64(((i % 3) * 12) * 1024 * 1024)
		ops := &telemetry.RuxbaseOpsSnapshot{}
		ops.Runtime.LiveHeapBytes = liveBytes
		ops.Runtime.HeapAllocBytes = liveBytes + sawtooth
		ops.Runtime.Goroutines = 40
		ts := start.Add(time.Duration(i) * sampleStep).Format(time.RFC3339)
		_ = appendTestLine(fMet, telemetry.Sample{
			TimestampUTC:  ts,
			ElapsedSec:    (time.Duration(i) * sampleStep).Seconds(),
			HealthReadyOK: true,
			RuxbaseOps:    ops,
			Postgres: &telemetry.PostgresMetrics{
				ServerVersion:          "18.7",
				ReplicationSlotsStatus: "CONFIGURED",
				LogicalWALStatus:       "CONFIGURED",
				StandbyStatus:          telemetry.StatusNotConfigured,
			},
			Host: telemetry.HostMetrics{DiskFreePct: 50.0},
		})
		_ = appendTestLine(fWork, map[string]any{
			"timestampUtc": ts,
			"success":      300,
		})
	}
	_ = fMet.Close()
	_ = fWork.Close()

	if err := writeTestLineFile(filepath.Join(dir, "integrity.jsonl"), IntegrityCheckReport{
		TimestampUTC:          end.Format(time.RFC3339),
		CampaignID:            cid,
		FullReconcile:         true,
		Passed:                true,
		StatusLabel:           "PASSED",
		RLSEnabled:            true,
		RuntimeRoleRestricted: true,
		ReleaseBlockersPassed: true,
		DirectSQLVisibility:   "OWNER_VISIBLE",
	}); err != nil {
		t.Fatal(err)
	}
	if err := writeTestLineFile(filepath.Join(dir, "backups.jsonl"), validTestBackupRecord(cid, end)); err != nil {
		t.Fatal(err)
	}
	if o.IncludeFaults {
		fFault, err := os.Create(filepath.Join(dir, "faults.jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		for _, drill := range []string{"hour24_worker_kill", "hour72_pg_disconnect", "hour120_backup_restore"} {
			_ = appendTestLine(fFault, map[string]any{"drill": drill, "passed": true})
		}
		_ = fFault.Close()
	}
	if o.DisqualifyingInt {
		if err := writeTestLineFile(filepath.Join(dir, "interruptions.jsonl"), state.InterruptionEvent{
			TimestampUTC:  start.Add(30 * time.Minute).Format(time.RFC3339),
			Kind:          "ruxbase_downtime",
			GapSeconds:    45.0,
			Disqualifying: true,
			Detail:        "ruxbase crashed during soak window",
		}); err != nil {
			t.Fatal(err)
		}
	}
	if !o.NonQualifyingDevMode && target >= time.Hour {
		formalizeSeedDir(t, dir)
	}
	return dir
}

func validTestBackupRecord(cid string, ts time.Time) state.BackupRecord {
	return state.BackupRecord{
		CampaignID:                  cid,
		TimestampUTC:                ts.Format(time.RFC3339),
		RestoreExitCode:             0,
		RecoveryScope:               "DATABASE_AND_STORAGE_METADATA_ONLY_EXCLUDES_OBJECT_PAYLOADS",
		DatabaseRestored:            true,
		StoragePayloadsRestored:     false,
		MigrationsCount:             15,
		PrimaryMigrationsCount:      15,
		RestoredItemsCount:          100,
		RestoredStorageMetadataRows: 10,
		RLSEnabled:                  true,
		RolesVerified:               true,
		OwnershipVerified:           true,
		GrantsVerified:              true,
		PoliciesVerified:            true,
		TenantIsolationVerified:     true,
		DataIntegrityVerified:       true,
		StorageMetadataVerified:     true,
		Passed:                      true,
	}
}

func appendTestLine(f *os.File, v any) error {
	b, err := jsonMarshal(v)
	if err != nil {
		return err
	}
	_, err = f.Write(append(b, '\n'))
	return err
}

func writeTestLineFile(path string, v any) error {
	b, err := jsonMarshal(v)
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(b, '\n'), 0o640)
}

func TestReconstructExpectedLedgerLifecycle(t *testing.T) {
	okTrue := true
	okFalse := false
	entries := []state.LedgerEntry{
		{Seq: 1, OpID: "op-1", Phase: "intent", Kind: "record_create", TenantID: "t0", ExpectedText: "T1", ExpectedHash: journeys.CanonicalRecordChecksum("op-1", "T1")},
		{Seq: 2, OpID: "op-1", Phase: "ack", Kind: "record_create", TenantID: "t0", EntityID: "id1", ExpectedText: "T1", ExpectedHash: journeys.CanonicalRecordChecksum("op-1", "T1"), Committed: &okTrue},
		{Seq: 3, OpID: "op-2", Phase: "intent", Kind: "record_update", TenantID: "t0", EntityID: "id1", ExpectedText: "T2", ExpectedHash: journeys.CanonicalRecordChecksum("op-2", "T2")},
		{Seq: 4, OpID: "op-2", Phase: "ack", Kind: "record_update", TenantID: "t0", EntityID: "id1", ExpectedText: "T2", ExpectedHash: journeys.CanonicalRecordChecksum("op-2", "T2"), Committed: &okTrue},
		{Seq: 5, OpID: "op-3", Phase: "intent", Kind: "record_create", TenantID: "t0", ExpectedText: "T3", ExpectedHash: journeys.CanonicalRecordChecksum("op-3", "T3")},
		{Seq: 6, OpID: "op-3", Phase: "ack", Kind: "record_create", TenantID: "t0", EntityID: "id2", ExpectedText: "T3", ExpectedHash: journeys.CanonicalRecordChecksum("op-3", "T3"), Committed: &okTrue},
		{Seq: 7, OpID: "op-4", Phase: "intent", Kind: "record_delete", TenantID: "t0", EntityID: "id2", Deleted: true},
		{Seq: 8, OpID: "op-4", Phase: "ack", Kind: "record_delete", TenantID: "t0", EntityID: "id2", Deleted: true, Committed: &okTrue},
		// Rejected update should leave id1 at op-2 state!
		{Seq: 9, OpID: "op-5", Phase: "intent", Kind: "record_update", TenantID: "t0", EntityID: "id1", ExpectedText: "BAD"},
		{Seq: 10, OpID: "op-5", Phase: "ack", Kind: "record_update", TenantID: "t0", EntityID: "id1", ExpectedText: "BAD", Committed: &okFalse},
	}

	rec := ReconstructExpectedLedger(entries)
	if len(rec.Malformations) != 0 || len(rec.OrderedEntities) != 2 || rec.MaxSeq != 10 {
		t.Fatalf("unexpected reconstruction: %+v", rec)
	}
	if rec.ByOpID["op-2"] == nil || rec.ByEntity["id1"] == nil || rec.ByEntity["id1"].LastSeq != 10 {
		t.Fatalf("expected ByOpID/ByEntity/LastSeq indexing, got %+v", rec.ByEntity["id1"])
	}
	if rec.OrderedEntities[0].OpID != "op-2" || rec.OrderedEntities[0].ExpectedText != "T2" || !rec.OrderedEntities[0].ExpectedPresent {
		t.Fatalf("id1 should reflect committed op-2 (not rejected op-5), got %+v", rec.OrderedEntities[0])
	}
	if !rec.OrderedEntities[1].Deleted || rec.OrderedEntities[1].ExpectedPresent {
		t.Fatalf("id2 should be marked Deleted, got %+v", rec.OrderedEntities[1])
	}
}

func TestReconcileAndA11AuditVerdictsAndCompletenessGates(t *testing.T) {
	// 1. Complete 168h clean campaign (even with 30% GC HeapAlloc sawtooth, steady LiveHeapBytes passes 5% gate!)
	dirOK := seedCampaignDir(t, 168.05, 1.5, 0, true)
	rep, err := reconcileT(dirOK, 168.0)
	if err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	if rep.Verdict != "PASS" || rep.Trends.MemoryMetricUsed != "live_heap_post_gc" {
		t.Fatalf("expected PASS using live_heap_post_gc, got verdict=%s metric=%s (missing=%v failures=%v)", rep.Verdict, rep.Trends.MemoryMetricUsed, rep.MissingEvidence, rep.FailureReasons)
	}
	if _, _, err := state.WriteSHA256Manifest(dirOK); err != nil {
		t.Fatalf("WriteSHA256Manifest: %v", err)
	}
	av, err := auditT(dirOK, 168.0)
	if err != nil {
		t.Fatalf("AuditCampaign: %v", err)
	}
	if av.Verdict != "W11-05_VERIFIED" || !av.ManifestVerified {
		t.Fatalf("expected W11-05_VERIFIED, got %+v", av)
	}

	// 2. Shortened run (12h < 168h) -> INCOMPLETE / W11-05_INCOMPLETE_EVIDENCE
	dirShort := seedCampaignDir(t, 12.0, 0.5, 0, false)
	repShort, _ := reconcileT(dirShort, 168.0)
	if repShort.Verdict != "INCOMPLETE" {
		t.Fatalf("shortened 12h campaign must be INCOMPLETE, got %s", repShort.Verdict)
	}
	avShort, _ := auditT(dirShort, 168.0)
	if avShort.Verdict != "W11-05_INCOMPLETE_EVIDENCE" {
		t.Fatalf("expected W11-05_INCOMPLETE_EVIDENCE, got %s", avShort.Verdict)
	}

	// 3. Cross-tenant leak -> FAIL / W11-05_FAILED
	dirLeak := seedCampaignDir(t, 168.05, 0.5, 1, true)
	_, _, _ = state.WriteSHA256Manifest(dirLeak)
	avLeak, _ := auditT(dirLeak, 168.0)
	if avLeak.Verdict != "W11-05_FAILED" {
		t.Fatalf("cross-tenant leak must produce W11-05_FAILED, got %s", avLeak.Verdict)
	}

	// 4. Live-heap drift > 5% -> FAIL
	dirDrift := seedCampaignDir(t, 168.05, 12.0, 0, true)
	repDrift, _ := reconcileT(dirDrift, 168.0)
	if repDrift.Verdict != "FAIL" {
		t.Fatalf("expected FAIL for >5%% heap drift (%.2f%%), got %s", repDrift.Trends.HeapDriftPct, repDrift.Verdict)
	}

	// 5. Idle worker (zero active HTTP workload windows) -> FAIL
	dirIdle := seedCampaignDir(t, 168.05, 0.5, 0, true)
	_ = writeTestLineFile(filepath.Join(dirIdle, "workload.jsonl"), map[string]any{"timestampUtc": "2026-11-16T00:00:00Z", "success": 0})
	repIdle, _ := reconcileT(dirIdle, 168.0)
	if repIdle.Verdict != "FAIL" || !strings.Contains(strings.Join(repIdle.FailureReasons, ";"), "idle worker cannot satisfy load continuity") {
		t.Fatalf("expected idle workload failure, got %+v", repIdle)
	}

	// 6. Missing backup evidence -> INCOMPLETE
	dirNoBackup := seedCampaignDir(t, 168.05, 0.5, 0, true)
	_ = os.Remove(filepath.Join(dirNoBackup, "backups.jsonl"))
	repNoBkp, _ := reconcileT(dirNoBackup, 168.0)
	if repNoBkp.Verdict != "INCOMPLETE" {
		t.Fatalf("expected INCOMPLETE when backups.jsonl is missing, got %s", repNoBkp.Verdict)
	}

	// 7. Unverified integrity check -> FAIL
	dirBadInt := seedCampaignDir(t, 168.05, 0.5, 0, true)
	_ = writeTestLineFile(filepath.Join(dirBadInt, "integrity.jsonl"), IntegrityCheckReport{
		TimestampUTC:           "2026-11-23T00:00:00Z",
		CampaignID:             "W11-05-168H-UNIT",
		FullReconcile:          true,
		Passed:                 false,
		VerificationIncomplete: true,
		Failures:               []string{"HIDDEN_BY_RLS"},
	})
	repBadInt, _ := reconcileT(dirBadInt, 168.0)
	if repBadInt.Verdict != "FAIL" {
		t.Fatalf("expected FAIL when integrity check is incomplete/failed, got %s", repBadInt.Verdict)
	}

	// 8. Tampered artifact after manifest freeze -> W11-05_FAILED
	if err := os.WriteFile(filepath.Join(dirOK, "backups.jsonl"), []byte(`{"campaignId":"W11-05-168H-UNIT","passed":true,"tampered":true}`+"\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	avTamper, _ := auditT(dirOK, 168.0)
	if avTamper.Verdict != "W11-05_FAILED" || avTamper.ManifestVerified {
		t.Fatalf("tampered artifact must fail A11 audit, got %+v", avTamper)
	}

	// 9. Corrupt metrics.jsonl -> FAIL (never silently skip malformed telemetry)
	dirCorruptMet := seedCampaignDir(t, 168.05, 0.5, 0, true)
	_ = os.WriteFile(filepath.Join(dirCorruptMet, "metrics.jsonl"), []byte("{not-json\n"), 0o640)
	repCorruptMet, _ := reconcileT(dirCorruptMet, 168.0)
	if repCorruptMet.Verdict != "FAIL" {
		t.Fatalf("expected FAIL for corrupt metrics.jsonl, got %s", repCorruptMet.Verdict)
	}

	// 10. Missing /api/ops/metrics runtime heap telemetry -> FAIL
	dirNoOps := seedCampaignDir(t, 168.05, 0.5, 0, true)
	_ = writeTestLineFile(filepath.Join(dirNoOps, "metrics.jsonl"), telemetry.Sample{
		TimestampUTC:  "2026-11-16T00:00:00Z",
		ElapsedSec:    60,
		HealthReadyOK: true,
		Host:          telemetry.HostMetrics{DiskFreePct: 50.0},
	})
	repNoOps, _ := reconcileT(dirNoOps, 168.0)
	if repNoOps.Verdict != "FAIL" {
		t.Fatalf("expected FAIL when runtime heap telemetry is missing, got %s (%v)", repNoOps.Verdict, repNoOps.FailureReasons)
	}
}

func TestReconcileDurationAndClockBoundaries(t *testing.T) {
	// Scenarios 1-6: exact second boundaries (rejecting 0.98h & floating-point rounding)
	cases := []struct {
		name         string
		mode         string
		elapsed      time.Duration
		reqSec       int64
		wantReconcil string
		wantAudit    string
	}{
		{
			name:         "pilot_3528s_098h_rejected",
			mode:         "pilot",
			elapsed:      3528 * time.Second,
			reqSec:       state.PilotRequiredSeconds,
			wantReconcil: "INCOMPLETE",
			wantAudit:    "PILOT_INCOMPLETE_EVIDENCE",
		},
		{
			name:         "pilot_3599s_no_round_up",
			mode:         "pilot",
			elapsed:      3599 * time.Second,
			reqSec:       state.PilotRequiredSeconds,
			wantReconcil: "INCOMPLETE",
			wantAudit:    "PILOT_INCOMPLETE_EVIDENCE",
		},
		{
			name:         "pilot_3600s_exact_pass",
			mode:         "pilot",
			elapsed:      3600 * time.Second,
			reqSec:       state.PilotRequiredSeconds,
			wantReconcil: "PASS",
			wantAudit:    "PILOT_VERIFIED",
		},
		{
			name:         "pilot_3605s_pass",
			mode:         "pilot",
			elapsed:      3605 * time.Second,
			reqSec:       state.PilotRequiredSeconds,
			wantReconcil: "PASS",
			wantAudit:    "PILOT_VERIFIED",
		},
		{
			name:         "soak_604799s_no_round_up",
			mode:         "soak",
			elapsed:      604799 * time.Second,
			reqSec:       state.SoakRequiredSeconds,
			wantReconcil: "INCOMPLETE",
			wantAudit:    "W11-05_INCOMPLETE_EVIDENCE",
		},
		{
			name:         "soak_604800s_exact_pass",
			mode:         "soak",
			elapsed:      604800 * time.Second,
			reqSec:       state.SoakRequiredSeconds,
			wantReconcil: "PASS",
			wantAudit:    "W11-05_VERIFIED",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := seedCampaignDirWithOpts(t, campaignSeedOpts{
				Mode:          tc.mode,
				Elapsed:       tc.elapsed,
				IncludeFaults: tc.mode == "soak",
			})
			opts := ReconcileOptions{RequiredSeconds: tc.reqSec, ExpectedMode: tc.mode}
			rep, err := reconcileOptsT(dir, opts)
			if err != nil {
				t.Fatalf("ReconcileWithOptions: %v", err)
			}
			if rep.Verdict != tc.wantReconcil {
				t.Fatalf("%s: want Reconcile=%s got=%s (missing=%v fail=%v elapsed=%.3fs)",
					tc.name, tc.wantReconcil, rep.Verdict, rep.MissingEvidence, rep.FailureReasons, rep.ElapsedSeconds)
			}
			if _, _, err := state.WriteSHA256Manifest(dir); err != nil {
				t.Fatal(err)
			}
			av, err := auditOptsT(dir, opts)
			if err != nil {
				t.Fatalf("AuditCampaignWithOptions: %v", err)
			}
			if av.Verdict != tc.wantAudit {
				t.Fatalf("%s: want Audit=%s got=%s", tc.name, tc.wantAudit, av.Verdict)
			}
			if tc.mode == "pilot" && av.Verdict == "W11-05_VERIFIED" {
				t.Fatalf("pilot campaign must NEVER earn W11-05_VERIFIED")
			}
		})
	}

	// Scenario 7a: draining time pushes LastHeartbeatUTC to 3600s, but FinalWorkloadHeartbeatUTC stopped at 3590s -> INCOMPLETE
	sub7a := 3590 * time.Second
	dirDrainShort := seedCampaignDirWithOpts(t, campaignSeedOpts{
		Mode:            "pilot",
		Elapsed:         3610 * time.Second,
		WorkloadElapsed: &sub7a,
	})
	rep7a, _ := reconcileOptsT(dirDrainShort, ReconcileOptions{ExpectedMode: "pilot", RequiredSeconds: state.PilotRequiredSeconds})
	if rep7a.Verdict != "INCOMPLETE" {
		t.Fatalf("draining time must not satisfy active workload duration; got %s", rep7a.Verdict)
	}

	// Scenario 7b: missing FinalWorkloadHeartbeatUTC -> INCOMPLETE
	dirNoWHB := seedCampaignDirWithOpts(t, campaignSeedOpts{
		Mode:                "pilot",
		Elapsed:             3600 * time.Second,
		OmitFinalWorkloadHB: true,
	})
	rep7b, _ := reconcileOptsT(dirNoWHB, ReconcileOptions{ExpectedMode: "pilot", RequiredSeconds: state.PilotRequiredSeconds})
	if rep7b.Verdict != "INCOMPLETE" {
		t.Fatalf("missing finalWorkloadHeartbeatUtc must yield INCOMPLETE, got %s", rep7b.Verdict)
	}

	// Scenario 8: terminal FAILED / PILOT_FAILED status -> FAIL / PILOT_FAILED
	dirTermFail := seedCampaignDirWithOpts(t, campaignSeedOpts{
		Mode:    "pilot",
		Status:  state.StatusPilotFailed,
		Elapsed: 3600 * time.Second,
	})
	_, _, _ = state.WriteSHA256Manifest(dirTermFail)
	avTermFail, _ := auditOptsT(dirTermFail, ReconcileOptions{ExpectedMode: "pilot", RequiredSeconds: state.PilotRequiredSeconds})
	if avTermFail.Verdict != "PILOT_FAILED" {
		t.Fatalf("expected PILOT_FAILED on terminal StatusPilotFailed, got %s", avTermFail.Verdict)
	}

	// Scenario 9: non-terminal status at full duration -> INCOMPLETE
	dirRunning := seedCampaignDirWithOpts(t, campaignSeedOpts{
		Mode:          "soak",
		Status:        state.StatusSoakRunning,
		Elapsed:       604800 * time.Second,
		IncludeFaults: true,
	})
	repRun, _ := reconcileOptsT(dirRunning, ReconcileOptions{ExpectedMode: "soak", RequiredSeconds: state.SoakRequiredSeconds})
	if repRun.Verdict != "INCOMPLETE" {
		t.Fatalf("non-terminal status must be INCOMPLETE, got %s", repRun.Verdict)
	}

	// Scenario 10: clock regression (FinalWorkloadHeartbeatUTC < OfficialStartUTC, OfficialStartUTC < InitializedAtUTC) -> FAIL
	dirClockBack := seedCampaignDirWithOpts(t, campaignSeedOpts{
		Mode:               "pilot",
		Elapsed:            3600 * time.Second,
		ClockShiftWorkload: -4000 * time.Second,
	})
	repClockBack, _ := reconcileOptsT(dirClockBack, ReconcileOptions{ExpectedMode: "pilot", RequiredSeconds: state.PilotRequiredSeconds})
	if repClockBack.Verdict != "FAIL" || !strings.Contains(strings.Join(repClockBack.FailureReasons, ";"), "clock regression") {
		t.Fatalf("expected FAIL on clock regression, got %+v", repClockBack)
	}
	dirInitOrder := seedCampaignDirWithOpts(t, campaignSeedOpts{
		Mode:            "pilot",
		Elapsed:         3600 * time.Second,
		ClockShiftStart: -10 * time.Minute,
	})
	repInitOrder, _ := reconcileOptsT(dirInitOrder, ReconcileOptions{ExpectedMode: "pilot", RequiredSeconds: state.PilotRequiredSeconds})
	if repInitOrder.Verdict != "FAIL" {
		t.Fatalf("expected FAIL when OfficialStartUTC precedes InitializedAtUTC, got %+v", repInitOrder)
	}

	// Scenario 11: disqualifying interruption -> FAIL
	dirDisq := seedCampaignDirWithOpts(t, campaignSeedOpts{
		Mode:             "pilot",
		Elapsed:          3600 * time.Second,
		DisqualifyingInt: true,
	})
	repDisq, _ := reconcileOptsT(dirDisq, ReconcileOptions{ExpectedMode: "pilot", RequiredSeconds: state.PilotRequiredSeconds})
	if repDisq.Verdict != "FAIL" || repDisq.DisqualifyingInterrupts != 1 {
		t.Fatalf("expected FAIL on disqualifying interruption, got %+v", repDisq)
	}

	// Scenario 12: shortened dev-non-qualifying run can NEVER earn pilot or W11-05 pass
	dirDev := seedCampaignDirWithOpts(t, campaignSeedOpts{
		Mode:                 "dev",
		Status:               state.StatusDevCompleted,
		Elapsed:              60 * time.Second,
		TargetDuration:       60 * time.Second,
		NonQualifyingDevMode: true,
	})
	_, _, _ = state.WriteSHA256Manifest(dirDev)
	repDev, _ := reconcileOptsT(dirDev, ReconcileOptions{RequiredSeconds: state.PilotRequiredSeconds})
	if repDev.Verdict != "FAIL" {
		t.Fatalf("dev-non-qualifying run must FAIL Reconcile, got %s", repDev.Verdict)
	}
	avDev, _ := auditOptsT(dirDev, ReconcileOptions{})
	if avDev.Verdict != "DEV_NON_QUALIFYING" {
		t.Fatalf("expected DEV_NON_QUALIFYING audit verdict, got %s", avDev.Verdict)
	}

	// Verify injectable clock store lifecycle enforces monotonic start -> active workload -> drain -> finalize
	clockNow := time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)
	stDir := t.TempDir()
	st, err := state.OpenWithOptions(stDir, state.OpenOptions{
		CampaignID:         "W11-05-CLOCK-STORE",
		Mode:               "pilot",
		TargetDuration:     time.Hour,
		DeferWorkloadStart: true,
		Now:                func() time.Time { return clockNow },
	})
	if err != nil {
		t.Fatalf("OpenWithOptions: %v", err)
	}
	clockNow = clockNow.Add(30 * time.Second)
	if err := st.StartActiveWorkload(time.Hour); err != nil {
		t.Fatalf("StartActiveWorkload: %v", err)
	}
	clockNow = clockNow.Add(3600 * time.Second)
	if err := st.RecordWorkloadTick(func(cp *state.Checkpoint) { cp.SuccessfulOps++ }); err != nil {
		t.Fatalf("RecordWorkloadTick: %v", err)
	}
	clockNow = clockNow.Add(5 * time.Second)
	if err := st.TransitionToDraining(); err != nil {
		t.Fatalf("TransitionToDraining: %v", err)
	}
	clockNow = clockNow.Add(20 * time.Second)
	if err := st.Update(func(cp *state.Checkpoint) { cp.CrossTenantChecks++ }); err != nil {
		t.Fatalf("Update during draining: %v", err)
	}
	if err := st.FinalizeTerminal(state.StatusPilotPassed); err != nil {
		t.Fatalf("FinalizeTerminal: %v", err)
	}
	cp := st.Snapshot()
	if got := cp.FinalWorkloadHeartbeatUTC.Sub(cp.OfficialStartUTC); got != 3600*time.Second {
		t.Fatalf("active workload duration polluted by drain/init: want 3600s got %s", got)
	}
}

func TestManifestAndReadOnlyAuditIntegrity(t *testing.T) {
	// 1. Simulate EXACT historical W11-05-FINAL-P2-01 mismatch (final-reconciliation.json written after SHA256SUMS.txt)
	// Expected SHA-256 recorded in SHA256SUMS.txt vs actual SHA-256 on disk in W11-05-PILOT-20261123T110530Z:
	const (
		histExpectedDigest = "5cb71505f83219f8885673f766984c6f53000efe1df23fd674638d83f772bd99"
		histActualDigest   = "8d5eb933a25f7732e28a1115fb50a6feaeef4be8fac383881a05d94259111325"
	)
	dirHist := seedCampaignDirWithOpts(t, campaignSeedOpts{
		Mode:    "pilot",
		Elapsed: 3600 * time.Second,
	})
	repHist, err := reconcileOptsT(dirHist, ReconcileOptions{ExpectedMode: "pilot", RequiredSeconds: state.PilotRequiredSeconds})
	if err != nil || repHist.Verdict != "PASS" {
		t.Fatalf("expected clean reconcile before manifest freeze, got err=%v rep=%+v", err, repHist)
	}
	preFreezePath := filepath.Join(dirHist, "final-reconciliation.json")
	if err := state.WriteJSON(preFreezePath, repHist); err != nil {
		t.Fatal(err)
	}
	if _, _, err := state.WriteSHA256Manifest(dirHist); err != nil {
		t.Fatal(err)
	}
	// Mutate final-reconciliation.json AFTER SHA256SUMS.txt (exact v1 freeze bug pattern)
	if err := state.WriteJSON(preFreezePath, map[string]any{
		"reconciliation":      repHist,
		"sha256ManifestPath":  filepath.Join(dirHist, "SHA256SUMS.txt"),
		"sha256ManifestFiles": 10,
	}); err != nil {
		t.Fatal(err)
	}
	avHist, err := auditOptsT(dirHist, ReconcileOptions{ExpectedMode: "pilot", RequiredSeconds: state.PilotRequiredSeconds})
	if err != nil {
		t.Fatalf("AuditCampaignWithOptions: %v", err)
	}
	if avHist.ManifestVerified || avHist.Verdict != "PILOT_FAILED" || len(avHist.ManifestMismatches) == 0 || !strings.Contains(avHist.ManifestMismatches[0], "final-reconciliation.json") {
		t.Fatalf("historical post-manifest overwrite must fail verification with PILOT_FAILED identifying final-reconciliation.json, got %+v (notes %s/%s)", avHist, histExpectedDigest, histActualDigest)
	}

	// 2. Valid freeze ordering: Reconcile -> Write final-reconciliation.json -> WriteSHA256Manifest -> Audit passes cleanly
	dirValid := seedCampaignDirWithOpts(t, campaignSeedOpts{
		Mode:          "soak",
		Elapsed:       604800 * time.Second,
		IncludeFaults: true,
	})
	repValid, err := reconcileOptsT(dirValid, ReconcileOptions{ExpectedMode: "soak", RequiredSeconds: state.SoakRequiredSeconds})
	if err != nil || repValid.Verdict != "PASS" {
		t.Fatalf("expected valid soak reconcile PASS, got err=%v rep=%+v", err, repValid)
	}
	if err := state.WriteJSON(filepath.Join(dirValid, "final-reconciliation.json"), repValid); err != nil {
		t.Fatal(err)
	}
	_, fileCnt, err := state.WriteSHA256Manifest(dirValid)
	if err != nil || fileCnt < 8 {
		t.Fatalf("WriteSHA256Manifest: cnt=%d err=%v", fileCnt, err)
	}

	// 8. Read-only guarantee proof: record mtimes + SHA-256 of EVERY file before AuditCampaignWithOptions
	snapBefore := snapshotDirState(t, dirValid)
	avValid, err := auditOptsT(dirValid, ReconcileOptions{ExpectedMode: "soak", RequiredSeconds: state.SoakRequiredSeconds})
	if err != nil {
		t.Fatalf("AuditCampaignWithOptions: %v", err)
	}
	if !avValid.ManifestVerified || avValid.Verdict != "W11-05_VERIFIED" {
		t.Fatalf("expected W11-05_VERIFIED with clean manifest, got %+v", avValid)
	}
	snapAfter := snapshotDirState(t, dirValid)
	assertDirUnchanged(t, snapBefore, snapAfter)

	// 3. Missing SHA256SUMS.txt -> NOT_VERIFIED / W11-05_INCOMPLETE_EVIDENCE
	dirNoSum := seedCampaignDirWithOpts(t, campaignSeedOpts{Mode: "soak", Elapsed: 604800 * time.Second, IncludeFaults: true})
	avNoSum, err := auditOptsT(dirNoSum, ReconcileOptions{ExpectedMode: "soak", RequiredSeconds: state.SoakRequiredSeconds})
	if err != nil || avNoSum.ManifestVerified || avNoSum.Verdict != "W11-05_INCOMPLETE_EVIDENCE" || avNoSum.Dimensions["sha256_manifest"] != "NOT_VERIFIED" {
		t.Fatalf("missing SHA256SUMS.txt must fail audit with W11-05_INCOMPLETE_EVIDENCE, got %+v err=%v", avNoSum, err)
	}

	// 4. Tampering any artifact after manifest -> FAILED
	dirTamper := seedCampaignDirWithOpts(t, campaignSeedOpts{Mode: "soak", Elapsed: 604800 * time.Second, IncludeFaults: true})
	_, _, _ = state.WriteSHA256Manifest(dirTamper)
	_ = writeTestLineFile(filepath.Join(dirTamper, "workload.jsonl"), map[string]any{"timestampUtc": "2026-11-16T00:00:00Z", "success": 99999})
	avTamper, _ := auditOptsT(dirTamper, ReconcileOptions{ExpectedMode: "soak", RequiredSeconds: state.SoakRequiredSeconds})
	if avTamper.ManifestVerified || avTamper.Verdict != "W11-05_FAILED" {
		t.Fatalf("tampered workload.jsonl must fail manifest audit, got %+v", avTamper)
	}

	// 5. Corrupt SHA256SUMS.txt format -> FAILED
	dirBadFmt := seedCampaignDirWithOpts(t, campaignSeedOpts{Mode: "soak", Elapsed: 604800 * time.Second, IncludeFaults: true})
	_ = os.WriteFile(filepath.Join(dirBadFmt, "SHA256SUMS.txt"), []byte("corrupt-single-token-line\n"), 0o640)
	avBadFmt, _ := auditOptsT(dirBadFmt, ReconcileOptions{ExpectedMode: "soak", RequiredSeconds: state.SoakRequiredSeconds})
	if avBadFmt.ManifestVerified || avBadFmt.Verdict != "W11-05_FAILED" {
		t.Fatalf("malformed SHA256SUMS.txt must fail audit, got %+v", avBadFmt)
	}

	// 6. Duplicate filename entries in SHA256SUMS.txt -> FAILED
	dirDup := seedCampaignDirWithOpts(t, campaignSeedOpts{Mode: "soak", Elapsed: 604800 * time.Second, IncludeFaults: true})
	_, _, _ = state.WriteSHA256Manifest(dirDup)
	sumBytes, _ := os.ReadFile(filepath.Join(dirDup, "SHA256SUMS.txt"))
	firstLine := strings.Split(strings.TrimSpace(string(sumBytes)), "\n")[0]
	_ = os.WriteFile(filepath.Join(dirDup, "SHA256SUMS.txt"), append(sumBytes, []byte(firstLine+"\n")...), 0o640)
	avDup, _ := auditOptsT(dirDup, ReconcileOptions{ExpectedMode: "soak", RequiredSeconds: state.SoakRequiredSeconds})
	if avDup.ManifestVerified || avDup.Verdict != "W11-05_FAILED" || !strings.Contains(strings.Join(avDup.ManifestMismatches, ";"), "duplicate manifest entry") {
		t.Fatalf("duplicate manifest entry must fail audit, got %+v", avDup)
	}

	// 7. Extra unmanifested post-finalization file -> FAILED (and verify audit remains read-only even on failure!)
	dirExtra := seedCampaignDirWithOpts(t, campaignSeedOpts{Mode: "soak", Elapsed: 604800 * time.Second, IncludeFaults: true})
	_, _, _ = state.WriteSHA256Manifest(dirExtra)
	if err := os.WriteFile(filepath.Join(dirExtra, "rogue-post-freeze.json"), []byte(`{"rogue":true}`+"\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	beforeFail := snapshotDirState(t, dirExtra)
	avExtra, _ := auditOptsT(dirExtra, ReconcileOptions{ExpectedMode: "soak", RequiredSeconds: state.SoakRequiredSeconds})
	if avExtra.ManifestVerified || avExtra.Verdict != "W11-05_FAILED" || !strings.Contains(strings.Join(avExtra.ManifestMismatches, ";"), "unmanifested post-finalization artifact") {
		t.Fatalf("extra unmanifested artifact must fail audit, got %+v", avExtra)
	}
	assertDirUnchanged(t, beforeFail, snapshotDirState(t, dirExtra))
}

func TestVerdictConsistencyPreventsErasedFailures(t *testing.T) {
	// 1. Historical failed integrity check followed later by a passing FullReconcile check MUST STILL FAIL
	dirErased := seedCampaignDirWithOpts(t, campaignSeedOpts{
		Mode:          "soak",
		Elapsed:       604800 * time.Second,
		IncludeFaults: true,
	})
	fInt, err := os.Create(filepath.Join(dirErased, "integrity.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	_ = appendTestLine(fInt, IntegrityCheckReport{
		TimestampUTC:          "2026-11-16T01:00:00Z",
		CampaignID:            "W11-05-168H-UNIT",
		FullReconcile:         false,
		Passed:                false,
		StatusLabel:           "FAILED",
		ConfirmedMissingRows:  1,
		Failures:              []string{"confirmed missing row during hourly check"},
		RLSEnabled:            true,
		RuntimeRoleRestricted: true,
		ReleaseBlockersPassed: true,
	})
	_ = appendTestLine(fInt, IntegrityCheckReport{
		TimestampUTC:          "2026-11-23T00:00:00Z",
		CampaignID:            "W11-05-168H-UNIT",
		FullReconcile:         true,
		Passed:                true,
		StatusLabel:           "PASSED",
		RLSEnabled:            true,
		RuntimeRoleRestricted: true,
		ReleaseBlockersPassed: true,
	})
	_ = fInt.Close()

	repErased, err := reconcileOptsT(dirErased, ReconcileOptions{ExpectedMode: "soak", RequiredSeconds: state.SoakRequiredSeconds})
	if err != nil {
		t.Fatal(err)
	}
	if repErased.Verdict != "FAIL" || repErased.IntegrityChecksFailed != 1 || repErased.IntegrityChecksPassed != 1 {
		t.Fatalf("historical integrity failure must NOT be erased by later pass: %+v", repErased)
	}
	_, _, _ = state.WriteSHA256Manifest(dirErased)
	avErased, _ := auditOptsT(dirErased, ReconcileOptions{ExpectedMode: "soak", RequiredSeconds: state.SoakRequiredSeconds})
	if avErased.Verdict != "W11-05_FAILED" || avErased.Dimensions["security_and_integrity"] != "FAILED" {
		t.Fatalf("expected W11-05_FAILED on historical integrity failure, got %+v", avErased)
	}

	// 2. Historical INTEGRITY_VERIFICATION_INCOMPLETE followed by passing check MUST STILL FAIL
	dirIncompHist := seedCampaignDirWithOpts(t, campaignSeedOpts{
		Mode:    "pilot",
		Elapsed: 3600 * time.Second,
	})
	fInt2, err := os.Create(filepath.Join(dirIncompHist, "integrity.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	_ = appendTestLine(fInt2, IntegrityCheckReport{
		TimestampUTC:           "2026-11-16T00:30:00Z",
		CampaignID:             "W11-05-PILOT-UNIT",
		Passed:                 false,
		VerificationIncomplete: true,
		StatusLabel:            "INTEGRITY_VERIFICATION_INCOMPLETE",
		UnresolvedInFlightRows: 2,
	})
	_ = appendTestLine(fInt2, IntegrityCheckReport{
		TimestampUTC:  "2026-11-16T01:00:00Z",
		CampaignID:    "W11-05-PILOT-UNIT",
		FullReconcile: true,
		Passed:        true,
		StatusLabel:   "PASSED",
	})
	_ = fInt2.Close()
	repInc, _ := reconcileOptsT(dirIncompHist, ReconcileOptions{ExpectedMode: "pilot", RequiredSeconds: state.PilotRequiredSeconds})
	if repInc.Verdict != "FAIL" {
		t.Fatalf("historical incomplete integrity check must FAIL reconciliation, got %+v", repInc)
	}

	// 3. Stale/mismatched campaignId or pre-start integrity timestamp -> FAIL
	dirStale := seedCampaignDirWithOpts(t, campaignSeedOpts{
		Mode:    "pilot",
		Elapsed: 3600 * time.Second,
	})
	_ = writeTestLineFile(filepath.Join(dirStale, "integrity.jsonl"), IntegrityCheckReport{
		TimestampUTC:  "2026-11-15T23:00:00Z", // before OfficialStartUTC!
		CampaignID:    "OTHER-CAMPAIGN",
		FullReconcile: true,
		Passed:        true,
		StatusLabel:   "PASSED",
	})
	repStale, _ := reconcileOptsT(dirStale, ReconcileOptions{ExpectedMode: "pilot", RequiredSeconds: state.PilotRequiredSeconds})
	if repStale.Verdict != "FAIL" {
		t.Fatalf("stale/mismatched integrity check must FAIL, got %+v", repStale)
	}

	// 4. Final integrity check missing FullReconcile when mutations > 0 -> INCOMPLETE
	dirPartial := seedCampaignDirWithOpts(t, campaignSeedOpts{
		Mode:    "pilot",
		Elapsed: 3600 * time.Second,
	})
	_ = writeTestLineFile(filepath.Join(dirPartial, "integrity.jsonl"), IntegrityCheckReport{
		TimestampUTC:  "2026-11-16T01:00:00Z",
		CampaignID:    "W11-05-PILOT-UNIT",
		FullReconcile: false,
		Passed:        true,
		StatusLabel:   "PASSED",
	})
	repPartial, _ := reconcileOptsT(dirPartial, ReconcileOptions{ExpectedMode: "pilot", RequiredSeconds: state.PilotRequiredSeconds})
	if repPartial.Verdict != "INCOMPLETE" {
		t.Fatalf("missing FullReconcile on final integrity check must return INCOMPLETE, got %+v", repPartial)
	}
}

type fileSnapshot struct {
	SHA256  string
	Size    int64
	ModNano int64
}

func snapshotDirState(t *testing.T, dir string) map[string]fileSnapshot {
	t.Helper()
	out := make(map[string]fileSnapshot)
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(raw)
		rel, _ := filepath.Rel(dir, path)
		out[rel] = fileSnapshot{
			SHA256:  hex.EncodeToString(sum[:]),
			Size:    info.Size(),
			ModNano: info.ModTime().UnixNano(),
		}
		return nil
	})
	if err != nil {
		t.Fatalf("snapshotDirState: %v", err)
	}
	return out
}

func assertDirUnchanged(t *testing.T, before, after map[string]fileSnapshot) {
	t.Helper()
	if len(before) != len(after) {
		t.Fatalf("read-only audit changed file count: before=%d after=%d", len(before), len(after))
	}
	for k, b := range before {
		a, ok := after[k]
		if !ok {
			t.Fatalf("read-only audit removed file %s", k)
		}
		if a.SHA256 != b.SHA256 || a.Size != b.Size || a.ModNano != b.ModNano {
			t.Fatalf("read-only audit modified %s: before=%+v after=%+v", k, b, a)
		}
	}
}

func TestFailedBackupsMissingMetricsAndIncompleteRestoreCannotPass(t *testing.T) {
	ts := time.Date(2026, 11, 29, 1, 0, 0, 0, time.UTC)

	t.Run("explicit_failed_backup_disqualifies", func(t *testing.T) {
		dir := seedCampaignDirWithOpts(t, campaignSeedOpts{Mode: "pilot", Elapsed: 3600 * time.Second})
		bad := validTestBackupRecord("W11-05-PILOT-UNIT", ts)
		bad.Passed = false
		bad.Error = "pg_restore exited with code 1"
		_ = writeTestLineFile(filepath.Join(dir, "backups.jsonl"), bad)

		rep, _ := reconcileOptsT(dir, ReconcileOptions{ExpectedMode: "pilot", RequiredSeconds: state.PilotRequiredSeconds})
		if rep.Verdict != "FAIL" || rep.BackupVerificationsFail != 1 {
			t.Fatalf("failed backup must FAIL reconcile, got %+v", rep)
		}
		_, _, _ = state.WriteSHA256Manifest(dir)
		av, _ := auditOptsT(dir, ReconcileOptions{ExpectedMode: "pilot", RequiredSeconds: state.PilotRequiredSeconds})
		if av.Verdict != "PILOT_FAILED" || av.Dimensions["backup_and_restore"] != "FAILED" {
			t.Fatalf("expected PILOT_FAILED + backup_and_restore=FAILED, got %+v", av)
		}
	})

	t.Run("incomplete_restoration_proof_variants_cannot_pass", func(t *testing.T) {
		mutateCases := []struct {
			name   string
			mutate func(*state.BackupRecord)
		}{
			{"naked_passed_true", func(r *state.BackupRecord) {
				*r = state.BackupRecord{CampaignID: r.CampaignID, TimestampUTC: r.TimestampUTC, Passed: true}
			}},
			{"roles_not_verified", func(r *state.BackupRecord) { r.RolesVerified = false }},
			{"ownership_not_verified", func(r *state.BackupRecord) { r.OwnershipVerified = false }},
			{"grants_not_verified", func(r *state.BackupRecord) { r.GrantsVerified = false }},
			{"policies_not_verified", func(r *state.BackupRecord) { r.PoliciesVerified = false }},
			{"tenant_isolation_not_verified", func(r *state.BackupRecord) { r.TenantIsolationVerified = false }},
			{"data_integrity_not_verified", func(r *state.BackupRecord) { r.DataIntegrityVerified = false }},
			{"storage_metadata_not_verified", func(r *state.BackupRecord) { r.StorageMetadataVerified = false }},
			{"rls_disabled", func(r *state.BackupRecord) { r.RLSEnabled = false }},
			{"database_not_restored", func(r *state.BackupRecord) { r.DatabaseRestored = false }},
			{"zero_migrations", func(r *state.BackupRecord) { r.MigrationsCount = 0 }},
			{"zero_restored_items", func(r *state.BackupRecord) { r.RestoredItemsCount = 0 }},
			{"corrupt_checksums", func(r *state.BackupRecord) { r.CorruptChecksums = 1 }},
		}

		for _, mc := range mutateCases {
			t.Run(mc.name, func(t *testing.T) {
				dir := seedCampaignDirWithOpts(t, campaignSeedOpts{Mode: "pilot", Elapsed: 3600 * time.Second})
				rec := validTestBackupRecord("W11-05-PILOT-UNIT", ts)
				mc.mutate(&rec)
				_ = writeTestLineFile(filepath.Join(dir, "backups.jsonl"), rec)

				rep, err := reconcileOptsT(dir, ReconcileOptions{ExpectedMode: "pilot", RequiredSeconds: state.PilotRequiredSeconds})
				if err != nil {
					t.Fatal(err)
				}
				if rep.Verdict != "FAIL" || rep.BackupVerificationsOK != 0 || rep.BackupVerificationsFail != 1 {
					t.Fatalf("%s: expected FAIL + ok=0 fail=1, got %+v", mc.name, rep)
				}
			})
		}
	})

	t.Run("missing_postgres_or_runtime_metrics_cannot_pass", func(t *testing.T) {
		dir := seedCampaignDirWithOpts(t, campaignSeedOpts{Mode: "pilot", Elapsed: 3600 * time.Second})
		ops := &telemetry.RuxbaseOpsSnapshot{}
		ops.Runtime.LiveHeapBytes = 8 * 1024 * 1024
		ops.Runtime.Goroutines = 20
		// Write complete count of samples WITHOUT Postgres metrics -> must FAIL
		fMet, err := os.Create(filepath.Join(dir, "metrics.jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		start := time.Date(2026, 11, 16, 0, 0, 0, 0, time.UTC)
		for i := range 60 {
			_ = appendTestLine(fMet, telemetry.Sample{
				TimestampUTC:  start.Add(time.Duration(i) * time.Minute).Format(time.RFC3339),
				ElapsedSec:    float64(i * 60),
				HealthReadyOK: true,
				RuxbaseOps:    ops,
				Host:          telemetry.HostMetrics{DiskFreePct: 50.0},
			})
		}
		_ = fMet.Close()

		rep, _ := reconcileOptsT(dir, ReconcileOptions{ExpectedMode: "pilot", RequiredSeconds: state.PilotRequiredSeconds})
		if rep.Verdict != "FAIL" || !strings.Contains(strings.Join(rep.FailureReasons, ";"), "missing PostgreSQL metrics") {
			t.Fatalf("expected FAIL when PostgreSQL metrics missing, got %+v", rep)
		}
	})

	t.Run("database_vs_storage_payload_scope_preserved", func(t *testing.T) {
		dir := seedCampaignDirWithOpts(t, campaignSeedOpts{Mode: "pilot", Elapsed: 3600 * time.Second})
		rep, err := reconcileOptsT(dir, ReconcileOptions{ExpectedMode: "pilot", RequiredSeconds: state.PilotRequiredSeconds})
		if err != nil || rep.Verdict != "PASS" {
			t.Fatalf("expected clean PASS with explicit DB-only scope, got err=%v rep=%+v", err, rep)
		}
		if rep.BackupRecoveryScope != "DATABASE_AND_STORAGE_METADATA_ONLY_EXCLUDES_OBJECT_PAYLOADS" {
			t.Fatalf("unexpected BackupRecoveryScope: %q", rep.BackupRecoveryScope)
		}
	})
}

func TestRequiredSSECoverageRejectsEmptyEvidence(t *testing.T) {
	if reasons := EvaluateSSECoverage(state.Checkpoint{}, time.Minute, SSECoverageThresholds{}); len(reasons) == 0 {
		t.Fatal("empty SSE coverage accepted")
	}
	dir := seedCampaignDirWithOpts(t, campaignSeedOpts{Mode: "pilot", Elapsed: time.Hour})
	// Make the coverage genuinely empty: no clients expected, nothing delivered (the formal seed fills it).
	var cp state.Checkpoint
	raw, _ := os.ReadFile(filepath.Join(dir, "state.json"))
	_ = json.Unmarshal(raw, &cp)
	cp.ExpectedSSEClients, cp.ExpectedTenants, cp.SSESubSuccess, cp.SSEDistinctSubscribersBound = 0, 0, 0, 0
	cp.SSEDistinctSubscribersDeliv, cp.SSEDistinctTenantsDeliv, cp.SSEPlannedReconnects, cp.SSEEventsRecv, cp.SSEUnknownOriginEvents = 0, 0, 0, 0, 0
	if err := state.WriteJSON(filepath.Join(dir, "state.json"), cp); err != nil {
		t.Fatal(err)
	}
	for _, opts := range []ReconcileOptions{
		{ExpectedMode: "pilot", RequiredSeconds: state.PilotRequiredSeconds, RequireSSECoverage: true},
		{ExpectedMode: "pilot", RequiredSeconds: state.PilotRequiredSeconds, SSECoverage: &SSECoverageThresholds{}},
	} {
		rep, err := reconcileOptsT(dir, opts)
		if err != nil || rep.Verdict != "FAIL" || !rep.SSECoverageChecked || rep.SSECoveragePassed {
			t.Fatalf("required empty coverage must fail: err=%v report=%+v", err, rep)
		}
	}
}
