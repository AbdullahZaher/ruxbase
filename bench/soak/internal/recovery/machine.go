package recovery

import (
	"context"
	"errors"
	"net/http"
	"sync"
)

// Phase is a subscriber-local diagnostic state, not a qualification verdict.
type Phase string

const (
	Disconnected     Phase = "DISCONNECTED"
	Connected        Phase = "CONNECTED"
	Subscribed       Phase = "SUBSCRIBED"
	ResyncRequired   Phase = "RESYNC_REQUIRED"
	BaselineFetching Phase = "BASELINE_FETCHING"
	BaselineVerified Phase = "BASELINE_VERIFIED_DIAGNOSTIC"
	RecoveryFailed   Phase = "RECOVERY_FAILED"
)

// Session is an opaque, connection-specific identity. A stale session cannot
// mutate a newer session, even if its principal and credential are unchanged.
type Session struct {
	ctx context.Context
}

type attempt struct {
	cancel context.CancelFunc
}

// Snapshot is secret-free. Pending remains true even after a diagnostic
// baseline has been verified: a trustworthy continuous SSE boundary is absent.
type Snapshot struct {
	Phase      Phase
	Generation uint64
	Pending    bool
	Bound      bool
}

// Diagnostic binds baseline evidence to a generation. It is never a formal
// recovery completion or a proof of replay/live origin.
type Diagnostic struct {
	Generation uint64
	Baseline   Evidence
}

// Machine owns a single subscriber's current session and recovery generation.
// It retains only one attempt and no event buffer. All transitions are fenced.
type Machine struct {
	mu                 sync.Mutex
	session            *Session
	scope              Scope
	hasScope           bool
	bound              bool
	generation         uint64
	verifiedGeneration uint64
	formalGeneration   uint64 // independently verified continuous boundary
	retiredGeneration  uint64 // previous scope; not recovery credit
	phase              Phase
	active             *attempt
}

func (m *Machine) stopAttemptLocked() {
	if m.active != nil {
		m.active.cancel()
		m.active = nil
	}
}

// Connect replaces the session and reports any principal/tenant/token change,
// so the subscriber can discard cursors belonging to a previous identity.
func (m *Machine) Connect(ctx context.Context, scope Scope) (*Session, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.stopAttemptLocked()
	changed := m.hasScope && m.scope != scope
	m.scope, m.hasScope = scope, true
	m.session = &Session{ctx: ctx}
	m.bound = false
	m.phase = Connected
	if m.pendingLocked() {
		m.phase = ResyncRequired
	}
	return m.session, changed
}

func (m *Machine) pendingLocked() bool {
	return m.generation > m.formalGeneration && m.generation > m.retiredGeneration
}

// RetirePreviousScope fences a generation belonging to a replaced identity.
// It does not verify that generation: its signed unresolved outcome remains.
func (m *Machine) RetirePreviousScope(session *Session) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.currentLocked(session) {
		m.retiredGeneration = m.generation
		m.phase = Connected
	}
}

// CompleteFormal is only used after the independently reconciled boundary
// has been recorded. Neither a bind nor a diagnostic baseline can invoke
// this transition successfully without an exact confirmed journal cursor.
func (m *Machine) CompleteFormal(generation uint64, scope Scope, in BoundaryInput) (string, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.session != nil || m.active != nil || !m.pendingLocked() ||
		generation != m.generation || scope != m.scope ||
		in.Connection.Generation != generation ||
		in.Connection.Observation.PrincipalID != scope.Principal ||
		in.Connection.Observation.TenantID != scope.Tenant {
		return "", false
	}
	cursor, ok := verifiedResumeCursor(in)
	if !ok {
		return "", false
	}
	m.formalGeneration = generation
	return cursor, true
}

func (m *Machine) currentLocked(session *Session) bool {
	return session != nil && session == m.session
}

// Acknowledge never changes a pending generation into a completed state.
func (m *Machine) Acknowledge(session *Session) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.currentLocked(session) || session.ctx.Err() != nil {
		return false
	}
	m.bound = true
	if !m.pendingLocked() {
		m.phase = Subscribed
	}
	return true
}

// Require supersedes any active attempt and keeps all formal recovery
// requests unresolved. A newer generation can never accept an older result.
func (m *Machine) Require(session *Session) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.currentLocked(session) {
		return false
	}
	m.stopAttemptLocked()
	if m.generation == ^uint64(0) {
		m.phase = RecoveryFailed
		return true
	}
	m.generation++
	m.phase = ResyncRequired
	return true
}

// Observe classifies an application frame as during recovery when appropriate.
// No frame establishes completion or a cursor. If a frame arrives while a
// diagnostic baseline is being fetched, the boundary is ambiguous: fail closed.
func (m *Machine) Observe(session *Session) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.currentLocked(session) || !m.pendingLocked() {
		return false
	}
	if m.active != nil || m.phase == BaselineVerified {
		m.stopAttemptLocked()
		m.phase = RecoveryFailed
	}
	return true
}

// Invalidate fences a known authorization or transport failure. Revocations
// not observed by the client are not claimed to be atomic with the wire.
func (m *Machine) Invalidate(session *Session) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.currentLocked(session) {
		return
	}
	m.stopAttemptLocked()
	m.bound = false
	m.phase = RecoveryFailed
}

func (m *Machine) Disconnect(session *Session) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.currentLocked(session) {
		return
	}
	m.stopAttemptLocked()
	m.session = nil
	m.bound = false
	m.phase = Disconnected
}

func (m *Machine) Snapshot() Snapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	phase := m.phase
	if phase == "" {
		phase = Disconnected
	}
	return Snapshot{Phase: phase, Generation: m.generation, Pending: m.pendingLocked(), Bound: m.bound}
}

// Verify runs the independent fixture oracle for the exact current generation.
// It is available only to a caller that controls all fixture mutations and
// authorization changes. Ordinary soak subscribers do not invoke this method.
// Completion is committed under the fixture gate and machine lock; no caller
// supplied Evidence value can be used to mark the generation verified.
func (m *Machine) Verify(ctx context.Context, session *Session, oracle *FixtureOracle, client *http.Client, baseURL string, perPage int) (Diagnostic, error) {
	m.mu.Lock()
	if !m.currentLocked(session) || !m.bound || session.ctx.Err() != nil || ctx.Err() != nil || !m.pendingLocked() || m.verifiedGeneration == m.generation || m.active != nil {
		m.mu.Unlock()
		return Diagnostic{}, errors.New("recovery attempt not admissible")
	}
	generation, scope := m.generation, m.scope
	attemptCtx, cancel := context.WithCancel(ctx)
	stopSession := context.AfterFunc(session.ctx, cancel)
	current := &attempt{cancel: cancel}
	m.active = current
	m.phase = BaselineFetching
	m.mu.Unlock()
	defer cancel()
	defer stopSession()

	evidence, err := oracle.verify(attemptCtx, client, baseURL, scope, perPage, func(verifyCtx context.Context, baseline Evidence) error {
		m.mu.Lock()
		defer m.mu.Unlock()
		if !m.currentLocked(session) || m.active != current || m.generation != generation || !m.bound || m.scope != scope || session.ctx.Err() != nil || verifyCtx.Err() != nil || baseline.Principal != scope.Principal || baseline.Tenant != scope.Tenant {
			return errors.New("stale or invalid recovery generation")
		}
		m.verifiedGeneration = generation
		m.active = nil
		m.phase = BaselineVerified
		return nil
	})
	if err != nil {
		m.mu.Lock()
		if m.active == current {
			m.active = nil
			m.phase = RecoveryFailed
		}
		m.mu.Unlock()
		return Diagnostic{}, err
	}
	return Diagnostic{Generation: generation, Baseline: evidence}, nil
}
