package apis

// ruxbase: qualification-only realtime delivery observer.
//
// It records, per realtime connection, the authoritative server-side facts needed to
// reconcile replay and live delivery with an independent expected inventory and with
// the stream a client actually parsed: the authenticated binding, the journal position
// at subscription bind, every replay window decision and candidate disposition, and
// every frame enqueued and then written+flushed to the SSE response.
//
// It does not change the SSE wire format. It is disabled unless
// BindRealtimeQualificationObserver is called for an app, holds bounded state, and
// exposes observations only through a superuser-only route. A flushed frame proves the
// server wrote it, never that a client received it.

import (
	"errors"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tools/hook"
	"github.com/AbdullahZaher/ruxbase/tools/router"
	"github.com/AbdullahZaher/ruxbase/tools/security"
	"github.com/AbdullahZaher/ruxbase/tools/subscriptions"
)

const (
	RealtimeObservationVersion = 1

	RealtimeOriginLive    = "live"
	RealtimeOriginReplay  = "replay"
	RealtimeOriginControl = "control"
	RealtimeOriginUnknown = "untagged"

	// Replay candidate dispositions.
	RealtimeDispositionSent           = "sent"
	RealtimeDispositionSkippedRecord  = "skipped_no_record"
	RealtimeDispositionSkippedAuth    = "skipped_unauthorized"
	RealtimeDispositionSkippedColl    = "skipped_collection"
	RealtimeDispositionSkippedSelf    = "skipped_already_sent"
	RealtimeDispositionOverlap        = "skipped_overlap"
	RealtimeDispositionResyncRequired = "resync_required"
	RealtimeDispositionPending        = "pending"

	defaultObserverMaxConnections = 64
	defaultObserverMaxFrames      = 4096
)

// RealtimeObserverConfig bounds the observer. Zero values select the defaults.
type RealtimeObserverConfig struct {
	MaxConnections         int
	MaxFramesPerConnection int
	// ArchiveDirectory is an explicit qualification-only opt-in. The caller
	// owns the private external directory and must preserve the archive.
	// Empty means the existing memory-only observer; stock server unchanged.
	ArchiveDirectory string
}

// RealtimeJournalPosition is a position in the legacy _realtime_events journal.
type RealtimeJournalPosition struct {
	Created string `json:"created"` // timestamptz rendered by PostgreSQL, microsecond precision
	ID      string `json:"id"`
	Xid     string `json:"xid,omitempty"` // commit fence of the inserting transaction (decimal xid8)
	Empty   bool   `json:"empty,omitempty"`
}

// RealtimeReplayCandidate is one journal row considered by a replay window.
type RealtimeReplayCandidate struct {
	JournalID    string `json:"journalId"`
	CollectionID string `json:"collectionId"`
	RecordID     string `json:"recordId"`
	Op           string `json:"op"`
	Disposition  string `json:"disposition"`
}

// RealtimeReplayWindow is the server decision for one replay attempt.
type RealtimeReplayWindow struct {
	Window     string                    `json:"window"`
	Cursor     string                    `json:"cursor"`
	Decision   string                    `json:"decision"` // complete, resync:<code>, no_subscriptions, pending
	Candidates []RealtimeReplayCandidate `json:"candidates"`
}

// RealtimeFrame is one message observed between producer and SSE writer.
type RealtimeFrame struct {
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
	Written      bool   `json:"written"` // WriteSSE and Flush both succeeded
	// WriteSeq is the order in which the single SSE writer flushed the frame. It can differ from
	// Seq (producer attempt order) because concurrent producers enqueue in a different order.
	WriteSeq   int64 `json:"writeSeq,omitempty"`
	WriteError bool  `json:"writeError,omitempty"`
}

// RealtimeConnectionObservation is the exported per-connection record.
type RealtimeConnectionObservation struct {
	Version        int                     `json:"version"`
	ClientID       string                  `json:"clientId"`
	PrincipalID    string                  `json:"principalId,omitempty"`
	PrincipalColl  string                  `json:"principalCollection,omitempty"`
	TenantID       string                  `json:"tenantId,omitempty"`
	Subscriptions  []string                `json:"subscriptions,omitempty"`
	Bound          bool                    `json:"bound"`
	BindCount      int                     `json:"bindCount"`
	BindJournal    RealtimeJournalPosition `json:"bindJournal"`
	Replay         []RealtimeReplayWindow  `json:"replay"`
	Frames         []RealtimeFrame         `json:"frames"`
	Closed         bool                    `json:"closed"`
	Truncated      bool                    `json:"truncated"`
	JournalAtClose RealtimeJournalPosition `json:"journalAtClose"`
}

type observedConnection struct {
	obs       RealtimeConnectionObservation
	nextSeq   int64
	nextWrite int64
	closedAt  time.Time
	leftSet   bool
	leftPos   RealtimeJournalPosition
}

// RealtimeObserver collects qualification observations for one app.
type RealtimeObserver struct {
	app   core.App
	cfg   RealtimeObserverConfig
	mu    sync.Mutex
	conns map[string]*observedConnection
	order []string
	// Dropped counts connections evicted before being read; a nonzero value means
	// the observer cannot support completeness for the evicted connections.
	dropped atomic.Int64
	archive *realtimeObserverArchive
}

var (
	realtimeObserverCount atomic.Int32
	// keyed by the subscriptions broker: transaction-scoped app clones share it, the app value differs
	realtimeObservers sync.Map // *subscriptions.Broker -> *RealtimeObserver
)

func realtimeObserverFor(app core.App) *RealtimeObserver {
	if realtimeObserverCount.Load() == 0 {
		return nil
	}
	if v, ok := realtimeObservers.Load(app.SubscriptionsBroker()); ok {
		return v.(*RealtimeObserver)
	}
	return nil
}

// BindRealtimeQualificationObserver enables the observer for app and, when r is not
// nil, registers GET /api/realtime/qualification/connections/{clientId} (superuser
// only). The stock server binds it only when explicitly enabled for qualification.
func BindRealtimeQualificationObserver(app core.App, r *router.Router[*core.RequestEvent], cfg RealtimeObserverConfig) (*RealtimeObserver, error) {
	if app == nil {
		return nil, errors.New("missing app")
	}
	if cfg.MaxConnections <= 0 {
		cfg.MaxConnections = defaultObserverMaxConnections
	}
	if cfg.MaxFramesPerConnection <= 0 {
		cfg.MaxFramesPerConnection = defaultObserverMaxFrames
	}
	o := &RealtimeObserver{app: app, cfg: cfg, conns: make(map[string]*observedConnection)}
	if cfg.ArchiveDirectory != "" {
		archive, err := openRealtimeObserverArchive(cfg.ArchiveDirectory, realtimeArchiveMaxBytes)
		if err != nil {
			return nil, err
		}
		o.archive = archive
	}
	if _, loaded := realtimeObservers.LoadOrStore(app.SubscriptionsBroker(), o); loaded {
		if o.archive != nil {
			_ = o.archive.close()
		}
		return nil, errors.New("realtime qualification observer already bound")
	}
	realtimeObserverCount.Add(1)

	const handlerID = "ruxbaseRealtimeQualificationObserver"
	app.OnRealtimeMessageSend().Bind(&hook.Handler[*core.RealtimeMessageEvent]{
		Id:       handlerID,
		Priority: 1000, // outermost: Next() returns after WriteSSE and Flush
		Func: func(e *core.RealtimeMessageEvent) error {
			o.archiveWriteIntent(e.Client.Id(), e.Message)
			err := e.Next()
			o.written(e.Client.Id(), e.Message, err)
			return err
		},
	})
	app.OnRealtimeConnectRequest().Bind(&hook.Handler[*core.RealtimeConnectRequestEvent]{
		Id:       handlerID,
		Priority: 1000,
		Func: func(e *core.RealtimeConnectRequestEvent) error {
			err := e.Next()
			o.closed(e.Client.Id())
			return err
		},
	})

	app.SubscriptionsBroker().SetUnregisterHook(o.leaving)

	if r != nil {
		r.GET("/api/realtime/qualification/connections/{clientId}", func(e *core.RequestEvent) error {
			e.Response.Header().Set("Cache-Control", "no-store")
			id := e.Request.PathValue("clientId")
			obs, ok := o.Observation(id, e.Request.URL.Query().Get("release") == "true")
			if !ok {
				return e.NotFoundError("Unknown or evicted connection.", nil)
			}
			return e.JSON(http.StatusOK, obs)
		}).Bind(RequireSuperuserAuth())
	}
	return o, nil
}

// Unbind disables the observer and removes its hooks (used by tests and shutdown).
func (o *RealtimeObserver) Unbind() {
	if _, loaded := realtimeObservers.LoadAndDelete(o.app.SubscriptionsBroker()); loaded {
		realtimeObserverCount.Add(-1)
	}
	o.app.SubscriptionsBroker().SetUnregisterHook(nil)
	o.app.OnRealtimeMessageSend().Unbind("ruxbaseRealtimeQualificationObserver")
	o.app.OnRealtimeConnectRequest().Unbind("ruxbaseRealtimeQualificationObserver")
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.archive != nil {
		_ = o.archive.close()
	}
}

// archiveLocked is called under o.mu. Any append failure permanently prevents
// the observer from giving complete evidence, but never changes the API result.
func (o *RealtimeObserver) archiveLocked(kind, clientID string, data any) {
	if o.archive != nil {
		_ = o.archive.append(kind, clientID, data)
	}
}

// Archive control/untagged write intent too; no payload or auth token is stored.
// For tagged messages the queue attempt already recorded producer intent.
func (o *RealtimeObserver) archiveWriteIntent(clientID string, msg *subscriptions.Message) {
	if o.archive == nil || msg == nil {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if msg.Provenance != nil && msg.Provenance.Seq > 0 {
		o.archiveLocked("write_intent", clientID, msg.Provenance.Seq)
		return
	}
	c := o.connLocked(clientID)
	o.archiveLocked("untagged_write_intent", clientID, c.observedTopic(msg.Name))
}

// Dropped returns the number of connections evicted before they were read.
func (o *RealtimeObserver) Dropped() int64 { return o.dropped.Load() }

// Observation returns a deep copy of a connection's observation, optionally releasing it.
func (o *RealtimeObserver) Observation(clientID string, release bool) (RealtimeConnectionObservation, bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	c := o.conns[clientID]
	if c == nil {
		return RealtimeConnectionObservation{}, false
	}
	out := c.obs
	out.Replay = make([]RealtimeReplayWindow, len(c.obs.Replay))
	for i, w := range c.obs.Replay {
		w.Candidates = append([]RealtimeReplayCandidate(nil), w.Candidates...)
		out.Replay[i] = w
	}
	out.Frames = append([]RealtimeFrame(nil), c.obs.Frames...)
	out.Subscriptions = append([]string(nil), c.obs.Subscriptions...)
	if release {
		o.archiveLocked("release", clientID, nil)
		o.removeLocked(clientID)
	}
	if o.archive != nil && o.archive.failed != nil {
		out.Truncated = true
	}
	return out, true
}

func (o *RealtimeObserver) removeLocked(clientID string) {
	delete(o.conns, clientID)
	for i, id := range o.order {
		if id == clientID {
			o.order = append(o.order[:i], o.order[i+1:]...)
			break
		}
	}
}

func (o *RealtimeObserver) connLocked(clientID string) *observedConnection {
	if c := o.conns[clientID]; c != nil {
		return c
	}
	if len(o.conns) >= o.cfg.MaxConnections {
		evict := ""
		for _, id := range o.order { // prefer the oldest closed connection
			if o.conns[id].obs.Closed {
				evict = id
				break
			}
		}
		if evict == "" && len(o.order) > 0 {
			evict = o.order[0]
		}
		if evict != "" {
			o.archiveLocked("evict", evict, nil)
			o.removeLocked(evict)
			o.dropped.Add(1)
		}
	}
	c := &observedConnection{obs: RealtimeConnectionObservation{
		Version: RealtimeObservationVersion, ClientID: clientID,
		Replay: []RealtimeReplayWindow{}, Frames: []RealtimeFrame{},
	}}
	o.conns[clientID] = c
	o.order = append(o.order, clientID)
	return c
}

// journalPosition is the position the node has released live (hooks source), so
// rows after it are still owed to a connection and rows before it are not. It
// falls back to the greatest resolved row in commit-safe order.
func (o *RealtimeObserver) journalPosition() RealtimeJournalPosition {
	if f := realtimeFrontierFor(o.app); f != nil && !realtimeFromReplication(o.app) {
		if pos := f.releasedPosition(); !pos.Empty {
			return pos
		}
	}
	var row struct {
		Created string `db:"created"`
		ID      string `db:"id"`
		Xid     string `db:"xid"`
	}
	horizon, err := realtimeJournalHorizon(o.app.ConcurrentDB())
	if err == nil {
		err = o.app.ConcurrentDB().NewQuery(
			"SELECT created::text AS created, id, commit_xid::text AS xid FROM " + realtimeEventsTable +
				" WHERE commit_xid < {:horizon}::text::xid8" +
				` ORDER BY commit_xid DESC, created DESC, id COLLATE "C" DESC LIMIT 1`).Bind(map[string]any{"horizon": horizon}).One(&row)
	}
	if err != nil {
		return RealtimeJournalPosition{Empty: true}
	}
	return RealtimeJournalPosition{Created: row.Created, ID: row.ID, Xid: row.Xid}
}

// bound records the authenticated binding after subscriptions are registered. The
// journal position is read after registration, so a baseline read that is causally
// issued after the bind response covers every state change at or before it.
func (o *RealtimeObserver) bound(client subscriptions.Client, auth *core.Record, tenant string, subs []string) {
	pos := o.journalPosition()
	if g, _ := client.Get(realtimeClientGateKey).(*realtimeGate); g != nil && g.fenceReady {
		// A replaying connection is bound at the replay fence: it covers every row
		// up to it and the gate delivers every later row live after the replay.
		pos = g.fencePos
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	c := o.connLocked(client.Id())
	c.obs.Bound = true
	c.obs.BindCount++
	c.obs.BindJournal = pos
	c.obs.TenantID = tenant
	c.obs.Subscriptions = make([]string, 0, len(subs))
	for _, sub := range subs {
		c.obs.Subscriptions = append(c.obs.Subscriptions, c.observedTopic(sub))
	}
	if auth != nil {
		c.obs.PrincipalID = auth.Id
		if auth.Collection() != nil {
			c.obs.PrincipalColl = auth.Collection().Name
		}
	}
	if o.archive != nil {
		// Only binding metadata, not the accumulated frames or replay history.
		binding := c.obs
		binding.Frames, binding.Replay = nil, nil
		o.archiveLocked("bind", client.Id(), binding)
	}
}

// Subscription options can include credentials. Redacted bindings cannot prove
// the exact authorized projection, so they cannot receive qualification credit.
func (c *observedConnection) observedTopic(name string) string {
	topic, _, redacted := strings.Cut(name, "?")
	c.obs.Truncated = c.obs.Truncated || redacted
	return topic
}

// queueAttempt tags the message before it can become visible to the writer.
func (o *RealtimeObserver) queueAttempt(clientID string, msg *subscriptions.Message) int64 {
	o.mu.Lock()
	defer o.mu.Unlock()
	c := o.connLocked(clientID)
	if len(c.obs.Frames) >= o.cfg.MaxFramesPerConnection {
		c.obs.Truncated = true
		o.archiveLocked("truncated", clientID, nil)
		return 0
	}
	c.nextSeq++
	p := msg.Provenance
	p.Seq = c.nextSeq
	c.obs.Frames = append(c.obs.Frames, RealtimeFrame{
		Seq: p.Seq, SSEID: msg.Id, Name: c.observedTopic(msg.Name), Origin: p.Origin, Window: p.Window, JournalID: p.JournalID,
		CollectionID: p.CollectionID, RecordID: p.RecordID, Op: p.Op,
	})
	o.archiveLocked("queue_intent", clientID, c.obs.Frames[len(c.obs.Frames)-1])
	return p.Seq
}

func (o *RealtimeObserver) admitted(clientID string, seq int64) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if c := o.conns[clientID]; c != nil && seq > 0 && seq <= int64(len(c.obs.Frames)) {
		c.obs.Frames[seq-1].Enqueued = true
		o.archiveLocked("admitted", clientID, seq)
	}
}

// written runs after the SSE writer attempted a message.
func (o *RealtimeObserver) written(clientID string, msg *subscriptions.Message, err error) {
	if msg == nil {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	c := o.connLocked(clientID)
	if p := msg.Provenance; p != nil && p.Seq > 0 {
		if i := int(p.Seq) - 1; i < len(c.obs.Frames) && c.obs.Frames[i].Seq == p.Seq {
			c.obs.Frames[i].Enqueued = true // The writer can run before the producer records admission.
			c.obs.Frames[i].Written, c.obs.Frames[i].WriteError = err == nil, err != nil
			if err == nil {
				c.nextWrite++
				c.obs.Frames[i].WriteSeq = c.nextWrite
			}
			o.archiveLocked("write_result", clientID, c.obs.Frames[i])
			return
		}
	}
	// Untagged frames (PB_CONNECT, resync controls, anything unexpected) are recorded at
	// the writer so the written sequence is complete; the reconciler classifies them.
	if len(c.obs.Frames) >= o.cfg.MaxFramesPerConnection {
		c.obs.Truncated = true
		o.archiveLocked("truncated", clientID, nil)
		return
	}
	origin := RealtimeOriginUnknown
	if msg.Name == "PB_CONNECT" || msg.Name == "PB_RESYNC_REQUIRED" {
		origin = RealtimeOriginControl
	}
	sseID := msg.Id
	if sseID == "" {
		sseID = clientID // mirrors Message.WriteSSE, which falls back to the client id
	}
	c.nextSeq++
	fr := RealtimeFrame{Seq: c.nextSeq, SSEID: sseID, Name: c.observedTopic(msg.Name), Origin: origin, Written: err == nil, WriteError: err != nil}
	if err == nil {
		c.nextWrite++
		fr.WriteSeq = c.nextWrite
	}
	c.obs.Frames = append(c.obs.Frames, fr)
	o.archiveLocked("write_result", clientID, fr)
}

// leaving records the delivery boundary of a connection right before it stops receiving: rows the
// node released after this point were not owed to it.
func (o *RealtimeObserver) leaving(clientID string) {
	pos := o.journalPosition()
	o.mu.Lock()
	defer o.mu.Unlock()
	if c := o.conns[clientID]; c != nil && !c.leftSet {
		c.leftPos, c.leftSet = pos, true
		o.archiveLocked("leaving", clientID, pos)
	}
}

func (o *RealtimeObserver) closed(clientID string) {
	pos := o.journalPosition()
	o.mu.Lock()
	defer o.mu.Unlock()
	if c := o.conns[clientID]; c != nil {
		if c.leftSet {
			pos = c.leftPos
		}
		c.obs.Closed = true
		c.obs.JournalAtClose = pos
		c.closedAt = time.Now()
		o.archiveLocked("closed", clientID, pos)
	}
}

// replayWindowObserver is the nil-safe handle used by realtimeReplayCursorForClient.
type replayWindowObserver struct {
	o        *RealtimeObserver
	clientID string
	window   string
	index    int
}

func (o *RealtimeObserver) replayStart(clientID, cursor string) *replayWindowObserver {
	o.mu.Lock()
	defer o.mu.Unlock()
	c := o.connLocked(clientID)
	w := RealtimeReplayWindow{
		Window: security.RandomString(16), Cursor: cursor, Decision: "pending", Candidates: []RealtimeReplayCandidate{},
	}
	c.obs.Replay = append(c.obs.Replay, w)
	if o.archive != nil {
		// The supplied cursor can contain arbitrary input. Persist only the
		// expected journal/legacy token alphabet, never arbitrary text.
		if len(cursor) > 256 || strings.IndexFunc(cursor, func(r rune) bool {
			return !(r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r == '_' || r == '.' || r == '-')
		}) >= 0 {
			c.obs.Truncated = true
			o.archiveLocked("truncated", clientID, nil)
		} else {
			o.archiveLocked("replay_start", clientID, w)
		}
	}
	return &replayWindowObserver{o: o, clientID: clientID, window: w.Window, index: len(c.obs.Replay) - 1}
}

func (w *replayWindowObserver) update(fn func(*RealtimeReplayWindow)) {
	if w == nil {
		return
	}
	w.o.mu.Lock()
	defer w.o.mu.Unlock()
	if c := w.o.conns[w.clientID]; c != nil && w.index < len(c.obs.Replay) && c.obs.Replay[w.index].Window == w.window {
		fn(&c.obs.Replay[w.index])
	}
}

// decide records the terminal decision of the window (first decision wins).
func (w *replayWindowObserver) decide(decision string) {
	w.update(func(r *RealtimeReplayWindow) {
		if r.Decision == "pending" {
			r.Decision = decision
			w.o.archiveLocked("replay_decision", w.clientID, struct{ Window, Decision string }{w.window, decision})
		}
	})
}

func (w *replayWindowObserver) candidates(events []realtimeReplayStoredEvent) {
	w.update(func(r *RealtimeReplayWindow) {
		for _, ev := range events {
			r.Candidates = append(r.Candidates, RealtimeReplayCandidate{
				JournalID: ev.Id, CollectionID: ev.CollectionId, RecordID: ev.RecordId, Op: ev.Op,
				Disposition: RealtimeDispositionPending,
			})
			if w.o.archive != nil {
				w.o.archiveLocked("replay_candidate", w.clientID, struct {
					Window    string
					Candidate RealtimeReplayCandidate
				}{w.window, r.Candidates[len(r.Candidates)-1]})
			}
		}
	})
}

// disposition sets the disposition of the first still-pending candidate for ev.
func (w *replayWindowObserver) disposition(journalID, disposition string) {
	w.update(func(r *RealtimeReplayWindow) {
		for i := range r.Candidates {
			if r.Candidates[i].JournalID == journalID && r.Candidates[i].Disposition == RealtimeDispositionPending {
				r.Candidates[i].Disposition = disposition
				w.o.archiveLocked("replay_disposition", w.clientID, struct{ Window, JournalID, Disposition string }{w.window, journalID, disposition})
				return
			}
		}
	})
}

// sent records a sent frame for ev (a candidate stays "sent" once any subscription matched).
func (w *replayWindowObserver) sent(journalID string) {
	w.update(func(r *RealtimeReplayWindow) {
		for i := range r.Candidates {
			if r.Candidates[i].JournalID == journalID && (r.Candidates[i].Disposition == RealtimeDispositionPending || r.Candidates[i].Disposition == RealtimeDispositionOverlap) {
				r.Candidates[i].Disposition = RealtimeDispositionSent
				w.o.archiveLocked("replay_disposition", w.clientID, struct{ Window, JournalID, Disposition string }{w.window, journalID, RealtimeDispositionSent})
				return
			}
		}
	})
}

// finish converts still-pending candidates into an explicit unauthorized/unsent disposition
// and marks the window complete only if every candidate was processed.
func (w *replayWindowObserver) finish() {
	w.update(func(r *RealtimeReplayWindow) {
		if r.Decision != "pending" {
			return
		}
		for i := range r.Candidates {
			if r.Candidates[i].Disposition == RealtimeDispositionPending {
				r.Candidates[i].Disposition = RealtimeDispositionSkippedAuth
			}
		}
		r.Decision = "complete"
		w.o.archiveLocked("replay_finish", w.clientID, w.window)
	})
}

// realtimeTagLive tags a live record message with its provenance (no-op unless bound).
func realtimeTagLive(app core.App, msg *subscriptions.Message, collectionID, recordID, op string) {
	if realtimeObserverFor(app) != nil {
		msg.Provenance = &subscriptions.Provenance{Origin: RealtimeOriginLive, CollectionID: collectionID, RecordID: recordID, Op: op}
	}
}

// realtimeObserveQueueAttempt records an attempt, never crediting admission up front.
func realtimeObserveQueueAttempt(app core.App, client subscriptions.Client, msg *subscriptions.Message) (*RealtimeObserver, int64) {
	if o := realtimeObserverFor(app); o != nil && msg.Provenance != nil {
		// A dry-cached message must not share a sequence across clients.
		p := *msg.Provenance
		msg.Provenance = &p
		return o, o.queueAttempt(client.Id(), msg)
	}
	return nil, 0
}

func realtimeTagReplay(w *replayWindowObserver, msg *subscriptions.Message, ev realtimeReplayStoredEvent) {
	if w == nil {
		return
	}
	msg.Provenance = &subscriptions.Provenance{
		Origin: RealtimeOriginReplay, Window: w.window, JournalID: ev.Id,
		CollectionID: ev.CollectionId, RecordID: ev.RecordId, Op: ev.Op,
	}
}
