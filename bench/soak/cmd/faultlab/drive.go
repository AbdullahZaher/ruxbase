package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"math/rand/v2"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/AbdullahZaher/ruxbase/bench/soak/internal/journeys"
)

const collection = journeys.SoakItemsCollection

type driveCfg struct {
	base, db, dataDir, superEmail, superPass, out string
	tenants, subs, workers, seed, perPage         int
	rate                                          float64
	duration, quiesce, settle, revokeAt           time.Duration
	baselineDelay                                 time.Duration
}

type drive struct {
	cfg    driveCfg
	client *http.Client // bounded requests
	stream *http.Client // SSE (no overall timeout)
	pool   *pgxpool.Pool
	fx     *journeys.Fixtures
	subs   []*driveSub

	unacked sync.Map // record id -> write attempts without an acknowledgement
	latMu   sync.Mutex
	lats    []time.Duration // latency of every acknowledged write
	acked   atomic.Int64
	failed  atomic.Int64
}

type driveSub struct {
	idx  int
	user journeys.SyntheticUser

	mu              sync.Mutex
	state           map[string]float64
	tomb            map[string]bool
	frames          map[string]int // journal id -> deliveries
	receipts        map[string][]frameReceipt
	bindAcks        map[int64]bool
	receiptCount    int
	receiptOverflow bool
	attempts        []driveAttempt
	attemptOverflow bool
	malformed       int
	cursor          string
	coverFrom       time.Time // database time at the bind of the current fresh connection
	baselineDone    bool
	revokedAt       time.Time

	connects, reconnects, resyncs, baselines, baselineRetries, bindRetries, isolation, events atomic.Int64
}

type tenantWriter struct {
	mu    sync.Mutex
	live  []*liveRec
	tuser journeys.SyntheticUser
}

type liveRec struct {
	id   string
	seq  int
	busy bool
}

func runDrive(args []string) error {
	var c driveCfg
	fs := flag.NewFlagSet("drive", flag.ExitOnError)
	fs.StringVar(&c.base, "base", "", "balancer URL")
	fs.StringVar(&c.db, "db", "", "direct PostgreSQL DSN (independent reads and tenant provisioning)")
	fs.StringVar(&c.dataDir, "data-dir", "", "scratch directory")
	fs.StringVar(&c.superEmail, "super-email", "", "")
	fs.StringVar(&c.superPass, "super-pass", "", "")
	fs.StringVar(&c.out, "out", "", "JSON report path")
	fs.IntVar(&c.tenants, "tenants", 2, "")
	fs.IntVar(&c.subs, "subs", 2, "subscribers per tenant (max 2)")
	fs.IntVar(&c.workers, "workers", 3, "writers per tenant")
	fs.IntVar(&c.seed, "seed", 120, "records per tenant created before the run")
	fs.IntVar(&c.perPage, "per-page", 25, "baseline page size")
	fs.Float64Var(&c.rate, "rate", 8, "writes per second per writer")
	fs.DurationVar(&c.duration, "duration", 90*time.Second, "")
	fs.DurationVar(&c.quiesce, "quiesce", 6*time.Second, "")
	fs.DurationVar(&c.settle, "settle", 45*time.Second, "")
	fs.DurationVar(&c.revokeAt, "revoke-at", 0, "revoke the membership of the first subscriber of tenant 0 at this offset")
	fs.DurationVar(&c.baselineDelay, "baseline-delay", 0, "pause between baseline pages")
	_ = fs.Parse(args)
	if c.base == "" || c.db == "" || c.superEmail == "" || c.superPass == "" || c.subs < 1 || c.subs > journeys.UsersPerTenant {
		return errors.New("-base, -db, -super-email, -super-pass are required; -subs must be 1 or 2")
	}
	if c.dataDir == "" {
		d, err := os.MkdirTemp("", "faultlab-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(d)
		c.dataDir = d
	}
	d := &drive{cfg: c, client: journeys.NewHTTPClient(6 * time.Second), stream: journeys.NewHTTPClient(0)}
	d.stream.Timeout = 0
	// Like a real client: give up on a connection that never answers (the headers arrive at once when it works).
	d.stream.Transport.(*http.Transport).ResponseHeaderTimeout = 10 * time.Second
	return d.run()
}

func (d *drive) run() error {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	prov, cleanup, err := journeys.NewCoreTenantProvisioner(d.cfg.db, d.cfg.dataDir)
	if err != nil {
		return err
	}
	defer cleanup()
	d.fx, err = journeys.EnsureFixtures(ctx, d.client, d.cfg.base, d.cfg.superEmail, d.cfg.superPass, d.cfg.tenants, prov)
	if err != nil {
		return fmt.Errorf("fixtures: %w", err)
	}
	if d.pool, err = pgxpool.New(ctx, d.cfg.db); err != nil {
		return err
	}
	defer d.pool.Close()

	perTenant := map[string][]journeys.SyntheticUser{}
	var tenantOrder []string
	for _, u := range d.fx.Users {
		if _, ok := perTenant[u.TenantID]; !ok {
			tenantOrder = append(tenantOrder, u.TenantID)
		}
		perTenant[u.TenantID] = append(perTenant[u.TenantID], u)
	}
	if len(tenantOrder) > d.cfg.tenants {
		tenantOrder = tenantOrder[:d.cfg.tenants]
	}
	var writers []*tenantWriter
	for _, t := range tenantOrder {
		w := &tenantWriter{tuser: perTenant[t][0]}
		writers = append(writers, w)
		for i := 0; i < d.cfg.seed; i++ {
			d.create(ctx, w)
		}
		for _, u := range perTenant[t][:d.cfg.subs] {
			d.subs = append(d.subs, &driveSub{idx: len(d.subs), user: u, state: map[string]float64{}, tomb: map[string]bool{}, frames: map[string]int{}})
		}
	}
	log.Printf("seeded %d acknowledged records; starting %d subscribers", d.acked.Load(), len(d.subs))
	var subWG sync.WaitGroup
	subCtx, subCancel := context.WithCancel(ctx)
	defer func() {
		subCancel()
		subWG.Wait()
	}()
	for _, s := range d.subs {
		subWG.Add(1)
		go func() { defer subWG.Done(); d.runSub(subCtx, s) }()
	}
	deadline := time.Now().Add(30 * time.Second)
	for !d.allBaselined() {
		if time.Now().After(deadline) {
			return errors.New("subscribers did not finish their first baseline")
		}
		time.Sleep(100 * time.Millisecond)
	}
	log.Printf("all subscribers bound and baselined; writers start")

	wctx, wstop := context.WithTimeout(ctx, d.cfg.duration)
	var wwg sync.WaitGroup
	for _, w := range writers {
		for i := 0; i < d.cfg.workers; i++ {
			wwg.Add(1)
			go func() { defer wwg.Done(); d.writeLoop(wctx, w) }()
		}
	}
	var revokeWG sync.WaitGroup
	var revokeErr error
	if d.cfg.revokeAt > 0 {
		revokeWG.Add(1)
		go func() {
			defer revokeWG.Done()
			select {
			case <-wctx.Done():
				revokeErr = errors.New("configured revocation did not execute")
				return
			case <-time.After(d.cfg.revokeAt):
			}
			target := d.subs[0]
			if rm, ok := prov.(interface{ RemoveTenantMember(string, string) error }); ok {
				if err := rm.RemoveTenantMember(target.user.TenantID, target.user.UserID); err != nil {
					revokeErr = fmt.Errorf("configured revocation failed: %w", err)
					return
				}
				var revokeDB time.Time
				if err := d.pool.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&revokeDB); err != nil {
					revokeErr = fmt.Errorf("revocation boundary unavailable: %w", err)
					return
				}
				target.mu.Lock()
				target.revokedAt = revokeDB
				target.mu.Unlock()
				log.Printf("revoked tenant membership of subscriber %d at database time %s", target.idx, revokeDB.Format(time.RFC3339Nano))
			} else {
				revokeErr = errors.New("configured revocation operation unavailable")
			}
		}()
	}
	<-wctx.Done()
	wstop()
	wwg.Wait()
	revokeWG.Wait()
	if revokeErr != nil {
		return revokeErr
	}
	log.Printf("writers stopped: acknowledged=%d failed=%d; settling", d.acked.Load(), d.failed.Load())
	time.Sleep(d.cfg.quiesce)

	var rep *report
	settleBy := time.Now().Add(d.cfg.settle)
	for {
		rep, err = d.evaluate(ctx)
		if err != nil {
			return err
		}
		if rep.Pass || time.Now().After(settleBy) {
			break
		}
		time.Sleep(2 * time.Second)
	}
	subCancel()
	subWG.Wait()
	// Freeze the final receipt/state inventory only after every reader and
	// bind worker has joined. The settling sample is not the final verdict.
	rep, err = d.evaluate(ctx)
	if err != nil {
		return err
	}
	raw, err := json.MarshalIndent(rep, "", " ")
	if err != nil {
		return err
	}
	fmt.Println(string(raw))
	if d.cfg.out != "" {
		if err := os.WriteFile(d.cfg.out, raw, 0o600); err != nil {
			return fmt.Errorf("write final diagnostic report: %w", err)
		}
	}
	if !rep.Pass {
		return errors.New("the independent oracle found unexplained loss, a stale authorization or an isolation violation")
	}
	return nil
}

func (d *drive) allBaselined() bool {
	for _, s := range d.subs {
		s.mu.Lock()
		ok := s.baselineDone
		s.mu.Unlock()
		if !ok {
			return false
		}
	}
	return true
}

func randID() string {
	const alphabet = "abcdefghijklmnopqrstuvwxyz0123456789"
	b := make([]byte, 15)
	for i := range b {
		b[i] = alphabet[rand.IntN(len(alphabet))]
	}
	return string(b)
}

func (d *drive) timed(ctx context.Context, method, url, token string, body any) (int, []byte, error) {
	start := time.Now()
	st, raw, err := journeys.DoJSON(ctx, d.client, method, url, token, body)
	if err == nil && st >= 200 && st < 300 {
		d.latMu.Lock()
		d.lats = append(d.lats, time.Since(start))
		d.latMu.Unlock()
	}
	return st, raw, err
}

func (d *drive) mark(id string) {
	v, _ := d.unacked.LoadOrStore(id, new(atomic.Int32))
	v.(*atomic.Int32).Add(1)
}

func (d *drive) create(ctx context.Context, w *tenantWriter) {
	id := randID()
	st, _, err := d.timed(ctx, http.MethodPost, d.cfg.base+"/api/collections/"+collection+"/records", w.tuser.Token, map[string]any{
		"id": id, "tenant_id": w.tuser.TenantID, "owner": "faultlab", "op_id": "op-" + id, "category": "c",
		"seq": 1, "amount": 1, "title": "t", "body": "b", "checksum": "x",
	})
	switch {
	case err == nil && st >= 200 && st < 300:
		d.acked.Add(1)
		w.mu.Lock()
		w.live = append(w.live, &liveRec{id: id, seq: 1})
		w.mu.Unlock()
	case err != nil || st >= 500:
		d.failed.Add(1)
		d.mark(id)
	default:
		d.failed.Add(1)
	}
}

func (d *drive) writeLoop(ctx context.Context, w *tenantWriter) {
	for ctx.Err() == nil {
		time.Sleep(time.Duration(float64(time.Second) / d.cfg.rate))
		w.mu.Lock()
		var pick *liveRec
		if n := len(w.live); n > 0 {
			if cand := w.live[rand.IntN(n)]; !cand.busy {
				cand.busy, pick = true, cand
			}
		}
		w.mu.Unlock()
		switch r := rand.IntN(10); {
		case pick == nil || r < 5:
			if pick != nil {
				w.mu.Lock()
				pick.busy = false
				w.mu.Unlock()
			}
			d.create(ctx, w)
		case r < 9:
			next := pick.seq + 1
			st, _, err := d.timed(ctx, http.MethodPatch, d.cfg.base+"/api/collections/"+collection+"/records/"+pick.id, w.tuser.Token, map[string]any{"seq": next, "title": "u"})
			w.mu.Lock()
			if err == nil && st >= 200 && st < 300 {
				pick.seq = next
				d.acked.Add(1)
			} else if err != nil || st >= 500 {
				d.failed.Add(1)
				d.mark(pick.id)
			}
			pick.busy = false
			w.mu.Unlock()
		default:
			st, _, err := d.timed(ctx, http.MethodDelete, d.cfg.base+"/api/collections/"+collection+"/records/"+pick.id, w.tuser.Token, nil)
			w.mu.Lock()
			if (err == nil && st >= 200 && st < 300) || (err == nil && st == http.StatusNotFound) {
				d.acked.Add(1)
				for i, r := range w.live {
					if r == pick {
						w.live = append(w.live[:i], w.live[i+1:]...)
						break
					}
				}
			} else {
				if err != nil || st >= 500 {
					d.failed.Add(1)
					d.mark(pick.id)
				}
				pick.busy = false
			}
			w.mu.Unlock()
		}
	}
}

// ---- subscribers -------------------------------------------------------------------------

func (d *drive) runSub(ctx context.Context, s *driveSub) {
	fresh := true
	for ctx.Err() == nil {
		s.mu.Lock()
		cursor := s.cursor
		if fresh {
			cursor = ""
		}
		if !s.beginAttemptLocked(cursor) {
			s.mu.Unlock()
			return
		}
		s.mu.Unlock()
		connCtx, cancel := context.WithCancel(ctx)
		req, _ := http.NewRequestWithContext(connCtx, http.MethodGet, d.cfg.base+"/api/realtime", nil)
		if cursor != "" {
			req.Header.Set("Last-Event-ID", cursor)
		}
		resp, err := d.stream.Do(req)
		if err != nil || resp.StatusCode != http.StatusOK {
			status := 0
			if resp != nil {
				status = resp.StatusCode
				_ = resp.Body.Close()
			}
			cancel()
			s.finishAttempt(status, 0, false)
			time.Sleep(200 * time.Millisecond)
			continue
		}
		connection := s.connects.Add(1)
		if cursor != "" {
			s.reconnects.Add(1)
		}
		resync := d.readStream(connCtx, cancel, s, resp.Body, fresh)
		_ = resp.Body.Close()
		cancel()
		s.finishAttempt(http.StatusOK, connection, resync)
		if resync {
			s.resyncs.Add(1)
			fresh = true
			log.Printf("subscriber %d: resynchronization required; recovering from a baseline", s.idx)
		} else if fresh {
			s.mu.Lock()
			fresh = !s.baselineDone // a connection that never completed its bind or baseline starts over
			s.mu.Unlock()
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// The complete bounded attempt history includes unsuccessful GETs, so an
// intervening connection cannot disappear from a duplicate-delivery proof.
type driveAttempt struct {
	Number           int    `json:"number"`
	Connection       int64  `json:"connection,omitempty"`
	ClientID         string `json:"clientId,omitempty"`
	RequestedCursor  string `json:"requestedCursor,omitempty"`
	PriorCursor      string `json:"priorCursor,omitempty"`
	CommittedCursor  string `json:"committedCursor,omitempty"`
	HTTPStatus       int    `json:"httpStatus"`
	BindAcknowledged bool   `json:"bindAcknowledged"`
	Resync           bool   `json:"resync"`
	Finished         bool   `json:"finished"`
}

const maxDriveAttempts = 2048

// beginAttemptLocked requires s.mu.
func (s *driveSub) beginAttemptLocked(cursor string) bool {
	if len(s.attempts) >= maxDriveAttempts {
		s.attemptOverflow = true
		return false
	}
	s.attempts = append(s.attempts, driveAttempt{
		Number: len(s.attempts) + 1, RequestedCursor: cursor, PriorCursor: s.cursor,
	})
	return true
}

func (s *driveSub) finishAttempt(status int, connection int64, resync bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a := &s.attempts[len(s.attempts)-1]
	a.HTTPStatus, a.Connection, a.Resync, a.Finished = status, connection, resync, true
	a.CommittedCursor, a.BindAcknowledged = s.cursor, connection != 0 && s.bindAcks[connection]
}

type connState struct {
	mu         sync.Mutex
	bound      bool
	pending    string
	marker     string          // first non-resumable receipt, never overwritten by a newer cursor
	staged     []driveMutation // parsed, not applied until this bind is acknowledged
	connection int64
}

type driveMutation struct {
	record       string
	action       string
	seq          float64
	journalID    string
	receiptIndex int
}

// Raw receipt metadata is diagnostic only. An unacknowledged binding does not
// erase a parsed delivery or excuse a repeated logical event.
type frameReceipt struct {
	Connection       int64  `json:"connection"`
	Attempt          int    `json:"attempt"`
	SSEID            string `json:"sseId"`
	Applied          bool   `json:"applied"`
	BoundAtReceipt   bool   `json:"boundAtReceipt"`
	BindAcknowledged bool   `json:"bindAcknowledged"`
	RecordID         string `json:"recordId"`
	Action           string `json:"action"`
	Topic            string `json:"topic"`
}

const maxDriveReceipts = 20000

func (d *drive) readStream(ctx context.Context, cancel context.CancelFunc, s *driveSub, body io.Reader, fresh bool) (resync bool) {
	cs := &connState{connection: s.connects.Load()}
	var bindWG sync.WaitGroup
	bindStarted := false
	// No goroutine from a dead connection may change the next connection's
	// cursor, baseline or bind state. Cancellation alone does not join it.
	defer func() {
		cancel()
		bindWG.Wait()
	}()
	sc := bufio.NewScanner(body)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	var id, event string
	var data strings.Builder
	for sc.Scan() {
		line := sc.Text()
		if line != "" {
			f, v, _ := strings.Cut(line, ":")
			v = strings.TrimPrefix(v, " ")
			switch f {
			case "id":
				id = v
			case "event":
				event = v
			case "data":
				if data.Len()+len(v)+1 > 1<<20 {
					s.mu.Lock()
					s.malformed++
					s.mu.Unlock()
					return false
				}
				if data.Len() > 0 {
					data.WriteByte('\n')
				}
				data.WriteString(v)
			}
			continue
		}
		payload := data.String()
		ev, eid := event, id
		id, event = "", ""
		data.Reset()
		switch {
		case ev == "PB_CONNECT":
			var c struct {
				ClientID string `json:"clientId"`
			}
			if bindStarted || json.Unmarshal([]byte(payload), &c) != nil || c.ClientID == "" || len(c.ClientID) > 255 {
				s.mu.Lock()
				s.malformed++
				s.mu.Unlock()
				return false
			}
			s.mu.Lock()
			if len(s.attempts) > 0 {
				s.attempts[len(s.attempts)-1].ClientID = c.ClientID
			}
			s.mu.Unlock()
			if fresh {
				s.mu.Lock()
				s.state, s.tomb, s.baselineDone, s.cursor = map[string]float64{}, map[string]bool{}, false, ""
				s.mu.Unlock()
			}
			bindStarted = true
			bindWG.Add(1)
			go func() {
				defer bindWG.Done()
				d.bind(ctx, cancel, s, cs, c.ClientID, fresh)
			}()
		case ev == "PB_RESYNC_REQUIRED":
			cs.mu.Lock()
			cancel()
			cs.mu.Unlock()
			return true
		case strings.HasPrefix(ev, "PB_") || payload == "":
		default:
			cs.mu.Lock()
			if !bindStarted {
				s.mu.Lock()
				s.malformed++
				s.mu.Unlock()
				cancel()
				cs.mu.Unlock()
				return false
			}
			if !d.applyFrame(s, ev, eid, payload, cs) {
				// Invalid frames must not become a resume position, even if
				// the subscription POST concurrently succeeds.
				cancel()
				cs.mu.Unlock()
				return false
			}
			// A best-effort unbacked event must not be hidden by the next
			// normal journal cursor. Reconnect from the marker once bound,
			// so the server can explicitly require a baseline.
			if cs.marker != "" {
				eid = cs.marker
			}
			if cs.bound {
				s.mu.Lock()
				s.cursor = eid
				s.mu.Unlock()
				if cs.marker != "" {
					cancel()
					cs.mu.Unlock()
					return false
				}
			} else {
				cs.pending = eid
			}
			cs.mu.Unlock()
		}
	}
	return false
}

func (d *drive) bind(ctx context.Context, cancel context.CancelFunc, s *driveSub, cs *connState, clientID string, fresh bool) {
	for attempt := 0; attempt < 5 && ctx.Err() == nil; attempt++ {
		st, _, err := journeys.DoJSON(ctx, d.client, http.MethodPost, d.cfg.base+"/api/realtime", s.user.Token, map[string]any{
			"clientId": clientID, "subscriptions": []string{collection},
		})
		if err == nil && st == http.StatusNoContent {
			var now time.Time
			if fresh {
				if err := d.pool.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&now); err != nil {
					cancel()
					return
				}
			}
			cs.mu.Lock()
			if ctx.Err() != nil {
				cs.mu.Unlock()
				return
			}
			cs.bound = true
			s.mu.Lock()
			if s.bindAcks == nil {
				s.bindAcks = make(map[int64]bool)
			}
			s.bindAcks[cs.connection] = true
			// Commit only this connection's staged state and cursor after the 204.
			for _, mutation := range cs.staged {
				s.applyCommittedMutation(mutation)
			}
			cs.staged = nil
			if cs.pending != "" {
				s.cursor = cs.pending
			}
			if fresh {
				s.coverFrom = now
			}
			s.mu.Unlock()
			marker := cs.marker
			cs.mu.Unlock()
			if marker != "" {
				cancel()
				return
			}
			if fresh && !d.baseline(ctx, s) {
				cancel()
			}
			return
		}
		s.bindRetries.Add(1)
		// An interrupted POST or server error leaves its effect unknown.
		// Do not initiate a second replay window on the same connection.
		if err != nil || st >= 500 {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	cancel() // the binding could not be established: reconnect
}

type baselineItem struct {
	ID       string   `json:"id"`
	TenantID string   `json:"tenant_id"`
	Seq      *float64 `json:"seq"`
}

var errBaselineTenant = errors.New("baseline record tenant mismatch")

func validatedBaselinePage(raw []byte, last, tenant string, limit int) ([]baselineItem, error) {
	var page struct {
		Items []baselineItem `json:"items"`
	}
	if json.Unmarshal(raw, &page) != nil || page.Items == nil || len(page.Items) > limit {
		return nil, errors.New("invalid baseline page")
	}
	for _, item := range page.Items {
		if item.TenantID != tenant {
			return nil, errBaselineTenant
		}
		if item.ID == "" || item.ID <= last || item.Seq == nil {
			return nil, errors.New("invalid or nonprogressing baseline record")
		}
		last = item.ID
	}
	return page.Items, nil
}

func (d *drive) baseline(ctx context.Context, s *driveSub) bool {
	last := ""
	for ctx.Err() == nil {
		q := url.Values{"perPage": {fmt.Sprint(d.cfg.perPage)}, "sort": {"id"}, "skipTotal": {"1"}}
		if last != "" {
			q.Set("filter", fmt.Sprintf(`id > %q`, last))
		}
		st, raw, err := journeys.DoJSON(ctx, d.client, http.MethodGet, d.cfg.base+"/api/collections/"+collection+"/records?"+q.Encode(), s.user.Token, nil)
		if err != nil || st != http.StatusOK {
			s.baselineRetries.Add(1)
			time.Sleep(150 * time.Millisecond) // a killed node: retry the same page
			continue
		}
		items, err := validatedBaselinePage(raw, last, s.user.TenantID, d.cfg.perPage)
		if err != nil {
			s.mu.Lock()
			s.malformed++
			s.mu.Unlock()
			if errors.Is(err, errBaselineTenant) {
				s.isolation.Add(1)
			}
			return false
		}
		s.mu.Lock()
		for _, it := range items {
			if cur, ok := s.state[it.ID]; !s.tomb[it.ID] && (!ok || *it.Seq > cur) {
				s.state[it.ID] = *it.Seq
			}
			last = it.ID
		}
		s.mu.Unlock()
		if len(items) < d.cfg.perPage {
			s.mu.Lock()
			s.baselineDone = true
			s.mu.Unlock()
			s.baselines.Add(1)
			return true
		}
		time.Sleep(d.cfg.baselineDelay)
	}
	return false
}

// applyFrame is called with cs.mu held. Raw receipts are retained regardless
// of the eventual bind result, but unacknowledged frames are only provisional.
func (d *drive) applyFrame(s *driveSub, event, eid, payload string, cs *connState) bool {
	invalid := func() bool {
		s.mu.Lock()
		s.malformed++
		s.mu.Unlock()
		return false
	}
	var f struct {
		Action string         `json:"action"`
		Record map[string]any `json:"record"`
	}
	if json.Unmarshal([]byte(payload), &f) != nil {
		return invalid()
	}
	id, _ := f.Record["id"].(string)
	seq, hasSeq := f.Record["seq"].(float64)
	tenant, _ := f.Record["tenant_id"].(string)
	prefix, jid, journal := strings.Cut(eid, "_j.")
	if tenant != "" && tenant != s.user.TenantID {
		s.isolation.Add(1)
		return false
	}
	if event != collection || !journal || prefix == "" || jid == "" || len(eid) > 128 || id == "" || tenant == "" ||
		(f.Action != "create" && f.Action != "update" && f.Action != "delete") ||
		(f.Action != "delete" && !hasSeq) {
		return invalid()
	}
	s.events.Add(1)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.receiptCount >= maxDriveReceipts {
		s.receiptOverflow = true
		return false
	}
	s.frames[jid]++
	if s.receipts == nil {
		s.receipts = make(map[string][]frameReceipt)
	}
	receiptIndex := len(s.receipts[jid])
	s.receipts[jid] = append(s.receipts[jid], frameReceipt{
		Connection: cs.connection, Attempt: len(s.attempts), SSEID: eid, BoundAtReceipt: cs.bound,
		RecordID: id, Action: f.Action, Topic: event,
	})
	s.receiptCount++
	if strings.HasPrefix(jid, "missing.") && cs.marker == "" {
		cs.marker = eid
	}
	mutation := driveMutation{record: id, action: f.Action, seq: seq, journalID: jid, receiptIndex: receiptIndex}
	if !cs.bound {
		// Bounded by maxDriveReceipts; no unbounded pre-ack payload buffer.
		cs.staged = append(cs.staged, mutation)
	} else {
		s.applyCommittedMutation(mutation)
	}
	return true
}

// applyCommittedMutation requires s.mu and is the single application path.
// Preserve an actual per-receipt application fact, not an inference from 204.
func (s *driveSub) applyCommittedMutation(m driveMutation) {
	s.applyMutation(m)
	s.receipts[m.journalID][m.receiptIndex].Applied = true
}

// applyMutation requires s.mu.
func (s *driveSub) applyMutation(m driveMutation) {
	if m.action == "delete" {
		s.tomb[m.record] = true
		delete(s.state, m.record)
		return
	}
	if cur, ok := s.state[m.record]; !s.tomb[m.record] && (!ok || m.seq >= cur) {
		s.state[m.record] = m.seq
	}
}

func (s *driveSub) hasAcknowledgedReceipt(journalID string) bool {
	for _, receipt := range s.receipts[journalID] {
		if s.bindAcks[receipt.Connection] {
			return true
		}
	}
	return false
}

// ---- oracle ------------------------------------------------------------------------------

type subReport struct {
	Subscriber            int                             `json:"subscriber"`
	Tenant                string                          `json:"tenant"`
	Principal             string                          `json:"principal"`
	DuplicateJournalFacts map[string]duplicateJournalFact `json:"duplicateJournalFacts,omitempty"`
	Revoked               bool                            `json:"revoked,omitempty"`
	Connects              int64                           `json:"connects"`
	Reconnects            int64                           `json:"cursorReconnects"`
	Resyncs               int64                           `json:"resyncs"`
	Baselines             int64                           `json:"baselines"`
	BaselineRetries       int64                           `json:"baselinePageRetries"`
	BindRetries           int64                           `json:"bindRetries"`
	Events                int64                           `json:"events"`
	DuplicateDeliveries   int                             `json:"duplicateDeliveries"`
	DuplicateReceipts     map[string][]frameReceipt       `json:"duplicateJournalReceipts,omitempty"`
	ReceiptOverflow       bool                            `json:"receiptOverflow,omitempty"`
	AttemptOverflow       bool                            `json:"attemptOverflow,omitempty"`
	Attempts              []driveAttempt                  `json:"attempts,omitempty"`
	MalformedFrames       int                             `json:"malformedFrames,omitempty"`
	ReceiptMismatches     int                             `json:"receiptMismatches,omitempty"`
	ReceiptMismatchKinds  map[string]int                  `json:"receiptMismatchKinds,omitempty"`
	ReceiptMismatchSample []string                        `json:"receiptMismatchSample,omitempty"`
	OwedJournalRows       int                             `json:"owedJournalRows"`
	MissingJournalRows    []string                        `json:"missingJournalRows,omitempty"`
	StateDiffExplained    int                             `json:"stateDiffsExplainedByUnacknowledgedWrites"`
	ExplainedNoJournal    int                             `json:"explainedDiffsWithoutAnyJournalRow"`
	StateDiffsUnexplained []string                        `json:"stateDiffsUnexplained,omitempty"`
	IsolationViolations   int64                           `json:"isolationViolations"`
	StaleAfterRevoke      int                             `json:"deliveriesAfterRevocation,omitempty"`
	Baselined             bool                            `json:"baselined"`
}

type report struct {
	Pass           bool               `json:"pass"`
	Acknowledged   int64              `json:"acknowledgedWrites"`
	Failed         int64              `json:"unacknowledgedOrFailedWrites"`
	UnackedIDs     int                `json:"recordsWithUnacknowledgedWrites"`
	JournalRows    int                `json:"journalRowsRead"`
	WriteLatencyMs map[string]float64 `json:"acknowledgedWriteLatencyMs"`
	Subscribers    []subReport        `json:"subscribers"`
	Failures       []string           `json:"failures,omitempty"`
}

type duplicateJournalFact struct {
	ID           string `json:"id"`
	CollectionID string `json:"collectionId"`
	RecordID     string `json:"recordId"`
	Op           string `json:"op"`
	Tenant       string `json:"tenant"`
	CreatedMS    int64  `json:"createdMs"`
}

type jrow struct {
	id, op, record, tenant string
	created                time.Time
	gone                   bool
	collectionID           string
}

func (d *drive) evaluate(ctx context.Context) (*report, error) {
	rows, err := d.pool.Query(ctx, `
		SELECT e.id, e.op, e.record_id, e.created, coalesce(i.tenant_id, dd.tenant, ''), (i.id IS NULL), e.collection_id
		FROM public._realtime_events e
		JOIN public._collections c ON c.id = e.collection_id AND c.name = $1
		LEFT JOIN LATERAL (SELECT tenant_id, id FROM public.`+collection+` WHERE id = e.record_id) i ON true
		LEFT JOIN LATERAL (SELECT x.snapshot->>'tenant_id' AS tenant FROM public._realtime_events x
			WHERE x.record_id = e.record_id AND x.op = 'delete' AND x.snapshot IS NOT NULL ORDER BY x.created LIMIT 1) dd ON i.id IS NULL
		WHERE e.source = 'hooks'`, collection)
	if err != nil {
		return nil, err
	}
	var journal []jrow
	for rows.Next() {
		var r jrow
		if err := rows.Scan(&r.id, &r.op, &r.record, &r.created, &r.tenant, &r.gone, &r.collectionID); err != nil {
			rows.Close()
			return nil, err
		}
		journal = append(journal, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("incomplete journal inventory: %w", err)
	}
	byID := map[string]jrow{}
	journaled := map[string]bool{} // record ids that have at least one journal row
	for _, r := range journal {
		byID[r.id] = r
		journaled[r.record] = true
	}
	rep := &report{Acknowledged: d.acked.Load(), Failed: d.failed.Load(), JournalRows: len(journal)}
	d.unacked.Range(func(_, _ any) bool { rep.UnackedIDs++; return true })
	d.latMu.Lock()
	lats := append([]time.Duration(nil), d.lats...)
	d.latMu.Unlock()
	sort.Slice(lats, func(i, j int) bool { return lats[i] < lats[j] })
	rep.WriteLatencyMs = map[string]float64{}
	for k, q := range map[string]int{"p50": 50, "p95": 95, "p99": 99, "max": 100} {
		if len(lats) > 0 {
			// Nearest-rank percentiles, not a rounded-down index.
			rank := (len(lats)*q + 99) / 100
			rep.WriteLatencyMs[k] = float64(lats[rank-1]) / 1e6
		}
	}
	fail := func(f string, a ...any) { rep.Failures = append(rep.Failures, fmt.Sprintf(f, a...)) }

	dbState := map[string]map[string]float64{}
	for _, s := range d.subs {
		if _, ok := dbState[s.user.TenantID]; ok {
			continue
		}
		m := map[string]float64{}
		r, err := d.pool.Query(ctx, `SELECT id, seq::float8 FROM public.`+collection+` WHERE tenant_id = $1`, s.user.TenantID)
		if err != nil {
			return nil, err
		}
		for r.Next() {
			var id string
			var seq float64
			if err := r.Scan(&id, &seq); err != nil {
				r.Close()
				return nil, err
			}
			m[id] = seq
		}
		r.Close()
		if err := r.Err(); err != nil {
			return nil, fmt.Errorf("incomplete tenant inventory: %w", err)
		}
		dbState[s.user.TenantID] = m
	}

	for _, s := range d.subs {
		s.mu.Lock()
		sr := subReport{Subscriber: s.idx, Tenant: s.user.TenantID, Principal: s.user.UserID, Connects: s.connects.Load(), Reconnects: s.reconnects.Load(),
			Resyncs: s.resyncs.Load(), Baselines: s.baselines.Load(), BaselineRetries: s.baselineRetries.Load(), BindRetries: s.bindRetries.Load(), Events: s.events.Load(), IsolationViolations: s.isolation.Load(),
			Revoked: !s.revokedAt.IsZero(), Baselined: s.baselineDone}
		sr.ReceiptOverflow = s.receiptOverflow
		sr.AttemptOverflow = s.attemptOverflow
		sr.Attempts = append([]driveAttempt(nil), s.attempts...)
		sr.MalformedFrames = s.malformed
		noteMismatch := func(jid, reason string) {
			sr.ReceiptMismatches++
			if sr.ReceiptMismatchKinds == nil {
				sr.ReceiptMismatchKinds = make(map[string]int)
			}
			sr.ReceiptMismatchKinds[reason]++
			if len(sr.ReceiptMismatchSample) < 32 {
				sr.ReceiptMismatchSample = append(sr.ReceiptMismatchSample, jid+":"+reason)
			}
		}
		for jid, n := range s.frames {
			// Every receipt, not only repetitions, must match an independent
			// journal row and the tenant scope of this diagnostic fixture.
			r, known := byID[jid]
			receipts := s.receipts[jid]
			if len(receipts) != n {
				noteMismatch(jid, "receipt_count")
			}
			for _, receipt := range receipts {
				if strings.HasPrefix(jid, "missing.") {
					noteMismatch(jid, "journal_capture_missing")
				} else if reason := receiptMismatch(r, known, s.user.TenantID, receipt); reason != "" {
					noteMismatch(jid, reason)
				}
			}
			if n > 1 {
				sr.DuplicateDeliveries += n - 1
				if sr.DuplicateReceipts == nil {
					sr.DuplicateReceipts = make(map[string][]frameReceipt)
				}
				receipts := append([]frameReceipt(nil), s.receipts[jid]...)
				for i := range receipts {
					receipts[i].BindAcknowledged = s.bindAcks[receipts[i].Connection]
				}
				sr.DuplicateReceipts[jid] = receipts
				if known {
					if sr.DuplicateJournalFacts == nil {
						sr.DuplicateJournalFacts = make(map[string]duplicateJournalFact)
					}
					sr.DuplicateJournalFacts[jid] = duplicateJournalFact{
						ID: r.id, CollectionID: r.collectionID, RecordID: r.record,
						Op: r.op, Tenant: r.tenant, CreatedMS: r.created.UnixMilli(),
					}
				}
			}
		}
		if s.revokedAt.IsZero() {
			if !s.baselineDone || s.coverFrom.IsZero() {
				fail("subscriber %d never completed a baseline", s.idx)
			}
			// 1. every authorized journal row after the bind is delivered, unless its record is gone
			for _, r := range journal {
				if r.tenant != s.user.TenantID || !r.created.After(s.coverFrom) {
					continue
				}
				sr.OwedJournalRows++
				if !s.hasAcknowledgedReceipt(r.id) && (r.op == "delete" || !r.gone) {
					sr.MissingJournalRows = append(sr.MissingJournalRows, r.id)
				}
			}
			// 2. the state rebuilt from the baseline and the stream converges to the database
			want := dbState[s.user.TenantID]
			var ids []string
			for id := range want {
				ids = append(ids, id)
			}
			for id := range s.state {
				if _, ok := want[id]; !ok {
					ids = append(ids, id)
				}
			}
			sort.Strings(ids)
			for _, id := range ids {
				w, inDB := want[id]
				g, has := s.state[id]
				if inDB == has && w == g {
					continue
				}
				if _, ok := d.unacked.Load(id); ok {
					sr.StateDiffExplained++
					if !journaled[id] {
						sr.ExplainedNoJournal++
					}
				} else {
					sr.StateDiffsUnexplained = append(sr.StateDiffsUnexplained, fmt.Sprintf("%s db=%v/%v client=%v/%v", id, inDB, w, has, g))
				}
			}
		} else {
			// stale authorization: nothing created after the revocation (plus a settle margin) may be delivered
			for jid := range s.frames {
				if r, ok := byID[jid]; ok && r.created.After(s.revokedAt.Add(3*time.Second)) {
					sr.StaleAfterRevoke++
				}
			}
		}
		s.mu.Unlock()
		rep.Failures = append(rep.Failures, subscriberIntegrityFailures(sr)...)
		rep.Subscribers = append(rep.Subscribers, sr)
	}
	rep.Pass = len(rep.Failures) == 0
	return rep, nil
}

// Distinguish absent inventory from a contradictory row. All reasons still
// fail the diagnostic; none excuses a delivery after revocation.
func receiptMismatch(row jrow, known bool, tenant string, receipt frameReceipt) string {
	switch {
	case !known:
		return "journal_row_missing"
	case row.tenant == "":
		return "journal_tenant_unknown"
	case row.tenant != tenant:
		return "journal_tenant_mismatch"
	case row.record != receipt.RecordID:
		return "record_mismatch"
	case row.op != receipt.Action:
		return "action_mismatch"
	case receipt.Topic != collection:
		return "topic_mismatch"
	default:
		return ""
	}
}

func subscriberIntegrityFailures(sr subReport) []string {
	var failures []string
	fail := func(f string, a ...any) { failures = append(failures, fmt.Sprintf(f, a...)) }
	if len(sr.MissingJournalRows) > 0 {
		fail("subscriber %d missed %d authorized journal rows", sr.Subscriber, len(sr.MissingJournalRows))
	}
	if len(sr.StateDiffsUnexplained) > 0 {
		fail("subscriber %d state diverges from the database on %d records not explained by an unacknowledged write", sr.Subscriber, len(sr.StateDiffsUnexplained))
	}
	// This diagnostic does not have evidence to adjudicate repeated logical
	// journal deliveries as expected replay. Withhold a clean pass rather
	// than silently accepting duplicates. This is not a public exactly-once promise.
	if sr.MalformedFrames > 0 || sr.ReceiptMismatches > 0 {
		fail("subscriber %d has %d malformed frames and %d independent receipt mismatches", sr.Subscriber, sr.MalformedFrames, sr.ReceiptMismatches)
	}
	if sr.ReceiptOverflow || sr.AttemptOverflow {
		fail("subscriber %d exceeded bounded receipt or attempt evidence", sr.Subscriber)
	}
	if sr.DuplicateDeliveries > 0 {
		fail("subscriber %d has %d unadjudicated duplicate journal deliveries", sr.Subscriber, sr.DuplicateDeliveries)
	}
	if sr.IsolationViolations > 0 {
		fail("subscriber %d received %d records of another tenant", sr.Subscriber, sr.IsolationViolations)
	}
	if sr.StaleAfterRevoke > 0 {
		fail("revoked subscriber %d received %d events created after the revocation", sr.Subscriber, sr.StaleAfterRevoke)
	}
	return failures
}
