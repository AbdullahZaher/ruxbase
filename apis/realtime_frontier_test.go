package apis

import (
	"fmt"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tools/subscriptions"
)

func newGateFixture(t *testing.T) (core.App, *subscriptions.DefaultClient, *realtimeGate) {
	t.Helper()
	app := core.NewBaseApp(core.BaseAppConfig{})
	client := subscriptions.NewDefaultClient()
	client.Subscribe("items/*")
	app.SubscriptionsBroker().Register(client)
	g := &realtimeGate{holding: true, deadline: time.Now().Add(time.Minute)}
	client.Set(realtimeClientGateKey, g)
	return app, client, g
}

func liveMsg(n int) *subscriptions.Message {
	return &subscriptions.Message{Name: "items/*", Id: fmt.Sprintf("%d_j.rt.gate%d", 1000+n, n), Data: []byte(fmt.Sprint(n))}
}

func drain(c subscriptions.Client) []string {
	var out []string
	for {
		select {
		case m := <-c.Channel():
			out = append(out, string(m.Data))
		default:
			return out
		}
	}
}

func TestRealtimeGateHoldsLiveFramesUntilReleaseInOrder(t *testing.T) {
	app, client, g := newGateFixture(t)
	for i := 1; i <= 3; i++ {
		if !realtimeQueueLive(app, client, liveMsg(i), realtimeAuthStamp{}, "", liveMsg(i).Name) {
			t.Fatalf("frame %d was not accepted", i)
		}
	}
	if got := drain(client); len(got) != 0 {
		t.Fatalf("live frames crossed the replay gate: %v", got)
	}
	g.release(app, client)
	if got := drain(client); fmt.Sprint(got) != "[1 2 3]" {
		t.Fatalf("held frames must flush in order after the replay, got %v", got)
	}
	// After the replay, later frames go straight to the queue, after the flushed ones.
	realtimeQueueLive(app, client, liveMsg(4), realtimeAuthStamp{}, "", liveMsg(4).Name)
	if got := drain(client); fmt.Sprint(got) != "[4]" {
		t.Fatalf("got %v", got)
	}
}

func TestRealtimeGateRechecksAuthorizationAtRelease(t *testing.T) {
	app, client, g := newGateFixture(t)
	realtimeQueueLive(app, client, liveMsg(1), realtimeAuthStamp{}, "", liveMsg(1).Name)
	client.Unsubscribe() // the subscription (or session) is gone before the replay ends
	g.release(app, client)
	if got := drain(client); len(got) != 0 {
		t.Fatalf("a held frame was delivered after its authorization ended: %v", got)
	}
}

func TestRealtimeGateIsBoundedAndClosesTheClient(t *testing.T) {
	app, client, _ := newGateFixture(t)
	for i := 0; i <= subscriptions.DefaultChannelBufferSize; i++ {
		realtimeQueueLive(app, client, liveMsg(i), realtimeAuthStamp{}, "", liveMsg(i).Name)
	}
	if !client.IsDiscarded() {
		t.Fatal("overflowing the gate must close the client so it reconnects from its last parsed cursor")
	}
}

func TestRealtimeGateAbandonsExpiredReplayWithoutAdvancingCursor(t *testing.T) {
	for _, explicitRelease := range []bool{false, true} {
		app, client, g := newGateFixture(t)
		if !realtimeQueueLive(app, client, liveMsg(1), realtimeAuthStamp{}, "", liveMsg(1).Name) {
			t.Fatal("expected live row to be held while replay is in progress")
		}
		g.deadline = time.Now().Add(-time.Second)
		if explicitRelease {
			g.release(app, client)
		} else if realtimeQueueLive(app, client, liveMsg(2), realtimeAuthStamp{}, "", liveMsg(2).Name) {
			t.Fatal("expired replay accepted a newer live row")
		}
		if msg, ok := <-client.Channel(); ok || !client.IsDiscarded() {
			t.Fatalf("expired replay did not close cleanly without advancing the cursor: %+v", msg)
		}
	}
}

func TestRealtimeJournalKeyOrder(t *testing.T) {
	now := time.Now()
	older := realtimeJournalKey{Xid: 5, Created: now.Add(time.Hour), Id: "z"}
	newer := realtimeJournalKey{Xid: 6, Created: now, Id: "a"}
	if !newer.after(older) || older.after(newer) {
		t.Fatal("the commit fence must dominate statement time")
	}
	a := realtimeJournalKey{Xid: 6, Created: now, Id: "rt.a"}
	b := realtimeJournalKey{Xid: 6, Created: now, Id: "rt.b"}
	if !b.after(a) || a.after(a) {
		t.Fatal("ties break by id in byte order, and a key is not after itself")
	}
}

func TestRealtimeGateDropsLiveFramesAtOrBeforeTheFenceEvenAfterRelease(t *testing.T) {
	app, client, g := newGateFixture(t)
	now := time.Now()
	g.fence, g.fenceReady = realtimeJournalKey{Xid: 10, Created: now, Id: "rt.b"}, true
	at := func(n int, k realtimeJournalKey) *subscriptions.Message {
		m := liveMsg(n)
		m.Order = &k
		return m
	}
	// A lagging node releases rows the client already has (the cursor row and
	// older ones) after the replay; only rows after the fence are delivered.
	realtimeQueueLive(app, client, at(1, realtimeJournalKey{Xid: 9, Created: now, Id: "rt.z"}), realtimeAuthStamp{}, "", at(1, realtimeJournalKey{Xid: 9, Created: now, Id: "rt.z"}).Name)
	realtimeQueueLive(app, client, at(2, realtimeJournalKey{Xid: 10, Created: now, Id: "rt.b"}), realtimeAuthStamp{}, "", at(2, realtimeJournalKey{Xid: 10, Created: now, Id: "rt.b"}).Name)
	realtimeQueueLive(app, client, at(3, realtimeJournalKey{Xid: 10, Created: now, Id: "rt.c"}), realtimeAuthStamp{}, "", at(3, realtimeJournalKey{Xid: 10, Created: now, Id: "rt.c"}).Name)
	g.release(app, client)
	realtimeQueueLive(app, client, at(4, realtimeJournalKey{Xid: 8, Created: now, Id: "rt.a"}), realtimeAuthStamp{}, "", at(4, realtimeJournalKey{Xid: 8, Created: now, Id: "rt.a"}).Name)
	realtimeQueueLive(app, client, at(5, realtimeJournalKey{Xid: 11, Created: now, Id: "rt.a"}), realtimeAuthStamp{}, "", at(5, realtimeJournalKey{Xid: 11, Created: now, Id: "rt.a"}).Name)
	if got := drain(client); fmt.Sprint(got) != "[3 5]" {
		t.Fatalf("only frames after the fence may follow the replay, got %v", got)
	}
}
