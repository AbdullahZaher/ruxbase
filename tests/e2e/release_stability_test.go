package e2e

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
)

// Bounded release stability validation: a fixed sequence of reads, writes,
// deletes, denied requests and realtime resumes against a two node cluster,
// repeated for RUXBASE_STABILITY_DURATION. Skipped unless the variable is set.
const stabilityDurationEnv = "RUXBASE_STABILITY_DURATION"

const (
	stabilityBatch        = 5
	stabilityEventTimeout = 30 * time.Second
	stabilityCycleTimeout = 2 * time.Minute // a longer cycle is treated as a deadlock
	stabilityWarmupCycles = 5
	stabilityMaxGrowth    = 100       // goroutines above the post warm-up level
	stabilityHeapSlack    = 128 << 20 // bytes above twice the post warm-up live heap
)

type stabilityTenant struct {
	id, token string
	live      []*stabilityStream // one per node
}

type stabilityStream struct {
	cancel context.CancelFunc
	id     string // realtime client id

	mu      sync.Mutex
	seen    map[string]int // "action recordId" -> frames
	cursor  string
	resync  string
	foreign int // records of another tenant
	closed  bool
}

func openStabilityStream(t *testing.T, base, lastEventID, tenant, token, topic string) *stabilityStream {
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

	s := &stabilityStream{cancel: cancel, seen: map[string]int{}, cursor: lastEventID}
	connected := make(chan string, 1)
	go func() {
		defer resp.Body.Close()
		scanner := bufio.NewScanner(resp.Body)
		scanner.Buffer(make([]byte, 1<<20), 1<<20)
		var id, event, data string
		for scanner.Scan() {
			line := scanner.Text()
			switch {
			case strings.HasPrefix(line, "id:"):
				id = strings.TrimSpace(line[3:])
			case strings.HasPrefix(line, "event:"):
				event = strings.TrimSpace(line[6:])
			case strings.HasPrefix(line, "data:"):
				data = strings.TrimSpace(line[5:])
			case line == "":
				s.receive(connected, tenant, id, event, data)
				id, event, data = "", "", ""
			}
		}
		s.mu.Lock()
		s.closed = true
		s.mu.Unlock()
	}()

	select {
	case s.id = <-connected:
	case <-time.After(10 * time.Second):
		t.Fatal("no PB_CONNECT")
	}

	body, _ := json.Marshal(map[string]any{"clientId": s.id, "subscriptions": []string{topic}})
	if status, res := stabilityRequest(t, http.MethodPost, base+"/api/realtime", string(body), tenant, token); status != http.StatusNoContent {
		t.Fatalf("subscribe: %d %s", status, res)
	}
	return s
}

func (s *stabilityStream) receive(connected chan<- string, tenant, id, event, data string) {
	switch event {
	case "":
		return
	case "PB_CONNECT":
		var d struct {
			ClientId string `json:"clientId"`
		}
		_ = json.Unmarshal([]byte(data), &d)
		connected <- d.ClientId
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if event == "PB_RESYNC_REQUIRED" {
		s.resync = data
		return
	}
	var d struct {
		Action string `json:"action"`
		Record struct {
			ID     string `json:"id"`
			Tenant string `json:"tenant_id"`
		} `json:"record"`
	}
	if err := json.Unmarshal([]byte(data), &d); err != nil || d.Record.ID == "" {
		return
	}
	if d.Record.Tenant != tenant {
		s.foreign++
	}
	s.seen[d.Action+" "+d.Record.ID]++
	if id != "" {
		s.cursor = id
	}
}

// expect waits until every key was received exactly once.
func (s *stabilityStream) expect(t *testing.T, who string, keys []string) {
	t.Helper()
	deadline := time.Now().Add(stabilityEventTimeout)
	for {
		s.mu.Lock()
		missing, repeated := 0, 0
		for _, key := range keys {
			switch n := s.seen[key]; {
			case n == 0:
				missing++
			case n > 1:
				repeated++
			}
		}
		resync, foreign, closed := s.resync, s.foreign, s.closed
		s.mu.Unlock()

		if foreign > 0 {
			t.Fatalf("%s: received %d record(s) of another tenant", who, foreign)
		}
		if resync != "" {
			t.Fatalf("%s: unexpected resync: %s", who, resync)
		}
		if repeated > 0 {
			t.Fatalf("%s: %d event(s) delivered more than once", who, repeated)
		}
		if missing == 0 {
			return
		}
		if closed || time.Now().After(deadline) {
			t.Fatalf("%s: %d of %d events not delivered (stream closed: %v)", who, missing, len(keys), closed)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (s *stabilityStream) lastCursor() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cursor
}

var stabilityClient = &http.Client{Timeout: 30 * time.Second}

func stabilityRequest(t *testing.T, method, url, body, tenant, token string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(method, url, strings.NewReader(body))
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
	res, err := stabilityClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(raw)
}

func stabilityTenants(t *testing.T, app core.App) []*stabilityTenant {
	t.Helper()
	users, err := app.FindCollectionByNameOrId("users")
	if err != nil {
		t.Fatal(err)
	}
	users.Fields.Add(&core.TextField{Name: "tenant_id"})
	if err := app.Save(users); err != nil {
		t.Fatal(err)
	}

	var result []*stabilityTenant
	for _, name := range []string{"alpha", "beta"} {
		tenant, err := app.CreateTenant("Stability "+name, "stability-"+name)
		if err != nil {
			t.Fatal(err)
		}
		user := core.NewRecord(users)
		user.SetEmail("stability-" + name + "@example.invalid")
		user.SetRandomPassword()
		user.Set("tenant_id", tenant.Id)
		if err := app.Save(user); err != nil {
			t.Fatal(err)
		}
		if _, err := app.AddTenantMember(tenant.Id, user.Id, core.RoleMember); err != nil {
			t.Fatal(err)
		}
		token, err := user.NewAuthToken()
		if err != nil {
			t.Fatal(err)
		}
		result = append(result, &stabilityTenant{id: tenant.Id, token: token})
	}
	return result
}

func TestReleaseStability(t *testing.T) {
	raw := os.Getenv(stabilityDurationEnv)
	if raw == "" {
		t.Skip(stabilityDurationEnv + " is not set")
	}
	duration, err := time.ParseDuration(raw)
	if err != nil {
		t.Fatal(err)
	}

	db, err := tests.NewFixturesTestDatabase()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tests.DropTestDatabase(db.Name) })

	var apps []*tests.TestApp
	var urls []string
	for range 2 {
		app, err := tests.NewTestAppWithConfig(core.BaseAppConfig{DatabaseURL: db.URL, ClusterMode: true})
		if err != nil {
			t.Fatal(err)
		}
		node := newClusterNode(t, app)
		apps = append(apps, app)
		urls = append(urls, node.srv.URL)
		t.Cleanup(node.srv.CloseClientConnections)
	}

	tenants := stabilityTenants(t, apps[0])
	rule := "tenant_id = @request.auth.tenant_id"
	create := `@request.auth.tenant_id != "" && @request.body.tenant_id = @request.auth.tenant_id`
	col := core.NewBaseCollection("stability_items")
	col.ListRule, col.ViewRule, col.UpdateRule, col.DeleteRule, col.CreateRule = &rule, &rule, &rule, &rule, &create
	col.Fields.Add(&core.TextField{Name: "title"}, &core.TextField{Name: "tenant_id", Required: true})
	if err := apps[0].Save(col); err != nil {
		t.Fatal(err)
	}
	if err := apps[1].ReloadCachedCollections(); err != nil {
		t.Fatal(err)
	}
	topic := col.Name + "/*"
	items := "/api/collections/" + col.Name + "/records"

	for _, tenant := range tenants {
		for _, url := range urls {
			s := openStabilityStream(t, url, "", tenant.id, tenant.token, topic)
			t.Cleanup(s.cancel)
			tenant.live = append(tenant.live, s)
		}
	}

	var counts struct {
		cycles, writes, reads, denied, events, resumes int
	}
	var baseGoroutines int
	var baseHeap uint64
	sample := func() (int, uint64) {
		runtime.GC()
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		return runtime.NumGoroutine(), m.HeapAlloc
	}

	// write performs one authorized request and returns the record id.
	write := func(t *testing.T, tenant *stabilityTenant, method, url, body string, want int) string {
		t.Helper()
		status, res := stabilityRequest(t, method, url, body, tenant.id, tenant.token)
		if status != want {
			t.Fatalf("%s %s: status %d, want %d: %s", method, url, status, want, res)
		}
		counts.writes++
		var record struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal([]byte(res), &record)
		return record.ID
	}
	expectLive := func(t *testing.T, tenant *stabilityTenant, keys []string) {
		t.Helper()
		for node, s := range tenant.live {
			s.expect(t, fmt.Sprintf("cycle %d node %d", counts.cycles, node), keys)
			counts.events += len(keys)
		}
	}

	cycle := func(t *testing.T) {
		writer := urls[counts.cycles%2]
		other := urls[(counts.cycles+1)%2]
		ids := make([][]string, len(tenants))

		for i, tenant := range tenants {
			var keys []string
			for n := range stabilityBatch {
				body := fmt.Sprintf(`{"title":"c%d-%d","tenant_id":%q}`, counts.cycles, n, tenant.id)
				id := write(t, tenant, http.MethodPost, writer+items, body, http.StatusOK)
				ids[i] = append(ids[i], id)
				keys = append(keys, "create "+id)
			}
			expectLive(t, tenant, keys)
		}

		for i, tenant := range tenants {
			status, res := stabilityRequest(t, http.MethodGet, other+items+"?perPage=500", "", tenant.id, tenant.token)
			if status != http.StatusOK || strings.Count(res, `"tenant_id":"`+tenant.id+`"`) < stabilityBatch {
				t.Fatalf("list: %d %s", status, res)
			}
			if foreign := tenants[1-i]; strings.Contains(res, foreign.id) {
				t.Fatal("list returned another tenant's records")
			}
			counts.reads++

			// every access to the other tenant's records is denied
			victim := other + items + "/" + ids[1-i][0]
			for _, method := range []string{http.MethodGet, http.MethodPatch, http.MethodDelete} {
				if status, res := stabilityRequest(t, method, victim, `{"title":"x"}`, tenant.id, tenant.token); status != http.StatusNotFound {
					t.Fatalf("cross tenant %s: status %d: %s", method, status, res)
				}
				counts.denied++
			}
			if status, res := stabilityRequest(t, http.MethodDelete, other+items+"/"+ids[i][0], "", "", ""); status < 400 {
				t.Fatalf("guest delete: status %d: %s", status, res)
			}
			counts.denied++
		}

		// resume: one tenant goes offline, both write, it resumes on the other node
		offline := tenants[counts.cycles%2]
		noisy := tenants[(counts.cycles+1)%2]
		resumer := openStabilityStream(t, writer, "", offline.id, offline.token, topic)
		anchor := write(t, offline, http.MethodPatch, writer+items+"/"+ids[counts.cycles%2][0], `{"title":"anchor"}`, http.StatusOK)
		resumer.expect(t, "anchor", []string{"update " + anchor})
		cursor := resumer.lastCursor()
		resumer.cancel()
		expectLive(t, offline, []string{"update " + anchor})

		var missed []string
		for _, id := range ids[counts.cycles%2][1:] {
			write(t, offline, http.MethodPatch, writer+items+"/"+id, `{"title":"missed"}`, http.StatusOK)
			missed = append(missed, "update "+id)
		}
		expectLive(t, offline, missed)
		gone := write(t, noisy, http.MethodPost, writer+items, fmt.Sprintf(`{"title":"noise","tenant_id":%q}`, noisy.id), http.StatusOK)
		expectLive(t, noisy, []string{"create " + gone})
		write(t, noisy, http.MethodDelete, writer+items+"/"+gone, "", http.StatusNoContent)
		expectLive(t, noisy, []string{"delete " + gone})

		resumed := openStabilityStream(t, other, cursor, offline.id, offline.token, topic)
		resumed.expect(t, "resume", missed)
		resumed.cancel()
		counts.events += len(missed)
		counts.resumes++

		for i, tenant := range tenants {
			var keys []string
			for _, id := range ids[i] {
				write(t, tenant, http.MethodDelete, other+items+"/"+id, "", http.StatusNoContent)
				keys = append(keys, "delete "+id)
			}
			expectLive(t, tenant, keys)
		}
	}

	started := time.Now()
	for time.Since(started) < duration {
		done := make(chan struct{})
		watchdog := time.AfterFunc(stabilityCycleTimeout, func() {
			select {
			case <-done:
			default:
				buf := make([]byte, 1<<20)
				panic(fmt.Sprintf("stability cycle stalled, possible deadlock:\n%s", buf[:runtime.Stack(buf, true)]))
			}
		})
		cycle(t)
		close(done)
		watchdog.Stop()
		counts.cycles++
		if counts.cycles == stabilityWarmupCycles {
			baseGoroutines, baseHeap = sample()
		}
	}

	if counts.cycles <= stabilityWarmupCycles {
		t.Fatalf("only %d cycles ran, the duration is too short", counts.cycles)
	}
	time.Sleep(2 * time.Second) // let closed connections unwind
	goroutines, heap := sample()
	summary, _ := json.Marshal(map[string]any{
		"seconds": int(time.Since(started).Seconds()), "cycles": counts.cycles, "writes": counts.writes,
		"reads": counts.reads, "denied": counts.denied, "events": counts.events, "resumes": counts.resumes,
		"goroutines": []int{baseGoroutines, goroutines}, "heapBytes": []uint64{baseHeap, heap},
	})
	t.Logf("stability summary: %s", summary)

	if goroutines > baseGoroutines+stabilityMaxGrowth {
		t.Errorf("goroutines grew from %d to %d", baseGoroutines, goroutines)
	}
	if heap > 2*baseHeap+stabilityHeapSlack {
		t.Errorf("live heap grew from %d to %d bytes", baseHeap, heap)
	}
}
