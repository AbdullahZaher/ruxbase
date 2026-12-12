package recovery

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestMachineGenerationFencing(t *testing.T) {
	scope := Scope{Principal: "u", Tenant: "a", Token: "secret"}
	planned := []Record{record("a1", "a")}
	for _, scenario := range []string{"new_request", "disconnect", "reconnect", "token_rotation", "authorization_failure", "incoming_frame", "cancel", "session_cancel"} {
		t.Run(scenario, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			sessionCtx, stopSession := context.WithCancel(ctx)
			defer stopSession()
			attemptCtx, stopAttempt := context.WithCancel(ctx)
			defer stopAttempt()
			oracle, err := NewFixtureOracle(scope, planned)
			if err != nil {
				t.Fatal(err)
			}
			var machine Machine
			session, changed := machine.Connect(sessionCtx, scope)
			if changed || !machine.Require(session) || !machine.Acknowledge(session) {
				t.Fatal("initial recovery setup failed")
			}
			if got := machine.Snapshot(); got.Phase != ResyncRequired || !got.Pending || !got.Bound {
				t.Fatalf("acknowledgment changed recovery: %+v", got)
			}
			entered := make(chan struct{})
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				close(entered)
				<-r.Context().Done()
			}))
			defer srv.Close()
			type result struct {
				diagnostic Diagnostic
				err        error
			}
			done := make(chan result, 1)
			go func() {
				d, err := machine.Verify(attemptCtx, session, oracle, srv.Client(), srv.URL, 1)
				done <- result{diagnostic: d, err: err}
			}()
			select {
			case <-entered:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			if got := machine.Snapshot(); got.Phase != BaselineFetching {
				t.Fatalf("expected fetching: %+v", got)
			}
			switch scenario {
			case "new_request":
				if !machine.Require(session) {
					t.Fatal("new request rejected")
				}
			case "disconnect":
				machine.Disconnect(session)
			case "reconnect", "token_rotation":
				next := scope
				if scenario == "token_rotation" {
					next.Token = "rotated"
				}
				newSession, changed := machine.Connect(ctx, next)
				if changed != (scenario == "token_rotation") || !machine.Acknowledge(newSession) || machine.Acknowledge(session) || machine.Require(session) {
					t.Fatal("old session accepted or changed scope not detected")
				}
			case "authorization_failure":
				machine.Invalidate(session)
			case "incoming_frame":
				if !machine.Observe(session) {
					t.Fatal("frame not classified during recovery")
				}
			case "cancel":
				stopAttempt()
			case "session_cancel":
				stopSession()
			}
			select {
			case got := <-done:
				if got.err == nil || got.diagnostic.Generation != 0 {
					t.Fatalf("stale or canceled recovery accepted: %+v", got)
				}
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			got := machine.Snapshot()
			wantGeneration := uint64(1)
			if scenario == "new_request" {
				wantGeneration = 2
			}
			if !got.Pending || got.Generation != wantGeneration || got.Phase == BaselineVerified {
				t.Fatalf("recovery not fenced: %+v", got)
			}
		})
	}
}

func TestMachineDiagnosticVerification(t *testing.T) {
	scope := Scope{Principal: "u", Tenant: "a", Token: "secret"}
	planned := []Record{record("a1", "a")}
	oracle, err := NewFixtureOracle(scope, planned)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != scope.Token {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"page": 1, "perPage": 1, "totalPages": 1, "totalItems": 1, "items": planned})
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var machine Machine
	session, _ := machine.Connect(ctx, scope)
	machine.Require(session)
	if _, err := machine.Verify(ctx, session, oracle, srv.Client(), srv.URL, 1); err == nil {
		t.Fatal("unbound recovery accepted")
	}
	machine.Acknowledge(session)
	for generation := uint64(1); generation <= 2; generation++ {
		if generation > 1 {
			machine.Require(session)
		}
		d, err := machine.Verify(ctx, session, oracle, srv.Client(), srv.URL, 1)
		if err != nil || d.Generation != generation || len(d.Baseline.Records) != 1 || d.Baseline.Records[0] != planned[0] {
			t.Fatalf("expected diagnostic baseline: %+v %v", d, err)
		}
		if got := machine.Snapshot(); got.Phase != BaselineVerified || !got.Pending {
			t.Fatalf("diagnostic baseline promoted to formal completion: %+v", got)
		}
		if _, err := machine.Verify(ctx, session, oracle, srv.Client(), srv.URL, 1); err == nil {
			t.Fatal("duplicate generation verification accepted")
		}
		if !machine.Observe(session) || machine.Snapshot().Phase != RecoveryFailed {
			t.Fatal("post-baseline ambiguous frame did not invalidate diagnostic state")
		}
	}
	machine.Disconnect(session)
	if got := machine.Snapshot(); !got.Pending || got.Phase != Disconnected || got.Generation != 2 {
		t.Fatalf("disconnect lost outstanding recovery: %+v", got)
	}
}

func TestFormalCompletionRequiresExactVerifiedCursor(t *testing.T) {
	scope := Scope{Principal: "user", Tenant: "tenant", Token: "secret"}
	in := pendingChain(t, nil)
	in.Connections = in.Connections[:1]
	c := &in.Connections[0]
	c.Observation.Frames = c.Observation.Frames[:2]
	c.Observation.JournalAtClose = ObsJournalPosition{
		ID: in.Journal[1].ID, Created: in.Journal[1].Created, Xid: in.Journal[1].Xid,
	}
	c.Client[1].Version, c.Client[1].Digest = "version", "digest"
	boundary := BoundaryInput{
		Connection:        *c,
		Chain:             ReconcileChain(in),
		Journal:           in.Journal[:2],
		BaselineAfterBind: true,
		AuthorizedAtEnd:   true,
		Baseline:          map[string]RecordVersion{},
		Final:             map[string]RecordVersion{c.Client[1].RecordID: {Version: "version", Digest: "digest"}},
	}
	if got := VerifyBoundary(boundary); got.Verdict != BoundaryVerified {
		t.Fatalf("fixture boundary invalid: %+v", got)
	}
	var m Machine
	session, _ := m.Connect(context.Background(), scope)
	m.Require(session)
	m.Acknowledge(session)
	if _, ok := m.CompleteFormal(1, scope, boundary); ok {
		t.Fatal("active connection completed")
	}
	m.Disconnect(session)
	invalid := boundary
	invalid.Chain.Verdict = VerdictGap
	if _, ok := m.CompleteFormal(1, scope, invalid); ok || !m.Snapshot().Pending {
		t.Fatal("incomplete boundary completed")
	}
	if _, ok := m.CompleteFormal(2, scope, boundary); ok {
		t.Fatal("wrong generation completed")
	}
	if _, ok := m.CompleteFormal(1, Scope{Principal: "other", Tenant: "tenant", Token: "secret"}, boundary); ok {
		t.Fatal("wrong scope completed")
	}
	cursor, ok := m.CompleteFormal(1, scope, boundary)
	if !ok || cursor != c.Client[1].SSEID || m.Snapshot().Pending {
		t.Fatalf("verified boundary did not restore exact cursor: %q %v %+v", cursor, ok, m.Snapshot())
	}
	next, _ := m.Connect(context.Background(), scope)
	if !m.Require(next) || !m.Snapshot().Pending || m.Snapshot().Generation != 2 {
		t.Fatal("new generation did not remain monotonic and pending")
	}
}
