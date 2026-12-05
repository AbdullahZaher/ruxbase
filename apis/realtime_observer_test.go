package apis_test

import (
	"sort"
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
)

type observerSSEFrame struct{ id, event, data string }

type observerSSEConn struct {
	t        *testing.T
	clientID string
	cancel   context.CancelFunc
	mu       sync.Mutex
	frames   []observerSSEFrame
	done     chan struct{}
}

func (c *observerSSEConn) snapshot() []observerSSEFrame {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]observerSSEFrame(nil), c.frames...)
}

func (c *observerSSEConn) waitFor(cond func([]observerSSEFrame) bool) []observerSSEFrame {
	c.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if f := c.snapshot(); cond(f) {
			return f
		}
		time.Sleep(10 * time.Millisecond)
	}
	c.t.Fatalf("condition not met; frames=%+v", c.snapshot())
	return nil
}

func (c *observerSSEConn) close() { c.cancel(); <-c.done }

// openObserverSSE connects, then subscribes with the given credentials.
func openObserverSSE(t *testing.T, base, lastEventID, token, tenant string, subs []string) *observerSSEConn {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/realtime", nil)
	if lastEventID != "" {
		req.Header.Set("Last-Event-ID", lastEventID)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	c := &observerSSEConn{t: t, cancel: cancel, done: make(chan struct{})}
	connected := make(chan string, 1)
	go func() {
		defer close(c.done)
		defer resp.Body.Close()
		sc := bufio.NewScanner(resp.Body)
		var id, event string
		for sc.Scan() {
			line := sc.Text()
			switch {
			case strings.HasPrefix(line, "id:"):
				id = strings.TrimSpace(line[3:])
			case strings.HasPrefix(line, "event:"):
				event = strings.TrimSpace(line[6:])
			case strings.HasPrefix(line, "data:"):
				f := observerSSEFrame{id: id, event: event, data: strings.TrimSpace(line[5:])}
				c.mu.Lock()
				c.frames = append(c.frames, f)
				c.mu.Unlock()
				if event == "PB_CONNECT" {
					var d struct {
						ClientID string `json:"clientId"`
					}
					_ = json.Unmarshal([]byte(f.data), &d)
					connected <- d.ClientID
				}
				id, event = "", ""
			}
		}
	}()
	select {
	case c.clientID = <-connected:
	case <-time.After(5 * time.Second):
		cancel()
		t.Fatal("no PB_CONNECT")
	}
	body, _ := json.Marshal(map[string]any{"clientId": c.clientID, "subscriptions": subs})
	sreq, _ := http.NewRequest(http.MethodPost, base+"/api/realtime", bytes.NewReader(body))
	sreq.Header.Set("Content-Type", "application/json")
	sreq.Header.Set("Authorization", token)
	sreq.Header.Set("X-Tenant-Id", tenant)
	sresp, err := http.DefaultClient.Do(sreq)
	if err != nil || sresp.StatusCode != http.StatusNoContent {
		t.Fatalf("subscribe failed: %v %v", err, sresp)
	}
	_ = sresp.Body.Close()
	return c
}

type observerFixture struct {
	app              core.App
	server           *httptest.Server
	collection       *core.Collection
	tokenA, tokenB   string
	tenantA, tenantB string
	superToken       string
}

func newObserverFixture(t *testing.T, bind bool) (*observerFixture, *apis.RealtimeObserver) {
	t.Helper()
	if os.Getenv(tests.TestDatabaseURLEnv) == "" {
		t.Skip("RUXBASE_TEST_URL not configured")
	}
	app, err := tests.NewEmptyTestApp()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Cleanup)
	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	var obs *apis.RealtimeObserver
	if bind {
		if obs, err = apis.BindRealtimeQualificationObserver(app, router, apis.RealtimeObserverConfig{}); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(obs.Unbind)
	}
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	users, err := app.FindCollectionByNameOrId("users")
	if err != nil {
		t.Fatal(err)
	}
	mk := func(email, slug string) (string, string) {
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
		return tok, tenant.Id
	}
	f := &observerFixture{app: app, server: server}
	f.tokenA, f.tenantA = mk("obs-a@example.com", "obs-tenant-a")
	f.tokenB, f.tenantB = mk("obs-b@example.com", "obs-tenant-b")

	supers, _ := app.FindCollectionByNameOrId(core.CollectionNameSuperusers)
	su := core.NewRecord(supers)
	su.SetEmail("obs-super@example.com")
	su.SetPassword("Password123!")
	if err := app.Save(su); err != nil {
		t.Fatal(err)
	}
	if f.superToken, err = su.NewAuthToken(); err != nil {
		t.Fatal(err)
	}

	rule := "@request.auth.id != ''"
	col := core.NewBaseCollection("obs_items")
	col.ListRule, col.ViewRule = &rule, &rule
	col.Fields.Add(&core.TextField{Name: core.TenantIdField}, &core.TextField{Name: "label"})
	if err := app.Save(col); err != nil {
		t.Fatal(err)
	}
	f.collection = col
	return f, obs
}

func (f *observerFixture) create(t *testing.T, tenant, label string) string {
	t.Helper()
	r := core.NewRecord(f.collection)
	r.Set(core.TenantIdField, tenant)
	r.Set("label", label)
	if err := f.app.Save(r); err != nil {
		t.Fatal(err)
	}
	return r.Id
}

var observerRandomID = regexp.MustCompile(`"id":"[a-z0-9]+"|"created":"[^"]*"|"updated":"[^"]*"|"clientId":"[^"]*"|"tenant_id":"[^"]*"`)

func normalizeObserverFrames(frames []observerSSEFrame) []string {
	out := make([]string, 0, len(frames))
	for _, f := range frames {
		out = append(out, f.event+"|"+observerRandomID.ReplaceAllString(f.data, "<v>"))
	}
	return out
}

func TestRealtimeObserver_DisabledByDefaultAndWireInvariant(t *testing.T) {
	var normalized [2][]string
	for i, bind := range []bool{false, true} {
		f, obs := newObserverFixture(t, bind)
		if (obs == nil) == bind {
			t.Fatalf("observer presence mismatch for bind=%v", bind)
		}
		conn := openObserverSSE(t, f.server.URL, "", f.tokenA, f.tenantA, []string{"obs_items/*"})
		f.create(t, f.tenantA, "wire")
		frames := conn.waitFor(func(fr []observerSSEFrame) bool { return len(fr) >= 2 })
		conn.close()
		normalized[i] = normalizeObserverFrames(frames)
		if bind {
			if _, ok := obs.Observation(conn.clientID, false); !ok {
				t.Fatal("bound observer recorded nothing")
			}
		}
	}
	if fmt.Sprint(normalized[0]) != fmt.Sprint(normalized[1]) {
		t.Fatalf("observer changed the SSE wire stream:\n off=%v\n on =%v", normalized[0], normalized[1])
	}
	// Without a bound observer the export route does not exist.
	f, _ := newObserverFixture(t, false)
	req, _ := http.NewRequest(http.MethodGet, f.server.URL+"/api/realtime/qualification/connections/x", nil)
	req.Header.Set("Authorization", f.superToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusNotFound {
		t.Fatalf("export route must be absent by default: %v %v", err, resp)
	}
}

func TestRealtimeObserver_ReplayAndLiveProvenanceTenantIsolationAndWriterReconciliation(t *testing.T) {
	f, obs := newObserverFixture(t, true)
	cursor := fmt.Sprintf("%d_baseline000", time.Now().Add(-2*time.Second).UnixMilli())
	// Journal rows after the cursor: two for tenant A, one for tenant B.
	a1 := f.create(t, f.tenantA, "a1")
	a2 := f.create(t, f.tenantA, "a2")
	b1 := f.create(t, f.tenantB, "b1")

	conn := openObserverSSE(t, f.server.URL, cursor, f.tokenA, f.tenantA, []string{"obs_items/*"})
	conn.waitFor(func(fr []observerSSEFrame) bool { return len(fr) >= 3 }) // PB_CONNECT + 2 replay
	live := f.create(t, f.tenantA, "live-a")
	f.create(t, f.tenantB, "live-b")
	frames := conn.waitFor(func(fr []observerSSEFrame) bool { return len(fr) >= 4 })
	time.Sleep(100 * time.Millisecond) // allow any (forbidden) extra frame to arrive
	frames = conn.snapshot()
	conn.close()

	var o apis.RealtimeConnectionObservation
	var ok bool
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if o, ok = obs.Observation(conn.clientID, false); ok && o.Closed {
			break // the server notices the disconnect asynchronously
		}
	}
	if !ok || !o.Bound || o.PrincipalColl != "users" || o.TenantID != f.tenantA || o.BindJournal.Empty {
		t.Fatalf("binding not observed: %+v", o)
	}
	if len(o.Replay) != 1 || o.Replay[0].Decision != "complete" || o.Replay[0].Cursor != cursor {
		t.Fatalf("replay window not complete: %+v", o.Replay)
	}
	disp := map[string]string{}
	for _, c := range o.Replay[0].Candidates {
		disp[c.RecordID] = c.Disposition
	}
	if disp[a1] != apis.RealtimeDispositionSent || disp[a2] != apis.RealtimeDispositionSent || disp[b1] != apis.RealtimeDispositionSkippedAuth {
		t.Fatalf("replay dispositions wrong (tenant isolation): %+v", disp)
	}

	// Authoritative origin per frame, and server-written sequence == client-parsed sequence.
	var written []apis.RealtimeFrame
	for _, fr := range o.Frames {
		if fr.Written {
			written = append(written, fr)
		}
		if fr.Origin == apis.RealtimeOriginUnknown {
			t.Fatalf("untagged data frame: %+v", fr)
		}
	}
	if len(written) != len(frames) {
		t.Fatalf("written=%d client=%d", len(written), len(frames))
	}
	sort.SliceStable(written, func(i, j int) bool { return written[i].WriteSeq < written[j].WriteSeq })
	origins := map[string]string{}
	for i, fr := range written {
		if fr.SSEID != frames[i].id || fr.Name != frames[i].event {
			t.Fatalf("frame %d mismatch: server=%+v client=%+v", i, fr, frames[i])
		}
		if fr.RecordID != "" {
			origins[fr.RecordID] = fr.Origin
		}
		if fr.RecordID == b1 {
			t.Fatalf("tenant B record observed on tenant A connection")
		}
	}
	if origins[a1] != apis.RealtimeOriginReplay || origins[a2] != apis.RealtimeOriginReplay || origins[live] != apis.RealtimeOriginLive {
		t.Fatalf("origins wrong: %+v", origins)
	}
	for _, fr := range written {
		if fr.Origin == apis.RealtimeOriginReplay && fr.JournalID == "" {
			t.Fatalf("replay frame without journal id: %+v", fr)
		}
	}
	if !o.Closed || o.JournalAtClose.Empty {
		t.Fatalf("closure not observed: %+v", o)
	}
}

func TestRealtimeObserver_ExportRequiresSuperuserAndReleases(t *testing.T) {
	f, obs := newObserverFixture(t, true)
	conn := openObserverSSE(t, f.server.URL, "", f.tokenA, f.tenantA, []string{"obs_items/*"})
	conn.close()
	get := func(token string, release bool) *http.Response {
		u := f.server.URL + "/api/realtime/qualification/connections/" + conn.clientID
		if release {
			u += "?release=true"
		}
		req, _ := http.NewRequest(http.MethodGet, u, nil)
		if token != "" {
			req.Header.Set("Authorization", token)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	for name, token := range map[string]string{"anonymous": "", "tenant user": f.tokenA} {
		if resp := get(token, false); resp.StatusCode != http.StatusUnauthorized && resp.StatusCode != http.StatusForbidden {
			t.Fatalf("%s read the observation: %d", name, resp.StatusCode)
		}
	}
	resp := get(f.superToken, true)
	var o apis.RealtimeConnectionObservation
	if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&o) != nil || o.ClientID != conn.clientID {
		t.Fatalf("superuser export failed: %d %+v", resp.StatusCode, o)
	}
	if _, still := obs.Observation(conn.clientID, false); still {
		t.Fatal("released observation was retained")
	}
}

func TestRealtimeObserver_BoundedConnectionsAndFrames(t *testing.T) {
	f, _ := newObserverFixture(t, false)
	o, err := apis.BindRealtimeQualificationObserver(f.app, nil, apis.RealtimeObserverConfig{MaxConnections: 2, MaxFramesPerConnection: 3})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(o.Unbind)
	if _, err := apis.BindRealtimeQualificationObserver(f.app, nil, apis.RealtimeObserverConfig{}); err == nil {
		t.Fatal("double bind accepted")
	}
	var ids []string
	for i := 0; i < 3; i++ {
		c := openObserverSSE(t, f.server.URL, "", f.tokenA, f.tenantA, []string{"obs_items/*"})
		ids = append(ids, c.clientID)
		c.close()
	}
	if o.Dropped() != 1 {
		t.Fatalf("expected one evicted connection, got %d", o.Dropped())
	}
	if _, ok := o.Observation(ids[0], false); ok {
		t.Fatal("oldest closed connection was not evicted")
	}
	c := openObserverSSE(t, f.server.URL, "", f.tokenA, f.tenantA, []string{"obs_items/*"})
	for i := 0; i < 6; i++ {
		f.create(t, f.tenantA, fmt.Sprint("n", i))
	}
	c.waitFor(func(fr []observerSSEFrame) bool { return len(fr) >= 7 })
	c.close()
	obsn, _ := o.Observation(c.clientID, false)
	if !obsn.Truncated || len(obsn.Frames) > 3 {
		t.Fatalf("frame bound not enforced / not flagged: truncated=%v frames=%d", obsn.Truncated, len(obsn.Frames))
	}
}
