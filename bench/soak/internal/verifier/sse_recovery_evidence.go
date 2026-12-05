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
	CampaignID                string                            `json:"campaignId"`
	EvidenceValid             bool                              `json:"evidenceValid"`
	Finalized                 bool                              `json:"finalized"`
	EventCount                int                               `json:"eventCount"`
	ProcessCount              int                               `json:"processCount"`
	SubscriberCount           int                               `json:"subscriberCount"`
	ConnectionCount           int                               `json:"connectionCount"`
	GenerationCount           int                               `json:"generationCount"`
	VerificationAttempts      int                               `json:"verificationAttempts"`
	DiagnosticVerifications   int                               `json:"diagnosticVerifications"`
	UnresolvedGenerations     []SSERecoveryUnresolvedGeneration `json:"unresolvedGenerations,omitempty"`
	FormalRecoveryCompleted   bool                              `json:"formalRecoveryCompleted"`
	ReplayCoverageEstablished bool                              `json:"replayCoverageEstablished"`
	FailureReasons            []string                          `json:"failureReasons,omitempty"`
}

type sseEvidenceConnection struct {
	principal           string
	tenant              string
	attempted           bool
	connected           bool
	failed              bool
	disconnected        bool
	subscribed          bool
	verificationStarted map[uint64]bool
	verificationResult  map[uint64]bool
}

type sseEvidenceGeneration struct {
	principal          string
	tenant             string
	unresolved         bool
	diagnosticVerified bool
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
	for _, event := range events {
		process := processes[event.ProcessInstance]
		if process == nil {
			process = make(map[string]*sseEvidenceSubscriber)
			processes[event.ProcessInstance] = process
		}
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
				principal:           event.PrincipalID,
				tenant:              event.TenantID,
				attempted:           true,
				verificationStarted: make(map[uint64]bool),
				verificationResult:  make(map[uint64]bool),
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
				if !generation.unresolved {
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
	for processID, subscribers := range processes {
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
	return report, nil
}
