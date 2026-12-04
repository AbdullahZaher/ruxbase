package e2e_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"sync"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/internal/syncjournal"
	"github.com/AbdullahZaher/ruxbase/tests"
)

type visibilityLoadClient struct {
	token, tenant, stream, ack string
	previous                  []string
}

type visibilityLoadResponse struct {
	Stream  string   `json:"stream"`
	AckID   string   `json:"ackId"`
	Visible []string `json:"visible"`
	Removed []string `json:"removed"`
}

func visibilityLoadCall(ctx context.Context, server string, client *visibilityLoadClient, action string, want int) (visibilityLoadResponse, int64, error) {
	var result visibilityLoadResponse
	body := map[string]string{}
	if action != "open" {
		body["stream"], body["ackId"] = client.stream, client.ack
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return result, 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, server+"/api/realtime/sync/v1/visibility/"+action, bytes.NewReader(raw))
	if err != nil {
		return result, 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", client.token)
	req.Header.Set("X-Tenant-Id", client.tenant)
	start := time.Now()
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return result, 0, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	elapsed := time.Since(start).Microseconds()
	if err != nil {
		return result, elapsed, err
	}
	if resp.StatusCode != want {
		return result, elapsed, fmt.Errorf("%s: status %d, expected %d", action, resp.StatusCode, want)
	}
	if resp.Header.Get("Cache-Control") != "no-store" {
		return result, elapsed, fmt.Errorf("missing no-store response")
	}
	if want == http.StatusOK {
		if err := json.Unmarshal(data, &result); err != nil {
			return result, elapsed, err
		}
	} else if want == http.StatusNoContent && len(data) != 0 {
		return result, elapsed, fmt.Errorf("nonempty acknowledgment")
	}
	return result, elapsed, nil
}

func TestAudit10VisibilityHTTP(t *testing.T) {
	profile := os.Getenv("RUXBASE_AUDIT10_VISIBILITY_PROFILE")
	if profile == "" {
		t.Skip("opt-in visibility HTTP diagnostic")
	}
	u, err := url.Parse(os.Getenv(tests.TestDatabaseURLEnv))
	if err != nil || u == nil || u.Scheme != "postgres" || u.User == nil ||
		u.User.Username() != "ruxbase_app" || u.Hostname() != "127.0.0.1" ||
		u.Path != "/ruxbase_test" || os.Getenv("AUDIT10_DISPOSABLE_HOST") != "YES" {
		t.Fatal("explicit disposable loopback fixture database required")
	}
	windows, cycles := 2, 4
	if profile == "extended" {
		windows, cycles = 3, 600
	} else if profile != "smoke" {
		t.Fatal("unknown visibility profile")
	}
	strict := os.Getenv("RUXBASE_RLS_STRICT")
	if strict != "true" && strict != "false" {
		t.Fatal("explicit RLS mode required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(windows*cycles)*time.Second+4*time.Minute)
	defer cancel()
	a, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	defer a.Cleanup()
	db := a.ConcurrentDB().(*dbx.DB)
	if err := db.TransactionalContext(ctx, nil, func(tx *dbx.Tx) error {
		return syncjournal.Provision(ctx, tx)
	}); err != nil {
		t.Fatal(err)
	}
	rule := ""
	col := core.NewBaseCollection("audit10_visibility_http")
	col.ListRule = &rule
	col.Fields.Add(&core.TextField{Name: core.TenantIdField})
	if err := a.Save(col); err != nil {
		t.Fatal(err)
	}
	if err := db.TransactionalContext(ctx, nil, func(tx *dbx.Tx) error {
		return syncjournal.AttachCapture(ctx, tx, col.Name, col.Id)
	}); err != nil {
		t.Fatal(err)
	}
	var clients [2][2]visibilityLoadClient
	var inventories [2][]string
	for tenantIndex := range 2 {
		tenant, err := a.CreateTenant(fmt.Sprintf("Visibility %d", tenantIndex), fmt.Sprintf("audit10-http-%d", tenantIndex))
		if err != nil {
			t.Fatal(err)
		}
		for principal := range 2 {
			user := ephemeralUser(t, a, fmt.Sprintf("visibility-http-%d-%d@example.test", tenantIndex, principal), tenant.Id)
			token, err := user.NewAuthToken()
			if err != nil {
				t.Fatal(err)
			}
			clients[tenantIndex][principal] = visibilityLoadClient{token: token, tenant: tenant.Id}
		}
		prefix := fmt.Sprintf("v%d", tenantIndex)
		for i := range syncjournal.MaxBaselineIDs {
			inventories[tenantIndex] = append(inventories[tenantIndex], fmt.Sprintf("%s%013d", prefix, i))
		}
		if _, err := db.NewQuery(`INSERT INTO public.audit10_visibility_http (id, tenant_id)
			SELECT CAST({:prefix} AS text) || lpad(i::text, 13, '0'), {:tenant}
			FROM generate_series(0, 4999) AS i`).Bind(dbx.Params{"prefix": prefix, "tenant": tenant.Id}).WithContext(ctx).Execute(); err != nil {
			t.Fatal(err)
		}
	}
	b, err := tests.NewTestAppWithConfig(core.BaseAppConfig{DatabaseURL: a.DatabaseURL(), EncryptionEnv: "pb_test_env"})
	if err != nil {
		t.Fatal(err)
	}
	defer b.Cleanup()
	var servers [2]*httptest.Server
	for i, app := range [2]*tests.TestApp{a, b} {
		if app.IsRLSStrict() != (strict == "true") {
			t.Fatal("RLS mode differs from requested mode")
		}
		r, err := apis.NewRouter(app)
		if err != nil {
			t.Fatal(err)
		}
		if err := apis.BindExperimentalSyncVisibilityV1(r, apis.ExperimentalSyncVisibilityConfig{
			CollectionID: col.Id, DeploymentEpoch: "audit10-fixture", PolicyRevision: "policy-1",
		}); err != nil {
			t.Fatal(err)
		}
		mux, err := r.BuildMux()
		if err != nil {
			t.Fatal(err)
		}
		servers[i] = httptest.NewServer(mux)
		defer servers[i].Close()
	}
	var pullSamples, ackSamples []int64
	for w := range windows {
		// The server grants a fixed 15-minute stream lifetime. Reopen
		// before expiration without changing the production timeout.
		for tenantIndex := range 2 {
			for principal := range 2 {
				c := &clients[tenantIndex][principal]
				opened, _, err := visibilityLoadCall(ctx, servers[principal].URL, c, "open", http.StatusOK)
				if err != nil || len(opened.Stream) != 36 {
					t.Fatalf("stream open failed: %v", err)
				}
				c.stream, c.ack, c.previous = opened.Stream, "", nil
			}
		}
		start := time.Now().Add(100 * time.Millisecond)
		var group sync.WaitGroup
		type result struct {
			pull, ack []int64
			err       error
		}
		var results [2]result
		for tenantIndex := range 2 {
			group.Add(1)
			go func() {
				defer group.Done()
				out := &results[tenantIndex]
				for n := range cycles {
					offered := start.Add(time.Duration(n)*time.Second + time.Duration(tenantIndex)*500*time.Millisecond)
					if delay := time.Until(offered); delay > 0 {
						select {
						case <-time.After(delay):
						case <-ctx.Done():
							out.err = ctx.Err()
							return
						}
					}
					c := &clients[tenantIndex][n%2]
					// One writer per tenant, deterministic churn between
					// requests. No mutation of the same tenant mid-pull.
					index := (w*cycles + n) % syncjournal.MaxBaselineIDs
					old := inventories[tenantIndex][index]
					next := fmt.Sprintf("v%d%013d", tenantIndex, syncjournal.MaxBaselineIDs+w*cycles+n)
					changed, err := db.NewQuery(`UPDATE public.audit10_visibility_http SET id = {:next}
						WHERE id = {:old} AND tenant_id = {:tenant}`).
						Bind(dbx.Params{"next": next, "old": old, "tenant": c.tenant}).WithContext(ctx).Execute()
					if err != nil {
						out.err = err
						return
					}
					count, err := changed.RowsAffected()
					if err != nil || count != 1 {
						out.err = fmt.Errorf("churn did not replace exactly one row")
						return
					}
					inventories[tenantIndex][index] = next
					want := slices.Clone(inventories[tenantIndex])
					slices.Sort(want)
					var removed []string
					for _, id := range c.previous {
						if _, found := slices.BinarySearch(want, id); !found {
							removed = append(removed, id)
						}
					}
					node := (n + w + tenantIndex) % 2
					pulled, pullUS, err := visibilityLoadCall(ctx, servers[node].URL, c, "pull", http.StatusOK)
					if err != nil || len(pulled.AckID) != 36 || !slices.Equal(pulled.Visible, want) || !slices.Equal(pulled.Removed, removed) {
						out.err = fmt.Errorf("pull failed or visibility mismatch: %v", err)
						return
					}
					// Acknowledge on the other node. The final repeated
					// ACK in each window exercises idempotent handoff.
					c.ack = pulled.AckID
					_, ackUS, err := visibilityLoadCall(ctx, servers[1-node].URL, c, "ack", http.StatusNoContent)
					if err != nil {
						out.err = err
						return
					}
					if n >= cycles-2 {
						if _, _, err := visibilityLoadCall(ctx, servers[node].URL, c, "ack", http.StatusNoContent); err != nil {
							out.err = err
							return
						}
					}
					c.previous = want
					out.pull = append(out.pull, pullUS)
					out.ack = append(out.ack, ackUS)
					t.Logf("audit10_visibility_http_sample window=%d tenant=%d cycle=%d pull_us=%d ack_us=%d completion_from_offer_us=%d", w, tenantIndex, n, pullUS, ackUS, time.Since(offered).Microseconds())
				}
			}()
		}
		group.Wait()
		for _, r := range results {
			if r.err != nil || len(r.pull) != cycles || len(r.ack) != cycles {
				t.Fatalf("incomplete visibility window: %v", r.err)
			}
			pullSamples = append(pullSamples, r.pull...)
			ackSamples = append(ackSamples, r.ack...)
		}
		if delay := time.Until(start.Add(time.Duration(cycles) * time.Second)); delay > 0 {
			time.Sleep(delay)
		}
		t.Logf("audit10_visibility_http_window window=%d cycles=%d scheduled_seconds=%d elapsed_ms=%d", w, cycles*2, cycles, time.Since(start).Milliseconds())
	}
	for tenantIndex := range 2 {
		var actual []string
		if err := db.NewQuery("SELECT id FROM public.audit10_visibility_http WHERE tenant_id = {:tenant} ORDER BY id COLLATE \"C\"").
			Bind(dbx.Params{"tenant": clients[tenantIndex][0].tenant}).WithContext(ctx).Column(&actual); err != nil {
			t.Fatal(err)
		}
		want := slices.Clone(inventories[tenantIndex])
		slices.Sort(want)
		if !slices.Equal(actual, want) {
			t.Fatal("source inventory differs")
		}
	}
	var journalRows int
	if err := db.NewQuery("SELECT count(*) FROM public._sync_journal WHERE collection_id = {:collection}").
		Bind(dbx.Params{"collection": col.Id}).WithContext(ctx).Row(&journalRows); err != nil || journalRows != 10000+4*windows*cycles {
		t.Fatalf("unexpected journal count: %d %v", journalRows, err)
	}
	// Negative paths are separately counted, not mixed into latency.
	owner := clients[0][0]
	foreign := clients[1][0]
	foreign.stream, foreign.ack = owner.stream, owner.ack
	if _, _, err := visibilityLoadCall(ctx, servers[1].URL, &foreign, "pull", http.StatusConflict); err != nil {
		t.Fatal(err)
	}
	if _, _, err := visibilityLoadCall(ctx, servers[1].URL, &foreign, "ack", http.StatusConflict); err != nil {
		t.Fatal(err)
	}
	foreign.tenant = owner.tenant
	if _, _, err := visibilityLoadCall(ctx, servers[0].URL, &foreign, "open", http.StatusForbidden); err != nil {
		t.Fatal(err)
	}
	// Simulated expiry is isolated to the final negative assertion.
	if _, err := db.NewQuery("UPDATE public._sync_manifest_streams SET expires_at = clock_timestamp() - interval '1 second' WHERE stream_id = {:id}").
		Bind(dbx.Params{"id": owner.stream}).WithContext(ctx).Execute(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := visibilityLoadCall(ctx, servers[0].URL, &owner, "ack", http.StatusConflict); err != nil {
		t.Fatal(err)
	}
	// Reset expired fixtures only after measured workload. Then demonstrate
	// the existing per-principal admission quota, without altering limits.
	if _, err := db.NewQuery("UPDATE public._sync_manifest_streams SET expires_at = clock_timestamp() - interval '1 second'").WithContext(ctx).Execute(); err != nil {
		t.Fatal(err)
	}
	for range syncjournal.MaxPrincipalStreams {
		if _, _, err := visibilityLoadCall(ctx, servers[0].URL, &owner, "open", http.StatusOK); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := visibilityLoadCall(ctx, servers[1].URL, &owner, "open", http.StatusTooManyRequests); err != nil {
		t.Fatal(err)
	}
	slices.Sort(pullSamples)
	slices.Sort(ackSamples)
	p := func(samples []int64, rank int) int64 { return samples[(rank*len(samples)+99)/100-1] }
	t.Logf("audit10_visibility_http_observation profile=%s strict=%s windows=%d cycles=%d scheduled_seconds=%d principals=4 tenants=2 ids_per_principal=5000 nodes=2 journal_rows=%d expected_denials=5 unexpected=0 pull_p95_us=%d pull_p99_us=%d ack_p95_us=%d ack_p99_us=%d scope=segmented_loopback_diagnostic",
		profile, strict, windows, len(pullSamples), windows*cycles, journalRows, p(pullSamples, 95), p(pullSamples, 99), p(ackSamples, 95), p(ackSamples, 99))
}

