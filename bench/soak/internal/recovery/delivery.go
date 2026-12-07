package recovery

// Delivery reconciliation: turns the server's authoritative observation of a subscriber's
// connection chain, the stream the client actually parsed, and an INDEPENDENTLY read journal
// inventory into a replay/live completeness verdict. It never infers origin from time, POST
// ordering or mutation timing: origin is taken only from server provenance, and anything
// that cannot be attributed uniquely is ambiguous and fails closed.
//
// It does not prove gapless or exactly-once delivery. It proves, for the observed chain,
// that every authorized journal row after the first bind was delivered or is explicitly
// dispositioned, or it reports the exact gap.

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	VerdictComplete  = "complete"
	VerdictGap       = "gap"
	VerdictAmbiguous = "ambiguous"
	VerdictViolation = "violation" // an unauthorized delivery was observed

	originLive, originReplay, originControl = "live", "replay", "control"
)

// The observation types mirror apis.RealtimeConnectionObservation (decoded from its JSON).
type ObsJournalPosition struct {
	Created string `json:"created"`
	ID      string `json:"id"`
	Xid     string `json:"xid,omitempty"`
	Empty   bool   `json:"empty,omitempty"`
}

type ObsReplayCandidate struct {
	JournalID    string `json:"journalId"`
	CollectionID string `json:"collectionId"`
	RecordID     string `json:"recordId"`
	Op           string `json:"op"`
	Disposition  string `json:"disposition"`
}

type ObsReplayWindow struct {
	Window     string               `json:"window"`
	Cursor     string               `json:"cursor"`
	Decision   string               `json:"decision"`
	Candidates []ObsReplayCandidate `json:"candidates"`
}

type ObsFrame struct {
	Seq          int64  `json:"seq"`
	SSEID        string `json:"sseId"`
	Name         string `json:"name"`
	Origin       string `json:"origin"`
	Window       string `json:"window,omitempty"`
	JournalID    string `json:"journalId,omitempty"`
	CollectionID string `json:"collectionId,omitempty"`
	RecordID     string `json:"recordId,omitempty"`
	Op           string `json:"op,omitempty"`
	Enqueued     bool   `json:"enqueued"`
	Written      bool   `json:"written"`
	WriteSeq     int64  `json:"writeSeq,omitempty"`
	WriteError   bool   `json:"writeError,omitempty"`
}

// writtenInOrder returns the frames the server flushed, in the order the single writer flushed them.
func writtenInOrder(frames []ObsFrame) []ObsFrame {
	var out []ObsFrame
	for _, f := range frames {
		if f.Written {
			out = append(out, f)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].WriteSeq < out[j].WriteSeq })
	return out
}

type Observation struct {
	Version        int                `json:"version"`
	ClientID       string             `json:"clientId"`
	PrincipalID    string             `json:"principalId,omitempty"`
	PrincipalColl  string             `json:"principalCollection,omitempty"`
	TenantID       string             `json:"tenantId,omitempty"`
	Bound          bool               `json:"bound"`
	BindCount      int                `json:"bindCount"`
	BindJournal    ObsJournalPosition `json:"bindJournal"`
	Replay         []ObsReplayWindow  `json:"replay"`
	Frames         []ObsFrame         `json:"frames"`
	Closed         bool               `json:"closed"`
	Truncated      bool               `json:"truncated"`
	JournalAtClose ObsJournalPosition `json:"journalAtClose"`
}

// ClientFrame is one frame the client actually parsed. RecordID/Action are decoded from
// the application payload and are empty for control frames.
type ClientFrame struct {
	SSEID    string
	Name     string
	RecordID string
	Action   string
	// Version and Digest identify the record state carried by a create/update frame
	// (its "updated" value and a digest of its application fields); empty for deletes.
	Version string
	Digest  string
}

// JournalRow is one row of the legacy _realtime_events journal read independently of the server.
type JournalRow struct {
	Created      string // PostgreSQL timestamptz text, e.g. "2026-12-05 16:30:18.393537+00"
	Xid          string // commit fence (decimal xid8); empty/0 for rows written before the fence existed
	ID           string
	CollectionID string
	RecordID     string
	Op           string
}

// Authz is the independent authorization/existence fact for a journal row's record.
type Authz struct {
	Known      bool
	Allowed    bool // the observed principal may receive this record's events
	RecordGone bool // the record no longer exists (a skipped create/update is then legitimate)
}

// ConnectionBundle is one connection of a subscriber's chain.
type ConnectionBundle struct {
	// ClientReportedID is only a diagnostic lookup hint from PB_CONNECT.
	// It is never a substitute for the independently observed ClientID.
	ClientReportedID string `json:"clientReportedId,omitempty"`
	// These cursors and connection identity are client-side diagnostic facts.
	// They do not substitute for a server replay window or terminal observation.
	ClientConnectionID    string `json:"clientConnectionId,omitempty"`
	ClientRequestedCursor string `json:"clientRequestedCursor,omitempty"`
	ClientCommittedCursor string `json:"clientCommittedCursor,omitempty"`
	Observation           Observation
	Client                []ClientFrame
	Generation            uint64 // subscriber's recovery generation at disconnect
	PlannedClose          bool
}

// Dispositions of a connection-close gap.
const (
	DispositionResolvedByReplay = "resolved_by_replay"
	DispositionUnresolved       = "unresolved"
	// DispositionPendingSuccessor is a trailing gap of a chain that is expected to be
	// continued: it is neither credited nor failed here, and the next chain that starts
	// at that connection resolves it or leaves it unresolved.
	DispositionPendingSuccessor = "pending_successor"
)

// ConnectionCloseGap records an admitted frame without confirmed client receipt
// at disconnect. The gap is always preserved; it is only resolved
// when the immediate successor replays the exact authorized event in the same
// generation and scope, and the client confirms receiving it.
type ConnectionCloseGap struct {
	Connection   int
	SSEID        string
	Topic        string
	JournalID    string
	CollectionID string
	RecordID     string
	Op           string
	Generation   uint64
	Written      bool // distinguishes an unconfirmed write from an unwritten admission
	Disposition  string
	ResolvedBy   int    // index of the resolving connection, -1 when unresolved
	Reason       string // why it stayed unresolved
}

// ChainInput describes one subscriber (principal+tenant) across consecutive connections.
type ChainInput struct {
	Principal   string
	Tenant      string
	Connections []ConnectionBundle
	// Journal holds independently read rows from the earliest replay lower bound through the
	// last connection's close position. The caller derives it with its own SQL.
	Journal   []JournalRow
	Authorize func(JournalRow) Authz
	// DeferTrailingGaps leaves the connection-close gaps of the LAST connection pending for
	// the next chain instead of failing them (the subscriber is expected to reconnect).
	DeferTrailingGaps bool
}

// ChainReport is the reconciliation outcome.
type ChainReport struct {
	Verdict         string
	Reasons         []string
	Connections     int
	ReplayWindows   int // windows whose decision was "complete"
	ReplayFrames    int // written frames with server-attributed replay origin
	LiveFrames      int
	UnconfirmedTail int // frames the server wrote that the client never parsed (never counted as delivered)
	MissingRows     []JournalRow
	// ExplainedMissing counts missing rows that fall inside a replay window the server itself
	// declared unresolved (a resync decision); UnexplainedMissing are rows the server believed
	// it delivered or never considered. B07-style acceptance needs UnexplainedMissing == 0.
	ExplainedMissing   int
	UnexplainedMissing int
	InventorySHA256    string
	ReplayCredit       bool // complete chain with at least one complete window and replayed frame
	// ConnectionCloseGaps preserves every frame queued but never written at a
	// connection close, with its subsequent disposition.
	ConnectionCloseGaps []ConnectionCloseGap
	// Notes are non-failing observations (for example a resolved connection-close gap).
	Notes            []string
	securityViolated bool
}

// position is the journal's total order: commit fence, statement time, id (byte order).
type position struct {
	x  uint64
	t  time.Time
	id string
}

func parsePosition(created, id, xid string) (position, error) {
	var x uint64
	if xid != "" {
		var perr error
		if x, perr = strconv.ParseUint(xid, 10, 64); perr != nil {
			return position{}, perr
		}
	}
	t, err := time.Parse("2006-01-02 15:04:05.999999999Z07", created)
	if err != nil {
		t, err = time.Parse("2006-01-02 15:04:05.999999999Z07:00", created)
	}
	return position{x: x, t: t, id: id}, err
}

func (p position) after(o position) bool {
	if p.x != o.x {
		return p.x > o.x
	}
	if !p.t.Equal(o.t) {
		return p.t.After(o.t)
	}
	return p.id > o.id
}

func cursorTime(cursor string) (time.Time, bool) {
	ms, _, ok := strings.Cut(cursor, "_")
	n, err := strconv.ParseInt(ms, 10, 64)
	if !ok || err != nil || n <= 0 {
		return time.Time{}, false
	}
	return time.UnixMilli(n), true
}

// Resolve the exact lower bound from the independent inventory, not from
// the observer's candidate list or the cursor's rounded timestamp prefix.
func cursorPosition(cursor string, journal map[string]position) (position, bool) {
	t, ok := cursorTime(cursor)
	if !ok {
		return position{}, false
	}
	_, suffix, _ := strings.Cut(cursor, "_")
	if id, exact := strings.CutPrefix(suffix, "j."); exact {
		p, found := journal[id]
		return p, found && p.t.UnixMilli() == t.UnixMilli()
	}
	return position{t: t}, true
}

func rowKey(collection, record, op string) string { return collection + "|" + record + "|" + op }

// ReconcileChain verifies replay/live delivery completeness for one subscriber chain.
func ReconcileChain(in ChainInput) ChainReport {
	r := ChainReport{Connections: len(in.Connections)}
	ambiguous := func(f string, a ...any) { r.Reasons = append(r.Reasons, "ambiguous: "+fmt.Sprintf(f, a...)) }
	gap := func(f string, a ...any) { r.Reasons = append(r.Reasons, "gap: "+fmt.Sprintf(f, a...)) }
	violation := func(f string, a ...any) {
		r.securityViolated = true
		r.Reasons = append(r.Reasons, "violation: "+fmt.Sprintf(f, a...))
	}
	finish := func() ChainReport {
		switch {
		case r.securityViolated:
			r.Verdict = VerdictViolation
		case hasPrefix(r.Reasons, "ambiguous:"):
			r.Verdict = VerdictAmbiguous
		case len(r.Reasons) > 0:
			r.Verdict = VerdictGap
		default:
			r.Verdict = VerdictComplete
		}
		r.ReplayCredit = r.Verdict == VerdictComplete && r.ReplayWindows > 0 && r.ReplayFrames > 0
		return r
	}
	if len(in.Connections) == 0 || in.Authorize == nil || in.Principal == "" || in.Tenant == "" {
		ambiguous("missing chain, principal, tenant or independent authorizer")
		return finish()
	}

	rows := make([]JournalRow, len(in.Journal))
	copy(rows, in.Journal)
	pos := make(map[string]position, len(rows))
	byID := make(map[string]JournalRow, len(rows))
	for _, row := range rows {
		p, err := parsePosition(row.Created, row.ID, row.Xid)
		if err != nil {
			ambiguous("unparseable independent journal position %q", row.Created)
			return finish()
		}
		if _, dup := byID[row.ID]; dup {
			ambiguous("duplicate row in independent journal inventory")
			return finish()
		}
		pos[row.ID], byID[row.ID] = p, row
	}
	sort.Slice(rows, func(i, j int) bool { return pos[rows[j].ID].after(pos[rows[i].ID]) })
	authz := make(map[string]Authz, len(rows))
	for _, row := range rows {
		authz[row.ID] = in.Authorize(row)
	}

	covered := map[string]int{} // legacy (collection|record|op) -> client-confirmed frame count
	exactCovered := map[string]bool{}
	var pending []ConnectionCloseGap
	type replayReceipt struct{ journalID, topic string }
	confirmedByConn := make([]map[replayReceipt]bool, len(in.Connections))
	type interval struct{ lo, hi position }
	var declared []interval // (cursor, bind] ranges of windows the server declared unresolved
	var inventory []string
	var firstBind, lastClose position
	seenConnections := map[string]bool{}
	for ci, c := range in.Connections {
		o := c.Observation
		tag := fmt.Sprintf("connection %d (%s)", ci, o.ClientID)
		switch {
		case o.ClientID == "" || seenConnections[o.ClientID]:
			ambiguous("%s: missing or repeated server connection identity", tag)
			continue
		case c.ClientReportedID != "" && c.ClientReportedID != o.ClientID:
			ambiguous("%s: reported client identity conflicts with observed identity", tag)
			continue
		case !o.Bound || o.BindCount != 1:
			ambiguous("%s: expected exactly one authenticated bind, got bound=%v count=%d", tag, o.Bound, o.BindCount)
			continue
		case o.PrincipalID != in.Principal || o.TenantID != in.Tenant:
			violation("%s: bound to %s/%s, expected %s/%s", tag, o.PrincipalID, o.TenantID, in.Principal, in.Tenant)
			continue
		case !o.Closed:
			ambiguous("%s: connection not closed; observation incomplete", tag)
			continue
		case o.Truncated:
			ambiguous("%s: observer frame bound exceeded", tag)
			continue
		case o.BindJournal.Empty || o.JournalAtClose.Empty:
			ambiguous("%s: journal positions unavailable", tag)
			continue
		}
		seenConnections[o.ClientID] = true
		if c.ClientConnectionID != "" {
			// New client captures carry the actual request cursor. Never
			// credit a replay window that contradicts that request.
			for _, w := range o.Replay {
				if c.ClientRequestedCursor == "" || w.Cursor != c.ClientRequestedCursor {
					ambiguous("%s: replay window cursor differs from client request", tag)
				}
			}
			if c.ClientRequestedCursor != "" && len(o.Replay) == 0 {
				ambiguous("%s: requested cursor has no observed replay window", tag)
			}
			if ci > 0 {
				prev := in.Connections[ci-1]
				if prev.ClientConnectionID != "" && prev.ClientCommittedCursor != c.ClientRequestedCursor {
					ambiguous("%s: successor did not request predecessor's committed cursor", tag)
				}
			}
		}
		bind, err1 := parsePosition(o.BindJournal.Created, o.BindJournal.ID, o.BindJournal.Xid)
		closeAt, err2 := parsePosition(o.JournalAtClose.Created, o.JournalAtClose.ID, o.JournalAtClose.Xid)
		if err1 != nil || err2 != nil {
			ambiguous("%s: unparseable observed journal position", tag)
			continue
		}
		if ci == 0 {
			firstBind = bind
		}
		lastClose = closeAt

		// Writer sequence vs. the stream the client actually parsed.
		seen := map[string]bool{}
		for _, f := range o.Frames {
			if f.Enqueued && !f.Written && f.Origin != originControl {
				// Preserved as a connection-close gap and resolved (or not) below.
				pending = append(pending, ConnectionCloseGap{
					Connection: ci, SSEID: f.SSEID, Topic: f.Name, JournalID: frameJournalID(f), CollectionID: f.CollectionID,
					RecordID: f.RecordID, Op: f.Op, Generation: c.Generation, ResolvedBy: -1,
				})
			}
		}
		written := writtenInOrder(o.Frames)
		for _, f := range written {
			k := f.SSEID + "\x00" + f.Name
			if seen[k] {
				ambiguous("%s: duplicate written frame %s/%s", tag, f.SSEID, f.Name)
			}
			seen[k] = true
		}
		if len(c.Client) > len(written) {
			ambiguous("%s: client parsed %d frames but the server wrote %d", tag, len(c.Client), len(written))
		}
		confirmedPrefix := 0
		for i := 0; i < len(c.Client) && i < len(written); i++ {
			got, sent := c.Client[i], written[i]
			if got.SSEID != sent.SSEID || got.Name != sent.Name {
				ambiguous("%s: client frame %d (%s/%s) differs from server frame (%s/%s)", tag, i, got.SSEID, got.Name, sent.SSEID, sent.Name)
				break
			}
			if (sent.Origin == originLive || sent.Origin == originReplay) && (got.RecordID != sent.RecordID || got.Action != sent.Op) {
				ambiguous("%s: client frame %d (%s/%s) differs from observed record or operation", tag, i, got.SSEID, got.Name)
				break
			}
			confirmedPrefix++
		}
		if len(c.Client) < len(written) {
			r.UnconfirmedTail += len(written) - len(c.Client) // not delivered; coverage below decides if a row is lost
		}

		windows := map[string]*ObsReplayWindow{}
		for i := range o.Replay {
			w := &o.Replay[i]
			if w.Window == "" || windows[w.Window] != nil {
				ambiguous("%s: missing or duplicate replay window identity", tag)
				continue
			}
			windows[w.Window] = w
		}
		confirmedHere := map[string]bool{}
		confirmedReplay := map[string][]replayReceipt{} // observed window -> parsed replay frames
		confirmedByConn[ci] = make(map[replayReceipt]bool)
		replayed := map[string]bool{}  // journal id -> a replay frame was written
		unwritten := map[string]bool{} // journal id -> a replay frame was enqueued but never written (a gap, already reported)
		for _, f := range o.Frames {
			if f.Origin == originReplay && f.Enqueued && !f.Written {
				unwritten[f.JournalID] = true
			}
		}
		for wi, f := range written {
			confirmed := wi < confirmedPrefix // a written tail or mismatched frame is not confirmed
			if wi >= len(c.Client) && confirmedPrefix == len(c.Client) && f.Origin != originControl {
				pending = append(pending, ConnectionCloseGap{
					Connection: ci, SSEID: f.SSEID, Topic: f.Name, JournalID: frameJournalID(f), CollectionID: f.CollectionID,
					RecordID: f.RecordID, Op: f.Op, Generation: c.Generation, Written: true, ResolvedBy: -1,
				})
			}
			switch f.Origin {
			case originControl:
				if f.Name == "PB_RESYNC_REQUIRED" {
					gap("%s: server requested resynchronization; no replay completion is claimed", tag)
				}
				continue
			case originReplay:
				w := windows[f.Window]
				if w == nil || f.JournalID == "" {
					ambiguous("%s: replay frame %s has no observed window/journal id", tag, f.SSEID)
					continue
				}
				replayed[f.JournalID] = true
			case originLive:
				if f.Window != "" || f.JournalID != "" {
					ambiguous("%s: live frame %s carries replay attribution", tag, f.SSEID)
					continue
				}
				r.LiveFrames++
			default:
				ambiguous("%s: frame %s/%s has no unique origin (%q)", tag, f.SSEID, f.Name, f.Origin)
				continue
			}
			if _, suffix, _ := strings.Cut(f.SSEID, "_"); strings.HasPrefix(suffix, "j.") {
				p, valid := cursorPosition(f.SSEID, pos)
				row := byID[p.id]
				if !valid || row.CollectionID != f.CollectionID || row.RecordID != f.RecordID || row.Op != f.Op || (f.Origin == originReplay && row.ID != f.JournalID) {
					ambiguous("%s: journal-backed frame %s has no matching independent row", tag, f.SSEID)
				} else {
					a := authz[row.ID]
					if !a.Known {
						ambiguous("%s: authorization of observed journal frame %s is unknown", tag, f.SSEID)
					} else if !a.Allowed {
						violation("%s: unauthorized journal frame %s", tag, f.SSEID)
					} else if confirmed {
						confirmedHere[row.ID], exactCovered[row.ID] = true, true
						if f.Origin == originReplay {
							confirmedReplay[f.Window] = append(confirmedReplay[f.Window], replayReceipt{row.ID, f.Name})
						}
					}
				}
			} else if f.Origin == originReplay {
				ambiguous("%s: replay frame %s lacks an exact journal-backed cursor", tag, f.SSEID)
			} else if confirmed {
				covered[rowKey(f.CollectionID, f.RecordID, f.Op)]++
			}
			if a := authzForRecord(rows, authz, f.CollectionID, f.RecordID); a.Known && !a.Allowed {
				violation("%s: record %s delivered to %s/%s but is not authorized", tag, f.RecordID, in.Principal, in.Tenant)
			}
		}

		for wi := range o.Replay {
			w := &o.Replay[wi]
			if windows[w.Window] != w {
				continue // missing/duplicate window was already rejected
			}
			cur, curOK := cursorPosition(w.Cursor, pos)
			if w.Decision != "complete" {
				gap("%s: replay window %s decision %q is not complete; resynchronization remains required", tag, w.Window, w.Decision)
				if curOK && strings.HasPrefix(w.Decision, "resync:") {
					declared = append(declared, interval{lo: cur, hi: bind})
				}
				continue
			}
			if !curOK {
				ambiguous("%s: replay window %s has an unparseable cursor", tag, w.Window)
				continue
			}
			cand := map[string]ObsReplayCandidate{}
			for _, cd := range w.Candidates {
				if _, exists := cand[cd.JournalID]; exists || cd.JournalID == "" {
					ambiguous("%s: duplicate or missing candidate identity in window %s", tag, w.Window)
					continue
				}
				row, known := byID[cd.JournalID]
				if !known || cd.CollectionID != row.CollectionID || cd.RecordID != row.RecordID || cd.Op != row.Op {
					ambiguous("%s: replay candidate %s does not match the independent journal", tag, cd.JournalID)
					continue
				}
				cand[cd.JournalID] = cd
			}
			for _, row := range rows { // independent rows the window was responsible for
				p := pos[row.ID]
				// Legacy cursors use a strict timestamp boundary; exact cursors
				// use the full timestamp/ID tuple (including same-tick rows).
				afterCursor := p.after(cur)
				if cur.id == "" {
					afterCursor = p.t.After(cur.t)
				}
				if !afterCursor || p.after(bind) {
					continue
				}
				cd, ok := cand[row.ID]
				if !ok {
					gap("%s: journal row %s (%s %s) after the cursor was not considered by the replay window", tag, row.ID, row.Op, row.RecordID)
					continue
				}
				if cd.Disposition == "skipped_overlap" {
					if !confirmedHere[row.ID] || !authz[row.ID].Known || !authz[row.ID].Allowed {
						gap("%s: overlapping row %s has no authorized, client-confirmed frame", tag, row.ID)
					}
					continue
				}
				validateDisposition(cd, authz[row.ID], replayed[row.ID] || unwritten[row.ID], w.Cursor, ambiguous, gap, violation, tag)
			}
			for _, cd := range w.Candidates {
				if _, ok := pos[cd.JournalID]; !ok {
					ambiguous("%s: replay candidate %s is not in the independent journal", tag, cd.JournalID)
				}
			}
			for _, receipt := range confirmedReplay[w.Window] {
				row := byID[receipt.journalID]
				p := pos[row.ID]
				afterCursor := p.after(cur)
				if cur.id == "" {
					afterCursor = p.t.After(cur.t)
				}
				if cd := cand[row.ID]; afterCursor && !p.after(bind) && cd.Disposition == "sent" &&
					cd.CollectionID == row.CollectionID && cd.RecordID == row.RecordID && cd.Op == row.Op {
					if confirmedByConn[ci][receipt] {
						ambiguous("%s: duplicate confirmed replay receipt for row %s and topic %s", tag, row.ID, receipt.topic)
						continue
					}
					confirmedByConn[ci][receipt] = true
					r.ReplayFrames++
				} else if afterCursor && !p.after(bind) {
					// The independent row is in this window, but its candidate
					// is absent or not marked sent: a definite evidence gap.
					gap("%s: confirmed replay receipt for row %s lacks a matching sent candidate", tag, row.ID)
				} else {
					ambiguous("%s: confirmed replay receipt for row %s lies outside its complete window", tag, row.ID)
				}
			}
			r.ReplayWindows++
		}
		inventory = append(inventory, fmt.Sprintf("%s|%s|%d|%d|%d", o.ClientID, bind.id, len(written), len(c.Client), len(o.Replay)))
	}

	// A planned close is settled only by the next connection's authorized replay receipt.
	for i := range pending {
		g := &pending[i]
		row, known := byID[g.JournalID]
		next := g.Connection + 1
		switch {
		case g.JournalID == "" || !known:
			g.Disposition, g.Reason = DispositionUnresolved, "the queued frame has no exact journal identity in the independent inventory"
		case row.CollectionID != g.CollectionID || row.RecordID != g.RecordID || row.Op != g.Op:
			g.Disposition, g.Reason = DispositionUnresolved, "the queued frame does not match its independent journal row"
			ambiguous("connection %d: queued frame %s does not match journal row %s", g.Connection, g.SSEID, g.JournalID)
		case !authz[g.JournalID].Known:
			g.Disposition, g.Reason = DispositionUnresolved, "the authorization of the journal row is unknown"
		case !authz[g.JournalID].Allowed:
			g.Disposition, g.Reason = DispositionUnresolved, "the journal row is not authorized for the subscriber"
		case !in.Connections[g.Connection].PlannedClose:
			g.Disposition, g.Reason = DispositionUnresolved, "the connection did not close for a planned reconnect"
		case next == len(in.Connections):
			g.Disposition, g.Reason = DispositionUnresolved, "there is no successor to replay the event"
		case in.Connections[next].Generation != g.Generation:
			g.Disposition, g.Reason = DispositionUnresolved, "the successor has a different recovery generation"
		case !confirmedByConn[next][replayReceipt{g.JournalID, g.Topic}]:
			g.Disposition, g.Reason = DispositionUnresolved, "the successor did not confirm replay of the event on this topic"
		default:
			g.Disposition, g.ResolvedBy = DispositionResolvedByReplay, next
		}
		status := "enqueued but never written"
		if g.Written {
			status = "written but never confirmed by the client"
		}
		if in.DeferTrailingGaps && next == len(in.Connections) && g.Reason == "there is no successor to replay the event" {
			g.Disposition = DispositionPendingSuccessor
			r.Notes = append(r.Notes, fmt.Sprintf("connection-close gap: connection %d frame %s (%s %s) was %s; left to the next connection", g.Connection, g.SSEID, g.Op, g.RecordID, status))
			continue
		}
		if g.Disposition == DispositionResolvedByReplay {
			r.Notes = append(r.Notes, fmt.Sprintf("connection-close gap: connection %d frame %s (%s %s) was %s; resolved by connection %d", g.Connection, g.SSEID, g.Op, g.RecordID, status, g.ResolvedBy))
		} else {
			gap("connection %d: frame %s was %s and stays unresolved: %s", g.Connection, g.SSEID, status, g.Reason)
		}
	}
	r.ConnectionCloseGaps = pending
	deferredRow := map[string]bool{} // rows whose delivery is left to the next chain
	for _, g := range pending {
		if g.Disposition == DispositionPendingSuccessor {
			deferredRow[g.JournalID] = true
		}
	}

	// Chain-wide coverage: every authorized journal row after the first bind and up to the last
	// close must be matched by a written frame (live or replay) for the same collection/record/op.
	if !firstBind.t.IsZero() && !lastClose.t.IsZero() {
		need := map[string][]JournalRow{}
		for _, row := range rows {
			p := pos[row.ID]
			if !p.after(firstBind) || p.after(lastClose) {
				continue
			}
			a := authz[row.ID]
			if !a.Known {
				ambiguous("authorization of journal row %s is unknown", row.ID)
				continue
			}
			if !a.Allowed || (a.RecordGone && row.Op != "delete") || exactCovered[row.ID] || deferredRow[row.ID] {
				continue
			}
			k := rowKey(row.CollectionID, row.RecordID, row.Op)
			need[k] = append(need[k], row)
		}
		keys := make([]string, 0, len(need))
		for k := range need {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if covered[k] < len(need[k]) {
				missing := need[k][covered[k]:]
				r.MissingRows = append(r.MissingRows, missing...)
				for _, m := range missing {
					p, in := pos[m.ID], false
					for _, d := range declared {
						in = in || (p.t.After(d.lo.t) && !p.after(d.hi))
					}
					if in {
						r.ExplainedMissing++
					} else {
						r.UnexplainedMissing++
					}
				}
				ids := make([]string, 0, 3)
				for _, m := range missing[:min(len(missing), 3)] {
					ids = append(ids, m.ID)
				}
				gap("%d authorized journal row(s) for %s have no delivered frame (journal %s)", len(missing), k, strings.Join(ids, ","))
			}
		}
	}
	for _, g := range r.ConnectionCloseGaps {
		inventory = append(inventory, fmt.Sprintf("gap|%d|%s|%q|%s|%d|%t|%s|%d", g.Connection, g.SSEID, g.Topic, g.JournalID, g.Generation, g.Written, g.Disposition, g.ResolvedBy))
	}
	h := sha256.Sum256([]byte(strings.Join(inventory, "\n") + fmt.Sprintf("\nrows=%d missing=%d", len(rows), len(r.MissingRows))))
	r.InventorySHA256 = hex.EncodeToString(h[:])
	return finish()
}

func hasPrefix(reasons []string, prefix string) bool {
	for _, r := range reasons {
		if strings.HasPrefix(r, prefix) {
			return true
		}
	}
	return false
}

func authzForRecord(rows []JournalRow, authz map[string]Authz, collection, record string) Authz {
	for _, row := range rows {
		if row.CollectionID == collection && row.RecordID == record {
			return authz[row.ID]
		}
	}
	return Authz{} // unknown: cannot assert a violation without an independent fact
}

func validateDisposition(cd ObsReplayCandidate, a Authz, sentFrame bool, cursor string, ambiguous, gap, violation func(string, ...any), tag string) {
	if !a.Known {
		ambiguous("%s: authorization of replayed row %s is unknown", tag, cd.JournalID)
		return
	}
	switch cd.Disposition {
	case "sent":
		if !a.Allowed {
			violation("%s: unauthorized row %s was sent", tag, cd.JournalID)
		}
		if !sentFrame {
			ambiguous("%s: candidate %s is 'sent' but no replay frame was written", tag, cd.JournalID)
		}
	case "skipped_unauthorized":
		if a.Allowed && !a.RecordGone {
			gap("%s: authorized row %s was skipped as unauthorized", tag, cd.JournalID)
		}
	case "skipped_no_record":
		if !a.RecordGone {
			gap("%s: row %s skipped as missing but the record exists", tag, cd.JournalID)
		}
	case "skipped_already_sent":
		if !strings.HasSuffix(cursor, cd.JournalID) && cursor != cd.JournalID {
			ambiguous("%s: row %s skipped as already sent but is not the cursor", tag, cd.JournalID)
		}
	default:
		gap("%s: row %s has disposition %q", tag, cd.JournalID, cd.Disposition)
	}
}

// frameJournalID is the exact journal identity of an observed frame (replay frames carry it,
// live frames name it in their cursor); empty when the frame has no exact identity.
func frameJournalID(f ObsFrame) string {
	if f.JournalID != "" {
		return f.JournalID
	}
	_, suffix, _ := strings.Cut(f.SSEID, "_")
	id, _ := strings.CutPrefix(suffix, "j.")
	if strings.HasPrefix(suffix, "j.") && !strings.HasPrefix(id, "missing.") {
		return id
	}
	return ""
}
