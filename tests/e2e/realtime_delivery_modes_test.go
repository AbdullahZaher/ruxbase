package e2e

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/core"
)

// Every permitted change is delivered exactly once to the clients of both
// nodes, and excluded records are never delivered, in both realtime sources.
func TestRealtimeDeliveryModes(t *testing.T) {
	t.Parallel()

	modes := map[string]func(t *testing.T) []*clusterNode{
		"hooks": func(t *testing.T) []*clusterNode { return newTestCluster(t, 2) },
		"replication": func(t *testing.T) []*clusterNode {
			nodes, _ := newReplicationCluster(t, 2)
			return nodes
		},
	}

	for mode, start := range modes {
		t.Run(mode, func(t *testing.T) {
			nodes := start(t)

			rule := "title != 'hidden'"
			collection := core.NewBaseCollection("delivery_modes")
			collection.ListRule, collection.ViewRule = &rule, &rule
			collection.Fields.Add(
				&core.TextField{Name: "title"},
				&core.SearchField{Name: "content", Fields: []string{"title"}, Language: "english"},
			)
			if err := nodes[0].app.Save(collection); err != nil {
				t.Fatal(err)
			}

			clients := make([]*sseClient, len(nodes))
			for i, node := range nodes {
				clients[i] = connectRealtime(t, node.srv.URL)
				subscribe(t, node, clients[i], "delivery_modes/*")
			}

			const total = 20
			expected := []string{}
			for i := range total {
				title := "visible"
				if i%4 == 0 {
					title = "hidden"
				}
				record := core.NewRecord(collection)
				record.Id = fmt.Sprintf("deliveryrec%04d", i)
				record.Set("title", title)
				writer := nodes[i%len(nodes)].app
				if err := writer.Save(record); err != nil {
					t.Fatal(err)
				}
				if title != "hidden" {
					record.Set("title", "visible again")
				}
				if err := writer.Save(record); err != nil {
					t.Fatal(err)
				}
				if title != "hidden" {
					for _, action := range []string{"create", "update"} {
						expected = append(expected, action+":"+record.Id)
					}
				}
			}

			assertDelivered := func(step string, expected []string) {
				t.Helper()
				slices.Sort(expected)
				for i, client := range clients {
					events := recordEvents(t, client, len(expected), 20*time.Second)
					// nothing else may follow
					events = append(events, recordEvents(t, client, 1, time.Second)...)
					slices.Sort(events)
					if !slices.Equal(events, expected) {
						t.Fatalf("%s, node %d: got %d events %v, expected %d %v", step, i, len(events), events, len(expected), expected)
					}
				}
			}
			assertDelivered("writes", expected)

			deleted := []string{}
			for i := range total {
				record, err := nodes[0].app.FindRecordById(collection, fmt.Sprintf("deliveryrec%04d", i))
				if err != nil {
					t.Fatal(err)
				}
				if record.GetString("title") != "hidden" {
					deleted = append(deleted, "delete:"+record.Id)
				}
				if err := nodes[i%len(nodes)].app.Delete(record); err != nil {
					t.Fatal(err)
				}
			}
			assertDelivered("deletes", deleted)
		})
	}
}
