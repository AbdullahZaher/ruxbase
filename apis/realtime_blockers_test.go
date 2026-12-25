// Regression tests for the realtime release blockers: writes made during
// delivery, repeated deletes of one record id, resumes forwarded to another
// node, and one subscriber or tenant forcing others to resynchronize.

package apis_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
	"github.com/AbdullahZaher/ruxbase/tools/subscriptions"
)

type rtNode struct {
	app *tests.TestApp
	url string
}

func rtNodes(t *testing.T, total int, clusterMode bool) []rtNode {
	t.Helper()
	return rtNodesServing(t, total, clusterMode, func(app *tests.TestApp) core.App { return app })
}

// rtNodesServing serves the value returned by wrap for each node app.
func rtNodesServing(t *testing.T, total int, clusterMode bool, wrap func(*tests.TestApp) core.App) []rtNode {
	t.Helper()
	db, err := tests.NewFixturesTestDatabase()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tests.DropTestDatabase(db.Name) })
	nodes := make([]rtNode, total)
	for i := range nodes {
		app, err := tests.NewTestAppWithConfig(core.BaseAppConfig{DatabaseURL: db.URL, ClusterMode: clusterMode})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(app.Cleanup)
		router, err := apis.NewRouter(wrap(app))
		if err != nil {
			t.Fatal(err)
		}
		mux, err := router.BuildMux()
		if err != nil {
			t.Fatal(err)
		}
		if clusterMode {
			select {
			case <-app.Cluster().Ready():
			case <-time.After(5 * time.Second):
				t.Fatal("cluster LISTEN timeout")
			}
		}
		srv := httptest.NewServer(mux)
		t.Cleanup(func() { srv.CloseClientConnections(); srv.Close() })
		nodes[i] = rtNode{app: app, url: srv.URL}
	}
	return nodes
}

type rtEvent struct{ name, id, data string }

type rtStream struct {
	clientID string
	cancel   context.CancelFunc
	mu       sync.Mutex
	events   []rtEvent
}

func (s *rtStream) snapshot() []rtEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]rtEvent(nil), s.events...)
}

func (s *rtStream) waitFor(t *testing.T, timeout time.Duration, done func([]rtEvent) bool) []rtEvent {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		events := s.snapshot()
		if done(events) || time.Now().After(deadline) {
			return events
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func rtConnect(t *testing.T, base, lastEventID string) *rtStream {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/realtime", nil)
	if err != nil {
		t.Fatal(err)
	}
	if lastEventID != "" {
		req.Header.Set("Last-Event-ID", lastEventID)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	s := &rtStream{cancel: cancel}
	connected := make(chan string, 1)
	go func() {
		defer resp.Body.Close()
		scanner := bufio.NewScanner(resp.Body)
		scanner.Buffer(make([]byte, 64*1024), 1<<20)
		var ev rtEvent
		for scanner.Scan() {
			line := scanner.Text()
			switch {
			case strings.HasPrefix(line, "id:"):
				ev.id = strings.TrimSpace(line[3:])
			case strings.HasPrefix(line, "event:"):
				ev.name = strings.TrimSpace(line[6:])
			case strings.HasPrefix(line, "data:"):
				ev.data = strings.TrimSpace(line[5:])
			case line == "" && ev.name != "":
				if ev.name == "PB_CONNECT" {
					connected <- ev.id
				} else {
					s.mu.Lock()
					s.events = append(s.events, ev)
					s.mu.Unlock()
				}
				ev = rtEvent{}
			}
		}
	}()
	t.Cleanup(cancel)
	select {
	case s.clientID = <-connected:
	case <-time.After(5 * time.Second):
		t.Fatal("no PB_CONNECT")
	}
	return s
}

func rtSubscribe(t *testing.T, base, clientID, token, tenant string, subs ...string) (int, string, time.Duration) {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"clientId": clientID, "subscriptions": subs})
	req, err := http.NewRequest(http.MethodPost, base+"/api/realtime", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", token)
	}
	if tenant != "" {
		req.Header.Set("X-Tenant-Id", tenant)
	}
	start := time.Now()
	resp, err := (&http.Client{Timeout: 60 * time.Second}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, strings.TrimSpace(string(raw)), time.Since(start)
}

func rtCollection(t *testing.T, app core.App, name, rule string, fields ...core.Field) *core.Collection {
	t.Helper()
	col := core.NewBaseCollection(name)
	col.ListRule, col.ViewRule = &rule, &rule
	col.Fields.Add(&core.TextField{Name: "title"})
	col.Fields.Add(fields...)
	if err := app.Save(col); err != nil {
		t.Fatal(err)
	}
	return col
}

func rtSave(t *testing.T, app core.App, col *core.Collection, values map[string]any) *core.Record {
	t.Helper()
	rec := core.NewRecord(col)
	for k, v := range values {
		rec.Set(k, v)
	}
	if err := app.Save(rec); err != nil {
		t.Fatal(err)
	}
	return rec
}

func rtCountRecords(events []rtEvent) (records int, resync string) {
	for _, e := range events {
		if e.name == "PB_RESYNC_REQUIRED" {
			resync = e.data
			continue
		}
		records++
	}
	return records, resync
}

// Invariant: a subscribe request for a live client that the owning node accepts
// must not be reported as "Missing or invalid client id", whichever node
// receives it.
func TestRealtimeRelease_CrossNodeSubscribeDuringSlowReplay(t *testing.T) {
	const missed = 40
	const perRecord = 150 * time.Millisecond // 40 x 150ms = 6s, above the 5s forwardTimeout

	nodes := rtNodes(t, 2, true)
	a, b := nodes[0], nodes[1]
	col := rtCollection(t, a.app, "rt_posts", "")

	var slow atomic.Bool
	a.app.OnRecordEnrich("rt_posts").BindFunc(func(e *core.RecordEnrichEvent) error {
		if slow.Load() {
			time.Sleep(perRecord)
		}
		return e.Next()
	})

	first := rtConnect(t, a.url, "")
	if status, body, _ := rtSubscribe(t, a.url, first.clientID, "", "", col.Name+"/*"); status != 204 {
		t.Fatalf("initial subscribe: %d %s", status, body)
	}
	rtSave(t, a.app, col, map[string]any{"title": "anchor"})
	anchor := first.waitFor(t, 5*time.Second, func(e []rtEvent) bool { return len(e) > 0 })
	if len(anchor) == 0 {
		t.Fatal("no anchor event")
	}
	cursor := anchor[0].id
	first.cancel()
	for i := range missed {
		rtSave(t, a.app, col, map[string]any{"title": fmt.Sprintf("missed-%02d", i)})
	}

	run := func(t *testing.T, via rtNode, isSlow bool) {
		slow.Store(isSlow)
		defer slow.Store(false)
		stream := rtConnect(t, a.url, cursor) // the stream is always on node A
		status, body, took := rtSubscribe(t, via.url, stream.clientID, "", "", col.Name+"/*")
		atResponse, _ := rtCountRecords(stream.snapshot())
		final, resync := rtCountRecords(stream.waitFor(t, 15*time.Second, func(e []rtEvent) bool {
			n, _ := rtCountRecords(e)
			return n >= missed
		}))
		t.Logf("status=%d took=%s replayedAtResponse=%d replayedFinally=%d resync=%q body=%s",
			status, took.Round(time.Millisecond), atResponse, final, resync, body)
		if status != http.StatusNoContent {
			t.Errorf("subscribe of a live client answered %d after %s while the owning node replayed %d/%d events",
				status, took.Round(time.Millisecond), final, missed)
		}
		stream.cancel()
	}

	t.Run("control_other_node_fast_replay", func(t *testing.T) { run(t, b, false) })
	t.Run("control_same_node_slow_replay", func(t *testing.T) { run(t, a, true) })
	t.Run("other_node_slow_replay", func(t *testing.T) { run(t, b, true) })
}

type rtTenants struct {
	node      rtNode
	col       *core.Collection
	tenantA   string
	tenantB   string
	tokenA    string
	subscribe string
}

func rtTenantFixture(t *testing.T) rtTenants {
	t.Helper()
	node := rtNodes(t, 1, true)[0]
	users, err := node.app.FindCollectionByNameOrId("users")
	if err != nil {
		t.Fatal(err)
	}
	users.Fields.Add(&core.TextField{Name: "tenant_id"})
	if err := node.app.Save(users); err != nil {
		t.Fatal(err)
	}
	a, err := node.app.CreateTenant("Release A", "rt-a")
	if err != nil {
		t.Fatal(err)
	}
	b, err := node.app.CreateTenant("Release B", "rt-b")
	if err != nil {
		t.Fatal(err)
	}
	user := core.NewRecord(users)
	user.SetEmail("rt-a@example.invalid")
	user.SetRandomPassword()
	user.Set("tenant_id", a.Id)
	if err := node.app.Save(user); err != nil {
		t.Fatal(err)
	}
	if _, err := node.app.AddTenantMember(a.Id, user.Id, core.RoleMember); err != nil {
		t.Fatal(err)
	}
	token, err := user.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}
	col := rtCollection(t, node.app, "rt_docs", "tenant_id = @request.auth.tenant_id",
		&core.TextField{Name: "tenant_id", Required: true})
	return rtTenants{node: node, col: col, tenantA: a.Id, tenantB: b.Id, tokenA: token, subscribe: col.Name + "/*"}
}

// reconnectAfter delivers one anchor event to tenant A, disconnects, runs
// offline, then resumes from the anchor and returns what tenant A received.
func (f rtTenants) reconnectAfter(t *testing.T, offline func()) (int, string) {
	t.Helper()
	first := rtConnect(t, f.node.url, "")
	if status, body, _ := rtSubscribe(t, f.node.url, first.clientID, f.tokenA, f.tenantA, f.subscribe); status != 204 {
		t.Fatalf("initial subscribe: %d %s", status, body)
	}
	rtSave(t, f.node.app, f.col, map[string]any{"title": "anchor", "tenant_id": f.tenantA})
	anchor := first.waitFor(t, 5*time.Second, func(e []rtEvent) bool { return len(e) > 0 })
	if len(anchor) == 0 {
		t.Fatal("no anchor event")
	}
	first.cancel()
	offline()
	resumed := rtConnect(t, f.node.url, anchor[0].id)
	status, body, _ := rtSubscribe(t, f.node.url, resumed.clientID, f.tokenA, f.tenantA, f.subscribe)
	if status != 204 {
		t.Fatalf("resume subscribe: %d %s", status, body)
	}
	events := resumed.waitFor(t, 2*time.Second, func([]rtEvent) bool { return false })
	resumed.cancel()
	return rtCountRecords(events)
}

func (f rtTenants) doc(t *testing.T, tenant, title string) *core.Record {
	return rtSave(t, f.node.app, f.col, map[string]any{"title": title, "tenant_id": tenant})
}

// Invariant: another tenant's activity must not force tenant A into a full
// resynchronization.
func TestRealtimeRelease_OtherTenantActivityForcesResync(t *testing.T) {
	f := rtTenantFixture(t)
	check := func(t *testing.T, offline func()) {
		records, resync := f.reconnectAfter(t, offline)
		t.Logf("tenant A replayed=%d resync=%q", records, resync)
		if resync != "" || records != 2 {
			t.Errorf("tenant A has 2 missed events of its own, got replayed=%d resync=%s", records, resync)
		}
	}
	t.Run("control_other_tenant_creates_a_record", func(t *testing.T) {
		check(t, func() {
			f.doc(t, f.tenantA, "a1")
			f.doc(t, f.tenantB, "b1")
			f.doc(t, f.tenantA, "a2")
		})
	})
	t.Run("other_tenant_creates_and_deletes_a_record", func(t *testing.T) {
		check(t, func() {
			f.doc(t, f.tenantA, "a1")
			b1 := f.doc(t, f.tenantB, "b1")
			if err := f.node.app.Delete(b1); err != nil {
				t.Fatal(err)
			}
			f.doc(t, f.tenantA, "a2")
		})
	})
	t.Run("other_tenant_writes_101_records", func(t *testing.T) {
		check(t, func() {
			f.doc(t, f.tenantA, "a1")
			for i := range 101 {
				f.doc(t, f.tenantB, fmt.Sprintf("b-%03d", i))
			}
			f.doc(t, f.tenantA, "a2")
		})
	})
}

// Invariant: realtimeFrontierWriteWait bounds (2s) how long a record write waits
// for live delivery. A slow delivery must not hold an unrelated write longer.
func TestRealtimeRelease_SlowDeliveryStallsUnrelatedWrite(t *testing.T) {
	const deliveryCost = 6 * time.Second
	const bound = 3 * time.Second // 2s write wait plus margin

	for _, clusterMode := range []bool{false, true} {
		t.Run(fmt.Sprintf("cluster=%v", clusterMode), func(t *testing.T) {
			app := rtNodes(t, 1, clusterMode)[0].app
			feed := rtCollection(t, app, "rt_feed", "")
			other := rtCollection(t, app, "rt_other", "")

			started := make(chan struct{})
			var once sync.Once
			app.OnRecordEnrich("rt_feed").BindFunc(func(e *core.RecordEnrichEvent) error {
				once.Do(func() {
					close(started)
					time.Sleep(deliveryCost)
				})
				return e.Next()
			})

			client := subscriptions.NewDefaultClient()
			client.Subscribe("rt_feed/*")
			app.SubscriptionsBroker().Register(client)
			stop := make(chan struct{})
			defer close(stop)
			go func() {
				for {
					select {
					case <-client.Channel():
					case <-stop:
						return
					}
				}
			}()

			// control: an unrelated write while nothing is being delivered
			t0 := time.Now()
			rtSave(t, app, other, map[string]any{"title": "control"})
			control := time.Since(t0)

			done := make(chan time.Duration, 1)
			go func() {
				start := time.Now()
				rec := core.NewRecord(feed)
				rec.Set("title", "slow")
				if err := app.Save(rec); err != nil {
					t.Error(err)
				}
				done <- time.Since(start)
			}()
			select {
			case <-started:
			case <-time.After(10 * time.Second):
				t.Fatal("delivery never started")
			}
			start := time.Now()
			rtSave(t, app, other, map[string]any{"title": "unrelated"})
			took := time.Since(start)
			t.Logf("control=%s unrelatedDuringDelivery=%s ownWrite=%s",
				control.Round(time.Millisecond), took.Round(time.Millisecond), (<-done).Round(time.Millisecond))
			if took > bound {
				t.Errorf("an unrelated write waited %s behind one %s delivery (bound %s)",
					took.Round(time.Millisecond), deliveryCost, bound)
			}
		})
	}
}

// Invariant: a slow replay behind another node is never reported as an unknown
// client, even when it outlasts every forwarding deadline.
func TestRealtimeRelease_CrossNodeReplayLongerThanDeadline(t *testing.T) {
	const missed = 40
	nodes := rtNodes(t, 2, true)
	a, b := nodes[0], nodes[1]
	col := rtCollection(t, a.app, "rt_long", "")
	var slow atomic.Bool
	a.app.OnRecordEnrich("rt_long").BindFunc(func(e *core.RecordEnrichEvent) error {
		if slow.Load() {
			time.Sleep(420 * time.Millisecond)
		}
		return e.Next()
	})
	first := rtConnect(t, a.url, "")
	rtSubscribe(t, a.url, first.clientID, "", "", col.Name+"/*")
	rtSave(t, a.app, col, map[string]any{"title": "anchor"})
	anchor := first.waitFor(t, 5*time.Second, func(e []rtEvent) bool { return len(e) > 0 })
	first.cancel()
	for i := range missed {
		rtSave(t, a.app, col, map[string]any{"title": fmt.Sprintf("m-%02d", i)})
	}
	slow.Store(true)
	stream := rtConnect(t, a.url, anchor[0].id)
	status, body, took := rtSubscribe(t, b.url, stream.clientID, "", "", col.Name+"/*")
	t.Logf("status=%d took=%s body=%s", status, took.Round(time.Millisecond), body)
	if status == 404 {
		t.Errorf("a live client accepted by the other node was reported as unknown")
	}
	stream.cancel()
}

// Invariant: a write made by a hook during live delivery returns, and the node
// keeps accepting writes.
func TestRealtimeRelease_WriteFromEnrichHookDuringDelivery(t *testing.T) {
	app := rtNodes(t, 1, false)[0].app
	feed := rtCollection(t, app, "rt_hook_feed", "")
	audit := rtCollection(t, app, "rt_hook_audit", "")
	other := rtCollection(t, app, "rt_hook_other", "")
	var once sync.Once
	nested := make(chan struct{})
	app.OnRecordEnrich("rt_hook_feed").BindFunc(func(e *core.RecordEnrichEvent) error {
		once.Do(func() {
			rec := core.NewRecord(audit)
			rec.Set("title", "read")
			if err := e.App.Save(rec); err != nil {
				t.Error(err)
			}
			close(nested)
		})
		return e.Next()
	})
	client := subscriptions.NewDefaultClient()
	client.Subscribe("rt_hook_feed/*")
	app.SubscriptionsBroker().Register(client)
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		for {
			select {
			case <-client.Channel():
			case <-stop:
				return
			}
		}
	}()
	save := func(col *core.Collection) {
		go func() {
			rec := core.NewRecord(col)
			rec.Set("title", "x")
			_ = app.Save(rec)
		}()
	}
	save(feed)
	select {
	case <-nested:
	case <-time.After(12 * time.Second):
		t.Fatal("deadlock: the write made inside the enrich hook did not return")
	}
	done := make(chan error, 1)
	go func() {
		rec := core.NewRecord(other)
		rec.Set("title", "y")
		done <- app.Save(rec)
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(8 * time.Second):
		t.Fatal("a later unrelated write is still blocked")
	}
}

// Invariant: one tenant's subscription filter cannot force another tenant's
// resuming client to resynchronize.
func TestRealtimeRelease_OtherTenantFilterErrorForcesResync(t *testing.T) {
	f := rtTenantFixture(t)
	users, err := f.node.app.FindCollectionByNameOrId("users")
	if err != nil {
		t.Fatal(err)
	}
	userB := core.NewRecord(users)
	userB.SetEmail("rt-b@example.invalid")
	userB.SetRandomPassword()
	userB.Set("tenant_id", f.tenantB)
	if err := f.node.app.Save(userB); err != nil {
		t.Fatal(err)
	}
	if _, err := f.node.app.AddTenantMember(f.tenantB, userB.Id, core.RoleMember); err != nil {
		t.Fatal(err)
	}
	tokenB, err := userB.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}
	for name, filter := range map[string]string{
		"control_filter_matches_nothing":  "title = 'zzz'",
		"filter_that_cannot_be_evaluated": "geoDistance(title, title, 0, 0) < 1",
	} {
		t.Run(name, func(t *testing.T) {
			opts, _ := json.Marshal(map[string]any{"query": map[string]string{"filter": filter}})
			topic := f.col.Name + "/*?options=" + url.QueryEscape(string(opts))
			records, resync := f.reconnectAfter(t, func() {
				bad := rtConnect(t, f.node.url, "")
				if status, body, _ := rtSubscribe(t, f.node.url, bad.clientID, tokenB, f.tenantB, topic); status != 204 {
					t.Fatalf("tenant B subscribe: %d %s", status, body)
				}
				f.doc(t, f.tenantA, "a1")
				f.doc(t, f.tenantB, "b1")
				time.Sleep(500 * time.Millisecond)
				f.doc(t, f.tenantA, "a2")
				bad.cancel()
			})
			if resync != "" || records != 2 {
				t.Errorf("tenant A replayed=%d resync=%q", records, resync)
			}
		})
	}
}

// Invariant: every committed delete reaches a connected, authorized subscriber
// once, with the data of the generation that was deleted.
func TestRealtimeRelease_DeleteRecreateDelete(t *testing.T) {
	for _, mode := range []string{"control_fast", "slow_sequential", "slow_independent", "stalled_horizon_sequential"} {
		t.Run(mode, func(t *testing.T) {
			node := rtNodes(t, 1, false)[0]
			app := node.app
			col := rtCollection(t, app, "rt_gen", "")
			// the slow hook is on another collection: events of a collection with
			// enrich hooks skip the versions that were already deleted
			app.OnRecordEnrich().UnbindAll()
			slowCol := rtCollection(t, app, "rt_slow", "")
			started := make(chan struct{})
			var once sync.Once
			app.OnRecordEnrich(slowCol.Name).BindFunc(func(e *core.RecordEnrichEvent) error {
				if e.Record.GetString("title") == "slow" {
					once.Do(func() { close(started) })
					time.Sleep(7 * time.Second)
				}
				return e.Next()
			})
			stream := rtConnect(t, node.url, "")
			if st, body, _ := rtSubscribe(t, node.url, stream.clientID, "", "", col.Name+"/*", slowCol.Name+"/*"); st != 204 {
				t.Fatalf("subscribe: %d %s", st, body)
			}
			const id = "genrecord000001"
			newGen := func(title string) *core.Record {
				r := core.NewRecord(col)
				r.Id = id
				r.Set("title", title)
				return r
			}
			x := rtSave(t, app, slowCol, map[string]any{"title": "x"})
			gen1 := newGen("gen1")
			if err := app.Save(gen1); err != nil {
				t.Fatal(err)
			}
			stream.waitFor(t, 5*time.Second, func(e []rtEvent) bool { return len(e) >= 2 })

			var wg sync.WaitGroup
			xDone := func() {}
			switch mode {
			case "slow_sequential", "slow_independent":
				wg.Add(1)
				go func() {
					defer wg.Done()
					x.Set("title", "slow")
					if err := app.Save(x); err != nil {
						t.Error(err)
					}
				}()
				select {
				case <-started:
				case <-time.After(10 * time.Second):
					t.Fatal("delivery never started")
				}
			case "stalled_horizon_sequential":
				// an unrelated open write transaction holds the release horizon
				tx := make(chan struct{})
				held := make(chan struct{})
				wg.Add(1)
				go func() {
					defer wg.Done()
					_ = app.RunInTransaction(func(txApp core.App) error {
						var xid string
						if err := txApp.DB().NewQuery("SELECT pg_current_xact_id()::text").Row(&xid); err != nil {
							t.Error(err)
						}
						close(held)
						<-tx
						return nil
					})
				}()
				<-held
				x.Set("title", "x2")
				if err := app.Save(x); err != nil { // waits the bound, marks the loop stalled
					t.Fatal(err)
				}
				xDone = func() { close(tx) }
			default:
				x.Set("title", "x2")
				if err := app.Save(x); err != nil {
					t.Fatal(err)
				}
			}

			rowsOf := func() int {
				var n int
				_ = app.ConcurrentDB().NewQuery("SELECT count(*) FROM _realtime_events WHERE record_id='" + id + "'").Row(&n)
				return n
			}
			start := time.Now()
			if mode == "slow_independent" {
				// independent requests: each starts once the previous one has COMMITTED
				step := func(want int, fn func() error) {
					wg.Add(1)
					go func() {
						defer wg.Done()
						if err := fn(); err != nil {
							t.Error(err)
						}
					}()
					for deadline := time.Now().Add(10 * time.Second); rowsOf() < want; {
						if time.Now().After(deadline) {
							t.Fatal("commit not visible")
						}
						time.Sleep(20 * time.Millisecond)
					}
				}
				step(2, func() error {
					r, err := app.FindRecordById(col, id)
					if err != nil {
						return err
					}
					return app.Delete(r)
				})
				step(3, func() error { return app.Save(newGen("gen2")) })
				step(4, func() error {
					r, err := app.FindRecordById(col, id)
					if err != nil {
						return err
					}
					return app.Delete(r)
				})
			} else {
				if err := app.Delete(gen1); err != nil {
					t.Fatal(err)
				}
				gen2 := newGen("gen2")
				if err := app.Save(gen2); err != nil {
					t.Fatal(err)
				}
				if err := app.Delete(gen2); err != nil {
					t.Fatal(err)
				}
			}
			took := time.Since(start)
			xDone()
			wg.Wait()
			stream.waitFor(t, 12*time.Second, func(e []rtEvent) bool { return len(e) >= 7 })
			time.Sleep(1500 * time.Millisecond)
			events := stream.snapshot()

			var got []string
			for _, e := range events {
				var d struct {
					Action string `json:"action"`
					Record struct {
						ID    string `json:"id"`
						Title string `json:"title"`
					} `json:"record"`
				}
				_ = json.Unmarshal([]byte(e.data), &d)
				if d.Record.ID == id {
					_, j, _ := strings.Cut(e.id, "_j.")
					got = append(got, d.Action+":"+d.Record.Title+"#"+j[len(j)-4:])
				}
			}
			var journal []struct {
				ID string `db:"id"`
				Op string `db:"op"`
			}
			_ = app.ConcurrentDB().NewQuery("SELECT id, op FROM _realtime_events WHERE record_id='" + id + "' ORDER BY commit_xid, created, id COLLATE \"C\"").All(&journal)
			var want []string
			for i, j := range journal {
				gen := "gen1"
				if i >= 2 {
					gen = "gen2"
				}
				want = append(want, j.Op+":"+gen+"#"+j.ID[len(j.ID)-4:])
			}
			t.Logf("mode=%s writerTime=%s\n   journal=%v\n   client =%v", mode, took.Round(time.Millisecond), want, got)
			if strings.Join(got, ",") != strings.Join(want, ",") {
				t.Errorf("client stream differs from journal: want %v got %v", want, got)
			}
		})
	}
}

// Invariant: deleting a recreated id inside one transaction, and a rolled back
// delete, still give the subscriber exactly the committed changes in order.
func TestRealtimeRelease_DeleteWithinTransactions(t *testing.T) {
	node := rtNodes(t, 1, false)[0]
	app := node.app
	// a repeated delete of an id is sent from its capture, without the counting enrich hook it has content
	app.OnRecordEnrich().UnbindAll()
	col := rtCollection(t, app, "rt_tx", "")
	stream := rtConnect(t, node.url, "")
	if st, body, _ := rtSubscribe(t, node.url, stream.clientID, "", "", col.Name+"/*"); st != 204 {
		t.Fatalf("subscribe: %d %s", st, body)
	}
	const id = "genrecord000001"
	newGen := func(title string) *core.Record {
		r := core.NewRecord(col)
		r.Id = id
		r.Set("title", title)
		return r
	}
	gen1 := newGen("gen1")
	if err := app.Save(gen1); err != nil {
		t.Fatal(err)
	}
	stream.waitFor(t, 5*time.Second, func(e []rtEvent) bool { return len(e) >= 1 })

	rollback := errors.New("rollback")
	err := app.RunInTransaction(func(txApp core.App) error {
		r, err := txApp.FindRecordById(col.Name, id)
		if err != nil {
			return err
		}
		if err := txApp.Delete(r); err != nil {
			return err
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatal(err)
	}

	err = app.RunInTransaction(func(txApp core.App) error {
		r, err := txApp.FindRecordById(col.Name, id)
		if err != nil {
			return err
		}
		if err := txApp.Delete(r); err != nil {
			return err
		}
		gen2 := newGen("gen2")
		if err := txApp.Save(gen2); err != nil {
			return err
		}
		return txApp.Delete(gen2)
	})
	if err != nil {
		t.Fatal(err)
	}

	stream.waitFor(t, 10*time.Second, func(e []rtEvent) bool { return len(e) >= 4 })
	time.Sleep(time.Second)
	var got []string
	for _, e := range stream.snapshot() {
		var d struct {
			Action string `json:"action"`
			Record struct {
				Title string `json:"title"`
			} `json:"record"`
		}
		_ = json.Unmarshal([]byte(e.data), &d)
		got = append(got, d.Action+":"+d.Record.Title)
	}
	want := "create:gen1,delete:gen1,create:gen2,delete:gen2"
	if strings.Join(got, ",") != want {
		t.Errorf("want %s got %v", want, got)
	}
}

// rtDeleteSequence reads the titles of the delete and create events a stream received.
func rtActions(events []rtEvent) string {
	var got []string
	for _, e := range events {
		var d struct {
			Action string `json:"action"`
			Record struct {
				Title string `json:"title"`
			} `json:"record"`
		}
		_ = json.Unmarshal([]byte(e.data), &d)
		got = append(got, d.Action+":"+d.Record.Title)
	}
	return strings.Join(got, ",")
}

// Invariant: a transaction that deletes one record id three times gives the subscriber each delete with
// the data of its own generation.
func TestRealtimeRelease_TripleDeleteInOneTransaction(t *testing.T) {
	node := rtNodes(t, 1, false)[0]
	app := node.app
	// a repeated delete of an id is sent from its capture, without the counting enrich hook it has content
	app.OnRecordEnrich().UnbindAll()
	col := rtCollection(t, app, "rt_triple", "")
	stream := rtConnect(t, node.url, "")
	if st, body, _ := rtSubscribe(t, node.url, stream.clientID, "", "", col.Name+"/*"); st != 204 {
		t.Fatalf("subscribe: %d %s", st, body)
	}
	const id = "genrecord000001"
	newGen := func(title string) *core.Record {
		r := core.NewRecord(col)
		r.Id = id
		r.Set("title", title)
		return r
	}
	if err := app.Save(newGen("gen1")); err != nil {
		t.Fatal(err)
	}
	stream.waitFor(t, 5*time.Second, func(e []rtEvent) bool { return len(e) >= 1 })

	lo := rtXidNow(t, app)
	err := app.RunInTransaction(func(txApp core.App) error {
		r, err := txApp.FindRecordById(col.Name, id)
		if err != nil {
			return err
		}
		if err := txApp.Delete(r); err != nil {
			return err
		}
		for _, title := range []string{"gen2", "gen3"} {
			g := newGen(title)
			if err := txApp.Save(g); err != nil {
				return err
			}
			if err := txApp.Delete(g); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	const want = "create:gen1,delete:gen1,create:gen2,delete:gen2,create:gen3,delete:gen3"
	stream.waitFor(t, 10*time.Second, func(e []rtEvent) bool { return len(e) >= 6 })
	time.Sleep(time.Second)
	if got := rtActions(stream.snapshot()); got != want {
		t.Errorf("want %s got %s", want, got)
	}
	rtNoDeleteKeys(t, app, col.Name, []string{id}, lo, rtXidNow(t, app))
}

// Invariant: concurrent deletes of one record deliver one delete and leave no pre-authorized
// messages on any client afterwards.
func TestRealtimeRelease_ConcurrentDuplicateDeletesLeaveNoKey(t *testing.T) {
	node := rtNodes(t, 1, false)[0]
	app := node.app
	col := rtCollection(t, app, "rt_dup", "")
	stream := rtConnect(t, node.url, "")
	if st, body, _ := rtSubscribe(t, node.url, stream.clientID, "", "", col.Name+"/*"); st != 204 {
		t.Fatalf("subscribe: %d %s", st, body)
	}
	rec := rtSave(t, app, col, map[string]any{"title": "dup"})
	stream.waitFor(t, 5*time.Second, func(e []rtEvent) bool { return len(e) >= 1 })

	var lo, hi string
	if err := app.DB().NewQuery("SELECT pg_current_xact_id()::text").Row(&lo); err != nil {
		t.Fatal(err)
	}
	const racers = 8
	ready, start := make(chan struct{}, racers), make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < racers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r, err := app.FindRecordById(col.Name, rec.Id)
			ready <- struct{}{}
			<-start
			if err == nil {
				_ = app.Delete(r)
			}
		}()
	}
	for i := 0; i < racers; i++ {
		<-ready
	}
	close(start)
	wg.Wait()
	if err := app.DB().NewQuery("SELECT pg_current_xact_id()::text").Row(&hi); err != nil {
		t.Fatal(err)
	}
	stream.waitFor(t, 10*time.Second, func(e []rtEvent) bool { return len(e) >= 2 })
	time.Sleep(2 * time.Second)

	if got := rtActions(stream.snapshot()); got != "create:dup,delete:dup" {
		t.Errorf("want create:dup,delete:dup got %s", got)
	}
	loX, _ := strconv.ParseUint(lo, 10, 64)
	hiX, _ := strconv.ParseUint(hi, 10, 64)
	for _, c := range app.SubscriptionsBroker().Clients() {
		for x := loX; x <= hiX; x++ {
			key := "delete/" + col.Name + "/" + rec.Id + "/" + strconv.FormatUint(x, 10)
			if c.Get(key) != nil {
				t.Errorf("client %s still holds %s", c.Id(), key)
			}
		}
		if c.Get("delete/"+col.Name+"/"+rec.Id) != nil {
			t.Errorf("client %s still holds the unsealed key", c.Id())
		}
	}
}

// Invariant: deleting a parent with cascading children gives the subscriber of the children one
// delete per child, each with its own data.
func TestRealtimeRelease_CascadeDeleteKeepsEachChild(t *testing.T) {
	node := rtNodes(t, 1, false)[0]
	app := node.app
	parent := rtCollection(t, app, "rt_parent", "")
	child := rtCollection(t, app, "rt_child", "", &core.RelationField{Name: "parent", CollectionId: parent.Id, CascadeDelete: true})
	stream := rtConnect(t, node.url, "")
	if st, body, _ := rtSubscribe(t, node.url, stream.clientID, "", "", child.Name+"/*"); st != 204 {
		t.Fatalf("subscribe: %d %s", st, body)
	}
	p := rtSave(t, app, parent, map[string]any{"title": "p"})
	for _, title := range []string{"c1", "c2", "c3"} {
		rtSave(t, app, child, map[string]any{"title": title, "parent": p.Id})
	}
	stream.waitFor(t, 5*time.Second, func(e []rtEvent) bool { return len(e) >= 3 })
	if err := app.Delete(p); err != nil {
		t.Fatal(err)
	}
	stream.waitFor(t, 10*time.Second, func(e []rtEvent) bool { return len(e) >= 6 })
	time.Sleep(time.Second)
	deleted := map[string]bool{}
	for _, part := range strings.Split(rtActions(stream.snapshot()), ",") {
		if strings.HasPrefix(part, "delete:") {
			deleted[strings.TrimPrefix(part, "delete:")] = true
		}
	}
	for _, title := range []string{"c1", "c2", "c3"} {
		if !deleted[title] {
			t.Errorf("no delete event for %s: %s", title, rtActions(stream.snapshot()))
		}
	}
}

// Invariant: a delete that removes no row (it lost a race for the row) leaves no pre-authorized
// messages on any client, and the delete that did remove it is delivered once.
func TestRealtimeRelease_ZeroRowDeleteLeavesNoKey(t *testing.T) {
	node := rtNodes(t, 1, false)[0]
	app := node.app
	parent := rtCollection(t, app, "rt_zparent", "")
	child := rtCollection(t, app, "rt_zchild", "", &core.RelationField{Name: "parent", CollectionId: parent.Id, CascadeDelete: true})
	stream := rtConnect(t, node.url, "")
	if st, body, _ := rtSubscribe(t, node.url, stream.clientID, "", "", parent.Name+"/*"); st != 204 {
		t.Fatalf("subscribe: %d %s", st, body)
	}
	p := rtSave(t, app, parent, map[string]any{"title": "zp"})
	rtSave(t, app, child, map[string]any{"title": "zc", "parent": p.Id})
	stream.waitFor(t, 5*time.Second, func(e []rtEvent) bool { return len(e) >= 1 })

	// The first delete pauses in its cascade, after its row is gone and before it commits.
	entered, once := make(chan struct{}), sync.Once{}
	app.OnRecordDeleteExecute(child.Name).BindFunc(func(e *core.RecordEvent) error {
		once.Do(func() {
			close(entered)
			time.Sleep(1500 * time.Millisecond)
		})
		return e.Next()
	})

	var lo, hi string
	if err := app.DB().NewQuery("SELECT pg_current_xact_id()::text").Row(&lo); err != nil {
		t.Fatal(err)
	}
	second, err := app.FindRecordById(parent.Name, p.Id)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_ = app.Delete(p)
	}()
	<-entered
	_ = app.Delete(second) // waits for the first delete's lock, then removes no row
	wg.Wait()
	if err := app.DB().NewQuery("SELECT pg_current_xact_id()::text").Row(&hi); err != nil {
		t.Fatal(err)
	}
	stream.waitFor(t, 10*time.Second, func(e []rtEvent) bool { return len(e) >= 2 })
	time.Sleep(2 * time.Second)

	if got := rtActions(stream.snapshot()); got != "create:zp,delete:zp" {
		t.Errorf("want create:zp,delete:zp got %s", got)
	}
	loX, _ := strconv.ParseUint(lo, 10, 64)
	hiX, _ := strconv.ParseUint(hi, 10, 64)
	for _, c := range app.SubscriptionsBroker().Clients() {
		for x := loX; x <= hiX; x++ {
			key := "delete/" + parent.Name + "/" + p.Id + "/" + strconv.FormatUint(x, 10)
			if c.Get(key) != nil {
				t.Errorf("client %s still holds %s", c.Id(), key)
			}
		}
		if c.Get("delete/"+parent.Name+"/"+p.Id) != nil {
			t.Errorf("client %s still holds the unsealed key", c.Id())
		}
	}
}

// rtNoDeleteKeys fails when any client still holds pre-authorized delete messages of the given
// records for a transaction between the two xids.
func rtNoDeleteKeys(t *testing.T, app core.App, collection string, ids []string, lo, hi string) {
	t.Helper()
	loX, _ := strconv.ParseUint(lo, 10, 64)
	hiX, _ := strconv.ParseUint(hi, 10, 64)
	for _, c := range app.SubscriptionsBroker().Clients() {
		for _, id := range ids {
			if c.Get("delete/"+collection+"/"+id) != nil {
				t.Errorf("client %s still holds the unsealed key of %s", c.Id(), id)
			}
			for x := loX; x <= hiX; x++ {
				if key := "delete/" + collection + "/" + id + "/" + strconv.FormatUint(x, 10); c.Get(key) != nil {
					t.Errorf("client %s still holds %s", c.Id(), key)
				}
			}
		}
	}
}

func rtXidNow(t *testing.T, app core.App) string {
	t.Helper()
	var xid string
	if err := app.DB().NewQuery("SELECT pg_current_xact_id()::text").Row(&xid); err != nil {
		t.Fatal(err)
	}
	return xid
}

// Invariant: a cascade that deletes many children gives one delete event per child, leaves no
// pre-authorized messages behind, and its delete request does not grow with the square of the size.
func TestRealtimeRelease_LargeCascadeDelete(t *testing.T) {
	node := rtNodes(t, 1, false)[0]
	app := node.app
	parent := rtCollection(t, app, "rt_bigparent", "")
	child := rtCollection(t, app, "rt_bigchild", "", &core.RelationField{Name: "parent", CollectionId: parent.Id, CascadeDelete: true})
	stream := rtConnect(t, node.url, "")
	if st, body, _ := rtSubscribe(t, node.url, stream.clientID, "", "", child.Name+"/*"); st != 204 {
		t.Fatalf("subscribe: %d %s", st, body)
	}
	p := rtSave(t, app, parent, map[string]any{"title": "p"})
	const children = 1500
	ids := make([]string, 0, children)
	for i := 0; i < children; i++ {
		ids = append(ids, rtSave(t, app, child, map[string]any{"title": fmt.Sprintf("c%d", i), "parent": p.Id}).Id)
	}
	stream.waitFor(t, 60*time.Second, func(e []rtEvent) bool { return len(e) >= children })
	lo := rtXidNow(t, app)
	start := time.Now()
	if err := app.Delete(p); err != nil {
		t.Fatal(err)
	}
	t.Logf("deleting the parent with %d children took %v", children, time.Since(start))
	stream.waitFor(t, 120*time.Second, func(e []rtEvent) bool { return len(e) >= 2*children })
	time.Sleep(2 * time.Second)
	deleted := map[string]bool{}
	for _, part := range strings.Split(rtActions(stream.snapshot()), ",") {
		if strings.HasPrefix(part, "delete:") {
			deleted[part] = true
		}
	}
	if len(deleted) != children {
		t.Errorf("want %d delete events, got %d", children, len(deleted))
	}
	rtNoDeleteKeys(t, app, child.Name, ids, lo, rtXidNow(t, app))
}

// Invariant: deletes made through the batch API are delivered once each, with their own data.
func TestRealtimeRelease_BatchDelete(t *testing.T) {
	node := rtNodes(t, 1, false)[0]
	app := node.app
	open := ""
	col := rtCollection(t, app, "rt_batch", "")
	col.DeleteRule = &open
	if err := app.Save(col); err != nil {
		t.Fatal(err)
	}
	app.Settings().Batch.Enabled = true
	if err := app.Save(app.Settings()); err != nil {
		t.Fatal(err)
	}
	stream := rtConnect(t, node.url, "")
	if st, body, _ := rtSubscribe(t, node.url, stream.clientID, "", "", col.Name+"/*"); st != 204 {
		t.Fatalf("subscribe: %d %s", st, body)
	}
	var requests []map[string]string
	var ids []string
	for i := 1; i <= 5; i++ {
		r := rtSave(t, app, col, map[string]any{"title": fmt.Sprintf("b%d", i)})
		ids = append(ids, r.Id)
		requests = append(requests, map[string]string{"method": "DELETE", "url": "/api/collections/" + col.Name + "/records/" + r.Id})
	}
	stream.waitFor(t, 5*time.Second, func(e []rtEvent) bool { return len(e) >= 5 })
	lo := rtXidNow(t, app)
	payload, _ := json.Marshal(map[string]any{"requests": requests})
	resp, err := http.Post(node.url+"/api/batch", "application/json", strings.NewReader(string(payload)))
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("batch: %d %s", resp.StatusCode, body)
	}
	stream.waitFor(t, 10*time.Second, func(e []rtEvent) bool { return len(e) >= 10 })
	time.Sleep(time.Second)
	deleted := map[string]int{}
	for _, part := range strings.Split(rtActions(stream.snapshot()), ",") {
		if strings.HasPrefix(part, "delete:") {
			deleted[part]++
		}
	}
	for i := 1; i <= 5; i++ {
		if deleted[fmt.Sprintf("delete:b%d", i)] != 1 {
			t.Errorf("delete:b%d delivered %d times: %v", i, deleted[fmt.Sprintf("delete:b%d", i)], deleted)
		}
	}
	rtNoDeleteKeys(t, app, col.Name, ids, lo, rtXidNow(t, app))
}

// The scoping above must not hide the subscriber's own uncertainty.
func TestRealtimeRelease_OwnTenantUncertaintyStillResyncs(t *testing.T) {
	f := rtTenantFixture(t)
	check := func(t *testing.T, code string, offline func()) {
		records, resync := f.reconnectAfter(t, offline)
		if records != 0 || !strings.Contains(resync, code) {
			t.Errorf("want %s, got replayed=%d resync=%q", code, records, resync)
		}
	}
	t.Run("own_record_created_and_deleted", func(t *testing.T) {
		check(t, "replay_unavailable", func() {
			if err := f.node.app.Delete(f.doc(t, f.tenantA, "gone")); err != nil {
				t.Fatal(err)
			}
		})
	})
	t.Run("own_record_moved_to_another_tenant_and_deleted", func(t *testing.T) {
		check(t, "replay_unavailable", func() {
			moved := f.doc(t, f.tenantA, "moved")
			moved.Set("tenant_id", f.tenantB)
			if err := f.node.app.Save(moved); err != nil {
				t.Fatal(err)
			}
			if err := f.node.app.Delete(moved); err != nil {
				t.Fatal(err)
			}
		})
	})
	t.Run("own_tenant_writes_101_records", func(t *testing.T) {
		check(t, "replay_window_exceeded", func() {
			for i := range 101 {
				f.doc(t, f.tenantA, fmt.Sprintf("a-%03d", i))
			}
		})
	})
}

// Invariant: a value a client sends, evaluated by a collection rule, cannot
// force other subscribers to resynchronize.
func TestRealtimeRelease_RequestValueRuleErrorIsNotAGap(t *testing.T) {
	node := rtNodes(t, 1, false)[0]
	col := rtCollection(t, node.app, "rt_geo", "geoDistance(@request.query.d, 0, 0, 0) >= 0")
	topic := func(value string) string {
		opts, _ := json.Marshal(map[string]any{"query": map[string]string{"d": value}})
		return col.Name + "/*?options=" + url.QueryEscape(string(opts))
	}
	subscribe := func(t *testing.T, stream *rtStream, value string) {
		if status, body, _ := rtSubscribe(t, node.url, stream.clientID, "", "", topic(value)); status != 204 {
			t.Fatalf("subscribe: %d %s", status, body)
		}
	}
	first := rtConnect(t, node.url, "")
	subscribe(t, first, "1")
	rtSave(t, node.app, col, map[string]any{"title": "anchor"})
	anchor := first.waitFor(t, 5*time.Second, func(e []rtEvent) bool { return len(e) > 0 })
	if len(anchor) == 0 {
		t.Fatal("no anchor event")
	}
	first.cancel()

	bad := rtConnect(t, node.url, "")
	subscribe(t, bad, "not-a-number")
	rtSave(t, node.app, col, map[string]any{"title": "a1"})
	time.Sleep(500 * time.Millisecond)
	rtSave(t, node.app, col, map[string]any{"title": "a2"})
	bad.cancel()

	resumed := rtConnect(t, node.url, anchor[0].id)
	subscribe(t, resumed, "1")
	records, resync := rtCountRecords(resumed.waitFor(t, 2*time.Second, func([]rtEvent) bool { return false }))
	if resync != "" || records != 2 {
		t.Errorf("replayed=%d resync=%q", records, resync)
	}
}

// A transaction that deletes one record id twice must announce the final delete
// even to a subscriber that holds prepared messages for only one of the two.
func TestRealtimeRelease_SubscribeBetweenTransactionDeletes(t *testing.T) {
	node := rtNodes(t, 1, false)[0]
	app := node.app
	// a repeated delete of an id is sent from its capture, without the counting enrich hook it has content
	app.OnRecordEnrich().UnbindAll()
	col := rtCollection(t, app, "rt_late", "")
	early := rtConnect(t, node.url, "")
	if st, body, _ := rtSubscribe(t, node.url, early.clientID, "", "", col.Name+"/*"); st != 204 {
		t.Fatalf("subscribe: %d %s", st, body)
	}
	rec := rtSave(t, app, col, map[string]any{"title": "one"})
	early.waitFor(t, 5*time.Second, func(e []rtEvent) bool { return len(e) >= 1 })

	late := rtConnect(t, node.url, "")
	err := app.RunInTransaction(func(tx core.App) error {
		return rtDeleteRecreateDelete(tx, col, rec.Id, func() error {
			st, body, _ := rtSubscribe(t, node.url, late.clientID, "", "", col.Name+"/*")
			if st != 204 {
				return fmt.Errorf("subscribe: %d %s", st, body)
			}
			return nil
		})
	})
	if err != nil {
		t.Fatal(err)
	}

	rtExpectActions(t, early, "create:one,delete:one,create:two,delete:two")
	rtExpectActions(t, late, "delete:one,create:two,delete:two")
}

// A failing delete of the same id drops the messages prepared for the delete
// that is still running; the transaction must announce both of its deletes.
func TestRealtimeRelease_FailedDeleteBetweenTransactionDeletes(t *testing.T) {
	node := rtNodes(t, 1, false)[0]
	app := node.app
	// a repeated delete of an id is sent from its capture, without the counting enrich hook it has content
	app.OnRecordEnrich().UnbindAll()
	col := rtCollection(t, app, "rt_veto", "")
	stream := rtConnect(t, node.url, "")
	if st, body, _ := rtSubscribe(t, node.url, stream.clientID, "", "", col.Name+"/*"); st != 204 {
		t.Fatalf("subscribe: %d %s", st, body)
	}
	rec := rtSave(t, app, col, map[string]any{"title": "one"})
	stream.waitFor(t, 5*time.Second, func(e []rtEvent) bool { return len(e) >= 1 })

	stale, err := app.FindRecordById(col.Name, rec.Id)
	if err != nil {
		t.Fatal(err)
	}
	var deletes int
	app.OnRecordDeleteExecute(col.Name).BindFunc(func(e *core.RecordEvent) error {
		if e.Record == stale {
			return errors.New("vetoed")
		}
		if deletes++; deletes == 2 {
			done := make(chan error, 1)
			go func() { done <- app.Delete(stale) }()
			if err := <-done; err == nil {
				return errors.New("the stale delete was not rejected")
			}
		}
		return e.Next()
	})
	err = app.RunInTransaction(func(tx core.App) error {
		return rtDeleteRecreateDelete(tx, col, rec.Id, nil)
	})
	if err != nil {
		t.Fatal(err)
	}

	rtExpectActions(t, stream, "create:one,delete:one,create:two,delete:two")
}

func rtDeleteRecreateDelete(tx core.App, col *core.Collection, id string, beforeLast func() error) error {
	old, err := tx.FindRecordById(col.Name, id)
	if err != nil {
		return err
	}
	if err := tx.Delete(old); err != nil {
		return err
	}
	again := core.NewRecord(col)
	again.Id = id
	again.Set("title", "two")
	if err := tx.Save(again); err != nil {
		return err
	}
	if beforeLast != nil {
		if err := beforeLast(); err != nil {
			return err
		}
	}
	return tx.Delete(again)
}

// rtExpectActions waits for the wanted "action:title" list and then for any extra event.
func rtExpectActions(t *testing.T, stream *rtStream, want string) {
	t.Helper()
	n := strings.Count(want, ",") + 1
	stream.waitFor(t, 8*time.Second, func(e []rtEvent) bool { return len(e) >= n })
	time.Sleep(time.Second)
	if got := rtActions(stream.snapshot()); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}
