package main

// R05-A (A11 finding B1) causal-mechanism regression.
//
// The test drives the real fault-lab proxy (lbServer), the real synthetic
// journey runner (journeys.Runner) and the real durable campaign ledger
// (state.Store) against a disposable in-memory backend. The backend commits a
// CRUD DELETE and then loses the HTTP response, which is the "uncertain
// mutation outcome" the A11 report describes.
//
// It verifies the corrected mechanism only. It does not, and cannot, prove that
// this mechanism caused the specific historical R05-A row: artifact
// 16142649299 preserves neither the affected entity identity nor the raw
// mutation ledger, and the historical proxy did not log non-dial CRUD transport
// errors at all.
//
// On harness 06ef463 (before ad4841b) the interrupted DELETE is recorded as a
// definitive HTTP 502 rejection, and this test fails. On the corrected harness
// it is recorded as an ambiguous transport outcome.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/bench/soak/internal/journeys"
	"github.com/AbdullahZaher/ruxbase/bench/soak/internal/state"
	"github.com/AbdullahZaher/ruxbase/bench/soak/internal/verifier"
)

const (
	r05aTenant        = "tenant_r05a"
	r05aMaxJourneys   = 2000
	r05aJourneyBudget = 10 * time.Second
	r05aWriteRatio    = 0.81
)

type r05aDeleteMode int

const (
	// The backend commits the delete, then the response is lost in transport.
	r05aCommitThenAbort r05aDeleteMode = iota
	// The backend authoritatively rejects the delete and does not commit it.
	r05aExplicitReject
)

// r05aBackend is a disposable stand-in for the soak_items record API. It holds
// the "database" state that the final reconciliation would observe.
type r05aBackend struct {
	mode r05aDeleteMode

	mu      sync.Mutex
	rows    map[string]bool
	nextID  int
	deletes []string
}

func (b *r05aBackend) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	_, _ = io.Copy(io.Discard, r.Body)
	prefix := "/api/collections/" + collection + "/records"
	switch {
	case r.Method == http.MethodPost && r.URL.Path == prefix:
		b.mu.Lock()
		b.nextID++
		id := fmt.Sprintf("r05a%011d", b.nextID)
		b.rows[id] = true
		b.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"id": id, "tenant_id": r05aTenant})
	case r.Method == http.MethodPatch && strings.HasPrefix(r.URL.Path, prefix+"/"):
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, prefix+"/"):
		id := strings.TrimPrefix(r.URL.Path, prefix+"/")
		b.mu.Lock()
		b.deletes = append(b.deletes, id)
		if b.mode == r05aExplicitReject {
			b.mu.Unlock()
			http.Error(w, "explicit upstream rejection", http.StatusBadGateway)
			return
		}
		delete(b.rows, id) // committed
		b.mu.Unlock()
		panic(http.ErrAbortHandler) // ...but the response never reaches the proxy
	case r.Method == http.MethodGet && r.URL.Path == prefix:
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"items":[]}`))
	default:
		http.NotFound(w, r)
	}
}

func (b *r05aBackend) firstDelete() (string, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.deletes) == 0 {
		return "", false
	}
	return b.deletes[0], true
}

func (b *r05aBackend) exists(id string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.rows[id]
}

// runR05ADelete drives synthetic journeys through the real proxy until the
// first CRUD DELETE reaches the backend, then returns the durable ledger.
func runR05ADelete(t *testing.T, mode r05aDeleteMode) (*r05aBackend, string, []state.LedgerEntry) {
	t.Helper()
	backend := &r05aBackend{mode: mode, rows: map[string]bool{}}
	upstream := httptest.NewServer(backend)
	t.Cleanup(upstream.Close)

	lb := &lbServer{
		backends: []*lbBackend{{name: "a", addr: strings.TrimPrefix(upstream.URL, "http://")}},
		client:   upstream.Client(), streams: map[uint64]*lbStream{}, logOut: io.Discard,
	}
	lb.mode.Store("pass")
	proxy := httptest.NewServer(lb)
	t.Cleanup(proxy.Close)

	dir := t.TempDir()
	store, err := state.Open(dir, "R05A-REGRESSION", "dev", time.Hour)
	if err != nil {
		t.Fatalf("open ledger store: %v", err)
	}
	fixtures := &journeys.Fixtures{Users: []journeys.SyntheticUser{{TenantID: r05aTenant, UserID: "u_r05a", Token: "synthetic"}}}
	runner := journeys.NewRunner(journeys.NewHTTPClient(r05aJourneyBudget), proxy.URL, fixtures, store)
	rng := rand.New(rand.NewPCG(5, 0xA))

	for i := 0; i < r05aMaxJourneys; i++ {
		if _, ok := backend.firstDelete(); ok {
			break
		}
		ctx, cancel := context.WithTimeout(context.Background(), r05aJourneyBudget)
		_ = runner.ExecuteMixed(ctx, rng, r05aWriteRatio)
		cancel()
	}
	id, ok := backend.firstDelete()
	if !ok {
		t.Fatalf("no CRUD DELETE reached the backend within %d journeys", r05aMaxJourneys)
	}
	entries, err := state.ReadLedger(dir)
	if err != nil {
		t.Fatalf("read ledger: %v", err)
	}
	return backend, id, entries
}

func r05aDeleteAck(t *testing.T, entries []state.LedgerEntry, entityID string) state.LedgerEntry {
	t.Helper()
	for _, e := range entries {
		if e.Phase == "ack" && e.Kind == "record_delete" && e.EntityID == entityID {
			return e
		}
	}
	t.Fatalf("no durable record_delete ack for entity %s", entityID)
	return state.LedgerEntry{}
}

func TestR05AInterruptedCommittedDeleteStaysAmbiguous(t *testing.T) {
	backend, id, entries := runR05ADelete(t, r05aCommitThenAbort)
	if backend.exists(id) {
		t.Fatalf("fixture error: backend did not commit delete of %s", id)
	}
	ack := r05aDeleteAck(t, entries, id)
	if ack.Committed == nil || *ack.Committed {
		t.Fatalf("uncertain delete recorded as committed: %+v", ack)
	}
	if ack.HTTPStatus != 0 || ack.Error == "" {
		t.Fatalf("committed-then-interrupted DELETE recorded as a definitive HTTP rejection "+
			"(status=%d error=%q); the verifier will report the committed row as missing", ack.HTTPStatus, ack.Error)
	}
	rec := verifier.ReconstructExpectedLedger(entries)
	if len(rec.AmbiguousByEntity[id]) != 1 {
		t.Fatalf("interrupted delete is not held as ambiguous for reconciliation: %+v", rec.AmbiguousByEntity)
	}
	if ent := rec.ByEntity[id]; ent == nil || !ent.ExpectedPresent || ent.Deleted {
		t.Fatalf("ambiguous delete must not be promoted to a definite delete before reconciliation: %+v", ent)
	}
}

// Negative control: an authoritative upstream HTTP rejection must stay a
// definite rejection. Transport ambiguity must not be widened to real 5xx.
func TestR05AExplicitUpstreamRejectionStaysDefinite(t *testing.T) {
	backend, id, entries := runR05ADelete(t, r05aExplicitReject)
	if !backend.exists(id) {
		t.Fatalf("fixture error: explicit rejection removed %s", id)
	}
	ack := r05aDeleteAck(t, entries, id)
	if ack.Committed == nil || *ack.Committed || ack.HTTPStatus != http.StatusBadGateway {
		t.Fatalf("explicit upstream 502 was not preserved as a definite rejection: %+v", ack)
	}
	rec := verifier.ReconstructExpectedLedger(entries)
	if len(rec.AmbiguousByEntity[id]) != 0 {
		t.Fatalf("explicit upstream rejection must not be treated as ambiguous: %+v", rec.AmbiguousByEntity[id])
	}
	if ent := rec.ByEntity[id]; ent == nil || !ent.ExpectedPresent {
		t.Fatalf("rejected delete must leave the entity expected present: %+v", ent)
	}
}
