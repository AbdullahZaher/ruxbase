package journeys

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/bench/soak/internal/recovery"
	"github.com/AbdullahZaher/ruxbase/bench/soak/internal/state"
)

// S7 PG17 (run 48406597262): a planned close leaves one written but
// unconfirmed trailing create after the committed cursor. The direct cursor
// successor receives only PB_CONNECT and PB_RESYNC_REQUIRED, and the deferred
// gap is then finalized as if no successor existed. These tests pin the
// separate, signed binding of that gap to the server's explicit invalidation.

const (
	pcPrincipal = "principal"
	pcTenant    = "tenant"
)

type pcFixture struct {
	rows map[string]recovery.JournalRow
	ids  []string
}

func newPCFixture() *pcFixture {
	base := time.Date(2026, 12, 9, 21, 29, 40, 0, time.UTC)
	f := &pcFixture{rows: map[string]recovery.JournalRow{}, ids: []string{"rt.r0", "rt.r1", "rt.r2", "rt.r3"}}
	for i, id := range f.ids {
		f.rows[id] = recovery.JournalRow{
			Created: base.Add(time.Duration(i) * time.Second).Format("2006-01-02 15:04:05.000000+00"),
			Xid:     fmt.Sprint(92700 + i), ID: id, CollectionID: "col", RecordID: "rec-" + id, Op: "create",
		}
	}
	return f
}

func (f *pcFixture) pos(id string) recovery.ObsJournalPosition {
	r := f.rows[id]
	return recovery.ObsJournalPosition{Created: r.Created, ID: r.ID, Xid: r.Xid}
}

func (f *pcFixture) sse(id string) string {
	ts, _ := time.Parse("2006-01-02 15:04:05.000000+00", f.rows[id].Created)
	return fmt.Sprintf("%d_j.%s", ts.UnixMilli(), id)
}

func (f *pcFixture) frame(seq int64, id string, written bool) recovery.ObsFrame {
	r := f.rows[id]
	fr := recovery.ObsFrame{Seq: seq, SSEID: f.sse(id), Name: "col/*", Origin: "live", CollectionID: "col",
		RecordID: r.RecordID, Op: "create", Enqueued: true, Written: written}
	if written {
		fr.WriteSeq = seq
	}
	return fr
}

func (f *pcFixture) client(id string) recovery.ClientFrame {
	return recovery.ClientFrame{SSEID: f.sse(id), Name: "col/*", RecordID: f.rows[id].RecordID, Action: "create"}
}

// predecessor is the planned-close connection: r1 confirmed (committed cursor),
// r2 written by the server but never confirmed by the client.
func (f *pcFixture) predecessor() recovery.ConnectionBundle {
	return recovery.ConnectionBundle{
		ClientReportedID: "server-a", ClientConnectionID: "attempt-a",
		ClientCommittedCursor: f.sse("rt.r1"),
		Observation: recovery.Observation{
			ClientID: "server-a", PrincipalID: pcPrincipal, TenantID: pcTenant, Bound: true, BindCount: 1, Closed: true,
			BindJournal: f.pos("rt.r0"), JournalAtClose: f.pos("rt.r2"),
			Frames: []recovery.ObsFrame{
				{Seq: 1, SSEID: "cid-a", Name: "PB_CONNECT", Origin: "control", Enqueued: true, Written: true, WriteSeq: 1},
				f.frame(2, "rt.r1", true), f.frame(3, "rt.r2", true),
			},
		},
		Client:     []recovery.ClientFrame{{SSEID: "cid-a", Name: "PB_CONNECT"}, f.client("rt.r1")},
		Generation: 0, PlannedClose: true,
	}
}

func (f *pcFixture) successor(pred recovery.ConnectionBundle) *formalCapture {
	return &formalCapture{
		clientID: "server-b", usedCursor: true, requestedCursor: pred.ClientCommittedCursor, resync: true,
		frames: []recovery.ClientFrame{{SSEID: "cid-b", Name: "PB_CONNECT"}, {Name: "PB_RESYNC_REQUIRED"}},
	}
}

type pcSource struct {
	SSEEvidenceSource
	rows      []recovery.JournalRow
	forbidden map[string]bool
}

func (s *pcSource) Journal(_ context.Context, _ string, _, _ recovery.ObsJournalPosition) ([]recovery.JournalRow, func(recovery.JournalRow) recovery.Authz, error) {
	return s.rows, func(r recovery.JournalRow) recovery.Authz {
		return recovery.Authz{Known: true, Allowed: !s.forbidden[r.ID]}
	}, nil
}

type pcRun struct {
	events []state.SSERecoveryEvidenceEvent
	st     *formalSubscriberState
}

func (r *pcRun) byType(typ string) []state.SSERecoveryEvidenceEvent {
	var out []state.SSERecoveryEvidenceEvent
	for _, e := range r.events {
		if e.EventType == typ {
			out = append(out, e)
		}
	}
	return out
}

// runPlannedCloseResync places the predecessor where formalConnectionEnded
// leaves a deferred planned close, then ends the direct successor.
func runPlannedCloseResync(t *testing.T, mutate func(f *pcFixture, pred *recovery.ConnectionBundle, fc *formalCapture, user *SyntheticUser, src *pcSource, gen *uint64)) *pcRun {
	t.Helper()
	f := newPCFixture()
	pred := f.predecessor()
	fc := f.successor(pred)
	user := SyntheticUser{UserID: pcPrincipal, TenantID: pcTenant}
	src := &pcSource{rows: []recovery.JournalRow{f.rows["rt.r0"], f.rows["rt.r1"], f.rows["rt.r2"]}, forbidden: map[string]bool{}}
	gen := uint64(1)
	if mutate != nil {
		mutate(f, &pred, fc, &user, src, &gen)
	}
	run := &pcRun{st: &formalSubscriberState{prev: &pred, deferred: true}}
	pool := &SSEPool{formalSource: src, evidenceRecorder: func(e state.SSERecoveryEvidenceEvent) error {
		run.events = append(run.events, e)
		return nil
	}}
	run.st.prevEvent = pool.formalBaseEvent(0, user, pred.ClientConnectionID, pred.Generation)
	pool.formalConnectionEnded(0, user, "attempt-b", gen, true, fc, run.st)
	return run
}

// RED before the correction: the gap was signed without any binding to the
// successor's explicit invalidation, so it was indistinguishable from a
// terminal gap with no successor at all.
func TestPlannedCloseResyncBindsCloseGapToInvalidation(t *testing.T) {
	run := runPlannedCloseResync(t, nil)
	replays := run.byType(state.SSERecoveryEvidenceReplayReconciled)
	links := run.byType(state.SSERecoveryEvidenceHistoryInvalidated)
	if len(replays) != 1 || len(links) != 1 {
		t.Fatalf("expected one preserved gap report and one invalidation link, got %d and %d: %+v", len(replays), len(links), run.events)
	}
	gap, link := replays[0], links[0]
	// The original negative historical outcome is preserved unchanged.
	if gap.ConnectionID != "attempt-a" || gap.Generation != 0 || gap.Outcome != recovery.VerdictGap ||
		gap.UnexplainedMissing != 1 || gap.ConnectionCloseGaps != 1 || gap.ConnectionCloseGapsResolved != 0 {
		t.Fatalf("historical gap report was altered: %+v", gap)
	}
	if gap.HistoryCursorSHA256 == "" || gap.HistoryGapSHA256 == "" {
		t.Fatalf("gap report does not bind the committed cursor and the unresolved gap: %+v", gap)
	}
	if link.ConnectionID != "attempt-b" || link.Generation != 1 || link.Outcome != "unresolved" ||
		link.HistoryPredecessor != "attempt-a" || link.HistoryCursorSHA256 != gap.HistoryCursorSHA256 ||
		link.HistoryGapSHA256 != gap.HistoryGapSHA256 || link.PrincipalID != pcPrincipal || link.TenantID != pcTenant ||
		link.InventorySHA256 != "" || link.UnexplainedMissing != 0 || link.ConnectionCloseGaps != 0 {
		t.Fatalf("invalidation link does not bind the exact predecessor, successor, scope and generation: %+v", link)
	}
	if run.st.recoveryGen != 1 || run.st.prev != nil {
		t.Fatal("explicit resync must leave the generation pending for an independent state boundary")
	}
}

func TestPlannedCloseResyncLinkRejectsNonmatchingHandoff(t *testing.T) {
	type mut = func(f *pcFixture, pred *recovery.ConnectionBundle, fc *formalCapture, user *SyntheticUser, src *pcSource, gen *uint64)
	cases := map[string]mut{
		"unplanned close": func(_ *pcFixture, p *recovery.ConnectionBundle, _ *formalCapture, _ *SyntheticUser, _ *pcSource, _ *uint64) {
			p.PlannedClose = false
		},
		"wrong cursor": func(f *pcFixture, _ *recovery.ConnectionBundle, fc *formalCapture, _ *SyntheticUser, _ *pcSource, _ *uint64) {
			fc.requestedCursor = f.sse("rt.r0")
		},
		"no cursor": func(_ *pcFixture, _ *recovery.ConnectionBundle, fc *formalCapture, _ *SyntheticUser, _ *pcSource, _ *uint64) {
			fc.usedCursor, fc.requestedCursor = false, ""
		},
		"same server client": func(_ *pcFixture, _ *recovery.ConnectionBundle, fc *formalCapture, _ *SyntheticUser, _ *pcSource, _ *uint64) {
			fc.clientID = "server-a"
		},
		"successor committed": func(f *pcFixture, _ *recovery.ConnectionBundle, fc *formalCapture, _ *SyntheticUser, _ *pcSource, _ *uint64) {
			fc.committedCursor = f.sse("rt.r3")
		},
		"successor application frame": func(f *pcFixture, _ *recovery.ConnectionBundle, fc *formalCapture, _ *SyntheticUser, _ *pcSource, _ *uint64) {
			fc.frames = append(fc.frames, f.client("rt.r2"))
		},
		"repeated control": func(_ *pcFixture, _ *recovery.ConnectionBundle, fc *formalCapture, _ *SyntheticUser, _ *pcSource, _ *uint64) {
			fc.frames = append(fc.frames, recovery.ClientFrame{Name: "PB_RESYNC_REQUIRED"})
		},
		"successor truncated": func(_ *pcFixture, _ *recovery.ConnectionBundle, fc *formalCapture, _ *SyntheticUser, _ *pcSource, _ *uint64) {
			fc.truncated = true
		},
		"predecessor truncated": func(_ *pcFixture, p *recovery.ConnectionBundle, _ *formalCapture, _ *SyntheticUser, _ *pcSource, _ *uint64) {
			p.Observation.Truncated = true
		},
		"predecessor not closed": func(_ *pcFixture, p *recovery.ConnectionBundle, _ *formalCapture, _ *SyntheticUser, _ *pcSource, _ *uint64) {
			p.Observation.Closed = false
		},
		"generation skipped": func(_ *pcFixture, _ *recovery.ConnectionBundle, _ *formalCapture, _ *SyntheticUser, _ *pcSource, g *uint64) {
			*g = 2
		},
		"wrong principal": func(_ *pcFixture, _ *recovery.ConnectionBundle, _ *formalCapture, u *SyntheticUser, _ *pcSource, _ *uint64) {
			u.UserID = "other-principal"
		},
		"wrong tenant": func(_ *pcFixture, _ *recovery.ConnectionBundle, _ *formalCapture, u *SyntheticUser, _ *pcSource, _ *uint64) {
			u.TenantID = "other-tenant"
		},
		"committed cursor is not the last receipt": func(f *pcFixture, p *recovery.ConnectionBundle, fc *formalCapture, _ *SyntheticUser, _ *pcSource, _ *uint64) {
			p.ClientCommittedCursor = f.sse("rt.r0")
			fc.requestedCursor = p.ClientCommittedCursor
		},
		// A genuinely missing authorized event that is not a trailing close gap.
		"genuine missing event": func(f *pcFixture, p *recovery.ConnectionBundle, _ *formalCapture, _ *SyntheticUser, _ *pcSource, _ *uint64) {
			p.Observation.Frames = []recovery.ObsFrame{p.Observation.Frames[0], f.frame(3, "rt.r2", true)}
			p.Client = []recovery.ClientFrame{p.Client[0]}
			p.ClientCommittedCursor = ""
		},
		"unauthorized trailing row": func(_ *pcFixture, _ *recovery.ConnectionBundle, _ *formalCapture, _ *SyntheticUser, s *pcSource, _ *uint64) {
			s.forbidden["rt.r2"] = true
		},
	}
	for name, m := range cases {
		t.Run(name, func(t *testing.T) {
			run := runPlannedCloseResync(t, m)
			if links := run.byType(state.SSERecoveryEvidenceHistoryInvalidated); len(links) != 0 {
				t.Fatalf("nonmatching handoff produced an invalidation link: %+v", links)
			}
			for _, e := range run.byType(state.SSERecoveryEvidenceReplayReconciled) {
				if e.HistoryGapSHA256 != "" || (e.HistoryCursorSHA256 != "" && e.Outcome != recovery.VerdictAmbiguous) {
					t.Fatalf("nonmatching handoff marked the gap report as invalidated: %+v", e)
				}
			}
		})
	}
}

// A planned close whose stream was completely confirmed needs no replay report and no link.
func TestPlannedCloseResyncCompleteDeliveryHasNoGapOrLink(t *testing.T) {
	run := runPlannedCloseResync(t, func(f *pcFixture, p *recovery.ConnectionBundle, _ *formalCapture, _ *SyntheticUser, _ *pcSource, _ *uint64) {
		p.Client = append(p.Client, f.client("rt.r2"))
		p.ClientCommittedCursor = f.sse("rt.r2")
	})
	if len(run.byType(state.SSERecoveryEvidenceReplayReconciled)) != 0 || len(run.byType(state.SSERecoveryEvidenceHistoryInvalidated)) != 0 {
		t.Fatalf("complete planned-close delivery produced a gap or a link: %+v", run.events)
	}
}

// A terminal planned close with no successor stays an unresolved connection-close gap.
func TestPlannedCloseTerminalGapWithoutSuccessorIsNotInvalidated(t *testing.T) {
	f := newPCFixture()
	pred := f.predecessor()
	src := &pcSource{rows: []recovery.JournalRow{f.rows["rt.r0"], f.rows["rt.r1"], f.rows["rt.r2"]}}
	var events []state.SSERecoveryEvidenceEvent
	pool := &SSEPool{formalSource: src, evidenceRecorder: func(e state.SSERecoveryEvidenceEvent) error {
		events = append(events, e)
		return nil
	}}
	user := SyntheticUser{UserID: pcPrincipal, TenantID: pcTenant}
	st := &formalSubscriberState{prev: &pred, deferred: true, prevEvent: pool.formalBaseEvent(0, user, pred.ClientConnectionID, 0)}
	pool.resetFormalScope(0, st)
	if len(events) != 1 || events[0].Outcome != recovery.VerdictGap || events[0].ConnectionCloseGaps != 1 ||
		events[0].HistoryCursorSHA256 != "" || events[0].HistoryGapSHA256 != "" {
		t.Fatalf("terminal gap without a successor must stay an unbound negative report: %+v", events)
	}
}

// A resync successor after a non-deferred (already settled) predecessor is not linked.
func TestPlannedCloseResyncWithoutDeferredPredecessorHasNoLink(t *testing.T) {
	f := newPCFixture()
	pred := f.predecessor()
	src := &pcSource{rows: []recovery.JournalRow{f.rows["rt.r0"], f.rows["rt.r1"], f.rows["rt.r2"]}}
	var events []state.SSERecoveryEvidenceEvent
	pool := &SSEPool{formalSource: src, evidenceRecorder: func(e state.SSERecoveryEvidenceEvent) error {
		events = append(events, e)
		return nil
	}}
	user := SyntheticUser{UserID: pcPrincipal, TenantID: pcTenant}
	st := &formalSubscriberState{prev: &pred, deferred: false}
	pool.formalConnectionEnded(0, user, "attempt-b", 1, true, f.successor(pred), st)
	if len(events) != 0 {
		t.Fatalf("a settled predecessor must not be re-reported or linked: %+v", events)
	}
}

// The signed link is accompanied by a diagnostic dump of the exact pair so
// the hosted comparator can verify the handoff against the independent
// archive instead of accepting the producer's own claim.
func TestPlannedCloseResyncDumpsPairForIndependentAdjudication(t *testing.T) {
	old := FormalDumpDir
	FormalDumpDir = t.TempDir()
	t.Cleanup(func() { FormalDumpDir = old })
	run := runPlannedCloseResync(t, nil)
	if len(run.byType(state.SSERecoveryEvidenceHistoryInvalidated)) != 1 {
		t.Fatal("fixture must sign one planned-close link")
	}
	raw, err := os.ReadFile(filepath.Join(FormalDumpDir, "chain-subscriber-0-attempt-b-planned-close-resync-successor.json"))
	if err != nil {
		t.Fatalf("planned-close pair was not dumped: %v", err)
	}
	var dump struct {
		Connections []recovery.ConnectionBundle `json:"connections"`
		Journal     []json.RawMessage           `json:"journal"`
	}
	if err := json.Unmarshal(raw, &dump); err != nil {
		t.Fatal(err)
	}
	if len(dump.Connections) != 2 || len(dump.Journal) == 0 {
		t.Fatalf("dump must hold the pair and the independent journal facts: %s", raw)
	}
	if out := os.Getenv("R03_PLANNED_CLOSE_OUT"); out != "" {
		link, _ := json.Marshal(run.byType(state.SSERecoveryEvidenceHistoryInvalidated)[0])
		if os.WriteFile(filepath.Join(out, "chain-subscriber-0-attempt-b-planned-close-resync-successor.json"), raw, 0o600) != nil ||
			os.WriteFile(filepath.Join(out, "signed-link.json"), link, 0o600) != nil {
			t.Fatal("cannot write controlled fixture")
		}
	}
	p, s := dump.Connections[0], dump.Connections[1]
	if p.ClientConnectionID != "attempt-a" || !p.PlannedClose || s.ClientConnectionID != "attempt-b" || s.ClientReportedID != "server-b" ||
		s.Generation != 1 || s.ClientRequestedCursor != p.ClientCommittedCursor || len(s.Client) != 2 || s.Client[1].Name != "PB_RESYNC_REQUIRED" {
		t.Fatalf("dumped pair does not match the signed handoff: %+v / %+v", p, s)
	}
}

// No link, no dump: a terminal gap without a control-only successor is not
// presented for state-recovery adjudication.
func TestPlannedCloseWithoutLinkDumpsNoPair(t *testing.T) {
	old := FormalDumpDir
	FormalDumpDir = t.TempDir()
	t.Cleanup(func() { FormalDumpDir = old })
	runPlannedCloseResync(t, func(_ *pcFixture, _ *recovery.ConnectionBundle, fc *formalCapture, _ *SyntheticUser, _ *pcSource, _ *uint64) {
		fc.frames = append(fc.frames, recovery.ClientFrame{SSEID: "x", Name: "col/*"})
	})
	matches, _ := filepath.Glob(filepath.Join(FormalDumpDir, "*planned-close-resync-successor.json"))
	if len(matches) != 0 {
		t.Fatalf("unlinked planned close was dumped as a handoff: %v", matches)
	}
}
