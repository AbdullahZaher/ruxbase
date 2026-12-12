// Package state manages durable campaign provenance, monotonic/wall-clock tracking,
// expected-results intent/ack ledgers, alert history, interruption records, and Prometheus exposition.
//
// CRITICAL INVARIANT: Restarting the soak process MUST NEVER silently reset the
// official 168-hour qualification clock, nor reuse a failed/completed campaign directory.
package state

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// CampaignStatus enumerates the explicit W11-05 governance lifecycle states.
type CampaignStatus string

const (
	StatusInfrastructurePreparing   CampaignStatus = "INFRASTRUCTURE_PREPARING"
	StatusPilotRunning              CampaignStatus = "PILOT_RUNNING"
	StatusPilotFailed               CampaignStatus = "PILOT_FAILED"
	StatusPilotPassed               CampaignStatus = "PILOT_PASSED"
	StatusSoakRunning               CampaignStatus = "SOAK_RUNNING"
	StatusDraining                  CampaignStatus = "DRAINING"
	StatusSoakInterrupted           CampaignStatus = "SOAK_INTERRUPTED"
	StatusSoakCompletedPendingAudit CampaignStatus = "SOAK_COMPLETED_PENDING_AUDIT"
	StatusVerified                  CampaignStatus = "W11-05_VERIFIED"
	StatusFailed                    CampaignStatus = "W11-05_FAILED"
	StatusDevCompleted              CampaignStatus = "DEV_NON_QUALIFYING_COMPLETED"

	// Canonical exact wall-clock qualification minimums (never rounded upward).
	PilotRequiredSeconds int64 = 3600
	SoakRequiredSeconds  int64 = 604800
)

// CandidateManifest freezes all build, image, schema, and configuration provenance
// prior to launching the official 168-hour campaign.
type CandidateManifest struct {
	CampaignID              string            `json:"campaignId"`
	CreatedAtUTC            string            `json:"createdAtUtc"`
	GitCommitSHA            string            `json:"gitCommitSha"`
	GitTreeSHA              string            `json:"gitTreeSha"`
	LinuxBinarySHA256       string            `json:"linuxBinarySha256"`
	DeployedBinarySHA256    string            `json:"deployedBinarySha256,omitempty"`
	DeployedBinaryVerified  bool              `json:"deployedBinaryVerified"`
	GoVersion               string            `json:"goVersion"`
	ContainerImageDigests   map[string]string `json:"containerImageDigests"`
	PostgresVersion         string            `json:"postgresVersion"`
	ExtensionVersions       map[string]string `json:"extensionVersions"`
	AppliedMigrationsCount  int               `json:"appliedMigrationsCount"`
	AppliedMigrationsSHA256 string            `json:"appliedMigrationsSha256"`
	ConfigHashes            map[string]string `json:"configHashes"`
	IntegrityVerifierVer    string            `json:"integrityVerifierVersion"`
	TrafficScheduleCapacity float64           `json:"trafficScheduleCapacityRps"`
	IsolationPassed         bool              `json:"isolationPassed"`
	IsolationNote           string            `json:"isolationNote,omitempty"`
	// Qualification profile bound at freeze (must equal the tool's compiled-in profile).
	QualificationProfileID     string `json:"qualificationProfileId,omitempty"`
	QualificationProfileSHA256 string `json:"qualificationProfileSha256,omitempty"`
}

// Checkpoint persists durable campaign clock and cumulative operation counters.
type Checkpoint struct {
	CampaignID                  string           `json:"campaignId"`
	Mode                        string           `json:"mode"` // "pilot", "soak", or "dev"
	Status                      CampaignStatus   `json:"status"`
	NonQualifyingDevMode        bool             `json:"nonQualifyingDevMode,omitempty"`
	InitializedAtUTC            time.Time        `json:"initializedAtUtc,omitempty"`
	OfficialStartUTC            time.Time        `json:"officialStartUtc"`
	EarliestValidEndUTC         time.Time        `json:"earliestValidEndUtc"`
	TargetDurationSec           float64          `json:"targetDurationSec"`
	FinalWorkloadHeartbeatUTC   time.Time        `json:"finalWorkloadHeartbeatUtc,omitempty"`
	DrainingStartedAtUTC        time.Time        `json:"drainingStartedAtUtc,omitempty"`
	CompletedAtUTC              time.Time        `json:"completedAtUtc,omitempty"`
	LastHeartbeatUTC            time.Time        `json:"lastHeartbeatUtc"`
	LastBootID                  string           `json:"lastBootId,omitempty"`
	ProcessStarts               int              `json:"processStarts"`
	QualificationProfileID      string           `json:"qualificationProfileId,omitempty"`
	QualificationProfileSHA256  string           `json:"qualificationProfileSha256,omitempty"`
	AttemptedOps                int64            `json:"attemptedOps"`
	SuccessfulOps               int64            `json:"successfulOps"`
	HTTPRequestsAttempted       int64            `json:"httpRequestsAttempted"`
	HTTPRequestsSucceeded       int64            `json:"httpRequestsSucceeded"`
	MutationsAttempted          int64            `json:"mutationsAttempted"`
	MutationsCommitted          int64            `json:"mutationsCommitted"`
	JourneysCompleted           int64            `json:"journeysCompleted"`
	NoOpSkipped                 int64            `json:"noOpSkipped"`
	LedgerPersistErrors         int64            `json:"ledgerPersistErrors"`
	FailedAppOps                int64            `json:"failedAppOps"`
	FailedGenOps                int64            `json:"failedGenOps"`
	TimedOutOps                 int64            `json:"timedOutOps"`
	ExpectedAuthDenials         int64            `json:"expectedAuthDenials"`
	HTTPUnexpectedAuthErrors    int64            `json:"httpUnexpectedAuthErrors"`
	HTTPUnexpectedClientErrors  int64            `json:"httpUnexpectedClientErrors"`
	HTTPStatus4xxErrors         int64            `json:"httpStatus4xxErrors"`
	HTTPStatus429Errors         int64            `json:"httpStatus429Errors"`
	HTTPStatus5xxErrors         int64            `json:"httpStatus5xxErrors"`
	HTTPTransportErrors         int64            `json:"httpTransportErrors"`
	CrossTenantChecks           int64            `json:"crossTenantChecks"`
	CrossTenantLeaks            int64            `json:"crossTenantLeaks"`
	HTTPCrossTenantLeaks        int64            `json:"httpCrossTenantLeaks"`
	SSECrossTenantLeaks         int64            `json:"sseCrossTenantLeaks"`
	IntegrityViolations         int64            `json:"integrityViolations"`
	CriticalAlerts              int64            `json:"criticalAlerts"`
	EmergencyStopped            bool             `json:"emergencyStopped"`
	EmergencyStopReason         string           `json:"emergencyStopReason,omitempty"`
	CurrentTargetRPS            float64          `json:"currentTargetRps"`
	CurrentAchievedRPS          float64          `json:"currentAchievedRps"`
	CurrentWindow               string           `json:"currentWindow,omitempty"`
	LastP50Ms                   float64          `json:"lastP50Ms"`
	LastP95Ms                   float64          `json:"lastP95Ms"`
	LastP99Ms                   float64          `json:"lastP99Ms"`
	ExpectedSSEClients          int              `json:"expectedSseClients,omitempty"`
	ExpectedTenants             int              `json:"expectedTenants,omitempty"`
	ActiveSSEClients            int              `json:"activeSseClients"`
	SSEConnAttempts             int64            `json:"sseConnAttempts,omitempty"`
	SSEConnSuccess              int64            `json:"sseConnSuccess,omitempty"`
	SSESubSuccess               int64            `json:"sseSubSuccess,omitempty"`
	SSEDistinctSubscribersBound int              `json:"sseDistinctSubscribersBound,omitempty"`
	SSEDistinctSubscribersDeliv int              `json:"sseDistinctSubscribersDelivered,omitempty"`
	SSEDistinctTenantsDeliv     int              `json:"sseDistinctTenantsDelivered,omitempty"`
	SSESubFailures              int64            `json:"sseSubFailures,omitempty"`
	SSESubFailuresByClass       map[string]int64 `json:"sseSubFailuresByClass,omitempty"`
	SSEDisconnectCauses         map[string]int64 `json:"sseDisconnectCauses,omitempty"`
	SSEReconnectAttempts        int64            `json:"sseReconnectAttempts,omitempty"`
	SSEPlannedReconnects        int64            `json:"ssePlannedReconnects,omitempty"`
	SSEPlannedReconnectOverlap  int64            `json:"ssePlannedReconnectOverlap,omitempty"`
	SSEUnexpectedReconnects     int64            `json:"sseUnexpectedReconnects,omitempty"`
	SSEEventsRecv               int64            `json:"sseEventsRecv,omitempty"`
	SSEReplayEventsRecv         int64            `json:"sseReplayEventsRecv,omitempty"`
	SSEResyncRequests           int64            `json:"sseResyncRequests,omitempty"`
	SSEResyncCompleted          int64            `json:"sseResyncCompleted,omitempty"`
	SSERecoveryEvidenceMode     string           `json:"sseRecoveryEvidenceMode,omitempty"`
	SSERecoveryEvidenceSeq      int64            `json:"sseRecoveryEvidenceSeq,omitempty"`
	SSERecoveryEvidenceHash     string           `json:"sseRecoveryEvidenceHash,omitempty"`
	SSEUnknownOriginEvents      int64            `json:"sseUnknownOriginEvents,omitempty"`
	SSEEventsDuringRecovery     int64            `json:"sseEventsDuringRecovery,omitempty"`
	SSEOutstandingResync        int64            `json:"sseOutstandingResync,omitempty"`
	SSEDuplicateEvents          int64            `json:"sseDuplicateEvents,omitempty"`
	SSEMalformedEvents          int64            `json:"sseMalformedEvents,omitempty"`
	LastBackupStatus            string           `json:"lastBackupStatus,omitempty"`
	LastBackupUTC               string           `json:"lastBackupUtc,omitempty"`
}

// SSERecoveryEvidenceContainmentV1 identifies observation-only containment; it is not baseline or replay proof.
const SSERecoveryEvidenceContainmentV1 = "CONTAINMENT_V1"

// LeakEvidence records a secret-free diagnostic entry for any cross-tenant leak.
type LeakEvidence struct {
	TimestampUTC   string `json:"timestampUtc"`
	Channel        string `json:"channel"` // "http" or "sse"
	Operation      string `json:"operation,omitempty"`
	Collection     string `json:"collection,omitempty"`
	Event          string `json:"event,omitempty"`
	EventID        string `json:"eventId,omitempty"`
	StatusCode     int    `json:"statusCode,omitempty"`
	ExpectedTenant string `json:"expectedTenant"`
	ActualTenant   string `json:"actualTenant"`
	RecordID       string `json:"recordId,omitempty"`
}

// LedgerEntry records a synthetic mutation intent or acknowledgment for PostgreSQL reconciliation.
type LedgerEntry struct {
	Seq          int64  `json:"seq,omitempty"`
	OpID         string `json:"opId"`
	Phase        string `json:"phase,omitempty"` // "intent" or "ack" (empty = legacy single entry)
	TimestampUTC string `json:"timestampUtc"`
	Kind         string `json:"kind"` // record_create, record_update, record_delete, storage_object
	TenantID     string `json:"tenantId"`
	Collection   string `json:"collection,omitempty"`
	EntityID     string `json:"entityId,omitempty"`
	ExpectedHash string `json:"expectedHash,omitempty"`
	ExpectedText string `json:"expectedText,omitempty"`
	HTTPStatus   int    `json:"httpStatus,omitempty"`
	Committed    *bool  `json:"committed,omitempty"`
	Error        string `json:"error,omitempty"`
	Deleted      bool   `json:"deleted,omitempty"`
}

// WorkerHeartbeat is persisted periodically by soak-worker inside the active campaign directory.
type WorkerHeartbeat struct {
	CampaignID         string `json:"campaignId"`
	PID                int    `json:"pid"`
	StartedAtUTC       string `json:"startedAtUtc"`
	LastHeartbeatUTC   string `json:"lastHeartbeatUtc"`
	JobsEnqueued       int64  `json:"jobsEnqueued"`
	JobsAttempted      int64  `json:"jobsAttempted"`
	JobsCompleted      int64  `json:"jobsCompleted"`
	JobsRetried        int64  `json:"jobsRetried"`
	JobsReclaimed      int64  `json:"jobsReclaimed"`
	WorkflowsCompleted int64  `json:"workflowsCompleted"`
	OutboxPublished    int64  `json:"outboxPublished"`
	MultipartCompleted int64  `json:"multipartCompleted"`
	MultipartErrors    int64  `json:"multipartErrors"`
	OrphanGCCleaned    int64  `json:"orphanGcCleaned"`
	IntegrityErrors    int64  `json:"integrityErrors"`
}

// InterruptionEvent records any process restart, workload gap, telemetry gap, or VPS reboot.
type InterruptionEvent struct {
	TimestampUTC   string  `json:"timestampUtc"`
	Kind           string  `json:"kind"` // process_restart, workload_gap, telemetry_gap, host_reboot, controlled_fault, emergency_stop
	GapSeconds     float64 `json:"gapSeconds"`
	Detail         string  `json:"detail"`
	Controlled     bool    `json:"controlled"`
	Disqualifying  bool    `json:"disqualifying"`
	RecoveredAtUTC string  `json:"recoveredAtUtc,omitempty"`
}

// AlertEvent records an operational alert with evidence and recovery context.
type AlertEvent struct {
	TimestampUTC string `json:"timestampUtc"`
	Severity     string `json:"severity"` // warning, critical
	Code         string `json:"code"`
	Component    string `json:"component"`
	Message      string `json:"message"`
	Evidence     string `json:"evidence,omitempty"`
	Recovery     string `json:"recovery,omitempty"`
}

// Store provides thread-safe durable persistence for a single campaign directory.
type Store struct {
	mu                  sync.Mutex
	dir                 string
	checkpoint          Checkpoint
	bootTimeMono        time.Time
	ledgerSeq           int64
	nowFn               func() time.Time
	sseEvidencePoisoned bool
	// Test-only write limits; zero selects SSERecoveryEvidenceMax*.
	sseEvidenceMaxEvents   int64
	sseEvidenceMaxBytes    int64
	sseEvidenceInitialized bool
	sseEvidenceIdentity    SSERecoveryEvidenceIdentity
	sseEvidenceSize        int64
	sseEvidenceSequence    int64
	sseEvidenceHash        string
}

// OpenOptions configures campaign store initialization and optional deterministic clock injection.
type OpenOptions struct {
	CampaignID           string
	Mode                 string // "pilot", "soak", or "dev"
	TargetDuration       time.Duration
	DeferWorkloadStart   bool // when true, starts in INFRASTRUCTURE_PREPARING until StartActiveWorkload
	NonQualifyingDevMode bool
	Now                  func() time.Time
}

// IsTerminalStatus reports whether a campaign state may never be resumed or reused.
func IsTerminalStatus(st CampaignStatus) bool {
	switch st {
	case StatusPilotFailed, StatusPilotPassed, StatusSoakCompletedPendingAudit, StatusVerified, StatusFailed, StatusDevCompleted:
		return true
	default:
		return false
	}
}

// Open initializes or resumes an active campaign store under dir using the system UTC clock.
func Open(dir, campaignID, mode string, targetDuration time.Duration) (*Store, error) {
	return OpenWithOptions(dir, OpenOptions{
		CampaignID:     campaignID,
		Mode:           mode,
		TargetDuration: targetDuration,
	})
}

// OpenWithClock initializes or resumes a campaign store using an injectable clock.
func OpenWithClock(dir, campaignID, mode string, targetDuration time.Duration, nowFn func() time.Time) (*Store, error) {
	return OpenWithOptions(dir, OpenOptions{
		CampaignID:     campaignID,
		Mode:           mode,
		TargetDuration: targetDuration,
		Now:            nowFn,
	})
}

// OpenWithOptions initializes or resumes an active campaign store under dir.
// If state.json already exists:
//   - refuses if CampaignID differs or if the campaign is in a terminal state (failed/completed)
//   - preserves OfficialStartUTC and EarliestValidEndUTC immutably
//   - appends a process_restart or host_reboot interruption event
func OpenWithOptions(dir string, opts OpenOptions) (*Store, error) {
	if opts.CampaignID == "" {
		return nil, fmt.Errorf("campaignID is required")
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, fmt.Errorf("create campaign evidence dir %s: %w", dir, err)
	}

	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}

	s := &Store{
		dir:          dir,
		bootTimeMono: nowFn().UTC(),
		nowFn:        nowFn,
	}

	statePath := filepath.Join(dir, "state.json")
	raw, err := os.ReadFile(statePath)
	now := s.now()
	bootID := readHostBootID()

	if err == nil {
		var existing Checkpoint
		if uErr := json.Unmarshal(raw, &existing); uErr != nil {
			return nil, fmt.Errorf("corrupt checkpoint %s: %w", statePath, uErr)
		}
		if existing.CampaignID != opts.CampaignID {
			return nil, fmt.Errorf("campaign ID mismatch in %s: existing=%q requested=%q (refusing to overwrite)", statePath, existing.CampaignID, opts.CampaignID)
		}
		if IsTerminalStatus(existing.Status) || existing.EmergencyStopped {
			return nil, fmt.Errorf("refusing to reuse terminal/stopped campaign %q (status=%s emergencyStopped=%v); generate a new campaign ID", existing.CampaignID, existing.Status, existing.EmergencyStopped)
		}
		if existing.Mode != "" && opts.Mode != "" && existing.Mode != opts.Mode {
			return nil, fmt.Errorf("campaign mode mismatch for %q: existing=%q requested=%q", opts.CampaignID, existing.Mode, opts.Mode)
		}

		// Preserve monotonic ledger sequence across process restarts
		if prevEntries, rErr := ReadLedger(dir); rErr == nil {
			for _, pe := range prevEntries {
				if pe.Seq > s.ledgerSeq {
					s.ledgerSeq = pe.Seq
				}
			}
			if int64(len(prevEntries)) > s.ledgerSeq {
				s.ledgerSeq = int64(len(prevEntries))
			}
		} else {
			return nil, fmt.Errorf("read existing ledger on resume: %w", rErr)
		}

		gapSec := 0.0
		if !existing.LastHeartbeatUTC.IsZero() {
			gapSec = now.Sub(existing.LastHeartbeatUTC).Seconds()
			if gapSec < 0 {
				gapSec = 0
			}
		}
		existing.ProcessStarts++
		rebooted := existing.LastBootID != "" && bootID != "" && existing.LastBootID != bootID
		existing.LastBootID = bootID
		existing.LastHeartbeatUTC = now
		s.checkpoint = existing

		kind := "process_restart"
		detail := fmt.Sprintf("soak process restarted (start #%d); original start time %s preserved", existing.ProcessStarts, existing.OfficialStartUTC.Format(time.RFC3339))
		if rebooted {
			kind = "host_reboot"
			detail = fmt.Sprintf("VPS reboot detected (boot_id changed); original start time %s preserved", existing.OfficialStartUTC.Format(time.RFC3339))
		}
		if aErr := s.AppendInterruption(InterruptionEvent{
			TimestampUTC:   now.Format(time.RFC3339),
			Kind:           kind,
			GapSeconds:     gapSec,
			Detail:         detail,
			Controlled:     false,
			Disqualifying:  gapSec > 300,
			RecoveredAtUTC: now.Format(time.RFC3339),
		}); aErr != nil {
			return nil, fmt.Errorf("record restart interruption: %w", aErr)
		}
		if err := s.saveLocked(); err != nil {
			return nil, err
		}
		return s, nil
	}
	if !os.IsNotExist(err) {
		return nil, fmt.Errorf("read checkpoint %s: %w", statePath, err)
	}

	status := StatusSoakRunning
	if opts.Mode == "pilot" {
		status = StatusPilotRunning
	}
	cp := Checkpoint{
		CampaignID:           opts.CampaignID,
		Mode:                 opts.Mode,
		Status:               status,
		NonQualifyingDevMode: opts.NonQualifyingDevMode,
		InitializedAtUTC:     now,
		TargetDurationSec:    opts.TargetDuration.Seconds(),
		LastHeartbeatUTC:     now,
		LastBootID:           bootID,
		ProcessStarts:        1,
	}
	if opts.DeferWorkloadStart {
		cp.Status = StatusInfrastructurePreparing
	} else {
		cp.OfficialStartUTC = now
		cp.EarliestValidEndUTC = now.Add(opts.TargetDuration)
	}
	s.checkpoint = cp
	if err := s.saveLocked(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Store) now() time.Time {
	if s.nowFn == nil {
		return time.Now().UTC()
	}
	return s.nowFn().UTC()
}

// StartActiveWorkload transitions from INFRASTRUCTURE_PREPARING into active workload execution
// and records the immutable OfficialStartUTC if it has not yet been set.
func (s *Store) StartActiveWorkload(targetDuration time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.checkpoint.EmergencyStopped || IsTerminalStatus(s.checkpoint.Status) {
		return fmt.Errorf("cannot start active workload in status %s (emergencyStopped=%v)", s.checkpoint.Status, s.checkpoint.EmergencyStopped)
	}
	now := s.now()
	if s.checkpoint.OfficialStartUTC.IsZero() {
		if !s.checkpoint.InitializedAtUTC.IsZero() && now.Before(s.checkpoint.InitializedAtUTC) {
			return fmt.Errorf("clock regression: active workload start %s precedes init %s", now.Format(time.RFC3339Nano), s.checkpoint.InitializedAtUTC.Format(time.RFC3339Nano))
		}
		s.checkpoint.OfficialStartUTC = now
		s.checkpoint.EarliestValidEndUTC = now.Add(targetDuration)
		s.checkpoint.TargetDurationSec = targetDuration.Seconds()
	}
	if s.checkpoint.Mode == "pilot" {
		s.checkpoint.Status = StatusPilotRunning
	} else {
		s.checkpoint.Status = StatusSoakRunning
	}
	s.checkpoint.LastHeartbeatUTC = now
	return s.saveLocked()
}

// RecordWorkloadTick mutates checkpoint counters and advances FinalWorkloadHeartbeatUTC
// strictly during active workload execution (never during init, draining, or emergency stop).
func (s *Store) RecordWorkloadTick(fn func(cp *Checkpoint)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.checkpoint.EmergencyStopped || (s.checkpoint.Status != StatusPilotRunning && s.checkpoint.Status != StatusSoakRunning) {
		return fmt.Errorf("cannot record workload heartbeat in status %s (emergencyStopped=%v)", s.checkpoint.Status, s.checkpoint.EmergencyStopped)
	}
	now := s.now()
	if !s.checkpoint.OfficialStartUTC.IsZero() && now.Before(s.checkpoint.OfficialStartUTC) {
		return fmt.Errorf("clock regression: workload heartbeat %s precedes start %s", now.Format(time.RFC3339Nano), s.checkpoint.OfficialStartUTC.Format(time.RFC3339Nano))
	}
	if !s.checkpoint.FinalWorkloadHeartbeatUTC.IsZero() && now.Before(s.checkpoint.FinalWorkloadHeartbeatUTC) {
		return fmt.Errorf("clock regression: workload heartbeat %s precedes prior heartbeat %s", now.Format(time.RFC3339Nano), s.checkpoint.FinalWorkloadHeartbeatUTC.Format(time.RFC3339Nano))
	}
	if fn != nil {
		fn(&s.checkpoint)
	}
	s.checkpoint.LastHeartbeatUTC = now
	s.checkpoint.FinalWorkloadHeartbeatUTC = now
	return s.saveLocked()
}

// TransitionToDraining moves the campaign into DRAINING while freezing FinalWorkloadHeartbeatUTC.
func (s *Store) TransitionToDraining() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.checkpoint.EmergencyStopped || IsTerminalStatus(s.checkpoint.Status) {
		return nil
	}
	now := s.now()
	s.checkpoint.Status = StatusDraining
	s.checkpoint.DrainingStartedAtUTC = now
	s.checkpoint.LastHeartbeatUTC = now
	return s.saveLocked()
}

// FinalizeTerminal transitions a campaign to a terminal state without advancing FinalWorkloadHeartbeatUTC.
func (s *Store) FinalizeTerminal(nextStatus CampaignStatus) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	s.checkpoint.Status = nextStatus
	s.checkpoint.CompletedAtUTC = now
	s.checkpoint.LastHeartbeatUTC = now
	return s.saveLocked()
}

// LatestSeq returns the highest persisted monotonic ledger sequence number.
func (s *Store) LatestSeq() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ledgerSeq
}

// Dir returns the evidence directory path.
func (s *Store) Dir() string {
	return s.dir
}

// Snapshot returns a copy of the current checkpoint.
func (s *Store) Snapshot() Checkpoint {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.checkpoint
}

// Update mutates the checkpoint atomically and flushes it to disk via temp-file rename.
func (s *Store) Update(fn func(cp *Checkpoint)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	fn(&s.checkpoint)
	s.checkpoint.LastHeartbeatUTC = s.now()
	return s.saveLocked()
}

func (s *Store) saveLocked() error {
	raw, err := json.MarshalIndent(&s.checkpoint, "", "  ")
	if err != nil {
		return err
	}
	tmp := filepath.Join(s.dir, "state.json.tmp")
	dst := filepath.Join(s.dir, "state.json")
	if err := os.WriteFile(tmp, raw, 0o640); err != nil {
		return err
	}
	return os.Rename(tmp, dst)
}

// AppendJSONL appends a single JSON record to filename inside the evidence directory.
func (s *Store) AppendJSONL(filename string, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.appendBytesLocked(filename, raw, false)
}

func (s *Store) appendBytesLocked(filename string, raw []byte, syncFile bool) error {
	f, err := os.OpenFile(filepath.Join(s.dir, filename), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o640)
	if err != nil {
		return err
	}
	if _, err := f.Write(append(raw, '\n')); err != nil {
		_ = f.Close()
		return err
	}
	if syncFile {
		if err := f.Sync(); err != nil {
			_ = f.Close()
			return err
		}
	}
	return f.Close()
}

// AppendLedger assigns a monotonic sequence number, durably appends+fsyncs an intent or
// acknowledgment ledger entry, and increments LedgerPersistErrors on failure.
func (s *Store) AppendLedger(entry LedgerEntry) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ledgerSeq++
	entry.Seq = s.ledgerSeq
	if entry.TimestampUTC == "" {
		entry.TimestampUTC = s.now().Format(time.RFC3339Nano)
	}
	raw, err := json.Marshal(entry)
	if err != nil {
		s.checkpoint.LedgerPersistErrors++
		return 0, err
	}
	if err := s.appendBytesLocked("ledger.jsonl", raw, true); err != nil {
		s.checkpoint.LedgerPersistErrors++
		_ = s.saveLocked()
		return 0, fmt.Errorf("persist ledger entry %s (%s): %w", entry.OpID, entry.Phase, err)
	}
	return entry.Seq, nil
}

// AppendInterruption records an outage/restart/fault interval.
func (s *Store) AppendInterruption(ev InterruptionEvent) error {
	return s.AppendJSONL("interruptions.jsonl", ev)
}

// AppendAlert records a warning or critical operational alert.
func (s *Store) AppendAlert(ev AlertEvent) error {
	if ev.Severity == "critical" {
		s.mu.Lock()
		s.checkpoint.CriticalAlerts++
		s.mu.Unlock()
	}
	return s.AppendJSONL("alerts.jsonl", ev)
}

// WriteJSON writes a standalone formatted JSON artifact atomically.
func WriteJSON(path string, v any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(raw, '\n'), 0o640); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// ReadLedger loads all expected-results ledger entries from a campaign directory, failing closed
// on any malformed JSONL line.
func ReadLedger(dir string) ([]LedgerEntry, error) {
	f, err := os.Open(filepath.Join(dir, "ledger.jsonl"))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	defer f.Close()

	var entries []LedgerEntry
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	lineNo := 0
	for sc.Scan() {
		lineNo++
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var e LedgerEntry
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			return nil, fmt.Errorf("parse ledger line %d: %w", lineNo, err)
		}
		entries = append(entries, e)
	}
	return entries, sc.Err()
}

// WriteSHA256Manifest computes SHA-256 checksums for every top-level artifact file in dir
// (excluding SHA256SUMS.txt and temporary files) and writes SHA256SUMS.txt atomically.
// Callers MUST NOT modify any hashed file after calling WriteSHA256Manifest.
func WriteSHA256Manifest(dir string) (string, int, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", 0, err
	}
	names := make([]string, 0, len(entries))
	for _, de := range entries {
		if de.IsDir() || de.Name() == "SHA256SUMS.txt" || strings.HasSuffix(de.Name(), ".tmp") {
			continue
		}
		names = append(names, de.Name())
	}
	slices.Sort(names)

	var b strings.Builder
	for _, name := range names {
		sum, err := FileSHA256(filepath.Join(dir, name))
		if err != nil {
			return "", 0, err
		}
		fmt.Fprintf(&b, "%s  %s\n", sum, name)
	}

	manifestPath := filepath.Join(dir, "SHA256SUMS.txt")
	tmpPath := manifestPath + ".tmp"
	if err := os.WriteFile(tmpPath, []byte(b.String()), 0o640); err != nil {
		return "", 0, err
	}
	if err := os.Rename(tmpPath, manifestPath); err != nil {
		return "", 0, err
	}
	return manifestPath, len(names), nil
}

// VerifySHA256Manifest validates every entry in SHA256SUMS.txt against actual files in dir,
// and detects any unmanifested regular files written after finalization.
func VerifySHA256Manifest(dir string) (verified bool, mismatches []string, checked int, err error) {
	mRaw, err := os.ReadFile(filepath.Join(dir, "SHA256SUMS.txt"))
	if err != nil {
		return false, nil, 0, err
	}
	manifested := make(map[string]struct{})
	for _, line := range strings.Split(string(mRaw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.Fields(line)
		if len(parts) != 2 {
			mismatches = append(mismatches, fmt.Sprintf("malformed manifest line: %q", line))
			continue
		}
		wantSum, name := parts[0], parts[1]
		if _, dup := manifested[name]; dup {
			mismatches = append(mismatches, fmt.Sprintf("duplicate manifest entry: %s", name))
			continue
		}
		manifested[name] = struct{}{}
		checked++
		gotSum, hErr := FileSHA256(filepath.Join(dir, name))
		if hErr != nil || gotSum != wantSum {
			mismatches = append(mismatches, fmt.Sprintf("%s: want=%s got=%s err=%v", name, wantSum, gotSum, hErr))
		}
	}
	if checked == 0 {
		mismatches = append(mismatches, "SHA256SUMS.txt contains zero entries")
	}
	if entries, rErr := os.ReadDir(dir); rErr != nil {
		mismatches = append(mismatches, fmt.Sprintf("read evidence dir: %v", rErr))
	} else {
		for _, de := range entries {
			if de.IsDir() || de.Name() == "SHA256SUMS.txt" {
				continue
			}
			if _, ok := manifested[de.Name()]; !ok {
				mismatches = append(mismatches, fmt.Sprintf("unmanifested post-finalization artifact: %s", de.Name()))
			}
		}
	}
	return len(mismatches) == 0, mismatches, checked, nil
}

// FileSHA256 returns the lowercase hex SHA-256 digest of path.
func FileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// MetricsHandler exposes Prometheus metrics and /healthz for the soak engine.
func (s *Store) MetricsHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		cp := s.Snapshot()
		if cp.EmergencyStopped {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte("emergency_stopped\n"))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok\n"))
	})
	mux.HandleFunc("/metrics", func(w http.ResponseWriter, _ *http.Request) {
		cp := s.Snapshot()
		elapsedSec := 0.0
		if !cp.OfficialStartUTC.IsZero() {
			elapsedSec = s.now().Sub(cp.OfficialStartUTC).Seconds()
		}
		if elapsedSec < 0 {
			elapsedSec = 0
		}
		pct := 0.0
		if cp.TargetDurationSec > 0 {
			pct = (elapsedSec / cp.TargetDurationSec) * 100.0
			if pct > 100.0 {
				pct = 100.0
			}
		}
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		var b strings.Builder
		writeMetric := func(name, mtype, help string, val any) {
			fmt.Fprintf(&b, "# HELP %s %s\n# TYPE %s %s\n%s %v\n", name, help, name, mtype, name, val)
		}
		writeMetric("ruxbase_soak_elapsed_seconds", "gauge", "Wall-clock seconds elapsed since official campaign start.", fmt.Sprintf("%.2f", elapsedSec))
		writeMetric("ruxbase_soak_completion_percent", "gauge", "Campaign completion percentage toward target duration.", fmt.Sprintf("%.4f", pct))
		writeMetric("ruxbase_soak_heartbeat_unix", "gauge", "Unix timestamp of last soak workload heartbeat.", cp.LastHeartbeatUTC.Unix())
		writeMetric("ruxbase_soak_process_starts_total", "counter", "Total soak process starts for this campaign.", cp.ProcessStarts)
		writeMetric("ruxbase_soak_ops_attempted_total", "counter", "Total attempted soak operations.", cp.AttemptedOps)
		writeMetric("ruxbase_soak_ops_success_total", "counter", "Total successful soak operations.", cp.SuccessfulOps)
		writeMetric("ruxbase_soak_http_requests_attempted_total", "counter", "Total HTTP requests attempted.", cp.HTTPRequestsAttempted)
		writeMetric("ruxbase_soak_http_requests_success_total", "counter", "Total HTTP requests succeeded.", cp.HTTPRequestsSucceeded)
		writeMetric("ruxbase_soak_mutations_attempted_total", "counter", "Total record/file mutations attempted.", cp.MutationsAttempted)
		writeMetric("ruxbase_soak_mutations_committed_total", "counter", "Total record/file mutations committed.", cp.MutationsCommitted)
		writeMetric("ruxbase_soak_noop_skipped_total", "counter", "Total skipped no-op actions.", cp.NoOpSkipped)
		writeMetric("ruxbase_soak_ledger_persist_errors_total", "counter", "Total durable ledger persistence errors.", cp.LedgerPersistErrors)
		writeMetric("ruxbase_soak_ops_failed_app_total", "counter", "Total failed operations attributed to application/DB.", cp.FailedAppOps)
		writeMetric("ruxbase_soak_ops_failed_gen_total", "counter", "Total failed operations attributed to load generator.", cp.FailedGenOps)
		writeMetric("ruxbase_soak_ops_timeout_total", "counter", "Total timed-out soak operations.", cp.TimedOutOps)
		writeMetric("ruxbase_soak_expected_auth_denials_total", "counter", "Total expected negative-test cross-tenant HTTP authorization denials (security test evidence, not application errors).", cp.ExpectedAuthDenials)
		writeMetric("ruxbase_soak_http_errors_auth_4xx_total", "counter", "Total unexpected HTTP 401/403 authorization failures on positive journeys.", cp.HTTPUnexpectedAuthErrors)
		writeMetric("ruxbase_soak_http_errors_client_4xx_total", "counter", "Total unexpected HTTP 4xx client errors (excluding 401/403/429 and expected negative-test denials).", cp.HTTPUnexpectedClientErrors)
		writeMetric("ruxbase_soak_http_errors_4xx_total", "counter", "Total unexpected HTTP 4xx (excluding 429 and expected negative-test denials) application failures.", cp.HTTPStatus4xxErrors)
		writeMetric("ruxbase_soak_http_errors_429_total", "counter", "Total HTTP 429 rate-limit failures.", cp.HTTPStatus429Errors)
		writeMetric("ruxbase_soak_http_errors_5xx_total", "counter", "Total HTTP 5xx server failures.", cp.HTTPStatus5xxErrors)
		writeMetric("ruxbase_soak_http_errors_transport_total", "counter", "Total HTTP transport/connection failures (non-timeout).", cp.HTTPTransportErrors)
		writeMetric("ruxbase_soak_target_rps", "gauge", "Current scheduled target arrival RPS.", fmt.Sprintf("%.2f", cp.CurrentTargetRPS))
		writeMetric("ruxbase_soak_achieved_rps", "gauge", "Current window achieved RPS.", fmt.Sprintf("%.2f", cp.CurrentAchievedRPS))
		writeMetric("ruxbase_soak_latency_p50_ms", "gauge", "Recent window p50 latency in milliseconds.", fmt.Sprintf("%.3f", cp.LastP50Ms))
		writeMetric("ruxbase_soak_latency_p95_ms", "gauge", "Recent window p95 latency in milliseconds.", fmt.Sprintf("%.3f", cp.LastP95Ms))
		writeMetric("ruxbase_soak_latency_p99_ms", "gauge", "Recent window p99 latency in milliseconds.", fmt.Sprintf("%.3f", cp.LastP99Ms))
		writeMetric("ruxbase_soak_sse_clients_active", "gauge", "Active authenticated and subscribed persistent SSE connections.", cp.ActiveSSEClients)
		writeMetric("ruxbase_soak_sse_conn_attempts_total", "counter", "Total SSE GET connection attempts.", cp.SSEConnAttempts)
		writeMetric("ruxbase_soak_sse_conn_success_total", "counter", "Total HTTP 200 SSE stream connections established.", cp.SSEConnSuccess)
		writeMetric("ruxbase_soak_sse_sub_success_total", "counter", "Total authenticated POST /api/realtime subscriptions accepted.", cp.SSESubSuccess)
		writeMetric("ruxbase_soak_sse_distinct_subscribers_bound", "gauge", "Distinct intended SSE subscriber identities that completed authenticated subscription.", cp.SSEDistinctSubscribersBound)
		writeMetric("ruxbase_soak_sse_distinct_subscribers_delivered", "gauge", "Distinct intended SSE subscriber identities that received valid application events.", cp.SSEDistinctSubscribersDeliv)
		writeMetric("ruxbase_soak_sse_distinct_tenants_delivered", "gauge", "Distinct synthetic tenants that received valid application SSE events.", cp.SSEDistinctTenantsDeliv)
		writeMetric("ruxbase_soak_sse_sub_failures_total", "counter", "Total failed SSE subscription attempts.", cp.SSESubFailures)
		writeMetric("ruxbase_soak_sse_reconnects_total", "counter", "Total SSE reconnect attempts.", cp.SSEReconnectAttempts)
		writeMetric("ruxbase_soak_sse_planned_reconnects_total", "counter", "Total planned TTL-based SSE reconnects.", cp.SSEPlannedReconnects)
		writeMetric("ruxbase_soak_sse_planned_reconnect_overlap_total", "counter", "Total planned reconnects observed while sibling subscribers remained active.", cp.SSEPlannedReconnectOverlap)
		writeMetric("ruxbase_soak_sse_unexpected_reconnects_total", "counter", "Total unexpected SSE reconnects.", cp.SSEUnexpectedReconnects)
		writeMetric("ruxbase_soak_sse_events_received_total", "counter", "Total valid application record SSE events received.", cp.SSEEventsRecv)
		writeMetric("ruxbase_soak_sse_replay_events_received_total", "counter", "Total independently verified replay events (unavailable in containment).", cp.SSEReplayEventsRecv)
		writeMetric("ruxbase_soak_sse_resync_requests_total", "counter", "Total PB_RESYNC_REQUIRED control events received.", cp.SSEResyncRequests)
		writeMetric("ruxbase_soak_sse_resync_completed_total", "counter", "Total independently verified baseline recovery completions (unavailable in containment).", cp.SSEResyncCompleted)
		writeMetric("ruxbase_soak_sse_unknown_origin_events_total", "counter", "Total valid application frames without independently verified replay/live origin.", cp.SSEUnknownOriginEvents)
		writeMetric("ruxbase_soak_sse_events_during_recovery_total", "counter", "Total valid application frames observed during outstanding recovery.", cp.SSEEventsDuringRecovery)
		writeMetric("ruxbase_soak_sse_outstanding_resync", "gauge", "Total unresolved recovery requests; no baseline verification is implemented.", cp.SSEOutstandingResync)
		writeMetric("ruxbase_soak_sse_duplicate_events_total", "counter", "Total duplicate SSE event IDs observed.", cp.SSEDuplicateEvents)
		writeMetric("ruxbase_soak_sse_malformed_events_total", "counter", "Total malformed non-control SSE event payloads observed.", cp.SSEMalformedEvents)
		writeMetric("ruxbase_soak_cross_tenant_checks_total", "counter", "Total negative cross-tenant RLS checks executed.", cp.CrossTenantChecks)
		writeMetric("ruxbase_soak_cross_tenant_leaks_total", "counter", "Total unauthorized cross-tenant data exposures detected (must be 0).", cp.CrossTenantLeaks)
		writeMetric("ruxbase_soak_http_cross_tenant_leaks_total", "counter", "Total unauthorized HTTP cross-tenant data exposures detected (must be 0).", cp.HTTPCrossTenantLeaks)
		writeMetric("ruxbase_soak_sse_cross_tenant_leaks_total", "counter", "Total unauthorized SSE cross-tenant data exposures detected (must be 0).", cp.SSECrossTenantLeaks)
		writeMetric("ruxbase_soak_integrity_violations_total", "counter", "Total data/storage/job integrity violations detected (must be 0).", cp.IntegrityViolations)
		writeMetric("ruxbase_soak_critical_alerts_total", "counter", "Total critical alerts emitted.", cp.CriticalAlerts)
		emerg := 0
		if cp.EmergencyStopped {
			emerg = 1
		}
		writeMetric("ruxbase_soak_emergency_stopped", "gauge", "1 if emergency stop was triggered, else 0.", emerg)
		backupOK := 0
		if cp.LastBackupStatus == "passed" {
			backupOK = 1
		}
		writeMetric("ruxbase_soak_last_backup_verified", "gauge", "1 if most recent online backup & isolated restore verified cleanly.", backupOK)
		_, _ = w.Write([]byte(b.String()))
	})
	return mux
}

func readHostBootID() string {
	raw, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}

// BackupRecord represents a structured online backup and isolated restore proof entry
// recorded in <dir>/backups.jsonl, explicitly distinguishing database + metadata restoration
// from binary storage-object payload restoration.
type BackupRecord struct {
	CampaignID                  string `json:"campaignId"`
	TimestampUTC                string `json:"timestampUtc"`
	DumpFile                    string `json:"dumpFile,omitempty"`
	SHA256                      string `json:"sha256,omitempty"`
	SizeBytes                   int64  `json:"sizeBytes,omitempty"`
	RestoreExitCode             int    `json:"restoreExitCode"`
	RecoveryScope               string `json:"recoveryScope,omitempty"`
	DatabaseRestored            bool   `json:"databaseRestored"`
	StoragePayloadsRestored     bool   `json:"storagePayloadsRestored"`
	MigrationsCount             int    `json:"migrationsCount"`
	PrimaryMigrationsCount      int    `json:"primaryMigrationsCount,omitempty"`
	RestoredItemsCount          int    `json:"restoredItemsCount"`
	NullTenantRows              int    `json:"nullTenantRows"`
	MissingChecksums            int    `json:"missingChecksums"`
	CorruptChecksums            int    `json:"corruptChecksums"`
	RestoredStorageMetadataRows int    `json:"restoredStorageMetadataRows,omitempty"`
	StorageMetadataErrors       int    `json:"storageMetadataErrors"`
	RLSEnabled                  bool   `json:"rlsEnabled"`
	RolesVerified               bool   `json:"rolesVerified"`
	OwnershipVerified           bool   `json:"ownershipVerified"`
	GrantsVerified              bool   `json:"grantsVerified"`
	PoliciesVerified            bool   `json:"policiesVerified"`
	TenantIsolationVerified     bool   `json:"tenantIsolationVerified"`
	DataIntegrityVerified       bool   `json:"dataIntegrityVerified"`
	StorageMetadataVerified     bool   `json:"storageMetadataVerified"`
	Passed                      bool   `json:"passed"`
	Error                       string `json:"error,omitempty"`
}

// ValidateComplete fails closed if the backup record failed or omits any mandatory
// isolated restore verification dimension.
func (r BackupRecord) ValidateComplete() error {
	if !r.Passed {
		if r.Error != "" {
			return errors.New(r.Error)
		}
		return errors.New("backup/restore check reported passed=false")
	}
	var missing []string
	if r.RestoreExitCode != 0 {
		missing = append(missing, fmt.Sprintf("restoreExitCode=%d", r.RestoreExitCode))
	}
	if !r.DatabaseRestored {
		missing = append(missing, "databaseRestored=false")
	}
	if r.MigrationsCount <= 0 {
		missing = append(missing, "migrationsCount=0")
	}
	if r.RestoredItemsCount <= 0 {
		missing = append(missing, "restoredItemsCount=0")
	}
	if r.NullTenantRows > 0 {
		missing = append(missing, fmt.Sprintf("nullTenantRows=%d", r.NullTenantRows))
	}
	if r.MissingChecksums > 0 {
		missing = append(missing, fmt.Sprintf("missingChecksums=%d", r.MissingChecksums))
	}
	if r.CorruptChecksums > 0 {
		missing = append(missing, fmt.Sprintf("corruptChecksums=%d", r.CorruptChecksums))
	}
	if !r.RLSEnabled {
		missing = append(missing, "rlsEnabled=false")
	}
	if !r.RolesVerified {
		missing = append(missing, "rolesVerified=false")
	}
	if !r.OwnershipVerified {
		missing = append(missing, "ownershipVerified=false")
	}
	if !r.GrantsVerified {
		missing = append(missing, "grantsVerified=false")
	}
	if !r.PoliciesVerified {
		missing = append(missing, "policiesVerified=false")
	}
	if !r.TenantIsolationVerified {
		missing = append(missing, "tenantIsolationVerified=false")
	}
	if !r.DataIntegrityVerified {
		missing = append(missing, "dataIntegrityVerified=false")
	}
	if !r.StorageMetadataVerified || r.StorageMetadataErrors > 0 {
		missing = append(missing, fmt.Sprintf("storageMetadataVerified=%v(errors=%d)", r.StorageMetadataVerified, r.StorageMetadataErrors))
	}
	if len(missing) > 0 {
		return fmt.Errorf("incomplete restoration proof: %s", strings.Join(missing, ", "))
	}
	return nil
}

// LatestBackupStatus returns the most recent verified/failed backup status and timestamp
// recorded in <dir>/backups.jsonl for expectedCampaignID. Incomplete proof records report "failed".
func LatestBackupStatus(dir, expectedCampaignID string) (string, string) {
	raw, err := os.ReadFile(filepath.Join(dir, "backups.jsonl"))
	if err != nil {
		return "", ""
	}
	var lastStatus, lastTS string
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var rec BackupRecord
		if json.Unmarshal([]byte(line), &rec) != nil {
			continue
		}
		if expectedCampaignID != "" && rec.CampaignID != "" && rec.CampaignID != expectedCampaignID {
			continue
		}
		if rec.ValidateComplete() == nil {
			lastStatus = "passed"
		} else {
			lastStatus = "failed"
		}
		lastTS = rec.TimestampUTC
	}
	return lastStatus, lastTS
}
