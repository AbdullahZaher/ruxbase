package apis_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
	"github.com/AbdullahZaher/ruxbase/tools/hook"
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

func TestRealtimeJournalPublicationDuringSubscription(t *testing.T) {
	f, _ := newObserverFixture(t, false)
	topic := []string{f.collection.Name + "/*"}
	first := openObserverSSE(t, f.server.URL, "", f.tokenA, f.tenantA, topic)
	seed := f.create(t, f.tenantA, "seed")
	cursor := first.waitFor(func(fr []observerSSEFrame) bool {
		return len(fr) == 2 && strings.Contains(fr[1].data, seed)
	})[1].id
	first.close()

	// Block only the journal INSERT, not reads or the record mutation. Wait for
	// PostgreSQL to confirm the writer reached that barrier before rebinding.
	journalPaused := make(chan struct{})
	releaseJournal := make(chan struct{})
	transactionDone := make(chan error, 1)
	go func() {
		transactionDone <- f.app.RunInTransaction(func(tx core.App) error {
			if _, err := tx.DB().NewQuery("LOCK TABLE public._realtime_events IN SHARE MODE").Execute(); err != nil {
				return err
			}
			close(journalPaused)
			<-releaseJournal
			return nil
		})
	}()
	var once sync.Once
	release := func() { once.Do(func() { close(releaseJournal) }) }
	defer release()
	select {
	case <-journalPaused:
	case err := <-transactionDone:
		t.Fatalf("cannot hold journal barrier: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("journal barrier timed out")
	}

	// Capture the record ID after commit, before production delivery hooks run.
	completed := make(chan error, 1)
	committed := make(chan string, 1)
	f.app.OnModelAfterCreateSuccess(f.collection.Name).Bind(&hook.Handler[*core.ModelEvent]{
		Priority: -100,
		Func: func(e *core.ModelEvent) error {
			committed <- fmt.Sprint(e.Model.PK())
			return e.Next()
		},
	})
	go func() {
		r := core.NewRecord(f.collection)
		r.Set(core.TenantIdField, f.tenantA)
		r.Set("label", "during transition")
		completed <- f.app.Save(r)
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var id string
	select {
	case id = <-committed:
	case err := <-completed:
		t.Fatalf("writer exited early: %v", err)
	case <-ctx.Done():
		t.Fatal("record commit timed out")
	}
	for {
		var waiting bool
		err := f.app.ConcurrentDB().NewQuery(`
			SELECT EXISTS (SELECT FROM pg_locks
			WHERE relation = 'public._realtime_events'::regclass
			AND database = (SELECT oid FROM pg_database WHERE datname = current_database())
			AND mode = 'RowExclusiveLock' AND NOT granted)
		`).WithContext(ctx).Row(&waiting)
		if err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
		time.Sleep(time.Millisecond)
	}
	second := openObserverSSE(t, f.server.URL, cursor, f.tokenA, f.tenantA, topic)
	defer second.close()
	release()
	if err := <-transactionDone; err != nil {
		t.Fatal(err)
	}
	if err := <-completed; err != nil {
		t.Fatal(err)
	}
	// A committed sentinel drains the actual stream. The event blocked at the
	// journal must precede it, even though replay ran while the insert was blocked.
	sentinel := f.create(t, f.tenantA, "sentinel")
	frames := second.waitFor(func(fr []observerSSEFrame) bool {
		return len(fr) > 1 && strings.Contains(fr[len(fr)-1].data, sentinel)
	})
	var matching int
	for _, frame := range frames {
		if strings.Contains(frame.data, id) {
			matching++
		}
	}
	if matching != 1 {
		t.Fatalf("committed record crossed neither replay nor live exactly once: got %d", matching)
	}
}

func TestRealtimeCursorUsesJournalPositionAfterDelayedPublication(t *testing.T) {
	f, _ := newObserverFixture(t, false)
	writer, err := tests.NewTestAppWithConfig(core.BaseAppConfig{DatabaseURL: f.app.(*tests.TestApp).DatabaseURL()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(writer.Cleanup)
	// This writer has no live path to the receiving node, as when a cluster
	// notification is unavailable. It still publishes to the shared journal.
	if _, err := apis.NewRouter(writer); err != nil {
		t.Fatal(err)
	}
	const pausedID = "delayedanchor00"
	if _, err := f.app.DB().NewQuery(`
		CREATE FUNCTION cursor_pause_insert() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			IF NEW.record_id = 'delayedanchor00' THEN PERFORM pg_advisory_xact_lock(825234); END IF;
			RETURN NEW;
		END
		$$;
		CREATE TRIGGER cursor_pause BEFORE INSERT ON public._realtime_events
		FOR EACH ROW EXECUTE FUNCTION cursor_pause_insert();
	`).Execute(); err != nil {
		t.Fatal(err)
	}

	topics := []string{f.collection.Name + "/*"}
	first := openObserverSSE(t, f.server.URL, "", f.tokenA, f.tenantA, topics)
	defer first.close()
	ready, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	unlock := func() { once.Do(func() { close(release) }) }
	defer unlock()
	finished := make(chan error, 1)
	go func() {
		finished <- writer.RunInTransaction(func(tx core.App) error {
			if _, err := tx.DB().NewQuery("SELECT pg_advisory_xact_lock(825234)").Execute(); err != nil {
				return err
			}
			close(ready)
			<-release
			return nil
		})
	}()
	select {
	case <-ready:
	case err := <-finished:
		t.Fatalf("barrier failed: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("missing barrier")
	}
	delayed := core.NewRecord(f.collection)
	delayed.Id = pausedID
	delayed.Set(core.TenantIdField, f.tenantA)
	committed := make(chan error, 1)
	go func() { committed <- f.app.Save(delayed) }()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for {
		var waiting bool
		err := f.app.ConcurrentDB().NewQuery(`SELECT EXISTS (
			SELECT FROM pg_locks WHERE locktype = 'advisory' AND objid = 825234 AND NOT granted
			AND database = (SELECT oid FROM pg_database WHERE datname = current_database())
		)`).WithContext(ctx).Row(&waiting)
		if err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
		time.Sleep(time.Millisecond)
	}
	collection, err := writer.FindCollectionByNameOrId(f.collection.Id)
	if err != nil {
		t.Fatal(err)
	}
	missed := core.NewRecord(collection)
	missed.Set(core.TenantIdField, f.tenantA)
	if err := writer.Save(missed); err != nil {
		t.Fatal(err)
	}
	// Make the missed journal row strictly older than the old cursor's
	// millisecond wall clock, without depending on a sleep duration.
	var created time.Time
	if err := writer.DB().NewQuery(`SELECT created FROM public._realtime_events WHERE record_id = {:id}`).Bind(map[string]any{"id": missed.Id}).Row(&created); err != nil {
		t.Fatal(err)
	}
	for time.Now().UnixMilli() <= created.UnixMilli() {
		if ctx.Err() != nil {
			t.Fatal("local clock did not pass publication time")
		}
		time.Sleep(time.Millisecond)
	}
	unlock()
	if err := <-finished; err != nil {
		t.Fatal(err)
	}
	if err := <-committed; err != nil {
		t.Fatal(err)
	}
	frames := first.waitFor(func(fr []observerSSEFrame) bool { return len(fr) >= 2 })
	if len(frames) != 2 || !strings.Contains(frames[1].data, pausedID) {
		t.Fatal("expected exactly one live record on the first node")
	}
	first.close()
	second := openObserverSSE(t, f.server.URL, frames[1].id, f.tokenA, f.tenantA, topics)
	defer second.close()
	sentinel := f.create(t, f.tenantA, "after replay")
	replayed := second.waitFor(func(fr []observerSSEFrame) bool {
		return len(fr) > 1 && strings.Contains(fr[len(fr)-1].data, sentinel)
	})
	for _, frame := range replayed {
		if strings.Contains(frame.data, missed.Id) {
			return
		}
	}
	t.Fatal("replay silently skipped a committed journal row before the live frame's send time")
}

func TestRealtimeCursorMissingAnchorRequiresResync(t *testing.T) {
	f, _ := newObserverFixture(t, false)
	topics := []string{f.collection.Name + "/*"}
	first := openObserverSSE(t, f.server.URL, "", f.tokenA, f.tenantA, topics)
	defer first.close()
	id := f.create(t, f.tenantA, "anchor")
	cursor := first.waitFor(func(fr []observerSSEFrame) bool { return len(fr) >= 2 })[1].id
	first.close()
	if _, err := f.app.DB().NewQuery(`DELETE FROM public._realtime_events WHERE record_id = {:id}`).Bind(map[string]any{"id": id}).Execute(); err != nil {
		t.Fatal(err)
	}
	second := openObserverSSE(t, f.server.URL, cursor, f.tokenA, f.tenantA, topics)
	defer second.close()
	sentinel := f.create(t, f.tenantA, "after failed replay")
	frames := second.waitFor(func(fr []observerSSEFrame) bool {
		return len(fr) > 1 && strings.Contains(fr[len(fr)-1].data, sentinel)
	})
	if len(frames) != 3 || frames[1].event != "PB_RESYNC_REQUIRED" || !strings.Contains(frames[1].data, "replay_unavailable") {
		t.Fatal("reconnect must require resynchronization when the journal anchor disappeared")
	}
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
	conn.waitFor(func(fr []observerSSEFrame) bool { return len(fr) >= 4 })
	time.Sleep(100 * time.Millisecond) // allow any (forbidden) extra frame to arrive
	frames := conn.snapshot()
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

func TestRealtimeObserver_PreBindResyncAndRedactedOptions(t *testing.T) {
	f, obs := newObserverFixture(t, true)
	const topic = "obs_items/*"
	const sentinel = "fixture-header-value"
	withOptions := topic + "?options=" + url.QueryEscape(`{"headers":{"X-Fixture":"`+sentinel+`"}}`)
	conn := openObserverSSE(t, f.server.URL, "expired", f.tokenA, f.tenantA, []string{withOptions})
	defer conn.close()
	f.create(t, f.tenantA, "live")
	frames := conn.waitFor(func(fr []observerSSEFrame) bool { return len(fr) >= 3 })
	if frames[1].event != "PB_RESYNC_REQUIRED" || frames[2].event != withOptions {
		t.Fatal("qualification observer must not change the client stream")
	}

	// The client may parse the bytes just before the observer records the flush.
	conn.waitFor(func(_ []observerSSEFrame) bool {
		o, _ := obs.Observation(conn.clientID, false)
		for _, fr := range o.Frames {
			if fr.Name == topic && fr.Written {
				return true
			}
		}
		return false
	})
	o, ok := obs.Observation(conn.clientID, false)
	if !ok || !o.Truncated || len(o.Subscriptions) != 1 || o.Subscriptions[0] != topic {
		t.Fatal("redacted bindings must not qualify")
	}
	if len(o.Frames) != 3 || o.Frames[1].Name != "PB_RESYNC_REQUIRED" || !o.Frames[1].Written || o.Frames[1].WriteSeq != 2 {
		t.Fatal("early resync frame is not accounted for in write order")
	}
	raw, err := json.Marshal(o)
	if err != nil || bytes.Contains(raw, []byte(sentinel)) {
		t.Fatal("export must not contain the subscription header value")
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
