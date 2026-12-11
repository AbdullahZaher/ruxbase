package apis_test

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"sync"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
	"github.com/AbdullahZaher/ruxbase/tools/subscriptions"
)

// Paced concurrent diagnostic for the hardened candidate only.
func TestRealtimeConcurrentTenantFanout(t *testing.T) {
	profile := os.Getenv("RUXBASE_AUDIT10_CONCURRENT_PROFILE")
	if profile == "" {
		t.Skip("matched authenticated fanout campaign not enabled")
	}
	if os.Getenv(tests.TestDatabaseURLEnv) == "" {
		t.Fatal("dedicated test database URL required")
	}
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()
	tenant, err := app.CreateTenant("Fanout own", "matched-fanout-own")
	if err != nil {
		t.Fatal(err)
	}
	foreign, err := app.CreateTenant("Fanout foreign", "matched-fanout-foreign")
	if err != nil {
		t.Fatal(err)
	}
	users, err := app.FindCollectionByNameOrId("users")
	if err != nil {
		t.Fatal(err)
	}
	mkUser := func(email, tenantID string) *core.Record {
		t.Helper()
		u := core.NewRecord(users)
		u.SetEmail(email)
		u.SetPassword("MatchedFixture!2026")
		u.SetVerified(true)
		if err := app.Save(u); err != nil {
			t.Fatal(err)
		}
		if _, err := app.AddTenantMember(tenantID, u.Id, core.RoleMember); err != nil {
			t.Fatal(err)
		}
		return u
	}
	foreignUser := mkUser("matched-foreign@example.test", foreign.Id)
	rule := ""
	col := core.NewBaseCollection("matched_fanout")
	col.ListRule = &rule
	col.ViewRule = &rule
	col.Fields.Add(&core.TextField{Name: core.TenantIdField}, &core.TextField{Name: "title"})
	if err := app.Save(col); err != nil {
		t.Fatal(err)
	}
	if _, err := apis.NewRouter(app); err != nil {
		t.Fatal(err)
	}
	const allowed = 8
	const denied = 2
	events := 40
	if profile == "extended" {
		events = 1200
	} else if profile != "preflight" {
		t.Fatal("unknown concurrent profile")
	}
	var recipients, forbidden []*subscriptions.DefaultClient
	register := func(auth *core.Record, tenantID string) *subscriptions.DefaultClient {
		client := subscriptions.NewDefaultClient()
		if auth != nil {
			client.Set(apis.RealtimeClientAuthKey, auth)
		}
		if tenantID != "" {
			client.Set(apis.RealtimeClientTenantKey, tenantID)
		}
		client.Subscribe(col.Name + "/*")
		app.SubscriptionsBroker().Register(client)
		return client
	}
	for i := range allowed {
		user := mkUser(fmt.Sprintf("matched-own-%d@example.test", i), tenant.Id)
		recipients = append(recipients, register(user, tenant.Id))
	}
	for range denied {
		forbidden = append(forbidden, register(foreignUser, foreign.Id), register(nil, ""))
	}

	clients := append(recipients, forbidden...)
	done := make(chan struct{})
	var readers sync.WaitGroup
	seen := make([]map[string]int, len(clients))
	arrivals := make([]map[string]time.Time, len(clients))
	bad := make([]int, len(clients))
	for i, client := range clients {
		seen[i] = map[string]int{}
		arrivals[i] = map[string]time.Time{}
		readers.Add(1)
		go func() {
			defer readers.Done()
			handle := func(msg subscriptions.Message) {
				arrived := time.Now()
				var payload struct {
					Action string `json:"action"`
					Record struct {
						ID     string `json:"id"`
						Tenant string `json:"tenant_id"`
					} `json:"record"`
				}
				if json.Unmarshal(msg.Data, &payload) != nil || payload.Action != "create" || payload.Record.ID == "" || payload.Record.Tenant != tenant.Id || i >= allowed {
					bad[i]++
					return
				}
				seen[i][payload.Record.ID]++
				if seen[i][payload.Record.ID] == 1 {
					arrivals[i][payload.Record.ID] = arrived
				}
			}
			for {
				select {
				case msg, ok := <-client.Channel():
					if !ok {
						bad[i]++ // unexpected subscription closure during the workload
						return
					}
					handle(msg)
				case <-done:
					for {
						select {
						case msg, ok := <-client.Channel():
							if !ok {
								bad[i]++
								return
							}
							handle(msg)
						default:
							return
						}
					}
				}
			}
		}()
	}
	const writers = 4
	jobs := make(chan int, events)
	queued := make([]time.Time, events)
	type writeResult struct {
		id                        string
		err                       error
		queued, started, finished time.Time
	}
	results := make(chan writeResult, events)
	var group sync.WaitGroup
	for range writers {
		group.Add(1)
		go func() {
			defer group.Done()
			for n := range jobs {
				record := core.NewRecord(col)
				record.Set(core.TenantIdField, tenant.Id)
				record.Set("title", fmt.Sprintf("event-%d", n))
				started := time.Now()
				err := app.Save(record)
				finished := time.Now()
				results <- writeResult{id: record.Id, err: err, queued: queued[n], started: started, finished: finished}
			}
		}()
	}
	// Capture only this candidate-only workload, including its existing drain.
	// The historical matched serial fixture is deliberately unchanged.
	frontierBefore := apis.RealtimeFrontierStats(app)
	// ConcurrentDB returns a dbx.Builder; only a concrete, non-transactional
	// database exposes sql.DB pool counters. This fixture must use that pool.
	db, ok := app.ConcurrentDB().(*dbx.DB)
	if !ok || db.DB() == nil {
		t.Fatal("concurrent database pool unavailable")
	}
	pool := db.DB()
	poolBefore := pool.Stats()
	start := time.Now()
	ticker := time.NewTicker(50 * time.Millisecond)
	for i := range events {
		<-ticker.C
		queued[i] = time.Now()
		jobs <- i
	}
	ticker.Stop()
	close(jobs)
	group.Wait()
	time.Sleep(500 * time.Millisecond)
	close(done)
	readers.Wait()
	frontierAfter := apis.RealtimeFrontierStats(app)
	if current, ok := app.ConcurrentDB().(*dbx.DB); !ok || current.DB() != pool {
		t.Fatal("concurrent database pool changed during profiling")
	}
	poolAfter := pool.Stats()
	expected := map[string]bool{}
	measured := make([]writeResult, 0, events)
	for range events {
		r := <-results
		if r.err != nil || r.id == "" || expected[r.id] {
			t.Fatalf("invalid write result: %s %v", r.id, r.err)
		}
		expected[r.id] = true
		measured = append(measured, r)
	}
	for i := range clients {
		if bad[i] != 0 {
			t.Fatalf("client %d observed %d invalid or forbidden deliveries", i, bad[i])
		}
		if i >= allowed {
			continue
		}
		if len(seen[i]) != events {
			t.Fatalf("client %d received %d distinct IDs, want %d", i, len(seen[i]), events)
		}
		for id := range expected {
			if seen[i][id] != 1 {
				t.Fatalf("client %d did not receive exactly one event for %s", i, id)
			}
		}
	}
	t.Logf("concurrent_fanout_observation events=%d authorized_clients=%d forbidden_clients=%d writers=%d delivered=%d missing=0 unexpected=0 elapsed_ms=%d",
		events, allowed, len(forbidden), writers, events*allowed, time.Since(start).Milliseconds())

	// Compute timings only after the unchanged exact-delivery assertions pass.
	// The final recipient timestamp measures broker receipt, not HTTP/SSE latency.
	queueTimes, saveTimes, allRecipientTimes, postSaveDrain := make([]time.Duration, 0, events), make([]time.Duration, 0, events), make([]time.Duration, 0, events), make([]time.Duration, 0, events)
	for _, r := range measured {
		last := r.started
		for i := range allowed {
			arrival, ok := arrivals[i][r.id]
			if !ok || arrival.Before(r.started) {
				t.Fatal("missing or invalid receipt timestamp")
			}
			if arrival.After(last) {
				last = arrival
			}
		}
		queueTimes = append(queueTimes, r.started.Sub(r.queued))
		saveTimes = append(saveTimes, r.finished.Sub(r.started))
		allRecipientTimes = append(allRecipientTimes, last.Sub(r.started))
		postSaveDrain = append(postSaveDrain, max(0, last.Sub(r.finished)))
	}
	phase, err := concurrentFanoutCounterDelta(frontierBefore, frontierAfter)
	if err != nil {
		t.Fatal(err)
	}
	if poolAfter.WaitCount < poolBefore.WaitCount || poolAfter.WaitDuration < poolBefore.WaitDuration {
		t.Fatal("database pool counters regressed")
	}
	profileData := map[string]any{
		"classification":                 "DIAGNOSTIC_ONLY",
		"profile":                        profile,
		"events":                         events,
		"authorizedClients":              allowed,
		"forbiddenClients":               len(forbidden),
		"writers":                        writers,
		"enqueueToSaveUs":                concurrentFanoutPercentiles(queueTimes),
		"saveUs":                         concurrentFanoutPercentiles(saveTimes),
		"saveStartToAllBrokerReceiptsUs": concurrentFanoutPercentiles(allRecipientTimes),
		"postSaveDrainUs":                concurrentFanoutPercentiles(postSaveDrain),
		"dbPoolWaitCount":                poolAfter.WaitCount - poolBefore.WaitCount,
		"dbPoolWaitUs":                   (poolAfter.WaitDuration - poolBefore.WaitDuration).Microseconds(),
		"frontierCounterDelta":           phase,
		"maxBatchBefore":                 frontierBefore["maxBatch"],
		"maxBatchAfter":                  frontierAfter["maxBatch"],
	}
	raw, err := json.Marshal(profileData)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("concurrent_fanout_profile %s", raw)
}

// Nearest-rank percentiles over actual per-event samples. Never average
// separately measured percentiles or infer missing latency as zero.
func concurrentFanoutPercentiles(samples []time.Duration) map[string]int64 {
	values := append([]time.Duration(nil), samples...)
	slices.Sort(values)
	result := make(map[string]int64, 4)
	for label, rank := range map[string]int{"p50": 50, "p95": 95, "p99": 99, "max": 100} {
		if len(values) != 0 {
			result[label] = values[(rank*len(values)+99)/100-1].Microseconds()
		}
	}
	return result
}

func concurrentFanoutCounterDelta(before, after map[string]any) (map[string]int64, error) {
	keys := []string{"horizonFallbacks", "blockedPolls", "loopErrors", "steps", "emptySteps", "rows", "horizonMs", "rowsQueryMs", "loadMs", "prepareMs", "fanoutMs"}
	delta := make(map[string]int64, len(keys))
	for _, key := range keys {
		a, okA := before[key].(int64)
		b, okB := after[key].(int64)
		if !okA || !okB || a < 0 || b < a {
			return nil, fmt.Errorf("missing or regressing frontier counter %s", key)
		}
		delta[key] = b - a
	}
	return delta, nil
}

func TestRealtimeConcurrentFanoutProfileMath(t *testing.T) {
	samples := []time.Duration{4 * time.Millisecond, time.Millisecond, 2 * time.Millisecond, 3 * time.Millisecond}
	p := concurrentFanoutPercentiles(samples)
	if p["p50"] != 2000 || p["p95"] != 4000 || p["p99"] != 4000 || p["max"] != 4000 {
		t.Fatalf("incorrect nearest-rank percentiles: %v", p)
	}
	if samples[0] != 4*time.Millisecond || len(concurrentFanoutPercentiles(nil)) != 0 {
		t.Fatal("percentile helper modified samples or fabricated observations")
	}
	before, after := map[string]any{}, map[string]any{}
	for _, key := range []string{"horizonFallbacks", "blockedPolls", "loopErrors", "steps", "emptySteps", "rows", "horizonMs", "rowsQueryMs", "loadMs", "prepareMs", "fanoutMs"} {
		before[key], after[key] = int64(3), int64(8)
	}
	d, err := concurrentFanoutCounterDelta(before, after)
	if err != nil || len(d) != 11 || d["fanoutMs"] != 5 {
		t.Fatalf("incorrect phase delta: %v, %v", d, err)
	}
	after["rows"] = int64(2)
	if _, err := concurrentFanoutCounterDelta(before, after); err == nil {
		t.Fatal("counter reset accepted")
	}
	delete(after, "rows")
	if _, err := concurrentFanoutCounterDelta(before, after); err == nil {
		t.Fatal("missing counter accepted")
	}
}
