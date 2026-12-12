package journeys

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"testing/iotest"
	"time"

	"github.com/AbdullahZaher/ruxbase/bench/soak/internal/state"
)

func testJourneyEvidenceIdentity(t *testing.T, campaign string) state.SSERecoveryEvidenceIdentity {
	t.Helper()
	publicKey, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return state.SSERecoveryEvidenceIdentity{
		CampaignID:       campaign,
		AppRevision:      strings.Repeat("a", 40),
		AppBinarySHA256:  strings.Repeat("b", 64),
		ToolRevision:     strings.Repeat("c", 40),
		ToolBinarySHA256: strings.Repeat("d", 64),
		SignerKeySHA256:  state.SSERecoveryEvidencePublicKeyHash(publicKey),
	}
}

func TestSSEPoolRecoveryEvidenceIsDisabledByDefault(t *testing.T) {
	pool := NewSSEPool("http://127.0.0.1:0", &Fixtures{}, 1)
	snapshot := pool.Snapshot()
	if snapshot.RecoveryEvidenceEnabled || snapshot.RecoveryEvidenceFinalized || snapshot.RecoveryEvidenceFailed {
		t.Fatalf("evidence must be disabled by default: %+v", snapshot)
	}
}

func TestSSEPoolRecoveryEvidenceRecordsConcurrentGenerationsAndReconnects(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()

	var connectionID int
	var mu sync.Mutex
	var events []state.SSERecoveryEvidenceEvent
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			mu.Lock()
			connectionID++
			id := connectionID
			mu.Unlock()
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprintf(w, "event:PB_CONNECT\ndata:{\"clientId\":\"client-%d\"}\n\nevent:PB_RESYNC_REQUIRED\ndata:{\"code\":\"replay_unavailable\"}\n\n", id)
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		case http.MethodPost:
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer srv.Close()

	fixtures := &Fixtures{Users: []SyntheticUser{
		{TenantID: "tenant-000000000001", UserID: "user-000000000001", Token: "secret-one"},
		{TenantID: "tenant-000000000001", UserID: "user-000000000002", Token: "secret-two"},
		{TenantID: "tenant-000000000002", UserID: "user-000000000003", Token: "secret-three"},
		{TenantID: "tenant-000000000002", UserID: "user-000000000004", Token: "secret-four"},
	}}
	pool := NewSSEPool(srv.URL, fixtures, 2)
	pool.PlannedReconnectBaseTTL = 20 * time.Millisecond
	if err := pool.ConfigureSSERecoveryEvidence(
		testJourneyEvidenceIdentity(t, "SSE-POOL-CONCURRENT"),
		"process-1",
		func(event state.SSERecoveryEvidenceEvent) error {
			mu.Lock()
			defer mu.Unlock()
			events = append(events, event)
			return nil
		},
		nil,
	); err != nil {
		t.Fatal(err)
	}

	done := make(chan struct{})
	go func() {
		pool.Run(ctx)
		close(done)
	}()
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	for pool.ConnAttempts.Load() < 4 || pool.ResyncRequests.Load() < 4 || pool.SubSuccess.Load() < 4 {
		select {
		case <-ctx.Done():
			t.Fatal("SSEPool did not reconnect both concurrent subscribers")
		case <-ticker.C:
		}
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("SSEPool did not stop after cancellation")
	}

	snapshot := pool.Snapshot()
	if snapshot.SubSuccess < 2 || snapshot.ResyncRequests < 2 || snapshot.ResyncCompleted != 0 || snapshot.ReplayEventsRecv != 0 {
		t.Fatalf("diagnostic evidence changed formal counters or ordinary subscription behavior: %+v", snapshot)
	}
	if !snapshot.RecoveryEvidenceEnabled || !snapshot.RecoveryEvidenceFinalized || snapshot.RecoveryEvidenceFailed {
		t.Fatalf("evidence did not finalize cleanly: %+v", snapshot)
	}

	mu.Lock()
	defer mu.Unlock()
	seenSubscriber := map[string]map[string]bool{}
	resyncGenerations := map[string][]uint64{}
	connections := map[string]map[string]bool{}
	identities := map[string]string{
		"subscriber-0": "user-000000000001/tenant-000000000001",
		"subscriber-1": "user-000000000003/tenant-000000000002",
	}
	eventTypes := map[string]int{}
	for _, event := range events {
		if event.Identity.CampaignID != "SSE-POOL-CONCURRENT" ||
			event.Identity.AppRevision != strings.Repeat("a", 40) ||
			event.Identity.ToolRevision != strings.Repeat("c", 40) ||
			event.ProcessInstance != "process-1" ||
			event.PrincipalID == "" || event.TenantID == "" ||
			strings.Contains(event.PrincipalID, "secret") || strings.Contains(event.TenantID, "secret") {
			t.Fatalf("event identity incomplete or contains credential material: %+v", event)
		}
		if got := event.PrincipalID + "/" + event.TenantID; got != identities[event.SubscriberID] {
			t.Fatalf("subscriber identity drifted: subscriber=%s got=%s want=%s", event.SubscriberID, got, identities[event.SubscriberID])
		}
		if event.ConnectionID == "" {
			t.Fatalf("event missing connection identity: %+v", event)
		}
		eventTypes[event.EventType]++
		if seenSubscriber[event.SubscriberID] == nil {
			seenSubscriber[event.SubscriberID] = map[string]bool{}
			connections[event.SubscriberID] = map[string]bool{}
		}
		seenSubscriber[event.SubscriberID][event.PrincipalID+"/"+event.TenantID] = true
		connections[event.SubscriberID][event.ConnectionID] = true
		if event.EventType == state.SSERecoveryEvidenceResyncRequired {
			resyncGenerations[event.SubscriberID] = append(resyncGenerations[event.SubscriberID], event.Generation)
		}
	}
	if len(seenSubscriber) != 2 {
		t.Fatalf("expected two separately identified subscribers: %v", seenSubscriber)
	}
	if len(resyncGenerations) != 2 || eventTypes[state.SSERecoveryEvidenceReconnected] < 2 ||
		eventTypes[state.SSERecoveryEvidenceUnresolved] < 2 || eventTypes[state.SSERecoveryEvidenceFinalized] != 2 {
		t.Fatalf("missing concurrent reconnect/finalization evidence: types=%v generations=%v", eventTypes, resyncGenerations)
	}
	for subscriber, generations := range resyncGenerations {
		if len(generations) < 2 || generations[0] != 1 || generations[1] != 2 {
			t.Fatalf("subscriber %s did not record monotonic generations across reconnect: %v", subscriber, generations)
		}
	}
	raw, err := json.Marshal(events)
	if err != nil {
		t.Fatal(err)
	}
	for _, token := range []string{"secret-one", "secret-two", "secret-three", "secret-four"} {
		if strings.Contains(string(raw), token) {
			t.Fatalf("credential value leaked into event evidence: %s", token)
		}
	}
	for subscriber, ids := range connections {
		if len(ids) < 2 {
			t.Fatalf("subscriber %s reconnect reused its connection identity: %v", subscriber, ids)
		}
	}
}

type sseRecoveryRoundTripFunc func(*http.Request) (*http.Response, error)

func (f sseRecoveryRoundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestSSEPoolRecordsMidStreamFailureAsFailedDisconnect(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var mu sync.Mutex
	var events []state.SSERecoveryEvidenceEvent
	const stream = "event:PB_CONNECT\ndata:{\"clientId\":\"client-1\"}\n\nevent:PB_RESYNC_REQUIRED\ndata:{}\n\n"
	pool := NewSSEPool("http://synthetic.invalid", &Fixtures{Users: []SyntheticUser{
		{TenantID: "tenant-000000000001", UserID: "user-000000000001", Token: "secret"},
	}}, 1)
	pool.client = &http.Client{Transport: sseRecoveryRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.Method != http.MethodGet {
			return &http.Response{StatusCode: http.StatusNoContent, Header: make(http.Header), Body: http.NoBody}, nil
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(io.MultiReader(strings.NewReader(stream), iotest.ErrReader(errors.New("mid-stream reset")))),
		}, nil
	})}
	if err := pool.ConfigureSSERecoveryEvidence(
		testJourneyEvidenceIdentity(t, "SSE-POOL-MIDSTREAM"),
		"process-1",
		func(event state.SSERecoveryEvidenceEvent) error {
			mu.Lock()
			defer mu.Unlock()
			events = append(events, event)
			return nil
		},
		nil,
	); err != nil {
		t.Fatal(err)
	}

	done := make(chan struct{})
	go func() {
		pool.Run(ctx)
		close(done)
	}()
	for pool.Reconnects.Load() == 0 {
		select {
		case <-ctx.Done():
			t.Fatal("pool did not record the mid-stream failure")
		case <-time.After(5 * time.Millisecond):
		}
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("SSEPool did not stop after cancellation")
	}

	mu.Lock()
	defer mu.Unlock()
	connected := false
	for _, event := range events {
		switch event.EventType {
		case state.SSERecoveryEvidenceConnected:
			connected = true
		case state.SSERecoveryEvidenceConnectionFailed:
			if connected {
				t.Fatalf("mid-stream read failure recorded as a connect failure: %+v", event)
			}
		case state.SSERecoveryEvidenceDisconnected:
			if event.Outcome != "failed" || event.FailureClass != "transport" {
				t.Fatalf("mid-stream failure was not attached to the disconnect: %+v", event)
			}
			return
		}
	}
	t.Fatal("mid-stream failure produced no disconnected event")
}

func TestSSEPoolUnacknowledgedBindDoesNotAdvanceCursor(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	user := SyntheticUser{UserID: "user", TenantID: "tenant", Token: "synthetic"}
	pool := NewSSEPool("http://synthetic.invalid", &Fixtures{Users: []SyntheticUser{user}}, 1)
	pool.BackoffBase = time.Millisecond
	pool.RestoreCursors(map[int]RestoredCursor{0: {PrincipalID: user.UserID, TenantID: user.TenantID, LastEventID: "confirmed"}})
	cursors := make(chan string, 2)
	pool.client = &http.Client{Transport: sseRecoveryRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.Method == http.MethodPost {
			<-req.Context().Done()
			return nil, req.Context().Err()
		}
		cursors <- req.Header.Get("Last-Event-ID")
		if pool.EventsRecv.Load() != 0 {
			cancel()
			return nil, context.Canceled
		}
		const stream = "event:PB_CONNECT\ndata:{\"clientId\":\"client-1\"}\n\n" +
			"id:unacknowledged\nevent:soak_items\ndata:{\"action\":\"create\",\"record\":{\"id\":\"item\",\"tenant_id\":\"tenant\"}}\n\n"
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(stream))}, nil
	})}
	pool.Run(ctx)
	if len(cursors) != 2 || pool.EventsRecv.Load() != 1 || pool.SubSuccess.Load() != 0 {
		t.Fatalf("expected one parsed frame followed by a reconnect without a subscribe acknowledgment: %+v", pool.Snapshot())
	}
	if original, reconnect := <-cursors, <-cursors; original != "confirmed" || reconnect != original {
		t.Fatalf("reconnect advanced an unacknowledged binding: original=%q reconnect=%q", original, reconnect)
	}
	if got := pool.CursorSnapshot()[0].LastEventID; got != "confirmed" {
		t.Fatalf("durable cursor = %q, want the last acknowledged cursor", got)
	}
}

type inactiveFormalSource struct{ SSEEvidenceSource }

func TestSSEPoolPreBindResyncStartsFormalRecovery(t *testing.T) {
	pool := &SSEPool{formalSource: inactiveFormalSource{}}
	st := &formalSubscriberState{}
	pool.formalConnectionEnded(0, SyntheticUser{}, "expired", 1, false,
		&formalCapture{usedCursor: true, resync: true, clientID: "expired"}, st)
	if st.recoveryGen != 1 {
		t.Fatalf("pre-bind resync did not schedule recovery: generation=%d", st.recoveryGen)
	}
}

func TestSSEPoolClosesSupersededGenerationOnRepeatedResync(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var mu sync.Mutex
	var events []state.SSERecoveryEvidenceEvent
	const stream = "event:PB_CONNECT\ndata:{\"clientId\":\"client-1\"}\n\n" +
		"event:PB_RESYNC_REQUIRED\ndata:{}\n\n" +
		"event:PB_RESYNC_REQUIRED\ndata:{}\n\n"
	pool := NewSSEPool("http://synthetic.invalid", &Fixtures{Users: []SyntheticUser{
		{TenantID: "tenant-000000000001", UserID: "user-000000000001", Token: "secret"},
	}}, 1)
	pool.client = &http.Client{Transport: sseRecoveryRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.Method != http.MethodGet {
			return &http.Response{StatusCode: http.StatusNoContent, Header: make(http.Header), Body: http.NoBody}, nil
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(stream)),
		}, nil
	})}
	if err := pool.ConfigureSSERecoveryEvidence(
		testJourneyEvidenceIdentity(t, "SSE-POOL-REPEATED-RESYNC"),
		"process-1",
		func(event state.SSERecoveryEvidenceEvent) error {
			mu.Lock()
			defer mu.Unlock()
			events = append(events, event)
			return nil
		},
		nil,
	); err != nil {
		t.Fatal(err)
	}

	done := make(chan struct{})
	go func() {
		pool.Run(ctx)
		close(done)
	}()
	for {
		mu.Lock()
		seen := false
		for _, event := range events {
			if event.EventType == state.SSERecoveryEvidenceResyncRequired && event.Generation == 2 {
				seen = true
			}
		}
		mu.Unlock()
		if seen {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("pool did not record the second resync generation")
		case <-time.After(5 * time.Millisecond):
		}
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("SSEPool did not stop after cancellation")
	}

	mu.Lock()
	defer mu.Unlock()
	index := make(map[string]int)
	for i, event := range events {
		if event.EventType == state.SSERecoveryEvidenceResyncRequired ||
			event.EventType == state.SSERecoveryEvidenceUnresolved {
			index[fmt.Sprintf("%s-%d", event.EventType, event.Generation)] = i
		}
	}
	resync1, okResync1 := index[fmt.Sprintf("%s-1", state.SSERecoveryEvidenceResyncRequired)]
	unresolved1, okUnresolved1 := index[fmt.Sprintf("%s-1", state.SSERecoveryEvidenceUnresolved)]
	resync2, okResync2 := index[fmt.Sprintf("%s-2", state.SSERecoveryEvidenceResyncRequired)]
	if !okResync1 || !okUnresolved1 || !okResync2 {
		t.Fatalf("superseded generation was not closed: %v", index)
	}
	if resync1 >= unresolved1 || unresolved1 >= resync2 {
		t.Fatalf("generation closure order is wrong: %v", index)
	}
}

func TestSSEPoolEvidenceWriteFailureDoesNotStopOrdinaryTraffic(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprint(w, "event:PB_CONNECT\ndata:{\"clientId\":\"client-1\"}\n\nevent:PB_RESYNC_REQUIRED\ndata:{\"code\":\"replay_unavailable\"}\n\n")
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		case http.MethodPost:
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer srv.Close()

	pool := NewSSEPool(srv.URL, &Fixtures{Users: []SyntheticUser{
		{TenantID: "tenant-000000000001", UserID: "user-000000000001", Token: "secret"},
	}}, 1)
	if err := pool.ConfigureSSERecoveryEvidence(
		testJourneyEvidenceIdentity(t, "SSE-POOL-WRITE-FAILURE"),
		"process-1",
		func(state.SSERecoveryEvidenceEvent) error { return errors.New("disk unavailable") },
		nil,
	); err != nil {
		t.Fatal(err)
	}
	pool.Run(ctx)
	snapshot := pool.Snapshot()
	if snapshot.SubSuccess != 1 || snapshot.ResyncRequests != 1 || snapshot.ResyncCompleted != 0 {
		t.Fatalf("evidence failure altered ordinary SSE behavior: %+v", snapshot)
	}
	if !snapshot.RecoveryEvidenceFailed || snapshot.RecoveryEvidenceFinalized || pool.SSERecoveryEvidenceError() == nil {
		t.Fatalf("evidence write failure was not surfaced as an incomplete diagnostic: %+v", snapshot)
	}
}

// TestSSEPoolRepeatedResyncFloodExhaustsOnlyTheDiagnostic floods one connection with
// resync controls while the recorder's capacity runs out. Recording must stop at the
// bound, finalization must not be claimed, and ordinary SSE counters must be unaffected.
func TestSSEPoolRepeatedResyncFloodExhaustsOnlyTheDiagnostic(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	const floods, capacity = 200, 25
	var mu sync.Mutex
	recorded := 0
	pool := NewSSEPool("http://synthetic.invalid", &Fixtures{Users: []SyntheticUser{
		{TenantID: "tenant-000000000001", UserID: "user-000000000001", Token: "secret"},
	}}, 1)
	stream := "event:PB_CONNECT\ndata:{\"clientId\":\"client-1\"}\n\n" +
		strings.Repeat("event:PB_RESYNC_REQUIRED\ndata:{}\n\n", floods)
	pool.client = &http.Client{Transport: sseRecoveryRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.Method != http.MethodGet {
			return &http.Response{StatusCode: http.StatusNoContent, Header: make(http.Header), Body: http.NoBody}, nil
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(stream)),
		}, nil
	})}
	if err := pool.ConfigureSSERecoveryEvidence(
		testJourneyEvidenceIdentity(t, "SSE-POOL-FLOOD"),
		"process-1",
		func(state.SSERecoveryEvidenceEvent) error {
			mu.Lock()
			defer mu.Unlock()
			if recorded >= capacity {
				return errors.New("SSE recovery evidence exceeds the ledger bound")
			}
			recorded++
			return nil
		},
		nil,
	); err != nil {
		t.Fatal(err)
	}
	pool.Run(ctx)

	snapshot := pool.Snapshot()
	mu.Lock()
	defer mu.Unlock()
	if recorded != capacity {
		t.Fatalf("recorder kept being called past its bound: recorded=%d", recorded)
	}
	if snapshot.ResyncRequests < floods || snapshot.ResyncCompleted != 0 {
		t.Fatalf("ordinary resync counters were altered by diagnostic exhaustion: %+v", snapshot)
	}
	if !snapshot.RecoveryEvidenceFailed || snapshot.RecoveryEvidenceFinalized || snapshot.RecoveryEvidenceFailureClass != "persistence" {
		t.Fatalf("exhaustion must make only the diagnostic failed and unfinalized: %+v", snapshot)
	}
}

// TestSSEPoolBindAndResyncEvidenceOrdering exercises bind acknowledgment while
// a second control is superseding an earlier generation.
func TestSSEPoolBindAndResyncEvidenceOrdering(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	releasePost := make(chan struct{})
	postReturned := make(chan struct{})
	var releaseOnce sync.Once
	var postOnce sync.Once
	var mu sync.Mutex
	var events []state.SSERecoveryEvidenceEvent
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			select {
			case <-releasePost:
			case <-r.Context().Done():
				return
			}
			w.WriteHeader(http.StatusNoContent)
			w.(http.Flusher).Flush()
			postOnce.Do(func() { close(postReturned) })
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "event:PB_CONNECT\ndata:{\"clientId\":\"c1\"}\n\nevent:PB_RESYNC_REQUIRED\ndata:{}\n\nevent:PB_RESYNC_REQUIRED\ndata:{}\n\n")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer srv.Close()
	pool := NewSSEPool(srv.URL, &Fixtures{Users: []SyntheticUser{
		{TenantID: "tenant", UserID: "user", Token: "synthetic"},
	}}, 1)
	if err := pool.ConfigureSSERecoveryEvidence(
		testJourneyEvidenceIdentity(t, "SSE-BIND-RESYNC-ORDER"),
		"process-1",
		func(event state.SSERecoveryEvidenceEvent) error {
			if event.EventType == state.SSERecoveryEvidenceUnresolved && event.Generation == 1 {
				releaseOnce.Do(func() { close(releasePost) })
				select {
				case <-postReturned:
				case <-ctx.Done():
					return ctx.Err()
				}
				// Widen the concurrent acknowledgment window.
				time.Sleep(25 * time.Millisecond)
			}
			mu.Lock()
			events = append(events, event)
			mu.Unlock()
			return nil
		},
		nil,
	); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		pool.Run(ctx)
		close(done)
	}()
	for pool.SubSuccess.Load() == 0 || pool.ResyncRequests.Load() < 2 {
		select {
		case <-ctx.Done():
			t.Fatal("did not exercise concurrent bind and second resync")
		case <-time.After(time.Millisecond):
		}
	}
	cancel()
	<-done
	mu.Lock()
	defer mu.Unlock()
	declared := map[uint64]bool{}
	bound := false
	for _, event := range events {
		if event.EventType == state.SSERecoveryEvidenceResyncRequired {
			declared[event.Generation] = true
		} else if event.Generation != 0 && !declared[event.Generation] {
			t.Fatalf("event %s references undeclared generation %d", event.EventType, event.Generation)
		}
		if event.EventType == state.SSERecoveryEvidenceSubscribed {
			bound = true
			if event.Generation != 2 {
				t.Fatalf("bind generation = %d, want the published second generation", event.Generation)
			}
		}
	}
	if !bound || !declared[1] || !declared[2] || pool.Snapshot().RecoveryEvidenceFailed {
		t.Fatal("missing bind or generation evidence")
	}
}
