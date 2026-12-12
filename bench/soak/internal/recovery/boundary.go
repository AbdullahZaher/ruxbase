package recovery

// Baseline-to-stream recovery boundary verification.
//
// A recovery is credited only when ALL of the following hold, each established independently:
//  1. the authorized baseline was read after the subscription bind completed (caller-attested
//     causal order, checked against the server's own bind observation);
//  2. the stream that followed is complete for the observed connection (ReconcileChain verdict);
//  3. baseline overlaid with the client-confirmed stream reproduces an independently read final
//     authorized state, except for records the independent journal shows changed after the
//     connection closed;
//  4. the principal's authorization was still valid at the end (no revocation or rotation).
//
// Reordered and duplicated frames are tolerated by last-writer-wins on the record version.
// Anything unverifiable leaves the recovery unresolved. No gapless, exactly-once or atomic
// revocation-to-wire guarantee is claimed or implied.

import (
	"fmt"
	"sort"
	"strings"
)

const (
	BoundaryVerified   = "verified"
	BoundaryUnresolved = "unresolved"
	BoundaryAmbiguous  = "ambiguous"
)

// RecordVersion is one record's state token.
type RecordVersion struct {
	Version string // the record's "updated" value
	Digest  string // digest of its authorized application fields
}

// BoundaryInput is everything needed to verify one recovery.
type BoundaryInput struct {
	// Connection is the fresh (no replay cursor) connection the recovery ran on; Chain is the
	// delivery reconciliation of that same connection.
	Connection ConnectionBundle
	Chain      ChainReport
	Journal    []JournalRow

	// BaselineAfterBind attests that the baseline GET was issued only after the bind response.
	BaselineAfterBind bool
	// Baseline is the authorized baseline read after the bind (id -> state).
	Baseline map[string]RecordVersion
	// Final is the independently read authorized state after the stream ended (id -> state).
	Final map[string]RecordVersion
	// AuthorizedAtEnd is an independent fact: the principal is still active in the tenant and
	// its credential was not rotated for the whole recovery.
	AuthorizedAtEnd bool
}

// BoundaryReport is the recovery outcome.
type BoundaryReport struct {
	Verdict string
	Reasons []string
	Diffs   []string
	// ExplainedByLaterChange lists records whose final state differs because the journal shows a
	// change after the connection closed (not a recovery defect).
	ExplainedByLaterChange []string
}

// VerifyBoundary verifies one baseline-to-stream recovery.
func VerifyBoundary(in BoundaryInput) BoundaryReport {
	var r BoundaryReport
	amb := func(f string, a ...any) { r.Reasons = append(r.Reasons, "ambiguous: "+fmt.Sprintf(f, a...)) }
	unres := func(f string, a ...any) { r.Reasons = append(r.Reasons, "unresolved: "+fmt.Sprintf(f, a...)) }
	finish := func() BoundaryReport {
		switch {
		case hasPrefix(r.Reasons, "ambiguous:"):
			r.Verdict = BoundaryAmbiguous
		case len(r.Reasons) > 0 || len(r.Diffs) > 0:
			r.Verdict = BoundaryUnresolved
		default:
			r.Verdict = BoundaryVerified
		}
		return r
	}

	o := in.Connection.Observation
	if len(o.Replay) != 0 {
		amb("a baseline recovery must run on a connection without a replay cursor")
	}
	if !o.Bound || o.BindCount != 1 {
		amb("the connection has no single authenticated bind")
	}
	if !in.BaselineAfterBind {
		unres("the baseline was not established as read after the bind; the stream could not cover it")
	}
	if !in.AuthorizedAtEnd {
		unres("authorization was revoked or rotated during recovery; a stale recovery cannot complete")
	}
	if in.Chain.Verdict != VerdictComplete {
		unres("the post-bind stream is not complete (%s)", in.Chain.Verdict)
	}
	if in.Baseline == nil || in.Final == nil {
		amb("baseline or independent final state is missing")
		return finish()
	}
	if in.Chain.UnexplainedMissing != 0 || len(in.Chain.MissingRows) != 0 {
		unres("%d journal row(s) were not delivered after the bind", len(in.Chain.MissingRows))
	}

	// Reconstruct: baseline overlaid with the client-confirmed stream (last-writer-wins by version).
	state := make(map[string]RecordVersion, len(in.Baseline))
	for id, v := range in.Baseline {
		state[id] = v
	}
	deleted := map[string]bool{}
	written := confirmedDataFrames(o, in.Connection.Client)
	for _, f := range written {
		switch f.Action {
		case "delete":
			deleted[f.RecordID] = true
			delete(state, f.RecordID)
		case "create", "update":
			if deleted[f.RecordID] {
				continue // a deleted record is never resurrected by a late frame
			}
			cur, ok := state[f.RecordID]
			switch {
			case ok && f.Version == cur.Version && f.Digest != cur.Digest:
				// Two different states share one version token (the "updated" value has millisecond
				// precision): their order cannot be established from the stream, so do not guess.
				amb("record %s has conflicting states at the same version %q", f.RecordID, f.Version)
			case !ok || f.Version > cur.Version || (f.Version == cur.Version):
				state[f.RecordID] = RecordVersion{Version: f.Version, Digest: f.Digest}
			}
		default:
			amb("frame %s has unsupported action %q", f.SSEID, f.Action)
		}
	}

	closePos, err := parsePosition(o.JournalAtClose.Created, o.JournalAtClose.ID, o.JournalAtClose.Xid)
	if err != nil {
		amb("unparseable closing journal position")
		return finish()
	}
	later := map[string]bool{}
	for _, row := range in.Journal {
		if p, err := parsePosition(row.Created, row.ID, row.Xid); err == nil && p.after(closePos) {
			later[row.RecordID] = true
		}
	}

	ids := map[string]bool{}
	for id := range state {
		ids[id] = true
	}
	for id := range in.Final {
		ids[id] = true
	}
	sorted := make([]string, 0, len(ids))
	for id := range ids {
		sorted = append(sorted, id)
	}
	sort.Strings(sorted)
	for _, id := range sorted {
		got, haveGot := state[id]
		want, haveWant := in.Final[id]
		if haveGot == haveWant && got == want {
			continue
		}
		if later[id] {
			r.ExplainedByLaterChange = append(r.ExplainedByLaterChange, id)
			continue
		}
		r.Diffs = append(r.Diffs, fmt.Sprintf("%s: reconstructed=%+v(present=%v) final=%+v(present=%v)", id, got, haveGot, want, haveWant))
	}
	return finish()
}

// confirmedDataFrames returns the written application frames the client actually parsed, in order.
func confirmedDataFrames(o Observation, client []ClientFrame) []ClientFrame {
	written := writtenInOrder(o.Frames)
	var out []ClientFrame
	for i := 0; i < len(client) && i < len(written); i++ {
		if client[i].RecordID != "" && written[i].Origin != originControl {
			out = append(out, client[i])
		}
	}
	return out
}

// verifiedResumeCursor is deliberately stricter than a verified baseline
// alone: only an actual final confirmed application cursor with an exact
// independent journal identity can restart incremental consumption.
func verifiedResumeCursor(in BoundaryInput) (string, bool) {
	o := in.Connection.Observation
	if !o.Closed || o.Truncated || in.Connection.ClientRequestedCursor != "" ||
		in.Chain.Connections != 1 || len(in.Chain.ConnectionCloseGaps) != 0 ||
		VerifyBoundary(in).Verdict != BoundaryVerified {
		return "", false
	}
	frames := confirmedDataFrames(o, in.Connection.Client)
	if len(frames) == 0 {
		return "", false
	}
	last := frames[len(frames)-1]
	_, id, ok := strings.Cut(last.SSEID, "_j.")
	if !ok || !strings.HasPrefix(id, "rt.") {
		return "", false
	}
	closeAt, err := parsePosition(o.JournalAtClose.Created, o.JournalAtClose.ID, o.JournalAtClose.Xid)
	if err != nil {
		return "", false
	}
	for _, row := range in.Journal {
		if row.ID != id {
			continue
		}
		p, err := parsePosition(row.Created, row.ID, row.Xid)
		if err != nil || p.after(closeAt) || row.RecordID != last.RecordID || row.Op != last.Action {
			return "", false
		}
		if _, ok := cursorPosition(last.SSEID, map[string]position{id: p}); ok {
			return last.SSEID, true
		}
	}
	return "", false
}
