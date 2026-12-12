package e2e_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/core"
)

type streamedFrame struct{ id, event, data string }

// streamUntil opens an SSE connection, subscribes, and reads frames until done
// reports true for the frames received so far (or the deadline passes). It
// returns the data frames the client fully parsed; the connection is then closed.
func streamUntil(t *testing.T, base, lastEventID string, subs []string, deadline time.Duration, done func([]streamedFrame) bool, bound ...func()) []streamedFrame {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), deadline)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/realtime", nil)
	if err != nil {
		t.Fatal(err)
	}
	if lastEventID != "" {
		req.Header.Set("Last-Event-ID", lastEventID)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	var frames []streamedFrame
	var cur streamedFrame
	subscribed := false
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 1<<20), 1<<20)
	for scanner.Scan() {
		line := scanner.Text()
		switch {
		case strings.HasPrefix(line, "id:"):
			cur.id = strings.TrimSpace(strings.TrimPrefix(line, "id:"))
		case strings.HasPrefix(line, "event:"):
			cur.event = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		case strings.HasPrefix(line, "data:"):
			cur.data = strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		case line == "":
			if cur.event == "PB_CONNECT" && !subscribed {
				var d struct {
					ClientId string `json:"clientId"`
				}
				if err := json.Unmarshal([]byte(cur.data), &d); err != nil || d.ClientId == "" {
					t.Fatalf("invalid PB_CONNECT: %s", cur.data)
				}
				body, _ := json.Marshal(map[string]any{"clientId": d.ClientId, "subscriptions": subs})
				sub, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/realtime", bytes.NewReader(body))
				if err != nil {
					t.Fatal(err)
				}
				sub.Header.Set("Content-Type", "application/json")
				subResp, err := http.DefaultClient.Do(sub)
				if err != nil {
					t.Fatal(err)
				}
				_ = subResp.Body.Close()
				if subResp.StatusCode != http.StatusNoContent {
					t.Fatalf("subscribe status %d", subResp.StatusCode)
				}
				subscribed = true
				for _, notify := range bound {
					notify()
				}
			} else if cur.event != "" && cur.event != "PB_CONNECT" {
				if cur.event == "PB_RESYNC_REQUIRED" {
					t.Fatalf("unexpected resync: %s", cur.data)
				}
				frames = append(frames, cur)
				if done(frames) {
					return frames
				}
			}
			cur = streamedFrame{}
		}
	}
	return frames
}

// Real writers on two cluster nodes, with journal inserts that finish out of
// order, and a client that is interrupted twice and moves between the nodes:
// every record must be delivered exactly once across the connections, using
// only the cursor of the last frame each connection parsed.
func TestRealtime_ConcurrentWritersAndNodeInterruptionsRecoverEveryRowOnce(t *testing.T) {
	nodes, muxes := ephemeralNodes(t)
	a, b := nodes[0], nodes[1]
	open := ""
	col := core.NewBaseCollection("frontier_items")
	col.ListRule, col.ViewRule = &open, &open
	col.Fields.Add(&core.TextField{Name: "title"})
	if err := a.Save(col); err != nil {
		t.Fatal(err)
	}
	if _, err := a.DB().NewQuery(`
		CREATE FUNCTION frontier_jitter() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN PERFORM pg_sleep(random() * 0.03); RETURN NEW; END $$;
		CREATE TRIGGER frontier_jitter BEFORE INSERT ON public._realtime_events
		FOR EACH ROW EXECUTE FUNCTION frontier_jitter();
	`).Execute(); err != nil {
		t.Fatal(err)
	}
	if err := b.ReloadCachedCollections(); err != nil {
		t.Fatal(err)
	}
	srvA, srvB := httptest.NewServer(muxes[0]), httptest.NewServer(muxes[1])
	defer srvA.Close()
	defer srvB.Close()
	topics := []string{col.Id + "/*"}

	const writersPerNode, each = 3, 10
	total := 2 * writersPerNode * each
	var mu sync.Mutex
	written := map[string]bool{}
	errs := make(chan error, total)
	var wg sync.WaitGroup
	startWriters := make(chan struct{})
	for n, app := range []core.App{a, b} {
		c, err := app.FindCollectionByNameOrId(col.Id)
		if err != nil {
			t.Fatal(err)
		}
		for w := 0; w < writersPerNode; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				// The fresh stream owes only events committed after binding.
				// Establish that boundary deterministically before writing.
				<-startWriters
				for i := 0; i < each; i++ {
					r := core.NewRecord(c)
					r.Set("title", fmt.Sprintf("n%d-w%d-%d", n, w, i))
					if err := app.Save(r); err != nil {
						errs <- err
						return
					}
					mu.Lock()
					written[r.Id] = true
					mu.Unlock()
					time.Sleep(5 * time.Millisecond)
				}
			}()
		}
	}

	seen := map[string]int{}
	record := func(frames []streamedFrame) {
		for _, f := range frames {
			var p struct {
				Record struct {
					ID string `json:"id"`
				} `json:"record"`
			}
			if err := json.Unmarshal([]byte(f.data), &p); err != nil {
				t.Fatalf("frame data: %v", err)
			}
			seen[p.Record.ID]++
		}
	}
	cursorOf := func(frames []streamedFrame, previous string) string {
		if len(frames) == 0 {
			return previous
		}
		return frames[len(frames)-1].id
	}

	// 1: node A until a quarter of the rows, then the connection is interrupted.
	f1 := streamUntil(t, srvA.URL, "", topics, 20*time.Second, func(fr []streamedFrame) bool { return len(fr) >= total/4 }, func() { close(startWriters) })
	record(f1)
	cursor := cursorOf(f1, "")
	// 2: node B from that cursor (writers are still running), interrupted again.
	f2 := streamUntil(t, srvB.URL, cursor, topics, 20*time.Second, func(fr []streamedFrame) bool { return len(fr) >= total/4 })
	record(f2)
	cursor = cursorOf(f2, cursor)
	// 3: node A again, until every row has been delivered once.
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	remaining := total - len(f1) - len(f2)
	f3 := streamUntil(t, srvA.URL, cursor, topics, 20*time.Second, func(fr []streamedFrame) bool { return len(fr) >= remaining })
	record(f3)

	// Each connection must deliver frames in journal order: a cursor is only a safe
	// resume point when no earlier row can arrive after it.
	var journal []struct {
		Id string `db:"id"`
	}
	if err := a.DB().NewQuery(`SELECT id FROM public._realtime_events WHERE collection_id = {:c}
		ORDER BY commit_xid, created, id COLLATE "C"`).Bind(map[string]any{"c": col.Id}).All(&journal); err != nil {
		t.Fatal(err)
	}
	rank := map[string]int{}
	for i, row := range journal {
		rank[row.Id] = i
	}
	for n, frames := range [][]streamedFrame{f1, f2, f3} {
		last := -1
		for _, f := range frames {
			_, journalID, ok := strings.Cut(f.id, "_j.")
			r, known := rank[journalID]
			if !ok || !known || r <= last {
				t.Fatalf("connection %d delivered a frame out of journal order or without a journal position: %q (rank %d after %d)", n+1, f.id, r, last)
			}
			last = r
		}
	}
	for id := range written {
		if seen[id] != 1 {
			t.Fatalf("record %s was delivered %d times across the interrupted connections (%d/%d/%d frames)", id, seen[id], len(f1), len(f2), len(f3))
		}
	}
	if len(seen) != len(written) {
		t.Fatalf("delivered %d records for %d writes", len(seen), len(written))
	}
}

// streamCollect keeps one SSE connection open and collects its data frames until stop is called.
func streamCollect(t *testing.T, base string, subs []string) (frames func() []streamedFrame, stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/realtime", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	var mu sync.Mutex
	var got []streamedFrame
	finished := make(chan struct{})
	connected := make(chan struct{}, 1)
	go func() {
		defer close(finished)
		defer resp.Body.Close()
		scanner := bufio.NewScanner(resp.Body)
		scanner.Buffer(make([]byte, 1<<20), 1<<20)
		var cur streamedFrame
		subscribed := false
		for scanner.Scan() {
			line := scanner.Text()
			switch {
			case strings.HasPrefix(line, "id:"):
				cur.id = strings.TrimSpace(line[3:])
			case strings.HasPrefix(line, "event:"):
				cur.event = strings.TrimSpace(line[6:])
			case strings.HasPrefix(line, "data:"):
				cur.data = strings.TrimSpace(line[5:])
			case line == "":
				if cur.event == "PB_CONNECT" && !subscribed {
					var d struct {
						ClientId string `json:"clientId"`
					}
					_ = json.Unmarshal([]byte(cur.data), &d)
					body, _ := json.Marshal(map[string]any{"clientId": d.ClientId, "subscriptions": subs})
					sub, _ := http.NewRequest(http.MethodPost, base+"/api/realtime", bytes.NewReader(body))
					sub.Header.Set("Content-Type", "application/json")
					if r, err := http.DefaultClient.Do(sub); err == nil {
						_ = r.Body.Close()
					}
					subscribed = true
					connected <- struct{}{}
				} else if cur.event != "" && !strings.HasPrefix(cur.event, "PB_") {
					mu.Lock()
					got = append(got, cur)
					mu.Unlock()
				}
				cur = streamedFrame{}
			}
		}
	}()
	select {
	case <-connected:
	case <-time.After(5 * time.Second):
		cancel()
		t.Fatal("stream did not subscribe")
	}
	return func() []streamedFrame {
			mu.Lock()
			defer mu.Unlock()
			return append([]streamedFrame(nil), got...)
		}, func() {
			cancel()
			<-finished
		}
}

func countDeliveries(frames []streamedFrame) map[string]int {
	out := map[string]int{}
	for _, f := range frames {
		var p struct {
			Record struct {
				ID string `json:"id"`
			} `json:"record"`
		}
		if json.Unmarshal([]byte(f.data), &p) == nil {
			out[p.Record.ID]++
		}
	}
	return out
}

func awaitDeliveries(t *testing.T, frames func() []streamedFrame, want map[string]bool, within time.Duration) map[string]int {
	t.Helper()
	deadline := time.Now().Add(within)
	for {
		got := countDeliveries(frames())
		missing := 0
		for id := range want {
			if got[id] == 0 {
				missing++
			}
		}
		if missing == 0 || time.Now().After(deadline) {
			return got
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// Every connection of the database is terminated, repeatedly, while writers on both nodes are active.
// The nodes reconnect on their own. Every journaled record is delivered to the client that stayed
// connected to the first node; a record whose journal insert was interrupted is accounted for by a replay gap.
func TestRealtime_DatabaseInterruptionLosesNoCommittedRow(t *testing.T) {
	nodes, muxes := ephemeralNodes(t)
	a, b := nodes[0], nodes[1]
	open := ""
	col := core.NewBaseCollection("frontier_blip")
	col.ListRule, col.ViewRule = &open, &open
	col.Fields.Add(&core.TextField{Name: "title"})
	if err := a.Save(col); err != nil {
		t.Fatal(err)
	}
	if err := b.ReloadCachedCollections(); err != nil {
		t.Fatal(err)
	}
	srvA := httptest.NewServer(muxes[0])
	defer srvA.Close()
	frames, stop := streamCollect(t, srvA.URL, []string{col.Id + "/*"})
	defer stop()

	var mu sync.Mutex
	saved := map[string]bool{}
	var wg sync.WaitGroup
	for n, app := range []core.App{a, b} {
		c, err := app.FindCollectionByNameOrId(col.Id)
		if err != nil {
			t.Fatal(err)
		}
		for w := 0; w < 2; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := 0; i < 40; i++ {
					r := core.NewRecord(c)
					r.Set("title", fmt.Sprintf("n%d-w%d-%d", n, w, i))
					if err := app.Save(r); err == nil {
						mu.Lock()
						saved[r.Id] = true
						mu.Unlock()
					}
					time.Sleep(25 * time.Millisecond)
				}
			}()
		}
	}
	time.Sleep(400 * time.Millisecond)
	// Terminate every other backend of the database, repeatedly for about a second (a node that is
	// mid-statement at one instant is idle at the next), so both nodes lose their connections more than once.
	var killed int
	for i := 0; i < 6; i++ {
		var n int
		if err := a.DB().NewQuery(`SELECT count(pg_terminate_backend(pid)) FROM pg_stat_activity WHERE datname = current_database() AND pid <> pg_backend_pid()`).Row(&n); err != nil {
			t.Logf("terminate backends: %v", err) // the interruption itself may close this connection
		}
		killed += n
		time.Sleep(150 * time.Millisecond)
	}
	wg.Wait()
	if killed == 0 {
		t.Fatal("the interruption terminated no backend")
	}
	mu.Lock()
	want := map[string]bool{}
	for id := range saved {
		want[id] = true
	}
	mu.Unlock()
	if len(want) < 20 {
		t.Fatalf("too few successful writes (%d) to judge the interruption", len(want))
	}
	got := awaitDeliveries(t, frames, want, 8*time.Second)
	// A write whose journal insert was interrupted is not in the journal (the journal is written after
	// the record commits): it is delivered on a best-effort path and recorded as a replay gap, so a
	// client that resumes from an older cursor is told to resynchronize. What must never happen is a
	// journaled row that is not delivered, or an unjournaled row without a recorded gap.
	var gaps int
	if err := a.DB().NewQuery("SELECT count(*) FROM public._realtime_replay_gaps WHERE collection_id = {:c}").Bind(map[string]any{"c": col.Id}).Row(&gaps); err != nil {
		t.Fatal(err)
	}
	var unjournaled, lost int
	for id := range want {
		if got[id] > 0 {
			continue
		}
		var journaled int
		if err := a.DB().NewQuery("SELECT count(*) FROM public._realtime_events WHERE record_id = {:r}").Bind(map[string]any{"r": id}).Row(&journaled); err != nil {
			t.Fatal(err)
		}
		if journaled > 0 {
			t.Fatalf("journaled record %s was never delivered after the database interruption (%d of %d delivered; %d backends terminated)", id, len(got), len(want), killed)
		}
		unjournaled++
		if gaps == 0 {
			lost++
		}
	}
	t.Logf("interruption: %d saved, %d delivered, %d unjournaled and undelivered (replay gap recorded: %v), %d backends terminated", len(want), len(got), unjournaled, gaps > 0, killed)
	if lost > 0 {
		t.Fatalf("%d record(s) were lost without a journal row or a recorded replay gap", lost)
	}
}

// A node that stops while its rows are still being released does not take them with it: the journal is
// the inventory and the surviving node delivers every committed row to its connected client.
func TestRealtime_NodeFailureLosesNoCommittedRow(t *testing.T) {
	nodes, muxes := ephemeralNodes(t)
	a, b := nodes[0], nodes[1]
	open := ""
	col := core.NewBaseCollection("frontier_nodefail")
	col.ListRule, col.ViewRule = &open, &open
	col.Fields.Add(&core.TextField{Name: "title"})
	if err := a.Save(col); err != nil {
		t.Fatal(err)
	}
	if err := b.ReloadCachedCollections(); err != nil {
		t.Fatal(err)
	}
	srvA := httptest.NewServer(muxes[0])
	defer srvA.Close()
	frames, stop := streamCollect(t, srvA.URL, []string{col.Id + "/*"})
	defer stop()
	c, err := b.FindCollectionByNameOrId(col.Id)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for w := 0; w < 3; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 15; i++ {
				r := core.NewRecord(c)
				r.Set("title", fmt.Sprintf("w%d-%d", w, i))
				if err := b.Save(r); err == nil {
					mu.Lock()
					want[r.Id] = true
					mu.Unlock()
				}
				time.Sleep(10 * time.Millisecond)
			}
		}()
	}
	wg.Wait()
	b.Cleanup() // the writer node goes away immediately after its last commit
	mu.Lock()
	snapshot := map[string]bool{}
	for id := range want {
		snapshot[id] = true
	}
	mu.Unlock()
	got := awaitDeliveries(t, frames, snapshot, 15*time.Second)
	for id := range snapshot {
		if got[id] != 1 {
			t.Fatalf("record %s of the failed node was delivered %d times by the surviving node", id, got[id])
		}
	}
}

// A batch whose records cannot be read (a database interruption) is retried, not skipped: the rows
// another node wrote while this node could not read are delivered once the reads work again, each
// exactly once, and nothing is recorded as a replay gap.
func TestRealtime_RecordReadFailureHoldsTheReleaseInsteadOfSkipping(t *testing.T) {
	nodes, muxes := ephemeralNodes(t)
	a, b := nodes[0], nodes[1]
	open := ""
	col := core.NewBaseCollection("frontier_readfail")
	col.ListRule, col.ViewRule = &open, &open
	col.Fields.Add(&core.TextField{Name: "title"})
	if err := a.Save(col); err != nil {
		t.Fatal(err)
	}
	if err := b.ReloadCachedCollections(); err != nil {
		t.Fatal(err)
	}
	srvA := httptest.NewServer(muxes[0])
	defer srvA.Close()
	frames, stop := streamCollect(t, srvA.URL, []string{col.Id + "/*"})
	defer stop()

	failUntil := time.Now().Add(2 * time.Second)
	apis.SetRealtimeFrontierReadFault(a, func() error {
		if time.Now().Before(failUntil) {
			return errors.New("injected: the database cannot be read")
		}
		return nil
	})
	defer apis.SetRealtimeFrontierReadFault(a, nil)
	c, err := b.FindCollectionByNameOrId(col.Id)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{}
	for i := 0; i < 20; i++ {
		r := core.NewRecord(c)
		r.Set("title", fmt.Sprintf("held-%d", i))
		if err := b.Save(r); err != nil {
			t.Fatal(err)
		}
		want[r.Id] = true
		time.Sleep(20 * time.Millisecond)
	}
	got := awaitDeliveries(t, frames, want, 15*time.Second)
	for id := range want {
		if got[id] != 1 {
			t.Fatalf("record %s was delivered %d times after the reads were interrupted", id, got[id])
		}
	}
	var gaps int
	if err := a.DB().NewQuery("SELECT count(*) FROM public._realtime_replay_gaps WHERE collection_id = {:c}").Bind(map[string]any{"c": col.Id}).Row(&gaps); err != nil {
		t.Fatal(err)
	}
	if gaps != 0 {
		t.Fatalf("a postponed release recorded %d replay gap(s)", gaps)
	}
}
