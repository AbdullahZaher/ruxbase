package apis_test

import (
	"encoding/json"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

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
	bad := make([]int, len(clients))
	for i, client := range clients {
		seen[i] = map[string]int{}
		readers.Add(1)
		go func() {
			defer readers.Done()
			handle := func(msg subscriptions.Message) {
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
			}
			for {
				select {
				case msg := <-client.Channel():
					handle(msg)
				case <-done:
					for {
						select {
						case msg := <-client.Channel():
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
	type writeResult struct {
		id  string
		err error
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
				err := app.Save(record)
				results <- writeResult{id: record.Id, err: err}
			}
		}()
	}
	start := time.Now()
	ticker := time.NewTicker(50 * time.Millisecond)
	for i := range events {
		<-ticker.C
		jobs <- i
	}
	ticker.Stop()
	close(jobs)
	group.Wait()
	time.Sleep(500 * time.Millisecond)
	close(done)
	readers.Wait()
	expected := map[string]bool{}
	for range events {
		r := <-results
		if r.err != nil || r.id == "" || expected[r.id] {
			t.Fatalf("invalid write result: %s %v", r.id, r.err)
		}
		expected[r.id] = true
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
}
