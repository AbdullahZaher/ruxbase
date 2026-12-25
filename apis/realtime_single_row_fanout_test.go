package apis

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tools/subscriptions"
)

func TestRealtimeAuthorizationSingleRowBoundedFanout(t *testing.T) {
	app := core.NewBaseApp(core.BaseAppConfig{})
	limit := realtimePrepareBudget(app)
	clients := make([]*subscriptions.DefaultClient, 2*limit)
	for i := range clients {
		clients[i] = subscriptions.NewDefaultClient()
		app.SubscriptionsBroker().Register(clients[i])
	}
	var active, peak atomic.Int32
	entered := make(chan struct{}, len(clients))
	release := make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	defer unblock()
	d := realtimeClientDelivery{
		prepare: func(client subscriptions.Client) []realtimeFrame {
			n := active.Add(1)
			for {
				p := peak.Load()
				if n <= p || peak.CompareAndSwap(p, n) {
					break
				}
			}
			entered <- struct{}{}
			<-release
			client.Set("prepared", true)
			return nil
		},
		commit: func(client subscriptions.Client, _ []realtimeFrame) {
			client.Set("committed", client.Get("prepared"))
			active.Add(-1)
		},
	}
	done := make(chan error, 1)
	go func() { done <- realtimeFanOut(app, []realtimeClientDelivery{d}, true) }()
	deadline := time.After(5 * time.Second)
	for range limit {
		select {
		case <-entered:
		case <-deadline:
			t.Fatal("independent client reads were not scheduled concurrently")
		}
	}
	if n := active.Load(); n != int32(limit) {
		t.Fatalf("active deliveries = %d, want %d", n, limit)
	}
	select {
	case <-done:
		t.Fatal("fan-out advanced before all clients completed")
	default:
	}
	unblock()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("fan-out failed to finish")
	}
	if peak.Load() != int32(limit) || active.Load() != 0 || len(entered) != len(clients)-limit {
		t.Fatalf("invalid concurrency or completion: peak=%d active=%d remaining=%d", peak.Load(), active.Load(), len(entered))
	}
	for _, client := range clients {
		if client.Get("committed") != true {
			t.Fatal("missing or unordered per-client prepare/commit")
		}
	}
}

func TestRealtimeAuthorizationSingleRowRechecksBeforeAdmission(t *testing.T) {
	for _, kind := range []string{"membership", "token", "unsubscribe"} {
		t.Run(kind, func(t *testing.T) {
			app, record := newRealtimeAuthorizationFixture()
			client := newRealtimeAuthorizationClient(app, record)
			d, err := realtimeRecordDeliverer(app, "update", record, false,
				func(*core.Record, *core.RequestInfo, *string) (bool, error) { return true, nil }, "", nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			prepare := d.prepare
			var prepared atomic.Bool
			d.prepare = func(c subscriptions.Client) []realtimeFrame {
				frames := prepare(c)
				prepared.Store(len(frames) > 0)
				switch kind {
				case "membership":
					app.active.Store(false)
				case "token":
					app.rotated.Store(true)
				case "unsubscribe":
					c.Unsubscribe()
				}
				return frames
			}
			if err := realtimeFanOut(app, []realtimeClientDelivery{d}, true); err != nil {
				t.Fatal(err)
			}
			if !prepared.Load() {
				t.Fatal("test did not prepare an authorized message")
			}
			if len(client.Channel()) != 0 {
				t.Fatal("prepared message delivered after authorization ended")
			}
		})
	}
}

func TestRealtimeAuthorizationSingleRowFailureClosesAffectedClient(t *testing.T) {
	app := core.NewBaseApp(core.BaseAppConfig{})
	failed := subscriptions.NewDefaultClient()
	healthy := subscriptions.NewDefaultClient()
	app.SubscriptionsBroker().Register(failed)
	app.SubscriptionsBroker().Register(healthy)
	d := realtimeClientDelivery{
		prepare: func(client subscriptions.Client) []realtimeFrame {
			if client.Id() == failed.Id() {
				panic("controlled delivery failure")
			}
			return nil
		},
		commit: func(client subscriptions.Client, _ []realtimeFrame) {
			client.Set("committed", true)
		},
	}
	if err := realtimeFanOut(app, []realtimeClientDelivery{d}, true); err == nil {
		t.Fatal("delivery failure was hidden")
	}
	if !failed.IsDiscarded() || healthy.IsDiscarded() || healthy.Get("committed") != true {
		t.Fatal("failure did not isolate the affected stream")
	}
}

func TestRealtimeAuthorizationBatchFailureClosesAffectedClient(t *testing.T) {
	for _, phase := range []string{"prepare", "commit"} {
		t.Run(phase, func(t *testing.T) {
			app := core.NewBaseApp(core.BaseAppConfig{})
			failed := subscriptions.NewDefaultClient()
			healthy := subscriptions.NewDefaultClient()
			app.SubscriptionsBroker().Register(failed)
			app.SubscriptionsBroker().Register(healthy)
			deliveries := make([]realtimeClientDelivery, 3)
			for i := range deliveries {
				deliveries[i] = realtimeClientDelivery{
					prepare: func(c subscriptions.Client) []realtimeFrame {
						if phase == "prepare" && i == 1 && c.Id() == failed.Id() {
							panic("controlled prepare failure")
						}
						return nil
					},
					commit: func(c subscriptions.Client, _ []realtimeFrame) {
						if phase == "commit" && i == 1 && c.Id() == failed.Id() {
							panic("controlled commit failure")
						}
						var count int
						if v, ok := c.Get("committed").(int); ok {
							count = v
						}
						c.Set("committed", count+1)
					},
				}
			}
			if err := realtimeFanOut(app, deliveries, true); err == nil {
				t.Fatal("batch failure was hidden")
			}
			if !failed.IsDiscarded() || healthy.IsDiscarded() || healthy.Get("committed") != 3 {
				t.Fatal("batch failure did not isolate the affected stream")
			}
			if phase == "prepare" && failed.Get("committed") != nil {
				t.Fatal("incompletely prepared batch was committed")
			}
			if phase == "commit" && failed.Get("committed") != 1 {
				t.Fatal("later cursor committed after a failed delivery")
			}
		})
	}
}
