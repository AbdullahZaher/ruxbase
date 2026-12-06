package e2e_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/core"
)

type streamedFrame struct{ id, event, data string }

// streamUntil opens an SSE connection, subscribes, and reads frames until done
// reports true for the frames received so far (or the deadline passes). It
// returns the data frames the client fully parsed; the connection is then closed.
func streamUntil(t *testing.T, base, lastEventID string, subs []string, deadline time.Duration, done func([]streamedFrame) bool) []streamedFrame {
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
	for n, app := range []core.App{a, b} {
		c, err := app.FindCollectionByNameOrId(col.Id)
		if err != nil {
			t.Fatal(err)
		}
		for w := 0; w < writersPerNode; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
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
	f1 := streamUntil(t, srvA.URL, "", topics, 20*time.Second, func(fr []streamedFrame) bool { return len(fr) >= total/4 })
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
