package apis_test

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/core"
)

// Reproducible local write/delivery diagnostic (not a formal B02/B03/B06 measurement).
// It is skipped unless RUXBASE_PERF_DIAG is set. Parameters (environment):
//
//	PERF_WRITERS (default 8), PERF_SECONDS (10), PERF_RATE (total writes/s, 0 = saturated),
//	PERF_SUBS (4), PERF_CONNS (database pool size, default the test default of 4), PERF_LABEL (printed).
//
// It prints writes/s, the latency of each Save call and the latency from the start
// of a Save to the arrival of its frame on a subscriber (SSE over HTTP).
func TestRealtimePerfDiagnostic(t *testing.T) {
	if os.Getenv("RUXBASE_PERF_DIAG") == "" {
		t.Skip("set RUXBASE_PERF_DIAG=1 to run the local write/delivery diagnostic")
	}
	envInt := func(k string, d int) int {
		if v, err := strconv.Atoi(os.Getenv(k)); err == nil {
			return v
		}
		return d
	}
	writers, seconds, rate, subs := envInt("PERF_WRITERS", 8), envInt("PERF_SECONDS", 10), envInt("PERF_RATE", 0), envInt("PERF_SUBS", 4)
	observerFixtureDataConns = envInt("PERF_CONNS", 0)
	defer func() { observerFixtureDataConns = 0 }()
	f, _ := newObserverFixture(t, false)
	topics := []string{f.collection.Name + "/*"}

	var mu sync.Mutex
	started := map[string]time.Time{}
	var arrival []time.Duration
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var wg sync.WaitGroup
	var got atomic.Int64
	for s := 0; s < subs; s++ {
		c := openObserverSSE(t, f.server.URL, "", f.tokenA, f.tenantA, topics)
		defer c.close()
		if s != 0 {
			continue
		}
		// Subscriber 0 is timed with its own reader on a second connection.
		wg.Add(1)
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, f.server.URL+"/api/realtime", nil)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		connected := make(chan string, 1)
		go func() {
			defer wg.Done()
			defer resp.Body.Close()
			sc := bufio.NewScanner(resp.Body)
			sc.Buffer(make([]byte, 1<<20), 1<<20)
			var event string
			for sc.Scan() {
				line := sc.Text()
				switch {
				case strings.HasPrefix(line, "event:"):
					event = strings.TrimSpace(line[6:])
				case strings.HasPrefix(line, "data:"):
					now := time.Now()
					if event == "PB_CONNECT" {
						var d struct {
							ClientID string `json:"clientId"`
						}
						_ = json.Unmarshal([]byte(line[5:]), &d)
						connected <- d.ClientID
						continue
					}
					var p struct {
						Record struct {
							ID string `json:"id"`
						} `json:"record"`
					}
					if json.Unmarshal([]byte(line[5:]), &p) == nil && p.Record.ID != "" {
						got.Add(1)
						mu.Lock()
						if st, ok := started[p.Record.ID]; ok {
							arrival = append(arrival, now.Sub(st))
						}
						mu.Unlock()
					}
				}
			}
		}()
		clientID := <-connected
		body, _ := json.Marshal(map[string]any{"clientId": clientID, "subscriptions": topics})
		sreq, _ := http.NewRequest(http.MethodPost, f.server.URL+"/api/realtime", strings.NewReader(string(body)))
		sreq.Header.Set("Content-Type", "application/json")
		sreq.Header.Set("Authorization", f.tokenA)
		sreq.Header.Set("X-Tenant-Id", f.tenantA)
		if sresp, err := http.DefaultClient.Do(sreq); err != nil || sresp.StatusCode != http.StatusNoContent {
			t.Fatalf("subscribe: %v", err)
		}
	}

	xacts := func() (n int64) {
		_ = f.app.ConcurrentDB().NewQuery("SELECT xact_commit FROM pg_stat_database WHERE datname = current_database()").Row(&n)
		return n
	}
	xact0 := xacts()
	var saves []time.Duration
	var writes atomic.Int64
	deadline := time.Now().Add(time.Duration(seconds) * time.Second)
	var tick <-chan time.Time
	if rate > 0 {
		ticker := time.NewTicker(time.Second / time.Duration(rate))
		defer ticker.Stop()
		tick = ticker.C
	}
	var wmu sync.Mutex
	var ww sync.WaitGroup
	begin := time.Now()
	for w := 0; w < writers; w++ {
		ww.Add(1)
		go func() {
			defer ww.Done()
			for time.Now().Before(deadline) {
				if tick != nil {
					select {
					case <-tick:
					case <-time.After(time.Until(deadline)):
						return
					}
				}
				r := core.NewRecord(f.collection)
				r.Id = core.GenerateDefaultRandomId()
				r.Set(core.TenantIdField, f.tenantA)
				r.Set("label", "x")
				st := time.Now()
				mu.Lock()
				started[r.Id] = st
				mu.Unlock()
				if err := f.app.Save(r); err != nil {
					t.Error(err)
					return
				}
				d := time.Since(st)
				wmu.Lock()
				saves = append(saves, d)
				wmu.Unlock()
				writes.Add(1)
			}
		}()
	}
	ww.Wait()
	elapsed := time.Since(begin)
	xact1 := xacts()
	time.Sleep(2 * time.Second)
	cancel()
	wg.Wait()
	pct := func(d []time.Duration, p float64) float64 {
		if len(d) == 0 {
			return 0
		}
		s := append([]time.Duration(nil), d...)
		sort.Slice(s, func(i, j int) bool { return s[i] < s[j] })
		return float64(s[int(float64(len(s)-1)*p)]) / 1e6
	}
	n := writes.Load()
	mu.Lock()
	defer mu.Unlock()
	t.Logf("PERFDIAG label=%s writers=%d subs=%d rate=%d writes=%d writes/s=%.1f save_ms p50=%.2f p95=%.2f p99=%.2f max=%.2f event_ms p50=%.2f p95=%.2f p99=%.2f max=%.2f delivered=%d xacts/write=%.1f",
		os.Getenv("PERF_LABEL"), writers, subs, rate, n, float64(n)/elapsed.Seconds(),
		pct(saves, .5), pct(saves, .95), pct(saves, .99), pct(saves, 1),
		pct(arrival, .5), pct(arrival, .95), pct(arrival, .99), pct(arrival, 1), got.Load(), float64(xact1-xact0)/float64(max(n, 1)))
	if st := perfFrontierStats(f.app); st != nil {
		t.Logf("PERFDIAG-FRONTIER label=%s %v", os.Getenv("PERF_LABEL"), st)
	}
	_ = fmt.Sprint
}
