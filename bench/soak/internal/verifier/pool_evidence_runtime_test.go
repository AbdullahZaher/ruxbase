package verifier

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/bench/soak/internal/journeys"
	"github.com/AbdullahZaher/ruxbase/bench/soak/internal/recovery"
	"github.com/AbdullahZaher/ruxbase/bench/soak/internal/sseevidence"
	"github.com/AbdullahZaher/ruxbase/bench/soak/internal/state"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
)

// poolRuntime is a real application (observer bound), a real SSEPool producing signed V2 evidence
// through the production recorder, and the independent evidence source on its own database connection.
type poolRuntime struct {
	t       *testing.T
	app     *tests.TestApp
	server  *httptest.Server
	col     *core.Collection
	users   []journeys.SyntheticUser
	userRec map[string]*core.Record
	tenants []string
	ledger  *v2Ledger
	pool    *journeys.SSEPool
	source  *sseevidence.Source
	super   string
	writes  atomic.Int64
	mu      sync.Mutex
	ids     map[string][]string // tenant -> live record ids
	// updatesOnly keeps the record set stable (only updates), so a multi-page baseline cannot be
	// shifted by creates or deletes; otherwise records are created, updated and deleted.
	updatesOnly bool
	// onRealtimeConnect, when set, runs before the server handles a realtime stream request.
	onRealtimeConnect atomic.Pointer[func(*http.Request)]
}

func newPoolRuntime(t *testing.T) *poolRuntime {
	t.Helper()
	if os.Getenv(tests.TestDatabaseURLEnv) == "" {
		t.Skip("RUXBASE_TEST_URL not configured")
	}
	app, err := tests.NewEmptyTestApp()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Cleanup)
	// like the soak server, no enrich hooks: a replayed delete keeps its tenant_id, which the pool requires
	app.OnRecordEnrich().UnbindAll()
	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	obs, err := apis.BindRealtimeQualificationObserver(app, router, apis.RealtimeObserverConfig{MaxFramesPerConnection: 20000})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(obs.Unbind)
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}
	rt := &poolRuntime{t: t, app: app, userRec: map[string]*core.Record{}, ids: map[string][]string{}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/api/realtime" {
			if hook := rt.onRealtimeConnect.Load(); hook != nil {
				(*hook)(r)
			}
		}
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	rt.server = server

	// A cursor carries the database clock and is checked against the application clock, so a skewed
	// test host would turn every reconnect into a cursor_expired resynchronization.
	var dbNow float64
	if err := app.DB().NewQuery("SELECT extract(epoch FROM clock_timestamp())::float8").Row(&dbNow); err != nil {
		t.Fatal(err)
	}
	if skew := float64(time.Now().UnixNano())/1e9 - dbNow; skew > 20 || skew < -20 {
		t.Skipf("the database clock differs from the host clock by %.0f s; replay cursors would expire", skew)
	}
	rule := "tenant_id = @request.auth.tenant_id"
	col := core.NewBaseCollection(journeys.SoakItemsCollection)
	col.ListRule, col.ViewRule = &rule, &rule
	col.Fields.Add(
		&core.TextField{Name: core.TenantIdField}, &core.TextField{Name: "owner"}, &core.TextField{Name: "op_id"},
		&core.TextField{Name: "category"}, &core.NumberField{Name: "seq"}, &core.NumberField{Name: "amount"},
		&core.TextField{Name: "title"}, &core.TextField{Name: "body"}, &core.TextField{Name: "checksum"}, &core.TextField{Name: "attachment"},
		&core.AutodateField{Name: "created", OnCreate: true},
		&core.AutodateField{Name: "updated", OnCreate: true, OnUpdate: true},
	)
	if err := app.Save(col); err != nil {
		t.Fatal(err)
	}
	rt.col = col

	usersCol, _ := app.FindCollectionByNameOrId("users")
	// like the soak fixtures: the users carry their tenant and the rules compare it
	usersCol.Fields.Add(&core.TextField{Name: core.TenantIdField})
	if err := app.Save(usersCol); err != nil {
		t.Fatal(err)
	}
	for _, slug := range []string{"pool-a", "pool-b"} {
		tenant, err := app.CreateTenant("T "+slug, slug)
		if err != nil {
			t.Fatal(err)
		}
		rt.tenants = append(rt.tenants, tenant.Id)
		for n := 0; n < journeys.UsersPerTenant; n++ {
			u := core.NewRecord(usersCol)
			u.SetEmail(fmt.Sprintf("%s-%d@example.com", slug, n))
			u.SetPassword("Password123!")
			u.Set(core.TenantIdField, tenant.Id) // the realtime bind derives the active tenant from the auth record
			if err := app.Save(u); err != nil {
				t.Fatal(err)
			}
			if _, err := app.AddTenantMember(tenant.Id, u.Id, core.RoleMember); err != nil {
				t.Fatal(err)
			}
			tok, err := u.NewAuthToken()
			if err != nil {
				t.Fatal(err)
			}
			rt.users = append(rt.users, journeys.SyntheticUser{TenantID: tenant.Id, UserID: u.Id, Email: u.Email(), Token: tok})
			rt.userRec[u.Id] = u
		}
	}
	supers, _ := app.FindCollectionByNameOrId(core.CollectionNameSuperusers)
	su := core.NewRecord(supers)
	su.SetEmail("pool-super@example.com")
	su.SetPassword("Password123!")
	if err := app.Save(su); err != nil {
		t.Fatal(err)
	}
	if rt.super, err = su.NewAuthToken(); err != nil {
		t.Fatal(err)
	}

	pg, err := pgxpool.New(context.Background(), app.DatabaseURL())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pg.Close)
	rt.source, err = sseevidence.New(server.URL, func() string { return rt.super }, http.DefaultClient, pg, journeys.SoakItemsCollection)
	if err != nil {
		t.Fatal(err)
	}
	rt.ledger = newV2Ledger(t, "POOL-RUNTIME")
	fixtures := &journeys.Fixtures{Users: rt.users, SuperuserToken: rt.super}
	dumpDir := os.Getenv("RUXBASE_SOAK_FORMAL_DUMP_DIR")
	if dumpDir == "" {
		dumpDir = t.TempDir()
	}
	journeys.FormalDumpDir = dumpDir // keep non-complete chains; a failing test prints their reasons
	t.Cleanup(func() {
		defer func() { journeys.FormalDumpDir = "" }()
		if !t.Failed() {
			return
		}
		t.Logf("release loop of the application: %v", apis.RealtimeFrontierStats(app))
		files, _ := filepath.Glob(filepath.Join(dumpDir, "chain-*.json"))
		for _, f := range files {
			raw, err := os.ReadFile(f)
			if err != nil {
				continue
			}
			var d struct {
				Report struct {
					Verdict string
					Reasons []string
				}
				Connections []struct {
					Observation struct {
						Closed, Truncated bool
						BindJournal       recovery.ObsJournalPosition
						JournalAtClose    recovery.ObsJournalPosition
						Replay            []struct {
							Cursor     string
							Decision   string
							Candidates []struct{ Disposition string }
						}
						Frames []struct {
							Origin            string
							Enqueued, Written bool
						}
					}
					Client []recovery.ClientFrame
				}
			}
			if json.Unmarshal(raw, &d) != nil {
				continue
			}
			reasons := d.Report.Reasons
			if len(reasons) > 12 {
				reasons = reasons[:12]
			}
			t.Logf("non-complete chain %s: %s %v", filepath.Base(f), d.Report.Verdict, reasons)
			for i, c := range d.Connections {
				origins := map[string]int{}
				unwritten := 0
				for _, fr := range c.Observation.Frames {
					origins[fr.Origin]++
					if fr.Enqueued && !fr.Written {
						unwritten++
					}
				}
				dispositions := map[string]int{}
				decisions := []string{}
				for _, w := range c.Observation.Replay {
					decisions = append(decisions, w.Decision+":"+w.Cursor)
					for _, cd := range w.Candidates {
						dispositions[cd.Disposition]++
					}
				}
				var lastCursor string
				for _, f := range c.Client {
					if f.Action != "" {
						lastCursor = f.SSEID
					}
				}
				t.Logf("  connection %d: closed=%v truncated=%v bind=%+v close=%+v frames=%v unwritten=%d clientFrames=%d lastCursor=%s replayDecisions=%v candidates=%v",
					i, c.Observation.Closed, c.Observation.Truncated, c.Observation.BindJournal, c.Observation.JournalAtClose, origins, unwritten, len(c.Client), lastCursor, decisions, dispositions)
			}
		}
	})
	rt.pool = journeys.NewSSEPool(server.URL, fixtures, 2)
	rt.pool.BackoffBase = 10 * time.Millisecond
	rt.pool.PlannedReconnectBaseTTL = 1800 * time.Millisecond
	return rt
}

// start configures the recorder (the production store and signing key) and the formal producer.
func (rt *poolRuntime) start(formal bool) (stop func()) {
	rt.t.Helper()
	if err := rt.pool.ConfigureSSERecoveryEvidence(rt.ledger.identity, "process-1", func(e state.SSERecoveryEvidenceEvent) error {
		return rt.ledger.store.AppendSSERecoveryEvidence(e, rt.ledger.priv)
	}, nil); err != nil {
		rt.t.Fatal(err)
	}
	if formal {
		for _, u := range rt.users {
			if err := rt.source.Prime(context.Background(), u.UserID, u.TenantID); err != nil {
				rt.t.Fatal(err)
			}
		}
		if err := rt.pool.ConfigureSSEFormalEvidence(rt.source); err != nil {
			rt.t.Fatal(err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); rt.pool.Run(ctx) }()
	return func() { cancel(); <-done }
}

func (rt *poolRuntime) waitBound(n int) {
	rt.t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if rt.pool.ActiveClients.Load() >= int64(n) {
			return
		}
	}
	rt.t.Fatalf("subscribers did not bind (%d active)", rt.pool.ActiveClients.Load())
}

// churn creates, updates and deletes records of both tenants until stop is closed.
func (rt *poolRuntime) churn(stop <-chan struct{}, every time.Duration) *sync.WaitGroup {
	var wg sync.WaitGroup
	for n, tenant := range rt.tenants {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; ; i++ {
				select {
				case <-stop:
					return
				case <-time.After(every):
				}
				rt.mutate(tenant, n, i)
			}
		}()
	}
	return &wg
}

func (rt *poolRuntime) mutate(tenant string, n, i int) {
	rt.mu.Lock()
	live := rt.ids[tenant]
	rt.mu.Unlock()
	if rt.updatesOnly && len(live) > 0 {
		if r, err := rt.app.FindRecordById(rt.col, live[i%len(live)]); err == nil {
			r.Set("title", fmt.Sprintf("u-%d-%d", n, i))
			r.Set("seq", float64(i))
			_ = rt.app.Save(r)
			rt.writes.Add(1)
		}
		return
	}
	switch {
	case i%5 == 4 && len(live) > 3:
		id := live[0]
		if r, err := rt.app.FindRecordById(rt.col, id); err == nil {
			if err := rt.app.Delete(r); err == nil {
				rt.mu.Lock()
				rt.ids[tenant] = rt.ids[tenant][1:]
				rt.mu.Unlock()
			}
		}
	case i%3 == 2 && len(live) > 0:
		if r, err := rt.app.FindRecordById(rt.col, live[len(live)-1]); err == nil {
			r.Set("title", fmt.Sprintf("updated-%d-%d", n, i))
			r.Set("seq", float64(i))
			_ = rt.app.Save(r)
		}
	default:
		r := core.NewRecord(rt.col)
		r.Set(core.TenantIdField, tenant)
		r.Set("owner", "o")
		r.Set("op_id", fmt.Sprintf("op-%d-%d", n, i))
		r.Set("category", "c")
		r.Set("seq", float64(i))
		r.Set("amount", float64(i)/4)
		r.Set("title", fmt.Sprintf("t-%d-%d", n, i))
		r.Set("body", "b")
		r.Set("checksum", "x")
		r.Set("attachment", "")
		if err := rt.app.Save(r); err == nil {
			rt.mu.Lock()
			rt.ids[tenant] = append(rt.ids[tenant], r.Id)
			rt.mu.Unlock()
			rt.writes.Add(1)
		}
	}
}

func (rt *poolRuntime) reconcile(resyncs int64) (*SSERecoveryEvidenceReport, error) {
	_ = rt.ledger.store.Update(func(cp *state.Checkpoint) { cp.SSEResyncRequests, cp.ExpectedSSEClients = resyncs, 2 })
	return rt.ledger.reconcile2(2)
}

// The real pool, driven by real traffic and planned reconnects, produces signed replay_reconciled
// outcomes from the observer, the independent journal and the independent authorization facts; the
// production verifier then accepts the ledger and credits the replay coverage.
func TestPostgreSQL_SSEPoolProducesSignedV2ReplayEvidence(t *testing.T) {
	rt := newPoolRuntime(t)
	stop := rt.start(true)
	defer stop()
	rt.waitBound(2)
	quit := make(chan struct{})
	wg := rt.churn(quit, 80*time.Millisecond)
	time.Sleep(7 * time.Second) // several planned reconnects with writes during the disconnect windows
	close(quit)
	wg.Wait()

	// End the positive scenario after actual receipt, not a sleep that can cancel
	// the last reconnect while there are still writes to recover.
	var terminal [2]string
	for i, tenant := range rt.tenants {
		marker := core.NewRecord(rt.col)
		marker.Set(core.TenantIdField, tenant)
		if err := rt.app.Save(marker); err != nil {
			t.Fatal(err)
		}
		if err := rt.app.DB().NewQuery(`SELECT id FROM public._realtime_events WHERE record_id = {:record}`).
			Bind(map[string]any{"record": marker.Id}).Row(&terminal[i]); err != nil {
			t.Fatal(err)
		}
	}
	deadline := time.Now().Add(12 * time.Second)
	for {
		cursors := rt.pool.CursorSnapshot()
		if strings.HasSuffix(cursors[0].LastEventID, "_j."+terminal[0]) && strings.HasSuffix(cursors[1].LastEventID, "_j."+terminal[1]) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the pool did not confirm receipt of the terminal rows before shutdown: cursors=%v journal IDs=%v", cursors, terminal)
		}
		time.Sleep(20 * time.Millisecond)
	}
	stop()
	report, err := rt.reconcile(0)
	if err != nil {
		t.Fatalf("the signed evidence produced by the pool was rejected: %v", err)
	}
	if !report.EvidenceValid || !report.Finalized {
		t.Fatalf("evidence invalid: %+v", report)
	}
	if !report.ReplayCoverageEstablished || report.ReplayFrames == 0 || report.UnexplainedMissing != 0 {
		entries, _ := os.ReadDir(rt.ledger.dir)
		for _, e := range entries {
			t.Log("ledger file:", e.Name())
		}
		if raw, err := os.ReadFile(filepath.Join(rt.ledger.dir, "sse-recovery.jsonl")); err == nil {
			for _, line := range strings.Split(string(raw), "\n") {
				if strings.Contains(line, "replay_reconciled") {
					t.Log(line[:min(len(line), 700)])
				}
			}
		}
		t.Logf("pool lifecycle on failure: %+v", rt.pool.Snapshot())
		t.Fatalf("the pool's reconciled replay was not credited: %+v", report)
	}
	if report.ConnectionCloseGaps != report.ConnectionCloseGapsResolved {
		t.Fatalf("every connection-close gap must be resolved: %d of %d", report.ConnectionCloseGapsResolved, report.ConnectionCloseGaps)
	}
	if missing, fail := mandatorySSERecoveryEvidenceReasons(report); len(missing)+len(fail) != 0 {
		t.Fatalf("mandatory gate: %v %v", missing, fail)
	}
	t.Logf("POOLEVIDENCE writes=%d replayFrames=%d windows=%d connections=%d closeGaps=%d/%d", rt.writes.Load(), report.ReplayFrames, report.ReplayWindows, report.ConnectionCount, report.ConnectionCloseGapsResolved, report.ConnectionCloseGaps)
}

// tamperingSource lets a test change one independent input the way a faulty or hostile
// environment could, to prove the pool records the consequence instead of crediting.
type tamperingSource struct {
	*sseevidence.Source
	observation func(recovery.Observation) recovery.Observation
	authz       func(recovery.JournalRow, recovery.Authz) recovery.Authz
}

func (s *tamperingSource) Observation(ctx context.Context, clientID string) (recovery.Observation, error) {
	o, err := s.Source.Observation(ctx, clientID)
	if err == nil && s.observation != nil {
		o = s.observation(o)
	}
	return o, err
}

func (s *tamperingSource) Journal(ctx context.Context, tenantID string, from, to recovery.ObsJournalPosition) ([]recovery.JournalRow, func(recovery.JournalRow) recovery.Authz, error) {
	rows, authz, err := s.Source.Journal(ctx, tenantID, from, to)
	if err != nil || s.authz == nil {
		return rows, authz, err
	}
	return rows, func(r recovery.JournalRow) recovery.Authz { return s.authz(r, authz(r)) }, nil
}

// runCampaign runs the pool with churn for the whole duration.
func (rt *poolRuntime) runCampaign(source journeys.SSEEvidenceSource, seconds time.Duration) {
	rt.t.Helper()
	defer rt.startCampaign(source)()
	quit := make(chan struct{})
	wg := rt.churn(quit, 80*time.Millisecond)
	time.Sleep(seconds)
	close(quit)
	wg.Wait()
	time.Sleep(campaignDrain)
}

// runCampaignUntilInvalidated churns until churnTail after invalidated is closed, then lets the pool
// run on for quiet, so the connections that end late close with nothing in flight. beforeChurn, when
// set, runs once the subscribers are bound and before the first write.
func (rt *poolRuntime) runCampaignUntilInvalidated(source journeys.SSEEvidenceSource, invalidated <-chan struct{}, limit, churnTail, quiet time.Duration, beforeChurn func()) {
	rt.t.Helper()
	defer rt.startCampaign(source)()
	if beforeChurn != nil {
		beforeChurn()
	}
	quit := make(chan struct{})
	wg := rt.churn(quit, 80*time.Millisecond)
	stopChurn := sync.OnceFunc(func() { close(quit); wg.Wait() })
	defer stopChurn()
	select {
	case <-invalidated:
	case <-time.After(limit):
		rt.t.Fatal("no subscriber resumed with a cursor")
	}
	time.Sleep(churnTail)
	stopChurn()
	time.Sleep(quiet + campaignDrain)
}

// campaignDrain is the pause between the end of a campaign and the cancellation of its pool.
const campaignDrain = 1500 * time.Millisecond

// startCampaign configures and runs the pool and returns once both subscribers are bound.
func (rt *poolRuntime) startCampaign(source journeys.SSEEvidenceSource) (stop func()) {
	rt.t.Helper()
	if err := rt.pool.ConfigureSSERecoveryEvidence(rt.ledger.identity, "process-1", func(e state.SSERecoveryEvidenceEvent) error {
		return rt.ledger.store.AppendSSERecoveryEvidence(e, rt.ledger.priv)
	}, nil); err != nil {
		rt.t.Fatal(err)
	}
	if source != nil {
		if err := rt.pool.ConfigureSSEFormalEvidence(source); err != nil {
			rt.t.Fatal(err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); rt.pool.Run(ctx) }()
	stop = func() { cancel(); <-done }
	rt.waitBound(2)
	return stop
}

func TestPostgreSQL_SSEPoolEvidenceIsWithheldOrFailsForEveryUncertainInput(t *testing.T) {
	cases := []struct {
		name   string
		source func(*poolRuntime) journeys.SSEEvidenceSource
		bad    bool // a recorded non-complete outcome (not merely absent evidence)
	}{
		{"no independent producer configured (evidence omitted)", func(*poolRuntime) journeys.SSEEvidenceSource { return nil }, false},
		{"unauthorized delivery: the independent facts deny a delivered row", func(rt *poolRuntime) journeys.SSEEvidenceSource {
			var n atomic.Int32
			return &tamperingSource{Source: rt.source, authz: func(r recovery.JournalRow, a recovery.Authz) recovery.Authz {
				if n.Add(1)%7 == 0 {
					a.Allowed = false
				}
				return a
			}}
		}, true},
		{"unknown authorization", func(rt *poolRuntime) journeys.SSEEvidenceSource {
			var n atomic.Int32
			return &tamperingSource{Source: rt.source, authz: func(r recovery.JournalRow, a recovery.Authz) recovery.Authz {
				if n.Add(1)%7 == 0 {
					a.Known = false
				}
				return a
			}}
		}, true},
		{"a queued frame the next connection never delivers stays unresolved", func(rt *poolRuntime) journeys.SSEEvidenceSource {
			var injected atomic.Bool
			rt.t.Cleanup(func() {
				if !injected.Load() {
					rt.t.Error("negative control did not inject a gap before a confirmed cursor")
				}
			})
			return &tamperingSource{Source: rt.source, observation: func(o recovery.Observation) recovery.Observation {
				if injected.Load() {
					return o
				}
				// The previous fixture selected the last written frame. That
				// frame could be unconfirmed and legitimately replayed. Select
				// a frame strictly before this subscriber's confirmed cursor
				// instead, so a normal successor cannot replay the old row.
				var cursor string
				for _, c := range rt.pool.CursorSnapshot() {
					if c.PrincipalID == o.PrincipalID && c.TenantID == o.TenantID {
						cursor = c.LastEventID
						break
					}
				}
				if cursor == "" {
					return o
				}
				// Live observations encode journal identity in the SSE cursor;
				// replay observations can also carry JournalID explicitly.
				journalID := func(f recovery.ObsFrame) string {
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
				var anchor recovery.ObsFrame
				for _, f := range o.Frames {
					if f.Written && f.SSEID == cursor {
						anchor = f
						break
					}
				}
				anchorID := journalID(anchor)
				if anchor.WriteSeq == 0 || anchorID == "" {
					return o
				}
				for i, f := range o.Frames {
					id := journalID(f)
					if f.Origin != "live" || !f.Enqueued || !f.Written || f.WriteSeq >= anchor.WriteSeq ||
						id == "" || id == anchorID || f.Name != anchor.Name {
						continue
					}
					if !injected.CompareAndSwap(false, true) {
						return o
					}
					frames := append([]recovery.ObsFrame(nil), o.Frames...)
					frames[i].Written, frames[i].WriteSeq = false, 0
					o.Frames = frames
					break
				}
				return o
			}}
		}, true},
		{"the observation of a connection is truncated", func(rt *poolRuntime) journeys.SSEEvidenceSource {
			return &tamperingSource{Source: rt.source, observation: func(o recovery.Observation) recovery.Observation { o.Truncated = true; return o }}
		}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rt := newPoolRuntime(t)
			for _, u := range rt.users {
				if err := rt.source.Prime(context.Background(), u.UserID, u.TenantID); err != nil {
					t.Fatal(err)
				}
			}
			rt.runCampaign(tc.source(rt), 5*time.Second)
			report, err := rt.reconcile(0)
			if err != nil {
				t.Fatalf("structurally valid evidence was rejected: %v", err)
			}
			if report.ReplayCoverageEstablished {
				t.Fatalf("uncertain evidence was credited: %+v", report)
			}
			if tc.bad {
				// The uncertainty is recorded as a signed non-complete outcome, not merely absent.
				raw, _ := os.ReadFile(filepath.Join(rt.ledger.dir, "sse-recovery.jsonl"))
				recorded := false
				for _, line := range strings.Split(string(raw), "\n") {
					if strings.Contains(line, `"eventType":"replay_reconciled"`) && !strings.Contains(line, `"outcome":"complete"`) {
						recorded = true
					}
				}
				if !recorded {
					t.Fatal("no signed non-complete replay outcome was recorded")
				}
			}
			if _, fail := mandatorySSERecoveryEvidenceReasons(report); len(fail) == 0 {
				if m, _ := mandatorySSERecoveryEvidenceReasons(report); len(m) == 0 {
					t.Fatal("the mandatory gate accepted uncertain evidence")
				}
			}
		})
	}
}

// A forged identity or a ledger edited after the fact is rejected by the independent verifier.
func TestPostgreSQL_SSEPoolEvidenceRejectsForgedIdentityAndEditedLedger(t *testing.T) {
	rt := newPoolRuntime(t)
	for _, u := range rt.users {
		if err := rt.source.Prime(context.Background(), u.UserID, u.TenantID); err != nil {
			t.Fatal(err)
		}
	}
	rt.runCampaign(rt.source, 4*time.Second)
	if _, err := rt.reconcile(0); err != nil {
		t.Fatalf("the genuine evidence must verify first: %v", err)
	}
	// 1: a different campaign/revision identity than the externally trusted one
	forged := rt.ledger.identity
	forged.AppRevision = strings.Repeat("f", 40)
	if _, err := ReconcileSSERecoveryEvidence(SSERecoveryEvidenceReconcileOptions{
		EvidenceDir: rt.ledger.dir, Identity: forged, PublicKey: rt.ledger.pub, Checkpoint: rt.ledger.store.Snapshot(), ExpectedSubscribers: 2,
	}); err == nil {
		t.Fatal("a forged revision identity must be rejected")
	}
	// 2: an outcome edited in place (a gap turned into complete) breaks the signature chain
	path := filepath.Join(rt.ledger.dir, "sse-recovery.jsonl")
	raw, _ := os.ReadFile(path)
	edited := strings.Replace(string(raw), `"outcome":"complete"`, `"outcome":"gap"`, 1)
	if edited == string(raw) {
		t.Skip("no replay outcome to edit in this run")
	}
	if err := os.WriteFile(path, []byte(edited), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := rt.reconcile(0); err == nil {
		t.Fatal("an edited ledger must be rejected")
	}
}

// seed creates n records per tenant before the pool starts.
func (rt *poolRuntime) seed(n int) {
	rt.t.Helper()
	for k, tenant := range rt.tenants {
		for i := 0; i < n; i++ {
			rt.mutate(tenant, k, i*10) // i*10 is never 2 or 4 mod 5/3 patterns that update/delete
		}
	}
}

// invalidateFirstResumedCursor removes the retained journal once, before the server handles the
// first stream request that carries a resume cursor, so that cursor's anchor row is always gone when
// the server evaluates it and the server must require a resync. A subscriber whose earlier
// connections delivered nothing holds no cursor, and the server rightly requires nothing of it.
// One write per user follows the removal: without it, a removal shortly before the churn stops leaves
// no retained row for the verifier to bind to. The returned channel is closed after those writes.
func (rt *poolRuntime) invalidateFirstResumedCursor() <-chan struct{} {
	invalidated := make(chan struct{})
	var once sync.Once
	hook := func(r *http.Request) {
		cursor := r.Header.Get("Last-Event-ID")
		if cursor == "" {
			return
		}
		once.Do(func() {
			defer close(invalidated)
			_, suffix, _ := strings.Cut(cursor, "_")
			anchor, ok := strings.CutPrefix(suffix, "j.")
			var retained int
			if err := rt.app.DB().NewQuery("SELECT count(*) FROM public._realtime_events WHERE id = {:id}").
				Bind(map[string]any{"id": anchor}).Row(&retained); err != nil || !ok || retained != 1 {
				rt.t.Errorf("the resume cursor %q does not name a retained journal row (rows=%d): %v", cursor, retained, err)
			}
			if _, err := rt.app.DB().NewQuery("DELETE FROM public._realtime_events").Execute(); err != nil {
				rt.t.Errorf("remove the retained journal: %v", err)
			}
			for i, u := range rt.users {
				rt.mutate(u.TenantID, len(rt.users)+i, 0)
			}
		})
	}
	rt.onRealtimeConnect.Store(&hook)
	return invalidated
}

// withholdFirstDeliveries waits, before any write, until both first connections have ended by plan,
// so the subscribers reconnect without a cursor.
func (rt *poolRuntime) withholdFirstDeliveries() {
	rt.t.Helper()
	for deadline := time.Now().Add(10 * time.Second); rt.pool.PlannedReconnects.Load() < 2; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			rt.t.Fatal("the first connections did not end by plan")
		}
	}
	for _, c := range rt.pool.CursorSnapshot() {
		if c.LastEventID != "" {
			rt.t.Fatalf("a subscriber holds a cursor before the first write: %q", c.LastEventID)
		}
	}
}

func (rt *poolRuntime) unresolvedOrVerified(report *SSERecoveryEvidenceReport) (verified, unresolved int) {
	return report.VerifiedGenerations, len(report.UnresolvedGenerations)
}

func TestPostgreSQL_SSEPoolFormalRecoveryAfterResyncThroughTheCampaignRuntime(t *testing.T) {
	for _, tc := range []struct {
		name        string
		seed        int
		updatesOnly bool
		// quietStart delays the first write until both subscribers have reconnected once
		quietStart bool
	}{
		{"single page with creates, updates and deletes during recovery", 20, false, false},
		{"multi-page baseline with concurrent updates", 250, true, false},
		{"first connections deliver nothing", 20, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rt := newPoolRuntime(t)
			rt.updatesOnly = tc.updatesOnly
			rt.seed(tc.seed)
			for _, u := range rt.users {
				if err := rt.source.Prime(context.Background(), u.UserID, u.TenantID); err != nil {
					t.Fatal(err)
				}
			}
			invalidated := rt.invalidateFirstResumedCursor()
			var beforeChurn func()
			if tc.quietStart {
				beforeChurn = rt.withholdFirstDeliveries
			}
			// churn (including during the baseline) until the recovery connection is about to end:
			// nominally the cursor is resumed 2.8 s into a 15 s campaign and the churn ends 1 s later
			rt.runCampaignUntilInvalidated(rt.source, invalidated, 15*time.Second, time.Second, 11200*time.Millisecond, beforeChurn)
			resyncs := rt.pool.ResyncRequests.Load()
			if resyncs == 0 {
				t.Fatal("the journal removal did not make the server require a resynchronization")
			}
			report, err := rt.reconcile(resyncs)
			if err != nil {
				t.Fatalf("evidence rejected: %v", err)
			}
			verified, unresolved := rt.unresolvedOrVerified(report)
			t.Logf("POOLRECOVERY resyncs=%d generations=%d verified=%d unresolved=%d replayFrames=%d", resyncs, report.GenerationCount, verified, unresolved, report.ReplayFrames)
			if verified == 0 || unresolved != 0 || !report.FormalRecoveryCompleted {
				t.Fatalf("every resync generation must be independently verified through the runtime: %+v", report)
			}
		})
	}
}

// A credential rotated or a membership revoked during the recovery withdraws its credit: the
// generation stays unresolved (the independent database facts, not the stream, decide).
func TestPostgreSQL_SSEPoolRecoveryStaysUnresolvedWhenAuthorizationChangesDuringRecovery(t *testing.T) {
	for _, mode := range []string{"token rotation", "membership revocation"} {
		t.Run(mode, func(t *testing.T) { recoveryWithAuthorizationChange(t, mode) })
	}
}

func recoveryWithAuthorizationChange(t *testing.T, mode string) {
	rt := newPoolRuntime(t)
	rt.seed(10)
	for _, u := range rt.users {
		if err := rt.source.Prime(context.Background(), u.UserID, u.TenantID); err != nil {
			t.Fatal(err)
		}
	}
	rt.invalidateFirstResumedCursor()
	quit, finished := make(chan struct{}), make(chan struct{})
	stopChanges := sync.OnceFunc(func() { close(quit); <-finished })
	defer stopChanges()
	go func() {
		defer close(finished)
		for rt.pool.ResyncRequests.Load() == 0 {
			select {
			case <-quit:
				return
			case <-time.After(5 * time.Millisecond):
			}
		}
		for _, u := range rt.users {
			if mode == "membership revocation" {
				_ = rt.app.RemoveTenantMember(u.TenantID, u.UserID)
				continue
			}
			rec := rt.userRec[u.UserID]
			rec.RefreshTokenKey()
			_ = rt.app.Save(rec)
		}
	}()
	rt.runCampaign(rt.source, 12*time.Second)
	stopChanges()
	report, err := rt.reconcile(rt.pool.ResyncRequests.Load())
	if err != nil {
		t.Fatalf("evidence rejected: %v", err)
	}
	if report.FormalRecoveryCompleted || len(report.UnresolvedGenerations) == 0 || report.VerifiedGenerations != 0 {
		t.Fatalf("a recovery whose authorization changed must stay unresolved: %+v", report)
	}
}

// A process restart is recorded as verified continuity, cursors are restored from the durable
// state, and the successor's replay is reconciled by its own signed outcomes. The crashed
// process's unfinished work is reported as interrupted, never completed on its behalf.
func TestPostgreSQL_SSEPoolRestartContinuityWithRealTraffic(t *testing.T) {
	rt := newPoolRuntime(t)
	for _, u := range rt.users {
		if err := rt.source.Prime(context.Background(), u.UserID, u.TenantID); err != nil {
			t.Fatal(err)
		}
	}
	rt.runCampaign(rt.source, 4*time.Second)
	// Persist the durable recovery state anchored to the ledger tail, as the runner does.
	cp := rt.ledger.store.Snapshot()
	st := state.SSERecoveryState{CampaignID: rt.ledger.campaign, ProcessInstance: "process-1", LedgerSeq: cp.SSERecoveryEvidenceSeq, LedgerHash: cp.SSERecoveryEvidenceHash}
	cursors := rt.pool.CursorSnapshot()
	for idx, c := range cursors {
		st.Subscribers = append(st.Subscribers, state.SSERecoverySubscriberState{
			SubscriberID: fmt.Sprintf("subscriber-%d", idx), PrincipalID: c.PrincipalID, TenantID: c.TenantID, LastEventID: c.LastEventID,
		})
	}
	if len(cursors) == 0 {
		t.Fatal("the first process established no replay cursor")
	}
	if err := state.WriteSSERecoveryState(rt.ledger.dir, st); err != nil {
		t.Fatal(err)
	}
	restored, outcome := restart(t, rt.ledger, "process-2")
	if outcome != "continuity_verified" || restored == nil || len(restored.Subscribers) == 0 {
		t.Fatalf("restart continuity was not verified: %s %+v", outcome, restored)
	}
	// The successor: a new pool process on the same ledger, resuming from the restored cursors.
	rt.pool = journeys.NewSSEPool(rt.server.URL, &journeys.Fixtures{Users: rt.users, SuperuserToken: rt.super}, 2)
	rt.pool.BackoffBase = 10 * time.Millisecond
	rt.pool.PlannedReconnectBaseTTL = 1800 * time.Millisecond
	restoredCursors := map[int]journeys.RestoredCursor{}
	for _, sub := range restored.Subscribers {
		var idx int
		if _, err := fmt.Sscanf(sub.SubscriberID, "subscriber-%d", &idx); err == nil && sub.LastEventID != "" {
			restoredCursors[idx] = journeys.RestoredCursor{PrincipalID: sub.PrincipalID, TenantID: sub.TenantID, LastEventID: sub.LastEventID}
		}
	}
	rt.pool.RestoreCursors(restoredCursors)
	if err := rt.pool.ConfigureSSERecoveryEvidence(rt.ledger.identity, "process-2", func(e state.SSERecoveryEvidenceEvent) error {
		return rt.ledger.store.AppendSSERecoveryEvidence(e, rt.ledger.priv)
	}, nil); err != nil {
		t.Fatal(err)
	}
	if err := rt.pool.ConfigureSSEFormalEvidence(rt.source); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); rt.pool.Run(ctx) }()
	rt.waitBound(2)
	quit := make(chan struct{})
	wg := rt.churn(quit, 80*time.Millisecond)
	time.Sleep(5 * time.Second)
	close(quit)
	wg.Wait()
	time.Sleep(1500 * time.Millisecond)
	cancel()
	<-done
	report, err := rt.reconcile(0)
	if err != nil {
		t.Fatalf("restart evidence rejected: %v", err)
	}
	if report.ContinuityVerified != 1 || report.ProcessCount != 2 {
		t.Fatalf("restart continuity must be reported: %+v", report)
	}
	if !report.ReplayCoverageEstablished || report.UnexplainedMissing != 0 {
		t.Fatalf("the successor's reconciled replay (resumed from the restored cursor) must stand on its own signed outcomes: %+v", report)
	}
}
