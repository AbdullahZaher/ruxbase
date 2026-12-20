package journeys

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/AbdullahZaher/ruxbase/bench/soak/internal/recovery"
	"github.com/AbdullahZaher/ruxbase/bench/soak/internal/state"
)

// SSEEvidenceSource supplies the independent inputs of formal (schema V2) SSE evidence. None of
// them may be derived from the stream or the REST listing being verified.
type SSEEvidenceSource interface {
	// Observation returns the server's observation of a connection once it is closed.
	Observation(ctx context.Context, clientID string) (recovery.Observation, error)
	// Journal returns the independently read journal rows from shortly before from to to
	// (inclusive) with the authorization facts of each row for the tenant.
	Journal(ctx context.Context, tenantID string, from, to recovery.ObsJournalPosition) ([]recovery.JournalRow, func(recovery.JournalRow) recovery.Authz, error)
	// Head returns the greatest resolved journal position.
	Head(ctx context.Context) (recovery.ObsJournalPosition, error)
	// AuthorizedState reads the tenant's authorized records directly from the database.
	AuthorizedState(ctx context.Context, tenantID string) (map[string]recovery.RecordVersion, error)
	// AuthorizedAtEnd reports whether the principal is still active in the tenant and its
	// credential was not rotated.
	AuthorizedAtEnd(ctx context.Context, principalID, tenantID string) (bool, error)
}

const (
	maxFormalClientFrames = 20000
	formalBaselineTimeout = 60 * time.Second
	formalEvidenceTimeout = 60 * time.Second
	baselinePerPage       = 100
	baselineAttempts      = 5
	maxBaselineRecords    = 100000
	maxBaselineBytes      = 4 << 20
)

// ConfigureSSEFormalEvidence connects the pool to the independent evidence inputs. The pool then
// produces signed replay_reconciled and recovery_verified outcomes itself. It requires the V2
// evidence recorder (ConfigureSSERecoveryEvidence) and must be called before the pool starts.
func (p *SSEPool) ConfigureSSEFormalEvidence(source SSEEvidenceSource) error {
	p.evidenceMu.Lock()
	defer p.evidenceMu.Unlock()
	if p.evidenceRunStarted {
		return errors.New("cannot configure formal SSE evidence after pool start")
	}
	if source == nil || !p.evidenceEnabled.Load() || p.evidenceIdentity.SchemaVersion != state.SSERecoveryEvidenceSchemaV2 {
		return errors.New("formal SSE evidence requires the schema V2 evidence recorder and an evidence source")
	}
	p.formalSource = source
	return nil
}

func (p *SSEPool) formalEnabled() bool {
	p.evidenceMu.Lock()
	defer p.evidenceMu.Unlock()
	return p.formalSource != nil
}

// FormalDumpDir, when set, retains raw chains for non-complete verdicts and close gaps.
var FormalDumpDir string

func dumpFormalChain(idx int, connectionID string, in recovery.ChainInput, report recovery.ChainReport) {
	dumpFormalChainScoped(idx, connectionID, in, report, "connection_bounds", recovery.ObsJournalPosition{})
}

// Capture a retained-prefix inventory even if the node-local observation was
// destroyed. The independent head is not a connection close boundary. Never
// pass these diagnostic facts to the replay or baseline acceptance verifier.
func diagnosticJournal(ctx context.Context, src SSEEvidenceSource, tenant string) ([]recovery.JournalRow, func(recovery.JournalRow) recovery.Authz, recovery.ObsJournalPosition, error) {
	head, err := src.Head(ctx)
	if err != nil {
		return nil, nil, head, err
	}
	if head.Empty || head.ID == "" || head.Created == "" || head.Xid == "" {
		return nil, nil, head, errors.New("independent diagnostic head unavailable")
	}
	rows, authorize, err := src.Journal(ctx, tenant, head, head)
	if err == nil && authorize == nil {
		err = errors.New("independent diagnostic authorization unavailable")
	}
	return rows, authorize, head, err
}

func dumpUnavailableObservationChain(src SSEEvidenceSource, idx int, connectionID string, in recovery.ChainInput, report recovery.ChainReport) {
	if FormalDumpDir == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	rows, authorize, head, err := diagnosticJournal(ctx, src, in.Tenant)
	scope := "independent_retained_prefix_unavailable"
	if err == nil {
		in.Journal, in.Authorize = rows, authorize
		scope = "independent_retained_prefix_not_connection_close"
	}
	dumpFormalChainScoped(idx, connectionID, in, report, scope, head)
}

func dumpFormalChainScoped(idx int, connectionID string, in recovery.ChainInput, report recovery.ChainReport, scope string, head recovery.ObsJournalPosition) {
	if FormalDumpDir == "" || (report.Verdict == recovery.VerdictComplete && len(report.ConnectionCloseGaps) == 0) {
		return
	}
	type authz struct {
		Row   recovery.JournalRow
		Authz recovery.Authz
	}
	facts := make([]authz, 0, len(in.Journal))
	for _, r := range in.Journal {
		facts = append(facts, authz{Row: r, Authz: in.Authorize(r)})
	}
	raw, err := json.MarshalIndent(map[string]any{
		"subscriber": idx, "connection": connectionID, "principal": in.Principal, "tenant": in.Tenant,
		"connections": in.Connections, "journal": facts, "report": report,
		"journalScope": scope, "diagnosticJournalHead": head,
	}, "", " ")
	if err != nil || os.MkdirAll(FormalDumpDir, 0o700) != nil {
		return
	}
	_ = os.WriteFile(filepath.Join(FormalDumpDir, fmt.Sprintf("chain-subscriber-%d-%s.json", idx, connectionID)), raw, 0o600)
}

// formalCapture is what the client of one connection actually parsed and fetched.
type formalCapture struct {
	clientID        string
	usedCursor      bool
	requestedCursor string
	committedCursor string
	subscribed      bool
	resync          bool
	frames          []recovery.ClientFrame
	truncated       bool

	baseline     map[string]recovery.RecordVersion
	baselineErr  error
	baselineDone chan struct{}
}

// add records one complete frame exactly as parsed (control frames included).
func (c *formalCapture) add(id, name, payload string) {
	if len(c.frames) >= maxFormalClientFrames {
		c.truncated = true
		return
	}
	f := recovery.ClientFrame{SSEID: id, Name: name}
	if name == "PB_CONNECT" {
		var d struct {
			ClientID string `json:"clientId"`
		}
		if json.Unmarshal([]byte(payload), &d) == nil {
			c.clientID = d.ClientID
		}
	} else if !strings.HasPrefix(name, "PB_") {
		var d struct {
			Action string          `json:"action"`
			Record json.RawMessage `json:"record"`
		}
		if json.Unmarshal([]byte(payload), &d) == nil {
			if recordID, version, err := recovery.ProjectRecord(d.Record); err == nil {
				f.RecordID, f.Action = recordID, d.Action
				if d.Action != "delete" {
					f.Version, f.Digest = version.Version, version.Digest
				}
			}
		}
	}
	c.frames = append(c.frames, f)
}

// startBaseline reads the authorized baseline AFTER the bind response (the caller starts it only
// once the subscription was acknowledged), page by page, and checks the pagination is consistent.
func (c *formalCapture) startBaseline(ctx context.Context, client *http.Client, baseURL, token string) {
	c.baselineDone = make(chan struct{})
	go func() {
		defer close(c.baselineDone)
		ctx, cancel := context.WithTimeout(ctx, formalBaselineTimeout)
		defer cancel()
		// A list is not an atomic snapshot: a record created or deleted while it is read makes the page
		// and its reported total disagree. Each attempt is a complete read after the bind, so a clean
		// repeat is as valid as the first; if none is consistent the recovery stays unresolved.
		for attempt := 0; attempt < baselineAttempts; attempt++ {
			c.baseline, c.baselineErr = fetchBaseline(ctx, client, baseURL, token)
			if c.baselineErr == nil || ctx.Err() != nil {
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(100 * time.Millisecond):
			}
		}
	}()
}

func fetchBaseline(ctx context.Context, client *http.Client, baseURL, token string) (map[string]recovery.RecordVersion, error) {
	hc := &http.Client{Transport: client.Transport, Timeout: client.Timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	out := map[string]recovery.RecordVersion{}
	previous, totalPages, totalItems := "", -1, -1
	for page := 1; ; page++ {
		q := url.Values{"page": {fmt.Sprint(page)}, "perPage": {fmt.Sprint(baselinePerPage)}, "sort": {"id"}}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/api/collections/"+SoakItemsCollection+"/records?"+q.Encode(), nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", token)
		resp, err := hc.Do(req)
		if err != nil {
			return nil, fmt.Errorf("baseline page %d transport failure: %w", page, err)
		}
		raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBaselineBytes+1))
		_ = resp.Body.Close()
		if err != nil || len(raw) > maxBaselineBytes || resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("baseline page %d unreadable or status %d", page, resp.StatusCode)
		}
		var listing struct {
			Page       *int              `json:"page"`
			PerPage    *int              `json:"perPage"`
			TotalItems *int              `json:"totalItems"`
			TotalPages *int              `json:"totalPages"`
			Items      []json.RawMessage `json:"items"`
		}
		if json.Unmarshal(raw, &listing) != nil || listing.Page == nil || listing.PerPage == nil || listing.TotalItems == nil || listing.TotalPages == nil || listing.Items == nil {
			return nil, errors.New("malformed baseline page")
		}
		if *listing.Page != page || *listing.PerPage != baselinePerPage {
			return nil, errors.New("inconsistent baseline pagination")
		}
		if totalPages < 0 {
			totalPages, totalItems = *listing.TotalPages, *listing.TotalItems
		}
		// A change of the totals between pages means a record was added or removed mid-read,
		// so the pages may have skipped or repeated a record: the baseline is not trustworthy.
		if *listing.TotalPages != totalPages || *listing.TotalItems != totalItems {
			return nil, errors.New("the collection changed during the paginated baseline read")
		}
		for _, item := range listing.Items {
			id, version, err := recovery.ProjectRecord(item)
			if err != nil || id <= previous {
				return nil, errors.New("duplicate, out-of-order or malformed baseline record")
			}
			previous = id
			out[id] = version
			if len(out) > maxBaselineRecords {
				return nil, errors.New("baseline exceeds the bound")
			}
		}
		if page >= totalPages {
			break
		}
	}
	if len(out) != totalItems {
		return nil, errors.New("baseline record count differs from the reported total")
	}
	return out, nil
}

// formalSubscriberState is the per-subscriber continuity of the evidence producer.
type formalSubscriberState struct {
	prev        *recovery.ConnectionBundle
	prevEvent   state.SSERecoveryEvidenceEvent
	deferred    bool                    // the prior close has not been settled by a replay report
	recoveryGen uint64                  // pending until a complete independent boundary can resume
	resume      *recovery.BoundaryInput // consumed immediately by the subscriber

	// Separate from the signed reconciliation chain: retain at most one
	// unavailable predecessor for the immediately following connection.
	diagnosticPredecessor *diagnosticPredecessor
}

// A missing terminal observation must never enter the positive replay chain.
// This bounded handoff only preserves inputs for offline investigation.
type diagnosticPredecessor struct {
	bundle              recovery.ConnectionBundle
	principal, tenant   string
	historyCursorSHA256 string   // set only after the negative report is signed
	reasons             []string // the signed negative report's reasons
}

func (s *formalSubscriberState) diagnosticHandoff(user SyntheticUser, current recovery.ConnectionBundle, observationMissing bool) []recovery.ConnectionBundle {
	previous := s.diagnosticPredecessor
	s.diagnosticPredecessor = nil
	if observationMissing {
		s.diagnosticPredecessor = &diagnosticPredecessor{bundle: current, principal: user.UserID, tenant: user.TenantID}
	}
	if !matchesDiagnosticHandoff(previous, user, current) || previous.bundle.Generation != current.Generation {
		return nil
	}
	return []recovery.ConnectionBundle{previous.bundle, current}
}

func matchesDiagnosticHandoff(previous *diagnosticPredecessor, user SyntheticUser, current recovery.ConnectionBundle) bool {
	if previous == nil || previous.principal != user.UserID || previous.tenant != user.TenantID ||
		previous.bundle.ClientReportedID == "" || current.ClientReportedID == "" ||
		previous.bundle.ClientReportedID == current.ClientReportedID ||
		previous.bundle.ClientConnectionID == "" || current.ClientConnectionID == "" ||
		previous.bundle.ClientConnectionID == current.ClientConnectionID ||
		previous.bundle.ClientCommittedCursor == "" ||
		previous.bundle.ClientCommittedCursor != current.ClientRequestedCursor {
		return false
	}
	return true
}

// Capture the direct cursor successor that requests a new recovery generation.
// Unlike a normal replay handoff, this is evidence of an interrupted history,
// not proof that any post-cursor row was replayed or a crash tail was complete.
func (s *formalSubscriberState) diagnosticResyncHandoff(user SyntheticUser, current recovery.ConnectionBundle) []recovery.ConnectionBundle {
	previous := s.diagnosticPredecessor
	s.diagnosticPredecessor = nil
	if !matchesDiagnosticHandoff(previous, user, current) ||
		current.Generation == 0 || previous.bundle.Generation != current.Generation-1 ||
		current.ClientCommittedCursor != "" || current.Observation.Truncated {
		return nil
	}
	controls := 0
	for _, f := range current.Client {
		if f.Name == "PB_RESYNC_REQUIRED" {
			controls++
		}
	}
	if controls != 1 {
		return nil
	}
	return []recovery.ConnectionBundle{previous.bundle, current}
}

// A state-only invalidation may link exactly one unavailable observation to
// its direct control-only successor. The cursor is hashed, not exposed in the ledger.
// Neither the link nor a later baseline manufactures a historical receipt.
func historyCursorDigest(b recovery.ConnectionBundle) string {
	if b.PlannedClose {
		return ""
	}
	return committedCursorDigest(b)
}

// committedCursorDigest hashes a committed journal cursor only when it is the
// last application frame the client actually parsed on that connection.
func committedCursorDigest(b recovery.ConnectionBundle) string {
	if b.Observation.Truncated || b.ClientCommittedCursor == "" {
		return ""
	}
	cursor := b.ClientCommittedCursor
	_, suffix, ok := strings.Cut(cursor, "_j.")
	if !ok || !strings.HasPrefix(suffix, "rt.") || len(suffix) <= 3 || len(cursor) > 256 {
		return ""
	}
	for i := len(b.Client) - 1; i >= 0; i-- {
		if strings.HasPrefix(b.Client[i].Name, "PB_") {
			continue
		}
		if b.Client[i].SSEID != cursor {
			return ""
		}
		sum := sha256.Sum256([]byte(cursor))
		return hex.EncodeToString(sum[:])
	}
	return ""
}

func (p *SSEPool) recordUnavailableHistory(report recovery.ChainReport, event state.SSERecoveryEvidenceEvent, st *formalSubscriberState, bundle recovery.ConnectionBundle) {
	e := report.ReplayEvent(event)
	pred := st.diagnosticPredecessor
	if pred != nil && pred.bundle.ClientConnectionID == bundle.ClientConnectionID && e.Outcome == "ambiguous" &&
		e.UnexplainedMissing == 1 && e.ReplayWindows == 0 && e.ReplayFrames == 0 && e.ConnectionCloseGaps == 0 {
		e.HistoryCursorSHA256 = historyCursorDigest(bundle)
	}
	if p.recordFormal(e) && pred != nil && pred.bundle.ClientConnectionID == bundle.ClientConnectionID {
		pred.historyCursorSHA256 = e.HistoryCursorSHA256
		pred.reasons = append([]string(nil), report.Reasons...)
	}
}

// Finish old-scope evidence using its original identity, then fence all
// retained handoffs before starting a different principal, tenant or token.
// An outstanding old generation must never be verified by a new identity.
func (p *SSEPool) resetFormalScope(idx int, st *formalSubscriberState) {
	p.formalFinalize(idx, st)
	*st = formalSubscriberState{}
}

func (p *SSEPool) formalBaseEvent(idx int, user SyntheticUser, connectionID string, generation uint64) state.SSERecoveryEvidenceEvent {
	return state.SSERecoveryEvidenceEvent{
		Identity: p.evidenceIdentity, SubscriberID: fmt.Sprintf("subscriber-%d", idx), PrincipalID: user.UserID, TenantID: user.TenantID,
		ProcessInstance: p.evidenceProcess, ConnectionID: connectionID, Generation: generation,
	}
}

// recordFormal persists a prepared V2 event through the same recorder as every other event.
func (p *SSEPool) recordFormal(event state.SSERecoveryEvidenceEvent) bool {
	p.evidenceMu.Lock()
	defer p.evidenceMu.Unlock()
	if p.evidenceFailed || p.evidenceRecorder == nil {
		return false
	}
	if err := p.evidenceRecorder(event); err != nil {
		p.evidenceFailed, p.evidenceErr, p.evidenceFailureClass = true, err, "persistence"
		return false
	}
	return true
}

// journalUnavailableReport keeps the signed "journal" reason unchanged and logs the read
// error that caused it; the error was previously discarded.
func journalUnavailableReport(connectionID string, err error) recovery.ChainReport {
	log.Printf("[soak] SSE evidence connection %s: journal read unavailable: %v", connectionID, err)
	return unavailableReport("journal")
}

func unavailableReport(reason string) recovery.ChainReport {
	sum := sha256.Sum256([]byte("unavailable|" + reason))
	return recovery.ChainReport{Verdict: recovery.VerdictAmbiguous, Reasons: []string{"ambiguous: independent inputs unavailable: " + reason}, InventorySHA256: hex.EncodeToString(sum[:])}
}

// formalConnectionEnded is called after a subscribed connection's disconnect was recorded. It
// reconciles the replay chain, or runs the baseline-to-stream recovery verification, and records
// the signed outcome. Anything that cannot be established is recorded as such, never omitted.
func (p *SSEPool) formalConnectionEnded(idx int, user SyntheticUser, connectionID string, generation uint64, planned bool, fc *formalCapture, st *formalSubscriberState) {
	p.evidenceMu.Lock()
	src := p.formalSource
	p.evidenceMu.Unlock()
	if src == nil {
		return
	}
	if fc != nil && fc.resync {
		// Retain the control-bearing direct successor before clearing the
		// diagnostic predecessor. Never fabricate its terminal observation
		// or promote this interrupted history into the signed replay chain.
		if FormalDumpDir != "" {
			bundle := recovery.ConnectionBundle{
				ClientReportedID: fc.clientID, ClientConnectionID: connectionID,
				ClientRequestedCursor: fc.requestedCursor, ClientCommittedCursor: fc.committedCursor,
				Client: fc.frames, Generation: generation,
			}
			bundle.Observation.Truncated = fc.truncated
			pred := st.diagnosticPredecessor
			if pair := st.diagnosticResyncHandoff(user, bundle); len(pair) == 2 {
				if pred.historyCursorSHA256 != "" && len(bundle.Client) == 2 && bundle.Client[0].Name == "PB_CONNECT" && bundle.Client[1].Name == "PB_RESYNC_REQUIRED" {
					e := p.formalBaseEvent(idx, user, connectionID, generation)
					e.EventType, e.Outcome = state.SSERecoveryEvidenceHistoryInvalidated, "unresolved"
					e.HistoryPredecessor, e.HistoryCursorSHA256 = pred.bundle.ClientConnectionID, pred.historyCursorSHA256
					p.recordFormal(e)
				}
				dumpUnavailableObservationChain(src, idx, connectionID+"-crash-resync-successor", recovery.ChainInput{
					Principal: user.UserID, Tenant: user.TenantID, Connections: pair,
				}, unavailableReport("predecessor observation; successor required resync"))
			}
		}
		st.diagnosticPredecessor = nil
		// An expired cursor can receive the resync control before the subscribe POST completes.
		// A planned close whose deferred tail is invalidated by this successor is bound to it.
		p.settleDeferred(idx, st, plannedCloseInvalidation(st, user, connectionID, generation, fc))
		st.recoveryGen = generation
		return
	}
	if fc == nil || !fc.subscribed || fc.clientID == "" {
		st.diagnosticPredecessor = nil
		p.formalFinalize(idx, st)
		// A failed acknowledgment does not erase already parsed receipts.
		// Preserve them for independent archive comparison without giving
		// the connection a bind, close, cursor or replay credit.
		if fc != nil && fc.clientID != "" && FormalDumpDir != "" {
			for _, frame := range fc.frames {
				if !strings.HasPrefix(frame.Name, "PB_") {
					bundle := recovery.ConnectionBundle{
						ClientReportedID: fc.clientID, ClientConnectionID: connectionID,
						ClientRequestedCursor: fc.requestedCursor, ClientCommittedCursor: fc.committedCursor,
						Client: fc.frames, Generation: generation,
					}
					bundle.Observation.Truncated = fc.truncated
					dumpUnavailableObservationChain(src, idx, connectionID+"-unacknowledged", recovery.ChainInput{
						Principal: user.UserID, Tenant: user.TenantID, Connections: []recovery.ConnectionBundle{bundle},
					}, unavailableReport("bind acknowledgment"))
					break
				}
			}
		}
		return
	}
	if st.recoveryGen != 0 || !fc.usedCursor {
		p.formalFinalize(idx, st)
	}
	ctx, cancel := context.WithTimeout(context.Background(), formalEvidenceTimeout)
	defer cancel()
	if fc.baselineDone != nil {
		<-fc.baselineDone
	}
	obs, obsErr := src.Observation(ctx, fc.clientID)
	bundle := recovery.ConnectionBundle{
		ClientReportedID: fc.clientID, ClientConnectionID: connectionID,
		ClientRequestedCursor: fc.requestedCursor, ClientCommittedCursor: fc.committedCursor,
		Observation: obs, Client: fc.frames, Generation: generation, PlannedClose: planned,
	}
	baseEvent := p.formalBaseEvent(idx, user, connectionID, generation)
	if fc.truncated {
		bundle.Observation.Truncated = true
	}

	// Capture the immediate same-scope cursor successor even if that successor
	// has a complete normal replay report. This is diagnostic only; retain
	// the original signed negative verdict and normal chain behavior below.
	var crashPred *diagnosticPredecessor
	if FormalDumpDir != "" {
		pred := st.diagnosticPredecessor
		if pair := st.diagnosticHandoff(user, bundle, obsErr != nil); len(pair) == 2 {
			crashPred = pred
			dumpUnavailableObservationChain(src, idx, connectionID+"-crash-successor", recovery.ChainInput{
				Principal: user.UserID, Tenant: user.TenantID, Connections: pair,
			}, unavailableReport("predecessor observation"))
		}
	}
	if st.recoveryGen != 0 {
		recGen := st.recoveryGen
		st.prev = nil
		// Failed, truncated or interrupted attempts leave the same generation
		// pending. A subsequent fresh connection must retry its full baseline.
		st.resume = p.formalRecover(ctx, src, idx, user, connectionID, recGen, fc, bundle, obsErr)
		return
	}
	prev := st.prev
	if obsErr != nil {
		p.formalFinalize(idx, st)
	} else {
		st.prev, st.prevEvent, st.deferred = &bundle, baseEvent, planned || !fc.usedCursor
	}
	if !fc.usedCursor {
		if obsErr != nil {
			report := unavailableReport("observation")
			dumpUnavailableObservationChain(src, idx, connectionID, recovery.ChainInput{
				Principal: user.UserID, Tenant: user.TenantID, Connections: []recovery.ConnectionBundle{bundle},
			}, report)
			p.recordUnavailableHistory(report, baseEvent, st, bundle)
		}
		return // a fresh connection starts a new chain
	}
	// A connection that resumed from a cursor owes a replay of everything after it. The chain is
	// the previous connection (whose queued-but-unwritten frames this one may resolve) and this one;
	// after a process restart there is no previous connection and the connection stands alone.
	connections := []recovery.ConnectionBundle{bundle}
	from := bundle.Observation.BindJournal
	if prev != nil {
		connections, from = []recovery.ConnectionBundle{*prev, bundle}, prev.Observation.BindJournal
	}
	report := unavailableReport("observation")
	chainIn := recovery.ChainInput{
		Principal: user.UserID, Tenant: user.TenantID, Connections: connections,
		DeferTrailingGaps: true,
	}
	if obsErr == nil {
		rows, authorize, err := src.Journal(ctx, user.TenantID, from, bundle.Observation.JournalAtClose)
		if err != nil {
			report = journalUnavailableReport(connectionID, err)
		} else {
			chainIn.Journal, chainIn.Authorize = rows, authorize
			report = recovery.ReconcileChain(chainIn)
		}
	}
	// Unavailable independent inputs are themselves important failure evidence.
	// Do not synthesize inventory or observation from the parsed client stream.
	if obsErr != nil {
		dumpUnavailableObservationChain(src, idx, connectionID, chainIn, report)
	} else {
		dumpFormalChain(idx, connectionID, chainIn, report)
	}
	logFormalOutcome(idx, connectionID, "replay", report.Verdict, report.Reasons)
	if obsErr != nil {
		p.recordUnavailableHistory(report, baseEvent, st, bundle)
	} else {
		p.recordFormal(report.ReplayEvent(baseEvent))
		p.recordCrashReconstruction(ctx, src, crashPred, bundle, report, baseEvent)
	}
}

// logFormalOutcome keeps a non-credited outcome visible to the operator (the signed event only
// carries the verdict); the reasons name journal and frame identifiers, never secrets.
func logFormalOutcome(idx int, connectionID, kind, verdict string, reasons []string) {
	if verdict == recovery.VerdictComplete || verdict == recovery.BoundaryVerified || len(reasons) == 0 {
		return
	}
	if len(reasons) > 5 {
		reasons = append(reasons[:5:5], fmt.Sprintf("... and %d more", len(reasons)-5))
	}
	log.Printf("[soak] SSE evidence subscriber-%d connection %s: %s outcome %s: %s", idx, connectionID, kind, verdict, strings.Join(reasons, "; "))
}

// formalFinalize settles deferred gaps when there is no usable immediate successor.
func (p *SSEPool) formalFinalize(idx int, st *formalSubscriberState) {
	p.settleDeferred(idx, st, nil)
}

// settleDeferred reconciles a deferred predecessor alone. When inv names its
// exact control-only resync successor, an unresolved trailing close gap is
// additionally bound to that explicit invalidation; the gap report itself is
// signed unchanged and never becomes replay credit.
func (p *SSEPool) settleDeferred(idx int, st *formalSubscriberState, inv *closeGapInvalidation) {
	p.evidenceMu.Lock()
	src := p.formalSource
	p.evidenceMu.Unlock()
	if src == nil || st.prev == nil {
		return
	}
	prev, event := *st.prev, st.prevEvent
	st.prev = nil
	if !st.deferred {
		return
	}
	writes, unwritten := 0, false
	for _, f := range prev.Observation.Frames {
		if f.Written {
			writes++
		}
		unwritten = unwritten || (f.Enqueued && !f.Written && f.Origin != "control")
	}
	// A fresh connection has not otherwise had its independent journal
	// coverage reconciled. Equal frame counts alone cannot prove coverage.
	if prev.ClientRequestedCursor != "" && !unwritten && writes == len(prev.Client) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), formalEvidenceTimeout)
	defer cancel()
	report := unavailableReport("journal")
	in := recovery.ChainInput{
		Principal: event.PrincipalID, Tenant: event.TenantID, Connections: []recovery.ConnectionBundle{prev},
	}
	rows, authorize, err := src.Journal(ctx, event.TenantID, prev.Observation.BindJournal, prev.Observation.JournalAtClose)
	if err != nil {
		report = journalUnavailableReport(event.ConnectionID, err)
	} else {
		in.Journal, in.Authorize = rows, authorize
		report = recovery.ReconcileChain(in)
	}
	if report.Verdict == recovery.VerdictComplete && len(report.ConnectionCloseGaps) == 0 {
		return // no replay credit needed for a complete fresh terminal stream
	}
	dumpFormalChain(idx, event.ConnectionID+"-terminal", in, report)
	logFormalOutcome(idx, event.ConnectionID, "final replay", report.Verdict, report.Reasons)
	replay := report.ReplayEvent(event)
	gapDigest := ""
	if inv != nil {
		gapDigest = closeGapSetDigest(report)
	}
	if gapDigest != "" {
		replay.HistoryCursorSHA256, replay.HistoryGapSHA256 = inv.cursorSHA256, gapDigest
	}
	if !p.recordFormal(replay) || gapDigest == "" {
		return
	}
	link := p.formalBaseEvent(idx, inv.user, inv.successor, inv.generation)
	link.EventType, link.Outcome = state.SSERecoveryEvidenceHistoryInvalidated, "unresolved"
	link.HistoryPredecessor, link.HistoryCursorSHA256, link.HistoryGapSHA256 = prev.ClientConnectionID, inv.cursorSHA256, gapDigest
	if p.recordFormal(link) {
		// Diagnostic only: retain the exact pair so the hosted comparator can
		// adjudicate the handoff against the independent archive. No signed field.
		dumpFormalChain(idx, inv.successor+"-planned-close-resync-successor", recovery.ChainInput{
			Principal: in.Principal, Tenant: in.Tenant, Connections: []recovery.ConnectionBundle{prev, inv.bundle},
			Journal: in.Journal, Authorize: in.Authorize,
		}, report)
	}
}

// closeGapInvalidation is the exact control-only successor of a planned close.
type closeGapInvalidation struct {
	user         SyntheticUser
	successor    string
	generation   uint64
	cursorSHA256 string
	bundle       recovery.ConnectionBundle // the successor's own capture, for the diagnostic dump only
}

// plannedCloseInvalidation accepts only the direct same-scope cursor successor
// of a deferred planned close that received nothing but PB_CONNECT and one
// PB_RESYNC_REQUIRED opening the next generation. It grants nothing by itself.
func plannedCloseInvalidation(st *formalSubscriberState, user SyntheticUser, connectionID string, generation uint64, fc *formalCapture) *closeGapInvalidation {
	if st.prev == nil || !st.deferred || st.recoveryGen != 0 || fc == nil {
		return nil
	}
	prev := st.prev
	o := prev.Observation
	if !prev.PlannedClose || !o.Closed || o.Truncated || !o.Bound || o.BindCount != 1 ||
		o.PrincipalID != user.UserID || o.TenantID != user.TenantID || generation == 0 || prev.Generation+1 != generation ||
		prev.ClientConnectionID == "" || connectionID == "" || prev.ClientConnectionID == connectionID ||
		fc.clientID == "" || prev.ClientReportedID == "" || fc.clientID == prev.ClientReportedID || fc.clientID == o.ClientID ||
		!fc.usedCursor || prev.ClientCommittedCursor == "" || fc.requestedCursor != prev.ClientCommittedCursor ||
		fc.committedCursor != "" || fc.truncated || len(fc.frames) != 2 ||
		fc.frames[0].Name != "PB_CONNECT" || fc.frames[1].Name != "PB_RESYNC_REQUIRED" {
		return nil
	}
	digest := committedCursorDigest(*prev)
	if digest == "" {
		return nil
	}
	successor := recovery.ConnectionBundle{ClientReportedID: fc.clientID, ClientConnectionID: connectionID,
		ClientRequestedCursor: fc.requestedCursor, Client: fc.frames, Generation: generation}
	return &closeGapInvalidation{user: user, successor: connectionID, generation: generation, cursorSHA256: digest, bundle: successor}
}

// closeGapSetDigest binds a terminal report whose only loss is unresolved
// trailing close gaps of a planned close: each matched, authorized journal row
// was admitted after the committed cursor and never confirmed by the client.
// Any other missing row, ambiguity or violation returns "" (no link).
func closeGapSetDigest(r recovery.ChainReport) string {
	if r.Verdict != recovery.VerdictGap || r.ReplayCredit || len(r.ConnectionCloseGaps) == 0 ||
		r.ExplainedMissing != 0 || r.UnexplainedMissing != len(r.ConnectionCloseGaps) || len(r.MissingRows) != len(r.ConnectionCloseGaps) {
		return ""
	}
	gaps := make(map[string]recovery.ConnectionCloseGap, len(r.ConnectionCloseGaps))
	for _, g := range r.ConnectionCloseGaps {
		if g.Connection != 0 || g.JournalID == "" || g.Disposition != recovery.DispositionUnresolved ||
			g.Reason != "there is no successor to replay the event" || g.ResolvedBy != -1 {
			return ""
		}
		if _, dup := gaps[g.JournalID]; dup {
			return ""
		}
		gaps[g.JournalID] = g
	}
	parts := make([]string, 0, len(r.MissingRows))
	for _, m := range r.MissingRows {
		g, ok := gaps[m.ID]
		if !ok || g.CollectionID != m.CollectionID || g.RecordID != m.RecordID || g.Op != m.Op {
			return ""
		}
		delete(gaps, m.ID)
		parts = append(parts, fmt.Sprintf("%s|%s|%s|%s|%s|%t", m.ID, m.CollectionID, m.RecordID, m.Op, g.SSEID, g.Written))
	}
	if len(gaps) != 0 {
		return ""
	}
	sort.Strings(parts)
	sum := sha256.Sum256([]byte(r.InventorySHA256 + "\n" + strings.Join(parts, "\n")))
	return hex.EncodeToString(sum[:])
}

// formalRecover verifies one baseline-to-stream recovery on the fresh connection that followed a
// resynchronization request, against an independently read end state.
func (p *SSEPool) formalRecover(ctx context.Context, src SSEEvidenceSource, idx int, user SyntheticUser, connectionID string, generation uint64, fc *formalCapture, bundle recovery.ConnectionBundle, obsErr error) *recovery.BoundaryInput {
	event := func(report recovery.BoundaryReport, in recovery.BoundaryInput) state.SSERecoveryEvidenceEvent {
		return report.RecoveryEvent(p.formalBaseEvent(idx, user, connectionID, generation), generation, in)
	}
	unresolved := func(reason string) {
		logFormalOutcome(idx, connectionID, "recovery", recovery.BoundaryUnresolved, []string{reason})
		p.recordFormal(event(recovery.BoundaryReport{Verdict: recovery.BoundaryUnresolved, Reasons: []string{"unresolved: " + reason}}, recovery.BoundaryInput{}))
	}
	if obsErr != nil || fc.baselineErr != nil || fc.baseline == nil || fc.usedCursor {
		if obsErr != nil {
			dumpUnavailableObservationChain(src, idx, connectionID+"-recovery-unavailable", recovery.ChainInput{
				Principal: user.UserID, Tenant: user.TenantID, Connections: []recovery.ConnectionBundle{bundle},
			}, unavailableReport("observation"))
		}
		unresolved(fmt.Sprintf("the baseline, the observation or the connection preconditions are unavailable (observation error: %v; baseline error: %v; baseline read: %v; used cursor: %v)",
			obsErr, fc.baselineErr, fc.baseline != nil, fc.usedCursor))
		return nil
	}
	final, err := src.AuthorizedState(ctx, user.TenantID)
	if err != nil {
		unresolved("the independent final state is unavailable")
		return nil
	}
	atEnd, err := src.AuthorizedAtEnd(ctx, user.UserID, user.TenantID)
	if err != nil {
		unresolved("the independent authorization state is unavailable")
		return nil
	}
	head, err := src.Head(ctx)
	if err != nil {
		unresolved("the journal head is unavailable")
		return nil
	}
	// The independent head is a conservative bound (it can lag behind rows the stream already
	// delivered while unrelated transactions are open); the inventory must reach at least the
	// connection's own close position.
	to := head
	if head.Empty || journalPositionBefore(head, bundle.Observation.JournalAtClose) {
		to = bundle.Observation.JournalAtClose
	}
	rows, authorize, err := src.Journal(ctx, user.TenantID, bundle.Observation.BindJournal, to)
	if err != nil {
		unresolved("the journal inventory is unavailable")
		return nil
	}
	chainIn := recovery.ChainInput{
		Principal: user.UserID, Tenant: user.TenantID, Connections: []recovery.ConnectionBundle{bundle},
		Journal: rows, Authorize: authorize,
	}
	chain := recovery.ReconcileChain(chainIn)
	dumpFormalChain(idx, connectionID+"-recovery", chainIn, chain)
	logFormalOutcome(idx, connectionID, "recovery stream", chain.Verdict, chain.Reasons)
	in := recovery.BoundaryInput{
		Connection: bundle, Chain: chain, Journal: rows, BaselineAfterBind: true,
		Baseline: fc.baseline, Final: final, AuthorizedAtEnd: atEnd,
	}
	boundary := recovery.VerifyBoundary(in)
	details := append([]string(nil), boundary.Reasons...)
	for _, d := range boundary.Diffs {
		details = append(details, "diff: "+d)
	}
	logFormalOutcome(idx, connectionID, "recovery", boundary.Verdict, details)
	if p.recordFormal(event(boundary, in)) && boundary.Verdict == recovery.BoundaryVerified {
		return &in
	}
	return nil
}

// journalPositionBefore orders two positions like the journal: commit fence, statement time, id.
func journalPositionBefore(a, b recovery.ObsJournalPosition) bool {
	x, _ := strconv.ParseUint(a.Xid, 10, 64)
	y, _ := strconv.ParseUint(b.Xid, 10, 64)
	if x != y {
		return x < y
	}
	if a.Created != b.Created {
		return a.Created < b.Created
	}
	return a.ID < b.ID
}

// WaitForFormalDrain uses the remainder of the existing drain budget after
// writers stop. Quiescence is an admission condition for final close only,
// never delivery/recovery credit; the signed independent gates still apply.
func (p *SSEPool) WaitForFormalDrain(ctx context.Context) bool {
	return p.waitForFormalDrain(ctx, 2*time.Second, 250*time.Millisecond)
}

func (p *SSEPool) waitForFormalDrain(ctx context.Context, quiet, interval time.Duration) bool {
	p.evidenceMu.Lock()
	src := p.formalSource
	p.evidenceMu.Unlock()
	if src == nil {
		return true
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	var previous recovery.ObsJournalPosition
	var events, attempts int64
	var since time.Time
	for ctx.Err() == nil {
		head, err := src.Head(ctx)
		received, connects, active := p.EventsRecv.Load(), p.ConnAttempts.Load(), p.ActiveClients.Load()
		if err != nil || head.Empty || head.ID == "" || head.Created == "" || head.Xid == "" || active != int64(p.count) {
			since = time.Time{}
		} else if since.IsZero() || head != previous || received != events || connects != attempts {
			since = time.Now()
		} else if time.Since(since) >= quiet {
			return ctx.Err() == nil
		}
		previous, events, attempts = head, received, connects
		select {
		case <-ctx.Done():
			return false
		case <-ticker.C:
		}
	}
	return false
}
