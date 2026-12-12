package verifier

import (
	"crypto/ed25519"
	"errors"
	"fmt"
	"sort"

	"github.com/AbdullahZaher/ruxbase/bench/soak/internal/state"
)

// SSERecoveryEvidenceReconcileOptions contains trust inputs obtained outside the evidence file.
type SSERecoveryEvidenceReconcileOptions struct {
	EvidenceDir         string
	Identity            state.SSERecoveryEvidenceIdentity
	PublicKey           ed25519.PublicKey
	Checkpoint          state.Checkpoint
	ExpectedSubscribers int
}

// SSERecoveryUnresolvedGeneration describes a diagnostic generation that remains formally pending.
type SSERecoveryUnresolvedGeneration struct {
	ProcessInstance    string `json:"processInstance"`
	SubscriberID       string `json:"subscriberId"`
	PrincipalID        string `json:"principalId"`
	TenantID           string `json:"tenantId"`
	Generation         uint64 `json:"generation"`
	DiagnosticVerified bool   `json:"diagnosticVerified"`
}

// SSERecoveryEvidenceReport is diagnostic only and cannot prove formal recovery or replay coverage.
type SSERecoveryEvidenceReport struct {
	CampaignID                  string                            `json:"campaignId"`
	EvidenceValid               bool                              `json:"evidenceValid"`
	Finalized                   bool                              `json:"finalized"`
	EventCount                  int                               `json:"eventCount"`
	ProcessCount                int                               `json:"processCount"`
	SubscriberCount             int                               `json:"subscriberCount"`
	ConnectionCount             int                               `json:"connectionCount"`
	GenerationCount             int                               `json:"generationCount"`
	VerificationAttempts        int                               `json:"verificationAttempts"`
	DiagnosticVerifications     int                               `json:"diagnosticVerifications"`
	UnresolvedGenerations       []SSERecoveryUnresolvedGeneration `json:"unresolvedGenerations,omitempty"`
	SchemaVersion               int                               `json:"schemaVersion,omitempty"`
	ReplayWindows               int                               `json:"replayWindows,omitempty"`
	ReplayFrames                int                               `json:"replayFrames,omitempty"`
	UnexplainedMissing          int                               `json:"unexplainedMissing,omitempty"`
	VerifiedGenerations         int                               `json:"verifiedGenerations,omitempty"`
	ConnectionCloseGaps         int                               `json:"connectionCloseGaps,omitempty"`
	ConnectionCloseGapsResolved int                               `json:"connectionCloseGapsResolved,omitempty"`
	InterruptedProcesses        []string                          `json:"interruptedProcesses,omitempty"`
	ContinuityVerified          int                               `json:"continuityVerified,omitempty"`
	FormalRecoveryCompleted     bool                              `json:"formalRecoveryCompleted"`
	ReplayCoverageEstablished   bool                              `json:"replayCoverageEstablished"`
	FailureReasons              []string                          `json:"failureReasons,omitempty"`
	// State-only candidates still require independent archive adjudication. Strict replay is unchanged.

	StateRecoveryCandidate bool                     `json:"stateRecoveryCandidate"`
	HistoryInvalidations   []SSEHistoryInvalidation `json:"historyInvalidations,omitempty"`
	// Unresolved planned-close gaps whose interval the server explicitly
	// invalidated and whose generation later reached a verified state boundary.
	// Diagnostic classification only: never replay credit, never a candidate.
	InvalidatedCloseGapsStateVerified int `json:"invalidatedCloseGapsStateVerified,omitempty"`
	// DEV-only crash receipt reconstruction diagnostics. Separate counters:
	// never replay credit, never a state-recovery candidate, never a gate input.
	// The hosted comparator still adjudicates witness, archive and handoff.
	CrashReceiptCandidates      int                      `json:"crashReceiptCandidates,omitempty"`
	CrashReceiptUnresolved      int                      `json:"crashReceiptUnresolved,omitempty"`
	CrashReceiptReconstructions []SSECrashReconstruction `json:"crashReceiptReconstructions,omitempty"`
}

// SSECrashReconstruction is one signed crash_receipt_reconstructed outcome
// bound to its exact crashed connection, observed successor and the crashed
// connection's own verified predecessor.
type SSECrashReconstruction struct {
	ProcessInstance          string `json:"processInstance"`
	SubscriberID             string `json:"subscriberId"`
	PrincipalID              string `json:"principalId"`
	TenantID                 string `json:"tenantId"`
	CrashedPredecessor       string `json:"crashedPredecessor"`
	Crashed                  string `json:"crashed"`
	Successor                string `json:"successor"`
	Generation               uint64 `json:"generation"`
	CursorSHA256             string `json:"cursorSha256,omitempty"`
	InventorySHA256          string `json:"inventorySha256,omitempty"`
	RequiredRows             int    `json:"requiredRows,omitempty"`
	Outcome                  string `json:"outcome"`
	Reason                   string `json:"reason,omitempty"`
	CrashedDisconnectedAtUTC string `json:"crashedDisconnectedAtUtc"`
	HistoryLinked            bool   `json:"historyLinked"`
}

// History invalidation kinds. They remain distinct outcomes.
const (
	SSEHistoryUnavailableObservation = "unavailable_observation"
	SSEHistoryPlannedCloseGap        = "planned_close_gap"
)

// SSEHistoryInvalidation binds a preserved negative replay report to a resync
// generation. A verified later boundary establishes state only, not historical delivery.
type SSEHistoryInvalidation struct {
	ProcessInstance  string `json:"processInstance"`
	SubscriberID     string `json:"subscriberId"`
	PrincipalID      string `json:"principalId"`
	TenantID         string `json:"tenantId"`
	Predecessor      string `json:"predecessor"`
	Successor        string `json:"successor"`
	CursorSHA256     string `json:"cursorSha256"`
	Generation       uint64 `json:"generation"`
	RecoveryVerified bool   `json:"recoveryVerified"`
	Kind             string `json:"kind"`
	GapSHA256        string `json:"gapSha256,omitempty"`
	CloseGaps        int    `json:"closeGaps,omitempty"`
}

type sseEvidenceConnection struct {
	previousConnection  string
	historyCursorSHA256 string
	historyGapSHA256    string
	historyCloseGaps    int
	historyGeneration   uint64
	badReplayReports    int
	historyLinked       bool
	resyncGeneration    uint64
	replayed            bool
	unavailableReport   bool
	crashReconstructed  bool
	disconnectedAt      string

	principal           string
	tenant              string
	attempted           bool
	connected           bool
	failed              bool
	disconnected        bool
	subscribed          bool
	verificationStarted map[uint64]bool
	verificationResult  map[uint64]bool
	recoveryOutcome     map[uint64]bool
}

type sseEvidenceGeneration struct {
	principal             string
	tenant                string
	unresolved            bool
	diagnosticVerified    bool
	formalVerified        bool // V2: recovery_verified outcome "verified" (independently reconciled boundary)
	stateBoundaryVerified bool
}

type sseEvidenceSubscriber struct {
	connections           map[string]*sseEvidenceConnection
	generations           map[uint64]*sseEvidenceGeneration
	highestGeneration     uint64
	successfulConnections int
	lastConnection        string
	finalized             bool
}

// ReconcileSSERecoveryEvidence independently validates signed SSEPool lifecycle events.
// The supplied public key, identity, checkpoint and subscriber count are trusted inputs;
// event contents can never establish formal completion or replay coverage.
func ReconcileSSERecoveryEvidence(opts SSERecoveryEvidenceReconcileOptions) (*SSERecoveryEvidenceReport, error) {
	report := &SSERecoveryEvidenceReport{
		CampaignID:                opts.Identity.CampaignID,
		FormalRecoveryCompleted:   false,
		ReplayCoverageEstablished: false,
	}
	fail := func(reason string) (*SSERecoveryEvidenceReport, error) {
		report.FailureReasons = append(report.FailureReasons, reason)
		return report, errors.New(reason)
	}
	if opts.EvidenceDir == "" {
		return fail("SSE recovery evidence directory is required")
	}
	if opts.Checkpoint.CampaignID != opts.Identity.CampaignID {
		return fail("SSE recovery evidence identity does not match checkpoint campaign")
	}
	if opts.ExpectedSubscribers <= 0 || opts.ExpectedSubscribers > 100_000 {
		return fail("expected SSE subscriber count is invalid")
	}
	events, err := state.ReadSSERecoveryEvidence(
		opts.EvidenceDir,
		opts.Identity,
		opts.PublicKey,
		opts.Checkpoint.SSERecoveryEvidenceSeq,
		opts.Checkpoint.SSERecoveryEvidenceHash,
	)
	if err != nil {
		return fail(fmt.Sprintf("validate signed SSE recovery evidence: %v", err))
	}
	report.EventCount = len(events)
	if len(events) == 0 {
		return fail("SSE recovery evidence is missing")
	}

	processes := make(map[string]map[string]*sseEvidenceSubscriber)
	resyncCount := int64(0)
	v2 := opts.Identity.SchemaVersion == state.SSERecoveryEvidenceSchemaV2
	report.SchemaVersion = opts.Identity.SchemaVersion
	var processOrder []string
	var prev *state.SSERecoveryEvidenceEvent
	replayEvents, replayBad := 0, false
	badReplayReports := 0
	observationHash := "d2d8789e7a6d1c39586b9062644ac86264a6cf79a7417f7fcb035f47cc47dddb" // SHA256("unavailable|observation")
	for ei := range events {
		event := events[ei]
		previous := prev
		prev = &events[ei]

		// Process continuity: every process after the first must begin with a signed record that
		// names its predecessor's exact ledger tail; nothing may be appended for an earlier process.
		if _, known := processes[event.ProcessInstance]; !known {
			if v2 && len(processOrder) > 0 && event.EventType != state.SSERecoveryEvidenceProcessStarted {
				return fail(fmt.Sprintf("process %s begins without a signed continuity record", event.ProcessInstance))
			}
			processOrder = append(processOrder, event.ProcessInstance)
			processes[event.ProcessInstance] = make(map[string]*sseEvidenceSubscriber)
		} else if event.EventType == state.SSERecoveryEvidenceProcessStarted {
			return fail("SSE recovery evidence contains a duplicate process instance")
		}
		if v2 && event.ProcessInstance != processOrder[len(processOrder)-1] {
			return fail(fmt.Sprintf("SSE recovery evidence appends events for process %s after a successor started", event.ProcessInstance))
		}
		if event.EventType == state.SSERecoveryEvidenceProcessStarted {
			if !v2 {
				return fail("process_started requires evidence schema V2")
			}
			if event.Outcome != "continuity_verified" {
				return fail("process restart continuity could not be verified")
			}
			if previous == nil || previous.ProcessInstance == event.ProcessInstance ||
				event.PredecessorProcess != previous.ProcessInstance ||
				event.PredecessorSeq != previous.Sequence || event.PredecessorHash != previous.Hash {
				return fail("process_started does not name the exact ledger tail of its predecessor")
			}
			report.ContinuityVerified++
			continue
		}

		process := processes[event.ProcessInstance]
		subscriber := process[event.SubscriberID]
		if subscriber == nil {
			subscriber = &sseEvidenceSubscriber{
				connections: make(map[string]*sseEvidenceConnection),
				generations: make(map[uint64]*sseEvidenceGeneration),
			}
			process[event.SubscriberID] = subscriber
		}
		if subscriber.finalized {
			return fail("SSE recovery evidence contains events after subscriber finalization")
		}
		connection := subscriber.connections[event.ConnectionID]
		if event.EventType == state.SSERecoveryEvidenceConnectionAttempted {
			if connection != nil {
				return fail("SSE recovery evidence contains a duplicate connection attempt")
			}
			for _, prior := range subscriber.connections {
				if prior.connected && !prior.disconnected {
					return fail("SSE recovery evidence overlaps connections for one subscriber")
				}
			}
			connection = &sseEvidenceConnection{
				previousConnection:  subscriber.lastConnection,
				principal:           event.PrincipalID,
				tenant:              event.TenantID,
				attempted:           true,
				verificationStarted: make(map[uint64]bool),
				verificationResult:  make(map[uint64]bool),
				recoveryOutcome:     make(map[uint64]bool),
			}
			subscriber.connections[event.ConnectionID] = connection
			subscriber.lastConnection = event.ConnectionID
		} else if connection == nil || !connection.attempted {
			return fail("SSE recovery evidence references a connection without an attempt")
		}
		if connection != nil && (connection.principal != event.PrincipalID || connection.tenant != event.TenantID) {
			return fail("SSE recovery evidence changes principal or tenant within a connection")
		}
		if event.Generation > 0 {
			generation := subscriber.generations[event.Generation]
			if generation == nil && event.EventType != state.SSERecoveryEvidenceResyncRequired {
				return fail("SSE recovery evidence references an unknown generation")
			}
			if generation != nil && (generation.principal != event.PrincipalID || generation.tenant != event.TenantID) {
				return fail("SSE recovery generation changes principal or tenant")
			}
		}

		switch event.EventType {
		case state.SSERecoveryEvidenceConnectionAttempted:
			// The attempt itself initialized this connection.
		case state.SSERecoveryEvidenceConnected, state.SSERecoveryEvidenceReconnected:
			if connection.failed || connection.connected || connection.disconnected {
				return fail("SSE recovery evidence has an invalid connection success transition")
			}
			want := state.SSERecoveryEvidenceConnected
			if subscriber.successfulConnections > 0 {
				want = state.SSERecoveryEvidenceReconnected
			}
			if event.EventType != want {
				return fail("SSE recovery evidence connection/reconnect order is inconsistent")
			}
			connection.connected = true
			subscriber.successfulConnections++
		case state.SSERecoveryEvidenceConnectionFailed:
			if connection.connected || connection.failed || connection.disconnected {
				return fail("SSE recovery evidence has an invalid failed-connection transition")
			}
			connection.failed = true
		case state.SSERecoveryEvidenceSubscribed:
			if !connection.connected || connection.disconnected || connection.subscribed {
				return fail("SSE recovery evidence has an invalid subscription transition")
			}
			connection.subscribed = true
		case state.SSERecoveryEvidenceResyncRequired:
			if !connection.connected || connection.disconnected || event.Generation != subscriber.highestGeneration+1 {
				return fail("SSE recovery evidence generation sequence is missing, repeated or reordered")
			}
			subscriber.highestGeneration = event.Generation
			connection.resyncGeneration = event.Generation
			subscriber.generations[event.Generation] = &sseEvidenceGeneration{
				principal: event.PrincipalID,
				tenant:    event.TenantID,
			}
			resyncCount++
		case state.SSERecoveryEvidenceVerificationStarted:
			generation := subscriber.generations[event.Generation]
			if !connection.connected || connection.disconnected || generation == nil || connection.verificationStarted[event.Generation] {
				return fail("SSE recovery evidence has an invalid verification-start transition")
			}
			connection.verificationStarted[event.Generation] = true
			report.VerificationAttempts++
		case state.SSERecoveryEvidenceVerificationResult:
			generation := subscriber.generations[event.Generation]
			if !connection.connected || connection.disconnected || generation == nil ||
				!connection.verificationStarted[event.Generation] || connection.verificationResult[event.Generation] {
				return fail("SSE recovery evidence has an invalid verification-result transition")
			}
			connection.verificationResult[event.Generation] = true
			if event.Outcome == "ok" {
				if event.BaselineSHA256 == "" {
					return fail("successful SSE diagnostic verification is missing its baseline digest")
				}
				generation.diagnosticVerified = true
				report.DiagnosticVerifications++
			} else if event.BaselineSHA256 != "" {
				return fail("failed SSE diagnostic verification unexpectedly contains a baseline digest")
			}
		case state.SSERecoveryEvidenceTimedOut, state.SSERecoveryEvidenceCanceled:
			if !connection.connected {
				connection.failed = true
			}
		case state.SSERecoveryEvidenceUnresolved:
			generation := subscriber.generations[event.Generation]
			if generation == nil {
				return fail("SSE recovery evidence marks an unknown generation unresolved")
			}
			generation.unresolved = true
		case state.SSERecoveryEvidenceDisconnected:
			if !connection.connected || connection.disconnected {
				return fail("SSE recovery evidence has an invalid disconnect transition")
			}
			connection.disconnected = true
			connection.disconnectedAt = event.AtUTC
		case state.SSERecoveryEvidenceReplayReconciled:
			if !v2 || !connection.disconnected {
				return fail("replay_reconciled requires schema V2 and a closed connection")
			}
			replayEvents++
			connection.replayed = true
			report.ReplayWindows += event.ReplayWindows
			report.ReplayFrames += event.ReplayFrames
			report.UnexplainedMissing += event.UnexplainedMissing
			report.ConnectionCloseGaps += event.ConnectionCloseGaps
			report.ConnectionCloseGapsResolved += event.ConnectionCloseGapsResolved
			// A complete outcome with an unresolved connection-close gap is never credited.
			if event.Outcome != "complete" || event.UnexplainedMissing != 0 || event.ConnectionCloseGapsResolved != event.ConnectionCloseGaps {
				replayBad = true
				badReplayReports++
				connection.badReplayReports++
				if event.Outcome == "ambiguous" && event.InventorySHA256 == observationHash && event.UnexplainedMissing == 1 &&
					event.ReplayWindows == 0 && event.ReplayFrames == 0 && event.ConnectionCloseGaps == 0 && event.HistoryGapSHA256 == "" {
					connection.historyCursorSHA256 = event.HistoryCursorSHA256
					connection.historyGeneration = event.Generation
					connection.unavailableReport = true
				} else if event.Outcome == "gap" && event.HistoryGapSHA256 != "" && event.HistoryCursorSHA256 != "" &&
					event.ConnectionCloseGaps > 0 && event.ConnectionCloseGapsResolved == 0 && event.UnexplainedMissing == event.ConnectionCloseGaps {
					// The negative report stays counted above; this only makes it linkable.
					connection.historyCursorSHA256, connection.historyGapSHA256 = event.HistoryCursorSHA256, event.HistoryGapSHA256
					connection.historyCloseGaps, connection.historyGeneration = event.ConnectionCloseGaps, event.Generation
				}
			}
		case state.SSERecoveryEvidenceHistoryInvalidated:
			prior := subscriber.connections[event.HistoryPredecessor]
			if !v2 || !connection.disconnected || subscriber.lastConnection != event.ConnectionID || connection.previousConnection != event.HistoryPredecessor ||
				connection.resyncGeneration != event.Generation || prior == nil || !prior.disconnected ||
				prior.principal != event.PrincipalID || prior.tenant != event.TenantID ||
				prior.badReplayReports != 1 || prior.historyLinked || prior.historyCursorSHA256 == "" ||
				prior.historyGeneration != event.Generation-1 || subscriber.highestGeneration != event.Generation ||
				prior.historyCursorSHA256 != event.HistoryCursorSHA256 || !prior.subscribed ||
				prior.historyGapSHA256 != event.HistoryGapSHA256 {
				return fail("history invalidation lacks an exact direct predecessor and resync")
			}
			prior.historyLinked = true
			kind := SSEHistoryUnavailableObservation
			if prior.historyGapSHA256 != "" {
				kind = SSEHistoryPlannedCloseGap
			}
			report.HistoryInvalidations = append(report.HistoryInvalidations, SSEHistoryInvalidation{
				ProcessInstance: event.ProcessInstance, SubscriberID: event.SubscriberID, PrincipalID: event.PrincipalID,
				TenantID: event.TenantID, Predecessor: event.HistoryPredecessor, Successor: event.ConnectionID,
				CursorSHA256: event.HistoryCursorSHA256, Generation: event.Generation,
				Kind: kind, GapSHA256: event.HistoryGapSHA256, CloseGaps: prior.historyCloseGaps,
			})
		case state.SSERecoveryEvidenceCrashReceiptReconstructed:
			if !v2 {
				return fail("crash_receipt_reconstructed requires schema V2")
			}
			entry, reason := crashReconstructionEntry(event, subscriber, connection)
			if reason != "" {
				return fail(reason)
			}
			subscriber.connections[event.HistoryPredecessor].crashReconstructed = true
			if entry.Outcome == "candidate" {
				report.CrashReceiptCandidates++
			} else {
				report.CrashReceiptUnresolved++
			}
			report.CrashReceiptReconstructions = append(report.CrashReceiptReconstructions, entry)
		case state.SSERecoveryEvidenceRecoveryVerified:
			generation := subscriber.generations[event.Generation]
			if !v2 || generation == nil || !connection.connected {
				return fail("recovery_verified requires schema V2 and a known generation")
			}
			// One connection verifies one boundary at most once per generation.
			if connection.recoveryOutcome[event.Generation] {
				return fail("recovery_verified is duplicated for one connection and generation")
			}
			connection.recoveryOutcome[event.Generation] = true
			if event.Outcome == "verified" {
				generation.formalVerified = true
				// The state-only contract requires a separate subscribed connection
				// after the control-bearing connection, with a closed verified boundary.
				if connection.subscribed && connection.disconnected && connection.resyncGeneration == 0 {
					generation.stateBoundaryVerified = true
				}
			}
		case state.SSERecoveryEvidenceFinalized:
			if event.ConnectionID != subscriber.lastConnection {
				return fail("SSE recovery finalization does not reference the last connection")
			}
			for _, candidate := range subscriber.connections {
				if !candidate.failed && !candidate.disconnected {
					return fail("SSE recovery subscriber finalized with a nonterminal connection")
				}
			}
			for _, generation := range subscriber.generations {
				if !generation.unresolved && !generation.formalVerified {
					return fail("SSE recovery subscriber finalized without recording an unresolved generation")
				}
			}
			subscriber.finalized = true
		default:
			return fail("SSE recovery evidence contains an unsupported event transition")
		}
	}

	if resyncCount != opts.Checkpoint.SSEResyncRequests {
		return fail(fmt.Sprintf(
			"SSE recovery event count does not match checkpoint requests: events=%d checkpoint=%d",
			resyncCount,
			opts.Checkpoint.SSEResyncRequests,
		))
	}
	if len(processes) == 0 {
		return fail("SSE recovery evidence contains no process instances")
	}
	expectedIDs := make(map[string]bool, opts.ExpectedSubscribers)
	for i := range opts.ExpectedSubscribers {
		expectedIDs[fmt.Sprintf("subscriber-%d", i)] = true
	}
	for pi, processID := range processOrder {
		subscribers := processes[processID]
		if v2 && pi < len(processOrder)-1 {
			// A process with a verified successor may have been interrupted: its missing
			// finalization is reported, its outstanding generations stay unresolved, and nothing is
			// credited for work that has no signed outcome. It is never completed on its behalf.
			unfinal := 0
			for _, sub := range subscribers {
				if !sub.finalized {
					unfinal++
				}
			}
			if unfinal > 0 || len(subscribers) != opts.ExpectedSubscribers {
				report.InterruptedProcesses = append(report.InterruptedProcesses, processID)
			}
			continue
		}
		if len(subscribers) != opts.ExpectedSubscribers {
			return fail(fmt.Sprintf("process %s has %d subscribers; expected %d", processID, len(subscribers), opts.ExpectedSubscribers))
		}
		for subscriberID := range expectedIDs {
			subscriber := subscribers[subscriberID]
			if subscriber == nil || !subscriber.finalized {
				return fail(fmt.Sprintf("process %s is missing finalized evidence for %s", processID, subscriberID))
			}
		}
	}

	report.ProcessCount = len(processes)
	seenConnections := make(map[string]bool)
	for processID, subscribers := range processes {
		for subscriberID, subscriber := range subscribers {
			report.SubscriberCount++
			for connectionID := range subscriber.connections {
				seenConnections[processID+"\x00"+subscriberID+"\x00"+connectionID] = true
			}
			for generationID, generation := range subscriber.generations {
				report.GenerationCount++
				if generation.formalVerified {
					report.VerifiedGenerations++
					continue // independently reconciled: not unresolved
				}
				report.UnresolvedGenerations = append(report.UnresolvedGenerations, SSERecoveryUnresolvedGeneration{
					ProcessInstance:    processID,
					SubscriberID:       subscriberID,
					PrincipalID:        generation.principal,
					TenantID:           generation.tenant,
					Generation:         generationID,
					DiagnosticVerified: generation.diagnosticVerified,
				})
			}
		}
	}
	report.ConnectionCount = len(seenConnections)
	sort.Slice(report.UnresolvedGenerations, func(i, j int) bool {
		a, b := report.UnresolvedGenerations[i], report.UnresolvedGenerations[j]
		if a.ProcessInstance != b.ProcessInstance {
			return a.ProcessInstance < b.ProcessInstance
		}
		if a.SubscriberID != b.SubscriberID {
			return a.SubscriberID < b.SubscriberID
		}
		return a.Generation < b.Generation
	})
	report.EvidenceValid = true
	report.Finalized = true
	if v2 {
		// Positive credit exists only in schema V2 and only from signed, independently reconciled
		// outcomes. Replay: at least one reconciled chain that delivered replayed frames, none
		// incomplete or with unexplained loss. Recovery: every generation verified, none unresolved.
		report.ReplayCoverageEstablished = replayEvents > 0 && !replayBad && report.ReplayFrames > 0 && report.UnexplainedMissing == 0
		report.FormalRecoveryCompleted = len(report.UnresolvedGenerations) == 0 && report.GenerationCount == report.VerifiedGenerations
		verifiedLinks, closeGapLinks := 0, 0
		for i := range report.HistoryInvalidations {
			link := &report.HistoryInvalidations[i]
			sub := processes[link.ProcessInstance][link.SubscriberID]
			gen := sub.generations[link.Generation]
			prior := sub.connections[link.Predecessor]
			link.RecoveryVerified = gen != nil && gen.stateBoundaryVerified && prior.badReplayReports == 1
			if link.RecoveryVerified {
				verifiedLinks++
			}
			if link.Kind == SSEHistoryPlannedCloseGap {
				closeGapLinks++
				if link.RecoveryVerified {
					report.InvalidatedCloseGapsStateVerified += link.CloseGaps
				}
			}
		}
		// A crash reconstruction candidate may never also be a resync-linked
		// (state-only) history: the two classes stay exclusive.
		for i := range report.CrashReceiptReconstructions {
			entry := &report.CrashReceiptReconstructions[i]
			entry.HistoryLinked = processes[entry.ProcessInstance][entry.SubscriberID].connections[entry.Crashed].historyLinked
			if entry.HistoryLinked && entry.Outcome == "candidate" {
				report.EvidenceValid, report.Finalized = false, false
				return fail("crash reconstruction candidate is also linked to a history invalidation")
			}
		}
		// This candidate is NOT historical replay coverage or a qualification pass.
		// The hosted S7 archive check and independent review must still adjudicate it.
		// A planned-close gap link is a separately reported outcome; it is not
		// covered by the owner-approved state-only candidate contract.
		report.StateRecoveryCandidate = closeGapLinks == 0 && report.FormalRecoveryCompleted && report.GenerationCount > 0 &&
			len(report.InterruptedProcesses) == 0 && report.ReplayWindows > 0 && report.ReplayFrames > 0 &&
			verifiedLinks == badReplayReports && verifiedLinks == len(report.HistoryInvalidations) &&
			report.UnexplainedMissing == verifiedLinks && report.ConnectionCloseGaps == report.ConnectionCloseGapsResolved
	}
	return report, nil
}

// crashReconstructionEntry validates the exact adjacency of a crash
// reconstruction: the successor is the current, closed direct successor of an
// unavailable-observation report in the same scope and generation, each
// crashed connection is classified at most once, and a candidate additionally
// needs the successor's complete replay, the signed cursor digest and a
// complete replay outcome on the crashed connection's own predecessor.
func crashReconstructionEntry(event state.SSERecoveryEvidenceEvent, subscriber *sseEvidenceSubscriber, connection *sseEvidenceConnection) (SSECrashReconstruction, string) {
	prior := subscriber.connections[event.HistoryPredecessor]
	if !connection.disconnected || subscriber.lastConnection != event.ConnectionID || connection.previousConnection != event.HistoryPredecessor ||
		prior == nil || !prior.disconnected || !prior.subscribed || prior.principal != event.PrincipalID || prior.tenant != event.TenantID ||
		!prior.unavailableReport || prior.badReplayReports != 1 || prior.historyGeneration != event.Generation || prior.crashReconstructed ||
		!connection.replayed {
		return SSECrashReconstruction{}, "crash reconstruction lacks an exact unavailable predecessor and closed successor"
	}
	entry := SSECrashReconstruction{
		ProcessInstance: event.ProcessInstance, SubscriberID: event.SubscriberID, PrincipalID: event.PrincipalID, TenantID: event.TenantID,
		CrashedPredecessor: prior.previousConnection, Crashed: event.HistoryPredecessor, Successor: event.ConnectionID,
		Generation: event.Generation, Outcome: event.Outcome, Reason: event.ReconstructionReason,
		CrashedDisconnectedAtUTC: prior.disconnectedAt,
	}
	if event.Outcome != "candidate" {
		return entry, ""
	}
	if connection.badReplayReports != 0 || prior.historyCursorSHA256 == "" ||
		prior.historyCursorSHA256 != event.HistoryCursorSHA256 || prior.historyLinked {
		return SSECrashReconstruction{}, "crash reconstruction candidate lacks a complete successor or the signed cursor"
	}
	// The producer cannot see whether the crashed connection's own predecessor
	// was signed complete (a complete fresh stream signs no replay outcome).
	// Without that, the candidate is ineligible (contract control 4): count it
	// unresolved instead of invalidating the whole ledger.
	if before := subscriber.connections[prior.previousConnection]; before == nil || !before.replayed || before.badReplayReports != 0 {
		entry.Outcome, entry.Reason = "unresolved", "predecessor_report"
		return entry, ""
	}
	entry.CursorSHA256, entry.InventorySHA256, entry.RequiredRows = event.HistoryCursorSHA256, event.InventorySHA256, event.ReconstructedRows
	return entry, ""
}
