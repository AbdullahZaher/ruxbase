package verifier

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/bench/soak/internal/recovery"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
)

// deliveryRuntime is a real two-tenant HTTP/SSE runtime with the qualification observer bound.
type deliveryRuntime struct {
	t         *testing.T
	app       core.App
	server    *httptest.Server
	obs       *apis.RealtimeObserver
	col       *core.Collection
	tokenA    string
	userA     string
	tenantA   string
	tenantB   string
	ledgerMu  sync.Mutex
	recTenant map[string]string // independent test ledger: record -> tenant
	recGone   map[string]bool
}

type rtConn struct {
	t        *testing.T
	clientID string
	cancel   context.CancelFunc
	mu       sync.Mutex
	frames   []recovery.ClientFrame
	done     chan struct{}
}

func (c *rtConn) client() []recovery.ClientFrame {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]recovery.ClientFrame(nil), c.frames...)
}

func (c *rtConn) last() string {
	f := c.client()
	if len(f) == 0 {
		return ""
	}
	return f[len(f)-1].SSEID
}

func (c *rtConn) close() { c.cancel(); <-c.done }

func (rt *deliveryRuntime) open(lastEventID string) *rtConn {
	rt.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, rt.server.URL+"/api/realtime", nil)
	if lastEventID != "" {
		req.Header.Set("Last-Event-ID", lastEventID)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		cancel()
		rt.t.Fatal(err)
	}
	c := &rtConn{t: rt.t, cancel: cancel, done: make(chan struct{})}
	rt.t.Cleanup(c.close) // an open SSE stream would otherwise block server.Close after a failure
	connected := make(chan string, 1)
	go func() {
		defer close(c.done)
		defer resp.Body.Close()
		sc := bufio.NewScanner(resp.Body)
		sc.Buffer(make([]byte, 64*1024), 1<<20)
		var id, event string
		for sc.Scan() {
			line := sc.Text()
			switch {
			case strings.HasPrefix(line, "id:"):
				id = strings.TrimSpace(line[3:])
			case strings.HasPrefix(line, "event:"):
				event = strings.TrimSpace(line[6:])
			case strings.HasPrefix(line, "data:"):
				f := recovery.ClientFrame{SSEID: id, Name: event}
				payload := strings.TrimSpace(line[5:])
				if event == "PB_CONNECT" {
					var d struct {
						ClientID string `json:"clientId"`
					}
					_ = json.Unmarshal([]byte(payload), &d)
					connected <- d.ClientID
				} else if !strings.HasPrefix(event, "PB_") {
					var d struct {
						Action string `json:"action"`
						Record struct {
							ID      string `json:"id"`
							Updated string `json:"updated"`
							Label   string `json:"label"`
						} `json:"record"`
					}
					_ = json.Unmarshal([]byte(payload), &d)
					f.RecordID, f.Action = d.Record.ID, d.Action
					if d.Action != "delete" {
						f.Version, f.Digest = d.Record.Updated, d.Record.Label
					}
				}
				c.mu.Lock()
				c.frames = append(c.frames, f)
				c.mu.Unlock()
				id, event = "", ""
			}
		}
	}()
	select {
	case c.clientID = <-connected:
	case <-time.After(5 * time.Second):
		cancel()
		rt.t.Fatal("no PB_CONNECT")
	}
	body, _ := json.Marshal(map[string]any{"clientId": c.clientID, "subscriptions": []string{"del_items/*"}})
	sreq, _ := http.NewRequest(http.MethodPost, rt.server.URL+"/api/realtime", bytes.NewReader(body))
	sreq.Header.Set("Content-Type", "application/json")
	sreq.Header.Set("Authorization", rt.tokenA)
	sreq.Header.Set("X-Tenant-Id", rt.tenantA)
	sresp, err := http.DefaultClient.Do(sreq)
	if err != nil || sresp.StatusCode != http.StatusNoContent {
		rt.t.Fatalf("subscribe failed: %v %v", err, sresp)
	}
	_ = sresp.Body.Close()
	return c
}

func (rt *deliveryRuntime) create(tenant, label string) string {
	r := core.NewRecord(rt.col)
	r.Set(core.TenantIdField, tenant)
	r.Set("label", label)
	if err := rt.app.Save(r); err != nil {
		rt.t.Fatal(err)
	}
	rt.ledgerMu.Lock()
	rt.recTenant[r.Id] = tenant
	rt.ledgerMu.Unlock()
	return r.Id
}

func (rt *deliveryRuntime) update(id, label string) {
	r, err := rt.app.FindRecordById(rt.col, id)
	if err != nil {
		rt.t.Fatal(err)
	}
	r.Set("label", label)
	if err := rt.app.Save(r); err != nil {
		rt.t.Fatal(err)
	}
}

func (rt *deliveryRuntime) remove(id string) {
	r, err := rt.app.FindRecordById(rt.col, id)
	if err != nil {
		rt.t.Fatal(err)
	}
	if err := rt.app.Delete(r); err != nil {
		rt.t.Fatal(err)
	}
	rt.ledgerMu.Lock()
	rt.recGone[id] = true
	rt.ledgerMu.Unlock()
}

// journal reads _realtime_events with a direct query, independent of the observer.
func (rt *deliveryRuntime) journal() []recovery.JournalRow {
	var rows []struct {
		Created      string `db:"created"`
		Xid          string `db:"xid"`
		ID           string `db:"id"`
		CollectionID string `db:"collection_id"`
		RecordID     string `db:"record_id"`
		Op           string `db:"op"`
	}
	err := rt.app.DB().NewQuery(`SELECT created::text AS created, commit_xid::text AS xid, id, collection_id, record_id, op FROM _realtime_events WHERE collection_id = {:c} ORDER BY commit_xid, created, id COLLATE "C"`).
		Bind(map[string]any{"c": rt.col.Id}).All(&rows)
	if err != nil {
		rt.t.Fatal(err)
	}
	out := make([]recovery.JournalRow, len(rows))
	for i, r := range rows {
		out[i] = recovery.JournalRow{Created: r.Created, Xid: r.Xid, ID: r.ID, CollectionID: r.CollectionID, RecordID: r.RecordID, Op: r.Op}
	}
	return out
}

func (rt *deliveryRuntime) authorize(row recovery.JournalRow) recovery.Authz {
	rt.ledgerMu.Lock()
	defer rt.ledgerMu.Unlock()
	tenant, ok := rt.recTenant[row.RecordID]
	if !ok {
		return recovery.Authz{}
	}
	return recovery.Authz{Known: true, Allowed: tenant == rt.tenantA, RecordGone: rt.recGone[row.RecordID]}
}

func (rt *deliveryRuntime) bundle(c *rtConn) recovery.ConnectionBundle {
	rt.t.Helper()
	var o apis.RealtimeConnectionObservation
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		var ok bool
		if o, ok = rt.obs.Observation(c.clientID, false); ok && o.Closed {
			break
		}
	}
	raw, _ := json.Marshal(o)
	var obs recovery.Observation
	if err := json.Unmarshal(raw, &obs); err != nil {
		rt.t.Fatal(err)
	}
	return recovery.ConnectionBundle{Observation: obs, Client: c.client()}
}

func (rt *deliveryRuntime) waitFrames(c *rtConn, n int) {
	rt.t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if len(c.client()) >= n {
			return
		}
	}
	rt.t.Fatalf("expected %d frames, have %d", n, len(c.client()))
}

func (rt *deliveryRuntime) chain(bundles ...recovery.ConnectionBundle) recovery.ChainInput {
	return recovery.ChainInput{
		Principal: rt.userA, Tenant: rt.tenantA, Connections: bundles,
		Journal: rt.journal(), Authorize: rt.authorize,
	}
}

func newDeliveryRuntime(t *testing.T, strict bool) *deliveryRuntime {
	t.Helper()
	if os.Getenv(tests.TestDatabaseURLEnv) == "" {
		t.Skip("RUXBASE_TEST_URL not configured")
	}
	t.Setenv(core.RLSStrictEnv, fmt.Sprint(strict))
	app, err := tests.NewEmptyTestApp()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Cleanup)
	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	obs, err := apis.BindRealtimeQualificationObserver(app, router, apis.RealtimeObserverConfig{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(obs.Unbind)
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	users, _ := app.FindCollectionByNameOrId("users")
	mk := func(email, slug string) (string, string, string) {
		u := core.NewRecord(users)
		u.SetEmail(email)
		u.SetPassword("Password123!")
		if err := app.Save(u); err != nil {
			t.Fatal(err)
		}
		tenant, err := app.CreateTenant("T "+slug, slug)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := app.AddTenantMember(tenant.Id, u.Id, core.RoleMember); err != nil {
			t.Fatal(err)
		}
		tok, err := app.GenerateTenantAuthToken(u, tenant.Id, time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		return tok, tenant.Id, u.Id
	}
	rt := &deliveryRuntime{t: t, app: app, server: server, obs: obs, recTenant: map[string]string{}, recGone: map[string]bool{}}
	rt.tokenA, rt.tenantA, rt.userA = mk("del-a@example.com", "del-tenant-a")
	_, rt.tenantB, _ = mk("del-b@example.com", "del-tenant-b")
	rule := "@request.auth.id != ''"
	col := core.NewBaseCollection("del_items")
	col.ListRule, col.ViewRule = &rule, &rule
	col.Fields.Add(
		&core.TextField{Name: core.TenantIdField}, &core.TextField{Name: "label"},
		&core.AutodateField{Name: "created", OnCreate: true},
		&core.AutodateField{Name: "updated", OnCreate: true, OnUpdate: true}, // the record version token
	)
	if err := app.Save(col); err != nil {
		t.Fatal(err)
	}
	rt.col = col
	return rt
}

// quiescentChain runs a two-connection chain with no in-flight events at the planned reconnect:
// mutations before, during downtime (including update, delete and a cross-tenant row), and after.
func (rt *deliveryRuntime) quiescentChain() (recovery.ConnectionBundle, recovery.ConnectionBundle) {
	conn1 := rt.open("")
	a1 := rt.create(rt.tenantA, "a1")
	rt.create(rt.tenantB, "b1")
	a2 := rt.create(rt.tenantA, "a2")
	rt.waitFrames(conn1, 1+2) // PB_CONNECT + two tenant A creates
	cursor := conn1.last()
	conn1.close()
	b1 := rt.bundle(conn1)

	// downtime: only replay can deliver these
	rt.update(a1, "a1-v2")
	a3 := rt.create(rt.tenantA, "a3")
	rt.remove(a2)
	rt.create(rt.tenantB, "b2")
	rt.update(a1, "a1-v3")

	conn2 := rt.open(cursor)
	rt.waitFrames(conn2, 1+4) // PB_CONNECT + update, create, delete, update
	rt.update(a3, "a3-v2")    // live after the bind
	rt.create(rt.tenantA, "a4")
	rt.waitFrames(conn2, 1+4+2)
	time.Sleep(100 * time.Millisecond) // a forbidden extra frame would arrive here
	conn2.close()
	return b1, rt.bundle(conn2)
}

func TestPostgreSQL_DeliveryReconciliationCompleteChain_PositiveAndNegative(t *testing.T) {
	for _, strict := range []bool{false, true} {
		t.Run(fmt.Sprintf("strict_rls_%t", strict), func(t *testing.T) {
			rt := newDeliveryRuntime(t, strict)
			b1, b2 := rt.quiescentChain()
			good := rt.chain(b1, b2)
			rep := recovery.ReconcileChain(good)
			if rep.Verdict != recovery.VerdictComplete || !rep.ReplayCredit || rep.ReplayWindows != 1 || rep.ReplayFrames != 4 || rep.LiveFrames != 4 {
				t.Fatalf("authoritative chain was not credited: %+v", rep)
			}
			if rep.InventorySHA256 == "" || len(rep.MissingRows) != 0 {
				t.Fatalf("unexpected report: %+v", rep)
			}

			clone := func() recovery.ChainInput {
				raw, _ := json.Marshal([]recovery.ConnectionBundle{b1, b2})
				var bs []recovery.ConnectionBundle
				_ = json.Unmarshal(raw, &bs)
				in := rt.chain(bs...)
				return in
			}
			dropReplayFrame := func(in *recovery.ChainInput) { // client lost a replay frame
				c := &in.Connections[1]
				c.Client = append(c.Client[:1], c.Client[2:]...)
			}
			cases := []struct {
				name   string
				mutate func(in *recovery.ChainInput)
				want   string
			}{
				{"client lost a replay frame", dropReplayFrame, recovery.VerdictAmbiguous},
				{"cursor and topic match but client parsed another record", func(in *recovery.ChainInput) {
					in.Connections[1].Client[1].RecordID = "differentrecord"
				}, recovery.VerdictAmbiguous},
				{"cursor and topic match but client parsed another action", func(in *recovery.ChainInput) {
					in.Connections[1].Client[1].Action += "-different"
				}, recovery.VerdictAmbiguous},
				{"origin stripped from a frame", func(in *recovery.ChainInput) { in.Connections[1].Observation.Frames[1].Origin = "untagged" }, recovery.VerdictAmbiguous},
				{"replay frame relabelled live", func(in *recovery.ChainInput) { in.Connections[1].Observation.Frames[1].Origin = "live" }, recovery.VerdictAmbiguous},
				{"live frame relabelled replay", func(in *recovery.ChainInput) {
					in.Connections[1].Observation.Frames[len(in.Connections[1].Observation.Frames)-1].Origin = "replay"
				}, recovery.VerdictAmbiguous},
				{"replay candidate removed", func(in *recovery.ChainInput) {
					w := &in.Connections[1].Observation.Replay[0]
					w.Candidates = w.Candidates[1:]
				}, recovery.VerdictGap},
				{"authorized row dispositioned unauthorized", func(in *recovery.ChainInput) {
					// pick a candidate whose record is independently known to be authorized and present
					// (the cursor's own row can legitimately be skipped when its record was deleted)
					for i, c := range in.Connections[1].Observation.Replay[0].Candidates {
						if a := rt.authorize(recovery.JournalRow{RecordID: c.RecordID}); a.Known && a.Allowed && !a.RecordGone {
							in.Connections[1].Observation.Replay[0].Candidates[i].Disposition = "skipped_unauthorized"
							return
						}
					}
					t.Fatal("no authorized, existing replay candidate")
				}, recovery.VerdictGap},
				{"replay window requires resync", func(in *recovery.ChainInput) {
					in.Connections[1].Observation.Replay[0].Decision = "resync:replay_window_exceeded"
				}, recovery.VerdictGap},
				{"replay window aborted", func(in *recovery.ChainInput) { in.Connections[1].Observation.Replay[0].Decision = "aborted" }, recovery.VerdictGap},
				{"replay window still pending", func(in *recovery.ChainInput) { in.Connections[1].Observation.Replay[0].Decision = "pending" }, recovery.VerdictGap},
				{"connection never closed", func(in *recovery.ChainInput) { in.Connections[0].Observation.Closed = false }, recovery.VerdictAmbiguous},
				{"observer truncated", func(in *recovery.ChainInput) { in.Connections[1].Observation.Truncated = true }, recovery.VerdictAmbiguous},
				{"bound twice", func(in *recovery.ChainInput) { in.Connections[1].Observation.BindCount = 2 }, recovery.VerdictAmbiguous},
				{"foreign principal", func(in *recovery.ChainInput) { in.Connections[1].Observation.PrincipalID = "someoneelse" }, recovery.VerdictViolation},
				{"server says a frame was never written but the client has it", func(in *recovery.ChainInput) {
					o := &in.Connections[1].Observation
					for i := range o.Frames {
						if o.Frames[i].WriteSeq == 3 {
							o.Frames[i].Written = false
						}
					}
				}, recovery.VerdictAmbiguous},
				{"enqueued but never written or received", func(in *recovery.ChainInput) {
					o := &in.Connections[1].Observation
					for i := range o.Frames {
						if o.Frames[i].WriteSeq == 3 { // third frame in write order
							o.Frames[i].Written = false
						}
					}
					c := &in.Connections[1]
					c.Client = append(c.Client[:2], c.Client[3:]...)
				}, recovery.VerdictGap}, // an enqueued-but-unwritten frame is a gap, not an attribution ambiguity
				{"duplicate written frame", func(in *recovery.ChainInput) {
					o := &in.Connections[1].Observation
					o.Frames = append(o.Frames, o.Frames[1])
				}, recovery.VerdictAmbiguous},
				{"unexpected extra client frame", func(in *recovery.ChainInput) {
					c := &in.Connections[1]
					c.Client = append(c.Client, recovery.ClientFrame{SSEID: "forged", Name: "del_items/*"})
				}, recovery.VerdictAmbiguous},
				{"no independent authorizer", func(in *recovery.ChainInput) { in.Authorize = nil }, recovery.VerdictAmbiguous},
				{"authorizer cannot decide", func(in *recovery.ChainInput) {
					in.Authorize = func(recovery.JournalRow) recovery.Authz { return recovery.Authz{} }
				}, recovery.VerdictAmbiguous},
				{"missing independent journal rows hide a delivery", func(in *recovery.ChainInput) { in.Journal = nil }, recovery.VerdictAmbiguous},
				{"cross-tenant record delivered", func(in *recovery.ChainInput) {
					o := &in.Connections[1].Observation
					var tenantBRecord string
					rt.ledgerMu.Lock()
					for id, tenant := range rt.recTenant {
						if tenant == rt.tenantB {
							tenantBRecord = id
						}
					}
					rt.ledgerMu.Unlock()
					o.Frames[len(o.Frames)-1].RecordID = tenantBRecord
				}, recovery.VerdictViolation},
			}
			for _, tc := range cases {
				t.Run(tc.name, func(t *testing.T) {
					in := clone()
					tc.mutate(&in)
					got := recovery.ReconcileChain(in)
					if got.Verdict != tc.want || got.ReplayCredit {
						t.Fatalf("want %s without credit, got %+v", tc.want, got)
					}
				})
			}
			t.Run("hiding an independently known journal row is a gap", func(t *testing.T) {
				in := clone()
				// A frame the client never got for a row that exists in the journal: remove its frames.
				for ci := range in.Connections {
					o := &in.Connections[ci].Observation
					var keepObs []recovery.ObsFrame
					var keepClient []recovery.ClientFrame
					dropped := map[string]bool{}
					for _, f := range o.Frames {
						if f.Op == "delete" {
							dropped[f.SSEID] = true
							continue
						}
						keepObs = append(keepObs, f)
					}
					for _, f := range in.Connections[ci].Client {
						if !dropped[f.SSEID] {
							keepClient = append(keepClient, f)
						}
					}
					o.Frames, in.Connections[ci].Client = keepObs, keepClient
					for wi := range o.Replay {
						for k := range o.Replay[wi].Candidates {
							if o.Replay[wi].Candidates[k].Op == "delete" {
								o.Replay[wi].Candidates[k].Disposition = "skipped_unauthorized"
							}
						}
					}
				}
				if got := recovery.ReconcileChain(in); got.Verdict == recovery.VerdictComplete {
					t.Fatalf("a silently dropped delete was credited: %+v", got)
				}
			})
		})
	}
}

// Churn at the reconnect boundary: whatever the server does, the verdict must agree with
// ground truth computed independently of the reconciler, and a complete verdict must never hide
// a row that no connection delivered. Unknown gaps are reported, not credited.
func TestPostgreSQL_DeliveryReconciliationUnderConcurrentChurn_VerdictMatchesGroundTruth(t *testing.T) {
	rt := newDeliveryRuntime(t, false)
	stop := make(chan struct{})
	var stopOnce sync.Once
	t.Cleanup(func() { stopOnce.Do(func() { close(stop) }) })
	var wg sync.WaitGroup
	var ids []string
	var idMu sync.Mutex
	for w := 0; w < 3; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; ; i++ {
				select {
				case <-stop:
					return
				default:
				}
				tenant := rt.tenantA
				if i%3 == 2 {
					tenant = rt.tenantB
				}
				id := rt.create(tenant, fmt.Sprintf("w%d-%d", w, i))
				idMu.Lock()
				ids = append(ids, id)
				n := len(ids)
				idMu.Unlock()
				if i%4 == 1 && n > 4 {
					idMu.Lock()
					target := ids[n/2]
					idMu.Unlock()
					func() {
						defer func() { _ = recover() }()
						rt.update(target, fmt.Sprintf("u%d", i))
					}()
				}
				time.Sleep(3 * time.Millisecond)
			}
		}(w)
	}
	time.Sleep(150 * time.Millisecond)

	var bundles []recovery.ConnectionBundle
	var cursor string
	for round := 0; round < 3; round++ {
		c := rt.open(cursor)
		time.Sleep(250 * time.Millisecond)
		cursor = c.last() // closed while writers are still active: events may be in flight
		c.close()
		bundle := rt.bundle(c)
		bundle.PlannedClose = true // this close is deliberately followed by a reconnect
		bundles = append(bundles, bundle)
		time.Sleep(60 * time.Millisecond)
	}
	c := rt.open(cursor)
	time.Sleep(250 * time.Millisecond)
	stopOnce.Do(func() { close(stop) })
	wg.Wait()
	time.Sleep(300 * time.Millisecond)
	c.close()
	bundles = append(bundles, rt.bundle(c))

	in := rt.chain(bundles...)
	rep := recovery.ReconcileChain(in)

	// Ground truth: authorized rows after the first bind (and up to the last close) versus frames
	// the clients actually parsed, computed without the reconciler.
	delivered := map[[3]string]bool{}
	for _, b := range bundles {
		for _, f := range b.Client {
			if _, id, ok := strings.Cut(f.SSEID, "_j."); ok && f.RecordID != "" {
				delivered[[3]string{id, f.RecordID, f.Action}] = true
			}
		}
	}
	first := bundles[0].Observation.BindJournal
	last := bundles[len(bundles)-1].Observation.JournalAtClose
	trulyMissing := 0
	for _, row := range in.Journal {
		if journalKeyAfter(row.Xid, row.Created, row.ID, first.Xid, first.Created, first.ID) &&
			!journalKeyAfter(row.Xid, row.Created, row.ID, last.Xid, last.Created, last.ID) {
			if a := rt.authorize(row); a.Known && a.Allowed && !delivered[[3]string{row.ID, row.RecordID, row.Op}] {
				trulyMissing++
			}
		}
	}
	t.Logf("verdict=%s reasons=%d trulyMissing=%d explained=%d unexplained=%d replayWindows=%d replayFrames=%d liveFrames=%d", rep.Verdict, len(rep.Reasons), trulyMissing, rep.ExplainedMissing, rep.UnexplainedMissing, rep.ReplayWindows, rep.ReplayFrames, rep.LiveFrames)
	if rep.Verdict == recovery.VerdictGap && rep.UnexplainedMissing == 0 && trulyMissing > 0 && rep.ExplainedMissing == 0 {
		t.Fatalf("a gap with missing rows must be classified as explained or unexplained: %+v", rep)
	}
	for _, reason := range rep.Reasons {
		// The server records a write only after the frame was flushed and before the connection is
		// reported closed, so a client can never have parsed a frame the observer did not account for.
		// A disagreement in either direction would be a connection-close accounting defect.
		if strings.Contains(reason, "client parsed") || strings.Contains(reason, "client frame") && strings.Contains(reason, "differs") {
			t.Fatalf("connection-close accounting mismatch between the server and the client: %s", reason)
		}
		if len(reason) > 400 {
			reason = reason[:400]
		}
		t.Logf("reason: %s", reason)
	}
	if rep.Verdict == recovery.VerdictViolation {
		t.Fatalf("authorization violation under churn: %v", rep.Reasons)
	}
	if rep.Verdict == recovery.VerdictComplete && trulyMissing > 0 {
		t.Fatalf("reconciler credited a chain with %d undelivered authorized rows", trulyMissing)
	}
	if trulyMissing > 0 && rep.Verdict == recovery.VerdictComplete {
		t.Fatal("unknown gap was credited")
	}
}

// journalKeyAfter orders by commit fence, then statement time, then id, like the server journal.
func journalKeyAfter(ax, ac, ai, bx, bc, bi string) bool {
	x, _ := strconv.ParseUint(ax, 10, 64)
	y, _ := strconv.ParseUint(bx, 10, 64)
	if x != y {
		return x > y
	}
	if ac != bc {
		return ac > bc
	}
	return ai > bi
}
