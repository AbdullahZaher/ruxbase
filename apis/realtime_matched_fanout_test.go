package apis_test

import (
	"encoding/json"
	"os"
	"runtime"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
	"github.com/AbdullahZaher/ruxbase/tools/subscriptions"
)

// This identical fixture is copied into the pinned pre-security revision
// by CI. It measures real database-backed fanout, not SSE wire latency.
// Direct client registration intentionally excludes handshake overhead.
func TestRealtimeMatchedAuthenticatedFanout(t *testing.T) {
	if os.Getenv("RUXBASE_TEST_MATCHED_FANOUT") != "1" {
		t.Skip("matched authenticated fanout campaign not enabled")
	}
	if os.Getenv(tests.TestDatabaseURLEnv) == "" {
		t.Fatal("dedicated test database URL required")
	}
	var before runtime.MemStats
	runtime.ReadMemStats(&before)
	goroutinesBefore := runtime.NumGoroutine()
	defer func() {
		var after runtime.MemStats
		runtime.ReadMemStats(&after)
		t.Logf("matched_resources alloc_bytes=%d heap_inuse_bytes=%d sys_bytes=%d goroutines_before=%d goroutines_after=%d", after.TotalAlloc-before.TotalAlloc, after.HeapInuse, after.Sys, goroutinesBefore, runtime.NumGoroutine())
	}()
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
	ownUser := mkUser("matched-own@example.test", tenant.Id)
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
	const allowed = 16
	const denied = 4
	events := 64
	if raw := os.Getenv("RUXBASE_TEST_MATCHED_FANOUT_EVENTS"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 64 || n > 4096 {
			t.Fatal("fanout event count must be between 64 and 4096")
		}
		events = n
	}
	const warmup = 8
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
	for range allowed {
		recipients = append(recipients, register(ownUser, tenant.Id))
	}
	for range denied {
		forbidden = append(forbidden, register(foreignUser, foreign.Id), register(nil, ""))
	}
	samples := make([]time.Duration, 0, events)
	delivered := 0
	for i := range events + warmup {
		record := core.NewRecord(col)
		record.Set(core.TenantIdField, tenant.Id)
		record.Set("title", "matched fixture")
		start := time.Now()
		if err := app.Save(record); err != nil {
			t.Fatal(err)
		}
		deadline := time.NewTimer(10 * time.Second)
		for _, client := range recipients {
			select {
			case msg := <-client.Channel():
				var payload struct {
					Action string `json:"action"`
					Record struct {
						ID     string `json:"id"`
						Tenant string `json:"tenant_id"`
					} `json:"record"`
				}
				if err := json.Unmarshal(msg.Data, &payload); err != nil || payload.Action != "create" || payload.Record.ID != record.Id || payload.Record.Tenant != tenant.Id {
					t.Fatalf("incorrect fanout event: %s %v", msg.Data, err)
				}
			case <-deadline.C:
				t.Fatal("missing authorized fanout delivery")
			}
		}
		deadline.Stop()
		elapsed := time.Since(start)
		for _, client := range forbidden {
			select {
			case msg := <-client.Channel():
				t.Fatalf("forbidden fanout delivery: %s", msg.Data)
			default:
			}
		}
		if i >= warmup {
			samples = append(samples, elapsed)
			delivered += allowed
		}
	}
	// Detect extra messages after the final completed event. This finite
	// observation is not a proof against arbitrary delayed delivery.
	time.Sleep(100 * time.Millisecond)
	for _, client := range append(recipients, forbidden...) {
		select {
		case msg := <-client.Channel():
			t.Fatalf("unexpected additional fanout delivery: %s", msg.Data)
		default:
		}
	}
	if delivered != events*allowed || len(samples) != events {
		t.Fatal("incomplete fanout samples")
	}
	var elapsed time.Duration
	for _, sample := range samples {
		elapsed += sample
	}
	slices.Sort(samples)
	p := func(rank int) int64 {
		return samples[(rank*len(samples)+99)/100-1].Microseconds()
	}
	t.Logf("matched_fanout_metric events=%d authorized_clients=%d forbidden_clients=%d delivered=%d missing=0 unexpected=0 p50_us=%d p95_us=%d p99_us=%d max_us=%d active_elapsed_us=%d active_events_per_second=%.3f",
		events, allowed, len(forbidden), delivered, p(50), p(95), p(99), p(100), elapsed.Microseconds(), float64(events)/elapsed.Seconds())
}
