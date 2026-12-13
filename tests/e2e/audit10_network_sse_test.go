package e2e_test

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
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
)

type networkSSEFrame struct {
	event string
	data  string
}

func readNetworkSSEFrame(scanner *bufio.Scanner) (networkSSEFrame, error) {
	var frame networkSSEFrame
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			if frame.event != "" || frame.data != "" {
				return frame, nil
			}
			continue
		}
		if value, ok := strings.CutPrefix(line, "event:"); ok {
			frame.event = strings.TrimSpace(value)
		} else if value, ok := strings.CutPrefix(line, "data:"); ok {
			if frame.data != "" {
				frame.data += "\n"
			}
			frame.data += strings.TrimSpace(value)
		}
	}
	if err := scanner.Err(); err != nil {
		return frame, err
	}
	return frame, fmt.Errorf("SSE stream ended")
}

type networkSSEPrincipal struct {
	token, tenant string
	allowed       bool
	node          int
}

type networkSSEReader struct {
	seen map[string]time.Time
	bad  int
	err  error
}

func TestAudit10NetworkSSE(t *testing.T) {
	profile := os.Getenv("RUXBASE_AUDIT10_NETWORK_SSE_PROFILE")
	if profile == "" {
		t.Skip("opt-in network SSE diagnostic")
	}
	// No implicit embedded database and no production or remote URL.
	u, err := url.Parse(os.Getenv(tests.TestDatabaseURLEnv))
	if err != nil || u == nil || u.Scheme != "postgres" || u.User == nil ||
		u.User.Username() != "ruxbase_app" || u.Hostname() != "127.0.0.1" ||
		u.Path != "/ruxbase_test" || os.Getenv("AUDIT10_DISPOSABLE_HOST") != "YES" {
		t.Fatal("explicit disposable loopback fixture database required")
	}
	windows, events := 2, 40
	if profile == "extended" {
		windows, events = 8, 4500 // 8 x 225 s active offered load.
	} else if profile != "smoke" {
		t.Fatal("unknown network SSE profile")
	}
	nodes, muxes := ephemeralNodes(t)
	a := nodes[0]
	own, err := a.CreateTenant("SSE own", "audit10-sse-own")
	if err != nil {
		t.Fatal(err)
	}
	foreign, err := a.CreateTenant("SSE foreign", "audit10-sse-foreign")
	if err != nil {
		t.Fatal(err)
	}
	rule := "@request.auth.id != ''"
	col := core.NewBaseCollection("audit10_network_sse")
	col.ListRule, col.ViewRule = &rule, &rule
	col.Fields.Add(&core.TextField{Name: core.TenantIdField}, &core.TextField{Name: "title"})
	if err := a.Save(col); err != nil {
		t.Fatal(err)
	}
	var servers [2]*httptest.Server
	for i, mux := range muxes {
		servers[i] = httptest.NewServer(mux)
		defer servers[i].Close()
	}
	var principals []networkSSEPrincipal
	for i := range 20 {
		tenant := own.Id
		if i >= 16 {
			tenant = foreign.Id
		}
		user := ephemeralUser(t, a, fmt.Sprintf("network-sse-%d@example.test", i), tenant)
		token, err := user.NewAuthToken()
		if err != nil {
			t.Fatal(err)
		}
		principals = append(principals, networkSSEPrincipal{token: token, tenant: tenant, allowed: i < 16, node: i % 2})
	}
	for i := range 4 {
		principals = append(principals, networkSSEPrincipal{node: i % 2})
	}
	allIDs := make([]string, 0, windows*events)
	allLatency := make([]int64, 0, windows*events*16)
	for w := range windows {
		ids, latency := runNetworkSSEWindow(t, nodes, servers, principals, col, own.Id, w, events)
		allIDs = append(allIDs, ids...)
		allLatency = append(allLatency, latency...)
	}
	var stored []string
	if err := a.DB().NewQuery("SELECT id FROM public.audit10_network_sse ORDER BY id").Column(&stored); err != nil {
		t.Fatal(err)
	}
	slices.Sort(allIDs)
	if !slices.Equal(stored, allIDs) || len(allLatency) != windows*events*16 {
		t.Fatal("source inventory or delivery samples differ")
	}
	slices.Sort(allLatency)
	p := func(rank int) int64 { return allLatency[(rank*len(allLatency)+99)/100-1] }
	t.Logf("audit10_network_sse_observation profile=%s windows=%d offered_events=%d offered_rate=20 active_offer_seconds=%d authorized_clients=16 forbidden_clients=8 writers=4 nodes=2 delivered=%d missing=0 unexpected=0 planned_reconnections=%d unplanned_reconnections=0 p95_us=%d p99_us=%d max_us=%d scope=segmented_loopback_diagnostic",
		profile, windows, windows*events, windows*events/20, len(allLatency), (windows-1)*len(principals), p(95), p(99), p(100))
}

func runNetworkSSEWindow(t *testing.T, nodes [2]*tests.TestApp, servers [2]*httptest.Server, principals []networkSSEPrincipal, col *core.Collection, tenant string, window, events int) ([]string, []int64) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(events)*50*time.Millisecond+90*time.Second)
	defer cancel()
	var readers sync.WaitGroup
	states := make([]networkSSEReader, len(principals))
	defer func() {
		cancel()
		readers.Wait()
	}()
	topic := col.Name + "/*"
	for i, principal := range principals {
		base := servers[principal.node].URL
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/realtime", nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
			t.Fatal("SSE handshake failed")
		}
		scanner := bufio.NewScanner(resp.Body)
		frame, err := readNetworkSSEFrame(scanner)
		var connected struct {
			ID string `json:"clientId"`
		}
		if err != nil || frame.event != "PB_CONNECT" || json.Unmarshal([]byte(frame.data), &connected) != nil || connected.ID == "" {
			t.Fatal("invalid SSE connection frame")
		}
		raw, err := json.Marshal(map[string]any{"clientId": connected.ID, "subscriptions": []string{topic}})
		if err != nil {
			t.Fatal(err)
		}
		sub, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/realtime", bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		sub.Header.Set("Content-Type", "application/json")
		if principal.token != "" {
			sub.Header.Set("Authorization", principal.token)
			sub.Header.Set("X-Tenant-Id", principal.tenant)
		}
		subResp, err := http.DefaultClient.Do(sub)
		if err != nil {
			t.Fatal(err)
		}
		_ = subResp.Body.Close()
		if subResp.StatusCode != http.StatusNoContent {
			t.Fatalf("subscription failed: %d", subResp.StatusCode)
		}
		states[i].seen = make(map[string]time.Time, events)
		readers.Add(1)
		go func() {
			defer readers.Done()
			state := &states[i]
			for {
				frame, err := readNetworkSSEFrame(scanner)
				received := time.Now()
				if err != nil {
					if ctx.Err() == nil {
						state.err = err
					}
					return
				}
				var payload struct {
					Action string `json:"action"`
					Record struct {
						ID     string `json:"id"`
						Tenant string `json:"tenant_id"`
					} `json:"record"`
				}
				if !principal.allowed || frame.event != topic || json.Unmarshal([]byte(frame.data), &payload) != nil ||
					payload.Action != "create" || payload.Record.ID == "" || payload.Record.Tenant != tenant {
					state.bad++
					continue
				}
				if _, exists := state.seen[payload.Record.ID]; exists {
					state.bad++
					continue
				}
				state.seen[payload.Record.ID] = received
			}
		}()
	}
	// Absolute monotonic schedule: never coalesce or drop offered events when
	// writers fall behind. Queue time is included in delivery latency.
	start := time.Now().Add(100 * time.Millisecond)
	ids := make([]string, events)
	scheduled := make(map[string]time.Time, events)
	for i := range events {
		ids[i] = fmt.Sprintf("s%014d", window*events+i)
		scheduled[ids[i]] = start.Add(time.Duration(i) * 50 * time.Millisecond)
	}
	jobs := make(chan int, events)
	writeErrors := make(chan error, events)
	var writers sync.WaitGroup
	for worker := range 4 {
		writers.Add(1)
		go func() {
			defer writers.Done()
			for n := range jobs {
				rec := core.NewRecord(col)
				rec.Set("id", ids[n])
				rec.Set(core.TenantIdField, tenant)
				rec.Set("title", ids[n])
				err := nodes[worker%2].WithContext(ctx).Save(rec)
				if err != nil {
					writeErrors <- err
				} else if rec.Id != ids[n] {
					writeErrors <- fmt.Errorf("source record ID mismatch")
				}
			}
		}()
	}
	for n := range events {
		if delay := time.Until(scheduled[ids[n]]); delay > 0 {
			time.Sleep(delay)
		}
		jobs <- n
	}
	// Include the final 50 ms slot; keep the scheduled offer window exact.
	if delay := time.Until(start.Add(time.Duration(events) * 50 * time.Millisecond)); delay > 0 {
		time.Sleep(delay)
	}
	close(jobs)
	writers.Wait()
	close(writeErrors)
	for err := range writeErrors {
		t.Errorf("source write failed: %v", err)
	}
	// Finite post-write observation barrier. No producer is active during
	// planned reconnect; this is not a crash/reconnect-with-replay test.
	time.Sleep(3 * time.Second)
	cancel()
	readers.Wait()
	latency := make([]int64, 0, events*16)
	for i, state := range states {
		if state.err != nil || state.bad != 0 {
			t.Fatalf("client %d stream error=%v unexpected=%d", i, state.err, state.bad)
		}
		if !principals[i].allowed {
			if len(state.seen) != 0 {
				t.Fatal("forbidden delivery")
			}
			continue
		}
		if len(state.seen) != events {
			t.Fatalf("client %d received %d, expected %d", i, len(state.seen), events)
		}
		for id, received := range state.seen {
			offered, ok := scheduled[id]
			if !ok || received.Before(offered) {
				t.Fatal("unexpected delivery identity or timestamp")
			}
			latency = append(latency, received.Sub(offered).Microseconds())
		}
	}
	if ctx.Err() != context.Canceled || t.Failed() {
		t.Fatal("network SSE window did not reconcile")
	}
	slices.Sort(latency)
	p99 := latency[(99*len(latency)+99)/100-1]
	t.Logf("audit10_network_sse_window window=%d events=%d delivered=%d p99_us=%d elapsed_ms=%d", window, events, len(latency), p99, time.Since(start).Milliseconds())
	return ids, latency
}
