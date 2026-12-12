package recovery

// Crash receipt reconstruction (DEV-only diagnostic contract, A11 design review
// on PR 82). It classifies a connection whose node-local observation a SIGKILL
// destroyed. Its client receipts and those of its observed direct successor
// are compared against the independent journal. The result is a separate
// diagnostic class. It is never replay credit and never changes the signed
// ambiguous outcome, the strict verdict or any gate. This file evaluates the
// producer-side predicates; the crash witness, archive prefix and predecessor
// handoff are adjudicated afterwards by the hosted comparator.

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
)

const (
	CrashReconstructionCandidate  = "candidate"
	CrashReconstructionUnresolved = "unresolved"

	CrashReasonInputs            = "independent_inputs"
	CrashReasonPredecessorReport = "predecessor_report"
	CrashReasonScope             = "scope"
	CrashReasonCursor            = "cursor"
	CrashReasonSuccessor         = "successor"
	CrashReasonBounds            = "bounds"
	CrashReasonReceipts          = "receipts"
	CrashReasonCoverage          = "coverage"
	CrashReasonNoObligation      = "no_obligation"

	unavailableObservationReason = "ambiguous: independent inputs unavailable: observation"
)

// CrashReconstructionInput is the crashed connection P, its signed report
// reasons, its direct successor S with S's signed replay verdict, and the
// independent journal covering P's requested cursor through S's bind.
type CrashReconstructionInput struct {
	Principal, Tenant string
	Crashed           ConnectionBundle
	CrashedReasons    []string
	Successor         ConnectionBundle
	SuccessorComplete bool
	Journal           []JournalRow
	Authorize         func(JournalRow) Authz
}

// CrashReconstructionReport is the producer-side outcome. Reason names the
// first failed predicate; it is empty only for a candidate.
type CrashReconstructionReport struct {
	Outcome               string
	Reason                string
	Detail                string
	RequiredRows          int
	CrashedReceipts       int
	SuccessorReceipts     int
	CommittedCursorSHA256 string
	InventorySHA256       string
}

type crashReceipt struct {
	row   JournalRow
	topic string
	conn  string // "P" or "S"
}

func unresolvedCrash(reason, format string, args ...any) CrashReconstructionReport {
	return CrashReconstructionReport{Outcome: CrashReconstructionUnresolved, Reason: reason, Detail: fmt.Sprintf(format, args...)}
}

// EvaluateCrashReconstruction applies the contract predicates in order and
// returns at the first failure. It never mutates its input.
func EvaluateCrashReconstruction(in CrashReconstructionInput) CrashReconstructionReport {
	if len(in.Journal) == 0 || in.Authorize == nil || in.Principal == "" || in.Tenant == "" {
		return unresolvedCrash(CrashReasonInputs, "independent journal, authorizer or scope unavailable")
	}
	pos, byID, err := indexJournal(in.Journal)
	if err != nil {
		return unresolvedCrash(CrashReasonInputs, "%v", err)
	}
	p, s := in.Crashed, in.Successor
	if r, ok := checkCrashedReport(in); !ok {
		return r
	}
	if r, ok := checkCrashScope(in); !ok {
		return r
	}
	lo, ok := cursorPosition(p.ClientRequestedCursor, pos)
	if !ok || p.ClientRequestedCursor == "" {
		return unresolvedCrash(CrashReasonCursor, "requested cursor has no exact independent journal position")
	}
	pApp := applicationFrames(p.Client)
	if len(pApp) == 0 {
		return unresolvedCrash(CrashReasonCursor, "crashed connection has no application receipt; an inherited cursor is not its own")
	}
	if p.ClientCommittedCursor != pApp[len(pApp)-1].SSEID {
		return unresolvedCrash(CrashReasonCursor, "committed cursor is not the last parsed application frame")
	}
	if _, ok := cursorPosition(p.ClientCommittedCursor, pos); !ok || !strings.Contains(p.ClientCommittedCursor, "_j.") {
		return unresolvedCrash(CrashReasonCursor, "committed cursor has no exact independent journal position")
	}
	if s.ClientRequestedCursor != p.ClientCommittedCursor {
		return unresolvedCrash(CrashReasonCursor, "successor did not request the crashed committed cursor")
	}
	if r, ok := checkCrashSuccessor(in); !ok {
		return r
	}
	hi, err := parsePosition(s.Observation.BindJournal.Created, s.Observation.BindJournal.ID, s.Observation.BindJournal.Xid)
	if s.Observation.BindJournal.Empty || err != nil || s.Observation.BindJournal.ID == "" {
		return unresolvedCrash(CrashReasonBounds, "successor bind position unavailable")
	}
	if bound, known := pos[s.Observation.BindJournal.ID]; !known || bound != hi || !hi.after(lo) {
		return unresolvedCrash(CrashReasonBounds, "successor bind is not an independent journal row after the lower bound")
	}
	receipts, r, ok := collectCrashReceipts(in, byID)
	if !ok {
		return r
	}
	return reconcileCrashCoverage(in, pos, lo, hi, receipts)
}

func indexJournal(rows []JournalRow) (map[string]position, map[string]JournalRow, error) {
	pos := make(map[string]position, len(rows))
	byID := make(map[string]JournalRow, len(rows))
	for _, row := range rows {
		p, err := parsePosition(row.Created, row.ID, row.Xid)
		if err != nil {
			return nil, nil, fmt.Errorf("unparseable independent journal position %q", row.Created)
		}
		if _, dup := byID[row.ID]; dup {
			return nil, nil, fmt.Errorf("duplicate independent journal row %s", row.ID)
		}
		pos[row.ID], byID[row.ID] = p, row
	}
	return pos, byID, nil
}

func checkCrashedReport(in CrashReconstructionInput) (CrashReconstructionReport, bool) {
	p := in.Crashed
	o := p.Observation
	switch {
	case len(in.CrashedReasons) != 1 || in.CrashedReasons[0] != unavailableObservationReason:
		return unresolvedCrash(CrashReasonPredecessorReport, "crashed report has reasons other than the unavailable observation"), false
	case o.ClientID != "" || o.Bound || o.BindCount != 0 || o.Closed || len(o.Frames) != 0:
		return unresolvedCrash(CrashReasonPredecessorReport, "crashed connection has an observation; the strict verifier applies"), false
	case o.Truncated:
		return unresolvedCrash(CrashReasonPredecessorReport, "crashed client capture was truncated"), false
	case p.PlannedClose:
		return unresolvedCrash(CrashReasonPredecessorReport, "a planned close is not a crash"), false
	}
	return CrashReconstructionReport{}, true
}

func checkCrashScope(in CrashReconstructionInput) (CrashReconstructionReport, bool) {
	p, s := in.Crashed, in.Successor
	switch {
	// An unobserved successor fails the successor predicate instead.
	case s.Observation.ClientID != "" && (s.Observation.PrincipalID != in.Principal || s.Observation.TenantID != in.Tenant):
		return unresolvedCrash(CrashReasonScope, "successor bound outside the crashed scope"), false
	case p.Generation != s.Generation:
		return unresolvedCrash(CrashReasonScope, "successor has a different recovery generation"), false
	case p.ClientConnectionID == "" || s.ClientConnectionID == "" || p.ClientConnectionID == s.ClientConnectionID:
		return unresolvedCrash(CrashReasonScope, "missing or repeated attempt identity"), false
	case p.ClientReportedID == "" || p.ClientReportedID == s.ClientReportedID:
		return unresolvedCrash(CrashReasonScope, "missing or repeated server identity"), false
	}
	return CrashReconstructionReport{}, true
}

func checkCrashSuccessor(in CrashReconstructionInput) (CrashReconstructionReport, bool) {
	s := in.Successor
	o := s.Observation
	switch {
	case o.ClientID == "" || o.ClientID != s.ClientReportedID || !o.Bound || o.BindCount != 1 || !o.Closed || o.Truncated:
		return unresolvedCrash(CrashReasonSuccessor, "successor observation is missing, incomplete or not singly bound"), false
	case len(o.Replay) != 1 || o.Replay[0].Cursor != s.ClientRequestedCursor || o.Replay[0].Decision != "complete":
		return unresolvedCrash(CrashReasonSuccessor, "successor needs exactly one complete replay window from the crashed cursor"), false
	case !in.SuccessorComplete:
		return unresolvedCrash(CrashReasonSuccessor, "successor signed replay outcome is not complete"), false
	}
	for _, f := range s.Client {
		if f.Name == "PB_RESYNC_REQUIRED" {
			return unresolvedCrash(CrashReasonSuccessor, "successor required resynchronization"), false
		}
	}
	return CrashReconstructionReport{}, true
}

func applicationFrames(frames []ClientFrame) []ClientFrame {
	out := make([]ClientFrame, 0, len(frames))
	for _, f := range frames {
		if !strings.HasPrefix(f.Name, "PB_") {
			out = append(out, f)
		}
	}
	return out
}

func receiptJournalID(sseID string) string {
	_, suffix, ok := strings.Cut(sseID, "_j.")
	if !ok || !strings.HasPrefix(suffix, "rt.") || len(suffix) <= 3 {
		return ""
	}
	return suffix
}

// collectCrashReceipts validates every application receipt of P and S
// against the independent journal and, for S, against S's own written frames.
func collectCrashReceipts(in CrashReconstructionInput, byID map[string]JournalRow) ([]crashReceipt, CrashReconstructionReport, bool) {
	written := map[string]ObsFrame{}
	for _, f := range in.Successor.Observation.Frames {
		if f.Written && (f.Origin == originLive || f.Origin == originReplay) {
			written[f.SSEID+"\x00"+f.Name] = f
		}
	}
	window := in.Successor.Observation.Replay[0].Window
	var out []crashReceipt
	seen := map[string]bool{}
	for _, side := range []struct {
		conn   string
		frames []ClientFrame
	}{{"P", applicationFrames(in.Crashed.Client)}, {"S", applicationFrames(in.Successor.Client)}} {
		for _, f := range side.frames {
			row, ok := byID[receiptJournalID(f.SSEID)]
			if !ok || row.RecordID != f.RecordID || row.Op != f.Action {
				return nil, unresolvedCrash(CrashReasonReceipts, "%s receipt %s does not match an independent journal row", side.conn, f.SSEID), false
			}
			if a := in.Authorize(row); !a.Known || !a.Allowed {
				return nil, unresolvedCrash(CrashReasonReceipts, "%s receipt %s is not authorized or has unknown authorization", side.conn, f.SSEID), false
			}
			k := row.ID + "\x00" + f.Name
			if seen[k] {
				return nil, unresolvedCrash(CrashReasonReceipts, "duplicate receipt for journal row %s", row.ID), false
			}
			seen[k] = true
			if side.conn == "S" {
				w, ok := written[f.SSEID+"\x00"+f.Name]
				if !ok || w.RecordID != row.RecordID || w.Op != row.Op ||
					(w.Origin == originReplay && (w.Window != window || w.JournalID != row.ID)) {
					return nil, unresolvedCrash(CrashReasonReceipts, "successor receipt %s was not written by the successor", f.SSEID), false
				}
			}
			out = append(out, crashReceipt{row: row, topic: f.Name, conn: side.conn})
		}
	}
	return out, CrashReconstructionReport{}, true
}

func reconcileCrashCoverage(in CrashReconstructionInput, pos map[string]position, lo, hi position, receipts []crashReceipt) CrashReconstructionReport {
	got := map[string]string{}
	pCount, sCount := 0, 0
	for _, rc := range receipts {
		if p := pos[rc.row.ID]; !p.after(lo) || p.after(hi) {
			continue
		}
		got[rc.row.ID] = rc.conn
		if rc.conn == "P" {
			pCount++
		} else {
			sCount++
		}
	}
	var lines []string
	for _, row := range in.Journal {
		p := pos[row.ID]
		if !p.after(lo) || p.after(hi) {
			continue
		}
		a := in.Authorize(row)
		if !a.Known {
			return unresolvedCrash(CrashReasonReceipts, "authorization of journal row %s is unknown", row.ID)
		}
		if !a.Allowed || (a.RecordGone && row.Op != "delete") {
			continue
		}
		conn, ok := got[row.ID]
		if !ok {
			return unresolvedCrash(CrashReasonCoverage, "required journal row %s has no client receipt", row.ID)
		}
		lines = append(lines, row.ID+"|"+conn)
	}
	if len(lines) == 0 {
		return unresolvedCrash(CrashReasonNoObligation, "no required journal row in the reconstructed interval")
	}
	sort.Strings(lines)
	lines = append(lines, "lo="+lo.id, "hi="+hi.id)
	inv := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	cur := sha256.Sum256([]byte(in.Crashed.ClientCommittedCursor))
	return CrashReconstructionReport{
		Outcome: CrashReconstructionCandidate, RequiredRows: len(lines) - 2,
		CrashedReceipts: pCount, SuccessorReceipts: sCount,
		CommittedCursorSHA256: hex.EncodeToString(cur[:]), InventorySHA256: hex.EncodeToString(inv[:]),
	}
}
