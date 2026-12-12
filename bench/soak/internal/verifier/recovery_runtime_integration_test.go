package verifier

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/bench/soak/internal/journeys"
	"github.com/AbdullahZaher/ruxbase/bench/soak/internal/recovery"
	"github.com/AbdullahZaher/ruxbase/bench/soak/internal/state"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
)

type recoverySSEFrame struct {
	event string
	data  string
	err   error
}

type recoverySSEStream struct {
	cancel context.CancelFunc
	body   io.ReadCloser
	frames <-chan recoverySSEFrame
}

func (s recoverySSEStream) close() {
	s.cancel()
	_ = s.body.Close()
}

func TestPostgreSQL_RealtimeRecoveryDiagnostic(t *testing.T) {
	if os.Getenv(tests.TestDatabaseURLEnv) == "" {
		t.Skip("RUXBASE_TEST_URL not configured")
	}

	for _, strict := range []bool{false, true} {
		t.Run(fmt.Sprintf("strict_rls_%t", strict), func(t *testing.T) {
			t.Setenv(core.RLSStrictEnv, fmt.Sprint(strict))
			app, err := tests.NewEmptyTestApp()
			if err != nil {
				t.Fatalf("create disposable test app: %v", err)
			}
			t.Cleanup(app.Cleanup)
			if app.IsRLSStrict() != strict {
				t.Fatalf("strict RLS configuration mismatch: got %t want %t", app.IsRLSStrict(), strict)
			}

			superusers, err := app.FindCollectionByNameOrId(core.CollectionNameSuperusers)
			if err != nil {
				t.Fatal(err)
			}
			superuser := core.NewRecord(superusers)
			superuser.SetEmail("recovery-runtime@staging.invalid")
			superuser.SetPassword("RecoveryRuntimePass!2026")
			if err := app.Save(superuser); err != nil {
				t.Fatalf("create fixture superuser: %v", err)
			}

			router, err := apis.NewRouter(app)
			if err != nil {
				t.Fatal(err)
			}
			mux, err := router.BuildMux()
			if err != nil {
				t.Fatal(err)
			}
			server := httptest.NewServer(mux)
			t.Cleanup(server.Close)

			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			client := server.Client()
			fixtures, err := journeys.EnsureFixtures(ctx, client, server.URL, "recovery-runtime@staging.invalid", "RecoveryRuntimePass!2026", 2, app)
			if err != nil {
				t.Fatalf("provision two-tenant runtime fixtures: %v", err)
			}

			users := []journeys.SyntheticUser{fixtures.Users[0], fixtures.Users[journeys.UsersPerTenant]}
			expected := make([][]recovery.Record, len(users))
			scopes := make([]recovery.Scope, len(users))
			for tenantIndex, user := range users {
				userRecord, err := app.FindRecordById("users", user.UserID)
				if err != nil {
					t.Fatalf("load tenant user: %v", err)
				}
				token, err := app.GenerateTenantAuthToken(userRecord, user.TenantID, time.Hour)
				if err != nil {
					t.Fatalf("mint tenant-bound test credential: %v", err)
				}
				scopes[tenantIndex] = recovery.Scope{Principal: user.UserID, Tenant: user.TenantID, Token: token}

				seedID := fixtures.SeedIDsByTen[user.TenantID]
				if seedID == "" {
					t.Fatalf("missing independently created seed for tenant %s", user.TenantID)
				}
				seedOp := "seed-" + user.TenantID
				seedTitle := "Baseline Seed " + user.TenantSlug
				expected[tenantIndex] = append(expected[tenantIndex], recovery.Record{
					ID:       seedID,
					Tenant:   user.TenantID,
					Owner:    user.UserID,
					OpID:     seedOp,
					Category: "cat_seed",
					Seq:      1,
					Amount:   10.5,
					Title:    seedTitle,
					Body:     "Synthetic staging seed record",
					Checksum: journeys.CanonicalRecordChecksum(seedOp, seedTitle),
				})
			}

			for i := range 2 {
				opID := fmt.Sprintf("recovery-page-%d", i)
				title := fmt.Sprintf("Recovery page %d", i)
				record := recovery.Record{
					Tenant:   scopes[0].Tenant,
					Owner:    scopes[0].Principal,
					OpID:     opID,
					Category: "recovery",
					Seq:      float64(i + 2),
					Amount:   float64(40 + i),
					Title:    title,
					Body:     "independent recovery fixture",
					Checksum: journeys.CanonicalRecordChecksum(opID, title),
				}
				status, raw, err := journeys.DoJSON(ctx, client, http.MethodPost, server.URL+"/api/collections/soak_items/records", scopes[0].Token, map[string]any{
					"tenant_id": record.Tenant,
					"owner":     record.Owner,
					"op_id":     record.OpID,
					"category":  record.Category,
					"seq":       record.Seq,
					"amount":    record.Amount,
					"title":     record.Title,
					"body":      record.Body,
					"checksum":  record.Checksum,
				})
				if err != nil || status != http.StatusOK {
					t.Fatalf("create pagination fixture: status=%d err=%v", status, err)
				}
				var created struct {
					ID string `json:"id"`
				}
				if err := json.Unmarshal(raw, &created); err != nil || created.ID == "" {
					t.Fatalf("decode created fixture ID: %v", err)
				}
				record.ID = created.ID
				expected[0] = append(expected[0], record)
			}

			machines := make([]recovery.Machine, len(scopes))
			oracles := make([]*recovery.FixtureOracle, len(scopes))
			for tenantIndex, scope := range scopes {
				oracle, err := recovery.NewFixtureOracle(scope, expected[tenantIndex])
				if err != nil {
					t.Fatalf("create independent tenant baseline: %v", err)
				}
				oracles[tenantIndex] = oracle
				stream, session := openRecoverySession(t, ctx, client, server.URL, &machines[tenantIndex], scope, false)

				diagnostic, err := machines[tenantIndex].Verify(ctx, session, oracle, client, server.URL, 1)
				stream.close()
				machines[tenantIndex].Disconnect(session)
				if err != nil {
					t.Fatalf("verify tenant %d baseline: %v", tenantIndex, err)
				}
				if diagnostic.Generation != 1 || diagnostic.Baseline.Principal != scope.Principal || diagnostic.Baseline.Tenant != scope.Tenant {
					t.Fatalf("diagnostic scope/generation mismatch: %+v", diagnostic)
				}
				if diagnostic.Baseline.Pages != len(expected[tenantIndex]) || len(diagnostic.Baseline.Records) != len(expected[tenantIndex]) {
					t.Fatalf("incomplete tenant baseline pagination: pages=%d records=%d expected=%d", diagnostic.Baseline.Pages, len(diagnostic.Baseline.Records), len(expected[tenantIndex]))
				}
				for _, record := range diagnostic.Baseline.Records {
					if record.Tenant != scope.Tenant {
						t.Fatalf("tenant %s baseline exposed tenant %s record %s", scope.Tenant, record.Tenant, record.ID)
					}
				}
			}

			var delayedRecord recovery.Record
			t.Run("delayed_application_frame_invalidates_baseline", func(t *testing.T) {
				stream, session := openRecoverySession(t, ctx, client, server.URL, &machines[0], scopes[0], false)
				held := &holdRecoveryPageTransport{
					next:    client.Transport,
					entered: make(chan struct{}, 1),
				}
				heldClient := &http.Client{Transport: held, Timeout: client.Timeout}
				type verifyResult struct {
					diagnostic recovery.Diagnostic
					err        error
				}
				done := make(chan verifyResult, 1)
				go func() {
					diagnostic, err := machines[0].Verify(ctx, session, oracles[0], heldClient, server.URL, 1)
					done <- verifyResult{diagnostic: diagnostic, err: err}
				}()
				select {
				case <-held.entered:
				case <-ctx.Done():
					stream.close()
					t.Fatal("baseline page was not reached")
				}

				liveRecord := createRecoveryRuntimeRecord(t, ctx, client, server.URL, scopes[0], 4)
				delayedRecord = liveRecord
				frame, err := waitRecoveryApplicationFrame(ctx, stream.frames)
				if err != nil {
					stream.close()
					t.Fatalf("wait for delayed live application frame: %v", err)
				}
				var payload struct {
					Action string `json:"action"`
					Record struct {
						ID       string `json:"id"`
						TenantID string `json:"tenant_id"`
					} `json:"record"`
				}
				if json.Unmarshal([]byte(frame.data), &payload) != nil ||
					payload.Action == "" || payload.Record.ID != liveRecord.ID || payload.Record.TenantID != scopes[0].Tenant {
					stream.close()
					t.Fatalf("unexpected live application frame: %s", frame.data)
				}
				if !machines[0].Observe(session) {
					stream.close()
					t.Fatal("delayed application frame was not classified during recovery")
				}
				result := <-done
				if result.err == nil || result.diagnostic.Generation != 0 {
					stream.close()
					machines[0].Disconnect(session)
					t.Fatalf("ambiguous recovery baseline was accepted: %+v", result)
				}
				if snapshot := machines[0].Snapshot(); !snapshot.Pending || snapshot.Phase != recovery.RecoveryFailed {
					stream.close()
					machines[0].Disconnect(session)
					t.Fatalf("delayed application frame did not fail closed: %+v", snapshot)
				}
				stream.close()
				machines[0].Disconnect(session)
				if snapshot := machines[0].Snapshot(); !snapshot.Pending || snapshot.Phase != recovery.Disconnected {
					t.Fatalf("disconnect cleared unresolved recovery: %+v", snapshot)
				}
			})

			t.Run("new_resync_and_credential_change_fence_stale_generation", func(t *testing.T) {
				stream, session := openRecoverySession(t, ctx, client, server.URL, &machines[0], scopes[0], false)
				held := &holdRecoveryPageTransport{
					next:    client.Transport,
					entered: make(chan struct{}, 1),
				}
				heldClient := &http.Client{Transport: held, Timeout: client.Timeout}
				type verifyResult struct {
					diagnostic recovery.Diagnostic
					err        error
				}
				done := make(chan verifyResult, 1)
				go func() {
					diagnostic, err := machines[0].Verify(ctx, session, oracles[0], heldClient, server.URL, 1)
					done <- verifyResult{diagnostic: diagnostic, err: err}
				}()
				select {
				case <-held.entered:
				case <-ctx.Done():
					stream.close()
					t.Fatal("baseline page was not reached before credential rotation")
				}

				user, err := app.FindRecordById("users", scopes[0].Principal)
				if err != nil {
					stream.close()
					t.Fatal(err)
				}
				if err := app.RevokeUserSession(user); err != nil {
					stream.close()
					t.Fatalf("revoke old tenant credential: %v", err)
				}
				rotatedToken, err := app.GenerateTenantAuthToken(user, scopes[0].Tenant, time.Hour)
				if err != nil {
					stream.close()
					t.Fatalf("mint rotated tenant credential: %v", err)
				}
				rotatedScope := scopes[0]
				rotatedScope.Token = rotatedToken
				status, _, err := journeys.DoJSON(ctx, client, http.MethodGet, server.URL+"/api/collections/soak_items/records", scopes[0].Token, nil)
				if err != nil || status != http.StatusUnauthorized {
					stream.close()
					t.Fatalf("revoked credential was not rejected: status=%d err=%v", status, err)
				}

				rotatedStream, rotatedSession := openRecoverySession(t, ctx, client, server.URL, &machines[0], rotatedScope, true)
				stale := <-done
				stream.close()
				if stale.err == nil || stale.diagnostic.Generation != 0 {
					rotatedStream.close()
					t.Fatalf("stale recovery generation was accepted after credential change: %+v", stale)
				}
				snapshot := machines[0].Snapshot()
				if !snapshot.Pending || snapshot.Generation != 4 || snapshot.Phase != recovery.ResyncRequired || !snapshot.Bound {
					rotatedStream.close()
					t.Fatalf("new genuine recovery request did not supersede stale generation: %+v", snapshot)
				}
				rotatedStream.close()
				machines[0].Disconnect(rotatedSession)
			})

			t.Run("baseline_mismatch_and_cancellation_fail_closed", func(t *testing.T) {
				wrong := append([]recovery.Record(nil), expected[1]...)
				wrong[0].Title += "-unexpected"
				wrongOracle, err := recovery.NewFixtureOracle(scopes[1], wrong)
				if err != nil {
					t.Fatal(err)
				}
				stream, session := openRecoverySession(t, ctx, client, server.URL, &machines[1], scopes[1], false)
				diagnostic, verifyErr := machines[1].Verify(ctx, session, wrongOracle, client, server.URL, 1)
				if verifyErr == nil || diagnostic.Generation != 0 {
					stream.close()
					t.Fatalf("mismatched independent baseline was accepted: %+v", diagnostic)
				}
				if snapshot := machines[1].Snapshot(); !snapshot.Pending || snapshot.Phase != recovery.RecoveryFailed {
					stream.close()
					t.Fatalf("baseline mismatch did not fail closed: %+v", snapshot)
				}
				stream.close()
				machines[1].Disconnect(session)

				cancelStream, cancelSession := openRecoverySession(t, ctx, client, server.URL, &machines[1], scopes[1], false)
				held := &holdRecoveryPageTransport{
					next:    client.Transport,
					entered: make(chan struct{}, 1),
				}
				heldClient := &http.Client{Transport: held, Timeout: client.Timeout}
				verifyCtx, cancelVerify := context.WithCancel(ctx)
				done := make(chan error, 1)
				go func() {
					_, err := machines[1].Verify(verifyCtx, cancelSession, oracles[1], heldClient, server.URL, 1)
					done <- err
				}()
				select {
				case <-held.entered:
					cancelVerify()
				case <-ctx.Done():
					cancelVerify()
					cancelStream.close()
					t.Fatal("baseline page was not reached before cancellation")
				}
				if err := <-done; err == nil {
					cancelStream.close()
					machines[1].Disconnect(cancelSession)
					t.Fatal("canceled runtime baseline unexpectedly succeeded")
				}
				if snapshot := machines[1].Snapshot(); !snapshot.Pending || snapshot.Generation != 3 || snapshot.Phase != recovery.RecoveryFailed {
					cancelStream.close()
					machines[1].Disconnect(cancelSession)
					t.Fatalf("canceled baseline did not remain unresolved: %+v", snapshot)
				}
				cancelStream.close()
				machines[1].Disconnect(cancelSession)
				if snapshot := machines[1].Snapshot(); !snapshot.Pending || snapshot.Generation != 3 || snapshot.Phase != recovery.Disconnected {
					t.Fatalf("disconnect cleared canceled recovery: %+v", snapshot)
				}
			})

			t.Run("baseline_timeout_fails_closed", func(t *testing.T) {
				stream, session := openRecoverySession(t, ctx, client, server.URL, &machines[1], scopes[1], false)
				held := &holdRecoveryPageTransport{
					next:    client.Transport,
					entered: make(chan struct{}, 1),
				}
				timeoutClient := &http.Client{Transport: held, Timeout: 50 * time.Millisecond}
				diagnostic, verifyErr := machines[1].Verify(ctx, session, oracles[1], timeoutClient, server.URL, 1)
				if verifyErr == nil || diagnostic.Generation != 0 {
					stream.close()
					t.Fatalf("timed-out runtime baseline was accepted: %+v", diagnostic)
				}
				if snapshot := machines[1].Snapshot(); !snapshot.Pending || snapshot.Generation != 4 || snapshot.Phase != recovery.RecoveryFailed {
					stream.close()
					t.Fatalf("timed-out baseline did not remain unresolved: %+v", snapshot)
				}
				stream.close()
				machines[1].Disconnect(session)
			})

			t.Run("sse_pool_persists_and_reconciles_controlled_generation", func(t *testing.T) {
				runtimeExpected := [][]recovery.Record{
					append(append([]recovery.Record(nil), expected[0]...), delayedRecord),
					append([]recovery.Record(nil), expected[1]...),
				}
				runSSEPoolRecoveryEvidenceRuntime(t, ctx, app, server, client, runtimeExpected, scopes, strict)
			})
		})
	}
}

func runSSEPoolRecoveryEvidenceRuntime(
	t *testing.T,
	ctx context.Context,
	app core.App,
	server *httptest.Server,
	client *http.Client,
	expectedByTenant [][]recovery.Record,
	scopes []recovery.Scope,
	strictRLS bool,
) {
	t.Helper()
	if len(scopes) != 2 || len(expectedByTenant) != 2 {
		t.Fatalf("controlled SSE evidence requires two tenant scopes: scopes=%d expected=%d", len(scopes), len(expectedByTenant))
	}
	controlledScopes := append([]recovery.Scope(nil), scopes...)
	poolUsers := make([]journeys.SyntheticUser, len(controlledScopes))
	for i := range controlledScopes {
		user, err := app.FindRecordById("users", controlledScopes[i].Principal)
		if err != nil {
			t.Fatal(err)
		}
		controlledScopes[i].Token, err = app.GenerateTenantAuthToken(user, controlledScopes[i].Tenant, time.Hour)
		if err != nil {
			t.Fatalf("mint fresh controlled SSE token for tenant %d: %v", i, err)
		}
		poolUsers[i] = journeys.SyntheticUser{
			TenantID: controlledScopes[i].Tenant,
			UserID:   controlledScopes[i].Principal,
			Token:    controlledScopes[i].Token,
		}
	}

	evidenceDir := t.TempDir()
	const campaignID = "RUNTIME-SSEPOOL-EVIDENCE"
	store, err := state.Open(evidenceDir, campaignID, "pilot", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	identity := state.SSERecoveryEvidenceIdentity{
		CampaignID:       campaignID,
		AppRevision:      strings.Repeat("a", 40),
		AppBinarySHA256:  strings.Repeat("b", 64),
		ToolRevision:     strings.Repeat("c", 40),
		ToolBinarySHA256: strings.Repeat("d", 64),
		SignerKeySHA256:  state.SSERecoveryEvidencePublicKeyHash(publicKey),
	}

	target, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	proxy := httputil.NewSingleHostReverseProxy(target)
	proxy.FlushInterval = -1
	staleCursor := fmt.Sprintf("%d_expired-runtime-cursor", time.Now().Add(-10*time.Minute).UnixMilli())
	proxy.ModifyResponse = func(response *http.Response) error {
		if strings.HasPrefix(response.Header.Get("Content-Type"), "text/event-stream") {
			response.Body = &staleRecoveryCursorBody{
				ReadCloser: response.Body,
				scanner:    bufio.NewScanner(response.Body),
				cursor:     staleCursor,
			}
			response.Body.(*staleRecoveryCursorBody).scanner.Buffer(make([]byte, 32*1024), 512*1024)
		}
		return nil
	}
	proxyServer := httptest.NewServer(proxy)
	defer proxyServer.Close()

	poolFixtures := &journeys.Fixtures{Users: poolUsers}
	pool := journeys.NewSSEPool(proxyServer.URL, poolFixtures, 2)
	pool.PlannedReconnectBaseTTL = 2 * time.Second
	expectedMu := sync.RWMutex{}
	expected := map[string][]recovery.Record{
		controlledScopes[0].Principal: append([]recovery.Record(nil), expectedByTenant[0]...),
		controlledScopes[1].Principal: append([]recovery.Record(nil), expectedByTenant[1]...),
	}
	scopeByUser := map[string]recovery.Scope{
		controlledScopes[0].Principal: controlledScopes[0],
		controlledScopes[1].Principal: controlledScopes[1],
	}
	if err := pool.ConfigureSSERecoveryEvidence(
		identity,
		"process-runtime",
		func(event state.SSERecoveryEvidenceEvent) error {
			return store.AppendSSERecoveryEvidence(event, privateKey)
		},
		func(user journeys.SyntheticUser) (*recovery.FixtureOracle, int, bool) {
			expectedMu.RLock()
			defer expectedMu.RUnlock()
			scope, ok := scopeByUser[user.UserID]
			records, hasRecords := expected[user.UserID]
			if !ok || !hasRecords || user.TenantID != scope.Tenant || user.Token != scope.Token {
				return nil, 0, false
			}
			oracle, oracleErr := recovery.NewFixtureOracle(scope, records)
			if oracleErr != nil {
				return nil, 0, false
			}
			return oracle, 1, true
		},
	); err != nil {
		t.Fatalf("configure controlled SSEPool evidence: %v", err)
	}
	if err := store.Update(func(checkpoint *state.Checkpoint) {
		checkpoint.ExpectedSSEClients = 2
	}); err != nil {
		t.Fatal(err)
	}

	poolCtx, cancelPool := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		pool.Run(poolCtx)
		close(done)
	}()
	waitForSSEPoolCondition(t, ctx, func() bool { return pool.SubSuccess.Load() >= 2 }, "both initial SSE subscriptions")
	for i, seq := range []int{9, 10} {
		liveRecord := createRecoveryRuntimeRecord(t, ctx, client, server.URL, controlledScopes[i], seq)
		expectedMu.Lock()
		expected[controlledScopes[i].Principal] = append(expected[controlledScopes[i].Principal], liveRecord)
		expectedMu.Unlock()
	}
	waitForSSEPoolCondition(t, ctx, func() bool { return pool.EventsRecv.Load() >= 2 }, "tenant-isolated live application events")
	waitForSSEPoolCondition(t, ctx, func() bool { return pool.ResyncRequests.Load() >= 2 }, "genuine expired-cursor resyncs")
	waitForSSERecoveryVerification(t, ctx, evidenceDir, identity, publicKey, store, 2)

	cancelPool()
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("SSEPool did not finalize after cancellation")
	}
	snapshot := pool.Snapshot()
	if !snapshot.RecoveryEvidenceFinalized || snapshot.RecoveryEvidenceFailed {
		t.Fatalf("runtime SSEPool evidence did not finalize: %+v err=%v", snapshot, pool.SSERecoveryEvidenceError())
	}
	if snapshot.ResyncRequests != 2 || snapshot.ResyncCompleted != 0 || snapshot.ReplayEventsRecv != 0 {
		t.Fatalf("diagnostic verification changed formal recovery/replay counters: %+v", snapshot)
	}
	if pool.Leaks.Load() != 0 {
		t.Fatalf("controlled SSEPool observed cross-tenant application events: leaks=%d", pool.Leaks.Load())
	}
	if err := store.Update(func(checkpoint *state.Checkpoint) {
		checkpoint.SSEResyncRequests = snapshot.ResyncRequests
		checkpoint.SSEResyncCompleted = snapshot.ResyncCompleted
		checkpoint.SSEReplayEventsRecv = snapshot.ReplayEventsRecv
	}); err != nil {
		t.Fatal(err)
	}
	store, err = state.Open(evidenceDir, campaignID, "pilot", time.Hour)
	if err != nil {
		t.Fatalf("reopen campaign evidence after SSEPool process exit: %v", err)
	}

	report, err := ReconcileSSERecoveryEvidence(SSERecoveryEvidenceReconcileOptions{
		EvidenceDir:         evidenceDir,
		Identity:            identity,
		PublicKey:           publicKey,
		Checkpoint:          store.Snapshot(),
		ExpectedSubscribers: 2,
	})
	if err != nil {
		t.Fatalf("reconcile persisted runtime SSEPool evidence: %v", err)
	}
	if !report.EvidenceValid || !report.Finalized || report.VerificationAttempts != 2 ||
		report.DiagnosticVerifications != 2 || report.FormalRecoveryCompleted ||
		report.ReplayCoverageEstablished || len(report.UnresolvedGenerations) != 2 ||
		!report.UnresolvedGenerations[0].DiagnosticVerified ||
		!report.UnresolvedGenerations[1].DiagnosticVerified {
		t.Fatalf("runtime SSEPool diagnostic was missing or promoted: %+v", report)
	}
	for _, generation := range report.UnresolvedGenerations {
		matched := false
		for _, scope := range controlledScopes {
			if generation.PrincipalID == scope.Principal && generation.TenantID == scope.Tenant {
				matched = true
			}
		}
		if !matched {
			t.Fatalf("persisted generation crossed tenant identity: %+v", generation)
		}
	}
	runSSEPoolIncompleteFinalizationRuntime(t, ctx, proxyServer.URL, poolUsers, identity, publicKey, privateKey)
	retainRuntimeSSEArtifacts(t, evidenceDir, identity, publicKey, strictRLS)
}

func runSSEPoolIncompleteFinalizationRuntime(
	t *testing.T,
	ctx context.Context,
	baseURL string,
	users []journeys.SyntheticUser,
	identity state.SSERecoveryEvidenceIdentity,
	publicKey ed25519.PublicKey,
	privateKey ed25519.PrivateKey,
) {
	t.Helper()
	const campaignID = "RUNTIME-SSEPOOL-INCOMPLETE"
	evidenceDir := t.TempDir()
	store, err := state.Open(evidenceDir, campaignID, "pilot", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	identity.CampaignID = campaignID
	pool := journeys.NewSSEPool(baseURL, &journeys.Fixtures{Users: users}, 2)
	if err := pool.ConfigureSSERecoveryEvidence(
		identity,
		"process-runtime-incomplete",
		func(event state.SSERecoveryEvidenceEvent) error {
			if event.EventType == state.SSERecoveryEvidenceFinalized && event.SubscriberID == "subscriber-0" {
				return errors.New("injected finalization write failure")
			}
			return store.AppendSSERecoveryEvidence(event, privateKey)
		},
		nil,
	); err != nil {
		t.Fatal(err)
	}
	if err := store.Update(func(checkpoint *state.Checkpoint) {
		checkpoint.ExpectedSSEClients = 2
	}); err != nil {
		t.Fatal(err)
	}

	poolCtx, cancelPool := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		pool.Run(poolCtx)
		close(done)
	}()
	waitForSSEPoolCondition(t, ctx, func() bool { return pool.SubSuccess.Load() >= 2 }, "both incomplete-finalization SSE subscriptions")
	cancelPool()
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("SSEPool did not stop after finalization-write failure")
	}
	if snapshot := pool.Snapshot(); !snapshot.RecoveryEvidenceFailed || snapshot.RecoveryEvidenceFinalized {
		t.Fatalf("injected finalization failure was not surfaced as incomplete: %+v", snapshot)
	}
	report, err := ReconcileSSERecoveryEvidence(SSERecoveryEvidenceReconcileOptions{
		EvidenceDir:         evidenceDir,
		Identity:            identity,
		PublicKey:           publicKey,
		Checkpoint:          store.Snapshot(),
		ExpectedSubscribers: 2,
	})
	if err == nil || report == nil || report.EvidenceValid || report.Finalized {
		t.Fatalf("incomplete runtime evidence unexpectedly reconciled: report=%+v err=%v", report, err)
	}
}

type runtimeSSERecoveryTrust struct {
	Version   int                               `json:"version"`
	Identity  state.SSERecoveryEvidenceIdentity `json:"identity"`
	PublicKey string                            `json:"publicKey"`
}

func retainRuntimeSSEArtifacts(
	t *testing.T,
	evidenceDir string,
	identity state.SSERecoveryEvidenceIdentity,
	publicKey ed25519.PublicKey,
	strictRLS bool,
) {
	t.Helper()
	artifactRoot := os.Getenv("RUXBASE_SSE_RECOVERY_ARTIFACT_DIR")
	if artifactRoot == "" {
		return
	}
	mode := "ordinary-rls"
	if strictRLS {
		mode = "strict-rls"
	}
	destination := filepath.Join(artifactRoot, mode)
	if err := os.MkdirAll(destination, 0o700); err != nil {
		t.Fatalf("create raw SSE evidence artifact directory: %v", err)
	}
	for _, name := range []string{"sse-recovery.jsonl", "state.json"} {
		raw, err := os.ReadFile(filepath.Join(evidenceDir, name))
		if err != nil {
			t.Fatalf("read raw SSE evidence artifact %s: %v", name, err)
		}
		if err := os.WriteFile(filepath.Join(destination, name), raw, 0o600); err != nil {
			t.Fatalf("retain raw SSE evidence artifact %s: %v", name, err)
		}
	}
	trust, err := json.MarshalIndent(runtimeSSERecoveryTrust{
		Version:   1,
		Identity:  identity,
		PublicKey: fmt.Sprintf("%x", publicKey),
	}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(destination, "trusted-public-key.json"), append(trust, '\n'), 0o600); err != nil {
		t.Fatalf("retain public SSE evidence trust input: %v", err)
	}
}

type staleRecoveryCursorBody struct {
	io.ReadCloser
	scanner *bufio.Scanner
	cursor  string
	buffer  []byte
}

func (body *staleRecoveryCursorBody) Read(p []byte) (int, error) {
	if len(body.buffer) == 0 {
		if !body.scanner.Scan() {
			if err := body.scanner.Err(); err != nil {
				return 0, err
			}
			return 0, io.EOF
		}
		line := body.scanner.Text()
		if strings.HasPrefix(line, "id:") {
			line = "id: " + body.cursor
		}
		body.buffer = append([]byte(line), '\n')
	}
	n := copy(p, body.buffer)
	body.buffer = body.buffer[n:]
	return n, nil
}

func waitForSSEPoolCondition(t *testing.T, ctx context.Context, condition func() bool, description string) {
	t.Helper()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for !condition() {
		select {
		case <-ctx.Done():
			t.Fatalf("timed out waiting for %s", description)
		case <-ticker.C:
		}
	}
}

func waitForSSERecoveryVerification(
	t *testing.T,
	ctx context.Context,
	evidenceDir string,
	identity state.SSERecoveryEvidenceIdentity,
	publicKey ed25519.PublicKey,
	store *state.Store,
	expectedResults int,
) {
	t.Helper()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	var lastErr error
	for {
		checkpoint := store.Snapshot()
		if checkpoint.CampaignID != "" {
			var events []state.SSERecoveryEvidenceEvent
			events, lastErr = state.ReadSSERecoveryEvidence(
				evidenceDir,
				identity,
				publicKey,
				checkpoint.SSERecoveryEvidenceSeq,
				checkpoint.SSERecoveryEvidenceHash,
			)
			resultCount := 0
			for _, event := range events {
				if event.EventType == state.SSERecoveryEvidenceVerificationResult {
					if event.Outcome != "ok" {
						t.Fatalf("controlled runtime baseline verification failed: %+v", event)
					}
					resultCount++
				}
			}
			if lastErr == nil && resultCount >= expectedResults {
				return
			}
		}
		select {
		case <-ctx.Done():
			t.Fatalf("timed out waiting for persisted SSE verification result: last error=%v", lastErr)
		case <-ticker.C:
		}
	}
}

func openRecoverySession(
	t *testing.T,
	parent context.Context,
	client *http.Client,
	baseURL string,
	machine *recovery.Machine,
	scope recovery.Scope,
	wantScopeChange bool,
) (recoverySSEStream, *recovery.Session) {
	t.Helper()

	streamCtx, cancel := context.WithCancel(parent)
	session, changed := machine.Connect(streamCtx, scope)
	if changed != wantScopeChange {
		cancel()
		t.Fatalf("tenant credential change mismatch: got %t want %t", changed, wantScopeChange)
	}
	cursor := fmt.Sprintf("%d_audit10expired000", time.Now().Add(-10*time.Minute).UnixMilli())
	request, err := http.NewRequestWithContext(streamCtx, http.MethodGet, baseURL+"/api/realtime", nil)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	request.Header.Set("Last-Event-ID", cursor)
	request.Header.Set("Authorization", scope.Token)
	request.Header.Set("X-Tenant-Id", scope.Tenant)
	response, err := client.Do(request)
	if err != nil {
		cancel()
		t.Fatalf("open authenticated realtime stream: %v", err)
	}
	if response.StatusCode != http.StatusOK {
		cancel()
		_ = response.Body.Close()
		t.Fatalf("realtime stream status=%d", response.StatusCode)
	}
	frames := make(chan recoverySSEFrame, 8)
	go scanRecoverySSE(streamCtx, response.Body, frames)
	stream := recoverySSEStream{cancel: cancel, body: response.Body, frames: frames}

	connect, err := waitRecoveryFrame(parent, frames, "PB_CONNECT")
	if err != nil {
		stream.close()
		t.Fatalf("wait for PB_CONNECT: %v", err)
	}
	var connected struct {
		ClientID string `json:"clientId"`
	}
	if err := json.Unmarshal([]byte(connect.data), &connected); err != nil || connected.ClientID == "" {
		stream.close()
		t.Fatalf("invalid PB_CONNECT payload: %v", err)
	}
	resync, err := waitRecoveryFrame(parent, frames, "PB_RESYNC_REQUIRED")
	if err != nil {
		stream.close()
		t.Fatalf("wait for genuine PB_RESYNC_REQUIRED: %v", err)
	}
	var resyncData struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal([]byte(resync.data), &resyncData); err != nil || resyncData.Code != "cursor_expired" {
		stream.close()
		t.Fatalf("expected cursor_expired from Ruxbase, got %q (%v)", resync.data, err)
	}
	if !machine.Require(session) {
		stream.close()
		t.Fatal("recovery machine rejected genuine resync event")
	}

	body, _ := json.Marshal(map[string]any{
		"clientId":      connected.ClientID,
		"subscriptions": []string{journeys.SoakItemsCollection},
	})
	subRequest, err := http.NewRequestWithContext(parent, http.MethodPost, baseURL+"/api/realtime", strings.NewReader(string(body)))
	if err != nil {
		stream.close()
		t.Fatal(err)
	}
	subRequest.Header.Set("Content-Type", "application/json")
	subRequest.Header.Set("Authorization", scope.Token)
	subRequest.Header.Set("X-Tenant-Id", scope.Tenant)
	subResponse, err := client.Do(subRequest)
	if err != nil {
		stream.close()
		t.Fatalf("bind authenticated realtime subscription: %v", err)
	}
	_ = subResponse.Body.Close()
	if subResponse.StatusCode != http.StatusNoContent {
		stream.close()
		t.Fatalf("subscription status=%d", subResponse.StatusCode)
	}
	if !machine.Acknowledge(session) {
		stream.close()
		t.Fatal("recovery machine rejected successful subscription binding")
	}

	return stream, session
}

type holdRecoveryPageTransport struct {
	next    http.RoundTripper
	entered chan struct{}
}

func (t *holdRecoveryPageTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	response, err := t.next.RoundTrip(request)
	if err != nil || request.URL.Path != "/api/collections/soak_items/records" {
		return response, err
	}
	select {
	case t.entered <- struct{}{}:
	default:
	}
	<-request.Context().Done()
	_ = response.Body.Close()
	return nil, request.Context().Err()
}

func createRecoveryRuntimeRecord(
	t *testing.T,
	ctx context.Context,
	client *http.Client,
	baseURL string,
	scope recovery.Scope,
	seq int,
) recovery.Record {
	t.Helper()
	opID := fmt.Sprintf("recovery-live-%d", seq)
	title := fmt.Sprintf("Delayed recovery frame %d", seq)
	record := recovery.Record{
		Tenant:   scope.Tenant,
		Owner:    scope.Principal,
		OpID:     opID,
		Category: "recovery",
		Seq:      float64(seq),
		Amount:   50,
		Title:    title,
		Body:     "live application frame during baseline verification",
		Checksum: journeys.CanonicalRecordChecksum(opID, title),
	}
	status, raw, err := journeys.DoJSON(ctx, client, http.MethodPost, baseURL+"/api/collections/soak_items/records", scope.Token, map[string]any{
		"tenant_id": record.Tenant,
		"owner":     record.Owner,
		"op_id":     record.OpID,
		"category":  record.Category,
		"seq":       record.Seq,
		"amount":    record.Amount,
		"title":     record.Title,
		"body":      record.Body,
		"checksum":  record.Checksum,
	})
	if err != nil || status != http.StatusOK {
		t.Fatalf("create delayed-frame fixture: status=%d err=%v", status, err)
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(raw, &created); err != nil || created.ID == "" {
		t.Fatalf("decode delayed-frame fixture ID: %v", err)
	}
	record.ID = created.ID
	return record
}

func waitRecoveryApplicationFrame(ctx context.Context, frames <-chan recoverySSEFrame) (recoverySSEFrame, error) {
	for {
		select {
		case <-ctx.Done():
			return recoverySSEFrame{}, ctx.Err()
		case frame, ok := <-frames:
			if !ok {
				return recoverySSEFrame{}, io.EOF
			}
			if frame.err != nil {
				return recoverySSEFrame{}, frame.err
			}
			if frame.event != "" && !strings.HasPrefix(frame.event, "PB_") {
				return frame, nil
			}
		}
	}
}

func scanRecoverySSE(ctx context.Context, body io.Reader, frames chan<- recoverySSEFrame) {
	defer close(frames)
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 32*1024), 512*1024)
	var eventName, data string
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			if eventName != "" || data != "" {
				select {
				case frames <- recoverySSEFrame{event: eventName, data: data}:
				case <-ctx.Done():
					return
				}
			}
			eventName, data = "", ""
			continue
		}
		if strings.HasPrefix(line, "event:") {
			eventName = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		} else if strings.HasPrefix(line, "data:") {
			data = strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		}
	}
	if err := scanner.Err(); err != nil && ctx.Err() == nil {
		select {
		case frames <- recoverySSEFrame{err: err}:
		case <-ctx.Done():
		}
	}
}

func waitRecoveryFrame(ctx context.Context, frames <-chan recoverySSEFrame, name string) (recoverySSEFrame, error) {
	for {
		select {
		case <-ctx.Done():
			return recoverySSEFrame{}, ctx.Err()
		case frame, ok := <-frames:
			if !ok {
				return recoverySSEFrame{}, io.EOF
			}
			if frame.err != nil {
				return recoverySSEFrame{}, frame.err
			}
			if frame.event == name {
				return frame, nil
			}
		}
	}
}
