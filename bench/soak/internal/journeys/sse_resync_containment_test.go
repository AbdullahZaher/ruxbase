package journeys

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// The server withholds its POST acknowledgment until the subscriber actually
// processes the control frame. It then optionally sends a delayed application
// frame before or after acknowledgment. A second GET is a barrier proving the first subscriber loop exited.
func TestAudit10ResyncDoesNotCompleteWithoutBaseline(t *testing.T) {
	for _, eventMode := range []string{"none", "before_ack", "after_ack"} {
		t.Run(eventMode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			var pool *SSEPool
			var connections atomic.Int64
			var acked atomic.Bool
			reconnected := make(chan struct{})
			wait := func(r *http.Request, predicate func() bool) bool {
				ticker := time.NewTicker(time.Millisecond)
				defer ticker.Stop()
				for !predicate() {
					select {
					case <-r.Context().Done():
						return false
					case <-ctx.Done():
						return false
					case <-ticker.C:
					}
				}
				return true
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/realtime" {
					http.NotFound(w, r)
					return
				}
				switch r.Method {
				case http.MethodGet:
					if connections.Add(1) > 1 {
						if r.Header.Get("Last-Event-ID") != "" {
							t.Error("unverified recovery established a cursor")
						}
						close(reconnected)
						cancel()
						return
					}
					w.Header().Set("Content-Type", "text/event-stream")
					flusher := w.(http.Flusher)
					_, _ = fmt.Fprint(w, "event:PB_CONNECT\ndata:{\"clientId\":\"c1\"}\n\nevent:PB_RESYNC_REQUIRED\ndata:{\"code\":\"replay_unavailable\"}\n\n")
					flusher.Flush()
					sendEvent := func() {
						_, _ = fmt.Fprintf(w, "id:1_delayed\nevent:%s\ndata:{\"action\":\"update\",\"record\":{\"id\":\"rec1\",\"tenant_id\":\"ten000000000001\"}}\n\n", SoakItemsCollection)
						flusher.Flush()
					}
					if eventMode == "before_ack" {
						sendEvent()
						// A following malformed frame is a scanner progress barrier.
						_, _ = fmt.Fprintf(w, "event:%s\ndata:invalid\n\n", SoakItemsCollection)
						flusher.Flush()
					}
					if !wait(r, func() bool { return acked.Load() && pool.SubSuccess.Load() == 1 }) {
						return
					}
					if eventMode == "after_ack" {
						sendEvent()
						_ = wait(r, func() bool { return pool.EventsRecv.Load() == 1 })
					}
				case http.MethodPost:
					if !wait(r, func() bool { return pool.ResyncRequests.Load() == 1 }) {
						return
					}
					if eventMode == "before_ack" {
						if !wait(r, func() bool { return pool.MalformedEvents.Load() == 1 }) {
							return
						}
						if pool.ResyncCompleted.Load() != 0 {
							t.Error("application frame falsely completed recovery before POST acknowledgment")
						}
					}
					w.WriteHeader(http.StatusNoContent)
					acked.Store(true)
				default:
					w.WriteHeader(http.StatusMethodNotAllowed)
				}
			}))
			defer srv.Close()
			pool = NewSSEPool(srv.URL, &Fixtures{
				Users: []SyntheticUser{{TenantID: "ten000000000001", UserID: "usr1", Token: "tok1"}},
			}, 1)
			pool.BackoffBase = time.Millisecond
			pool.BackoffMax = time.Millisecond
			pool.Run(ctx)
			select {
			case <-reconnected:
			default:
				t.Fatal("did not exercise reconnect after acknowledged subscription")
			}
			snap := pool.Snapshot()
			if snap.SubSuccess != 1 || snap.ResyncRequests != 1 || snap.ResyncCompleted != 0 || snap.OutstandingResync != 1 {
				t.Fatalf("false completion or missing recovery request: %+v", snap)
			}
			if eventMode != "none" && (snap.EventsRecv != 1 || snap.UnknownOriginEvents != 1 || snap.EventsDuringRecovery != 1) {
				t.Fatalf("delayed frame not classified as unknown during recovery: %+v", snap)
			}
			if snap.ReplayEventsRecv != 0 {
				t.Fatalf("unverified replay credited: %+v", snap)
			}
		})
	}
}
