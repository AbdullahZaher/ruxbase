package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/bench/soak/internal/journeys"
)

func TestFaultlabRejectsUnadjudicatedDuplicate(t *testing.T) {
	if got := subscriberIntegrityFailures(subReport{Subscriber: 1}); len(got) != 0 {
		t.Fatalf("clean subscriber rejected: %v", got)
	}
	got := subscriberIntegrityFailures(subReport{Subscriber: 1, DuplicateDeliveries: 2})
	if len(got) != 1 || !strings.Contains(got[0], "unadjudicated duplicate") {
		t.Fatalf("duplicate deliveries must withhold a clean verdict: %v", got)
	}
}

func TestFaultlabSSERequiresCompleteFrameAndAcknowledgedBind(t *testing.T) {
	for _, status := range []int{http.StatusNoContent, http.StatusUnauthorized} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPost {
					w.WriteHeader(status)
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = fmt.Fprint(w, "event: PB_CONNECT\ndata: {\"clientId\":\"fixture\"}\n\nid: complete\nevent: items\ndata: {\"action\":\"create\"}\n\nid: partial\nevent: items\ndata: {\"action\":\"create\"}\n")
				w.(http.Flusher).Flush()
				<-r.Context().Done()
			}))
			defer server.Close()
			var out bytes.Buffer
			err := runSSEProbe([]string{"-base", server.URL, "-collection", "items", "-for", "1s"}, &out)
			if status == http.StatusNoContent {
				if err != nil || !strings.Contains(out.String(), `"id":"complete"`) || !strings.Contains(out.String(), `"bind":204`) {
					t.Fatalf("complete stream with acknowledged bind rejected: %v, %s", err, out.String())
				}
			} else if err == nil || strings.Contains(out.String(), `"bind":204`) {
				t.Fatalf("failed bind earned probe credit: %v, %s", err, out.String())
			}
			if strings.Contains(out.String(), `"id":"partial"`) {
				t.Fatal("unterminated SSE frame was recorded")
			}
		})
	}
}

func TestFaultlabProxyPreservesInterruptedResponse(t *testing.T) {
	for _, truncated := range []bool{false, true} {
		t.Run(fmt.Sprint(truncated), func(t *testing.T) {
			backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.WriteString(w, "prefix")
				w.(http.Flusher).Flush()
				if truncated {
					panic(http.ErrAbortHandler)
				}
				_, _ = io.WriteString(w, "suffix")
			}))
			defer backend.Close()
			s := &lbServer{
				backends: []*lbBackend{{name: "test", addr: strings.TrimPrefix(backend.URL, "http://")}},
				client:   backend.Client(), streams: map[uint64]*lbStream{}, logOut: io.Discard,
			}
			s.mode.Store("pass")
			proxy := httptest.NewServer(s)
			defer proxy.Close()
			resp, err := proxy.Client().Get(proxy.URL + "/api/files/test")
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			body, readErr := io.ReadAll(resp.Body)
			if truncated {
				if readErr == nil || string(body) != "prefix" {
					t.Fatalf("interrupted upstream became a clean response: %q, %v", body, readErr)
				}
			} else if readErr != nil || string(body) != "prefixsuffix" {
				t.Fatalf("complete response changed: %q, %v", body, readErr)
			}
		})
	}
}

func TestFaultlabReadStreamJoinsCanceledBind(t *testing.T) {
	started := make(chan struct{})
	stopped := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Drain the request so net/http can observe the canceled connection.
		_, _ = io.Copy(io.Discard, r.Body)
		close(started)
		<-r.Context().Done()
		close(stopped)
	}))
	defer server.Close()
	d := &drive{cfg: driveCfg{base: server.URL}, client: server.Client()}
	s := &driveSub{}
	reader, writer := io.Pipe()
	defer reader.Close()
	defer writer.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	finished := make(chan struct{})
	go func() {
		d.readStream(ctx, cancel, s, reader, false)
		close(finished)
	}()
	if _, err := io.WriteString(writer, "event: PB_CONNECT\ndata: {\"clientId\":\"fixture\"}\n\n"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("bind did not start")
	}
	_ = writer.Close()
	select {
	case <-finished:
	case <-time.After(3 * time.Second):
		t.Fatal("stream did not join canceled bind")
	}
	select {
	case <-stopped:
	case <-time.After(3 * time.Second):
		t.Fatal("old subscription request was not canceled")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.bindAcks) != 0 || s.cursor != "" {
		t.Fatal("canceled binding modified the successor state")
	}
}

func TestFaultlabInvalidFrameCannotAdvanceCursor(t *testing.T) {
	for _, tc := range []struct {
		name, topic, cursor, payload string
	}{
		{"bad JSON", collection, "client_j.row", "{"},
		{"wrong topic", "other", "client_j.row", `{"action":"create","record":{"id":"r","tenant_id":"t","seq":1}}`},
		{"missing cursor", collection, "", `{"action":"create","record":{"id":"r","tenant_id":"t","seq":1}}`},
		{"missing tenant", collection, "client_j.row", `{"action":"create","record":{"id":"r","seq":1}}`},
		{"wrong tenant", collection, "client_j.row", `{"action":"create","record":{"id":"r","tenant_id":"other","seq":1}}`},
		{"bad action", collection, "client_j.row", `{"action":"other","record":{"id":"r","tenant_id":"t","seq":1}}`},
		{"missing state", collection, "client_j.row", `{"action":"update","record":{"id":"r","tenant_id":"t"}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusNoContent)
			}))
			defer server.Close()
			d := &drive{cfg: driveCfg{base: server.URL}, client: server.Client()}
			s := &driveSub{user: journeys.SyntheticUser{TenantID: "t"}, cursor: "prior_j.anchor",
				state: map[string]float64{}, tomb: map[string]bool{}, frames: map[string]int{}}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			stream := fmt.Sprintf("event: PB_CONNECT\ndata: {\"clientId\":\"fixture\"}\n\nid: %s\nevent: %s\ndata: %s\n\n", tc.cursor, tc.topic, tc.payload)
			d.readStream(ctx, cancel, s, strings.NewReader(stream), false)
			if s.cursor != "prior_j.anchor" || len(s.frames) != 0 || len(s.state) != 0 || s.malformed+int(s.isolation.Load()) != 1 {
				t.Fatal("invalid frame advanced state or escaped failure accounting")
			}
		})
	}
}

func TestFaultlabBindCommitsOnlyAcknowledgedFrames(t *testing.T) {
	for _, status := range []int{http.StatusNoContent, http.StatusBadGateway} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				w.WriteHeader(status)
			}))
			defer server.Close()
			d := &drive{cfg: driveCfg{base: server.URL}, client: server.Client()}
			s := &driveSub{user: journeys.SyntheticUser{TenantID: "t"}, cursor: "prior_j.anchor", state: map[string]float64{"deleted": 1}, tomb: map[string]bool{}, frames: map[string]int{}}
			cs := &connState{connection: 1}
			for _, item := range []struct{ cursor, body string }{
				{"client_j.create", `{"action":"create","record":{"id":"new","tenant_id":"t","seq":1}}`},
				{"client_j.update", `{"action":"update","record":{"id":"new","tenant_id":"t","seq":2}}`},
				{"client_j.delete", `{"action":"delete","record":{"id":"deleted","tenant_id":"t"}}`},
			} {
				cs.mu.Lock()
				ok := d.applyFrame(s, collection, item.cursor, item.body, cs)
				cs.pending = item.cursor
				cs.mu.Unlock()
				if !ok {
					t.Fatal("valid frame rejected")
				}
			}
			if len(s.state) != 1 || s.state["deleted"] != 1 || len(s.tomb) != 0 || s.cursor != "prior_j.anchor" || s.hasAcknowledgedReceipt("create") {
				t.Fatal("provisional frames changed confirmed state")
			}
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			d.bind(ctx, cancel, s, cs, "client", false)
			if requests.Load() != 1 || len(s.frames) != 3 || s.receiptCount != 3 {
				t.Fatal("ambiguous bind was retried or raw evidence was lost")
			}
			for _, receipts := range s.receipts {
				if len(receipts) != 1 || receipts[0].Applied != (status == http.StatusNoContent) {
					t.Fatal("receipt application evidence differs from actual bind result")
				}
			}
			if status == http.StatusNoContent {
				if !cs.bound || s.cursor != "client_j.delete" || s.state["new"] != 2 || len(s.state) != 1 || !s.tomb["deleted"] || !s.hasAcknowledgedReceipt("create") || len(cs.staged) != 0 {
					t.Fatal("acknowledged bind did not commit the staged mutations and cursor")
				}
			} else if cs.bound || s.cursor != "prior_j.anchor" || s.state["deleted"] != 1 || len(s.state) != 1 || len(s.tomb) != 0 || s.hasAcknowledgedReceipt("create") {
				t.Fatal("failed bind earned state or delivery credit")
			}
		})
	}
}

func TestFaultlabReceiptMismatchClassification(t *testing.T) {
	row := jrow{tenant: "t", record: "r", op: "create"}
	receipt := frameReceipt{RecordID: "r", Action: "create", Topic: collection}
	for _, tc := range []struct {
		name   string
		row    jrow
		known  bool
		tenant string
		frame  frameReceipt
	}{
		{"", row, true, "t", receipt},
		{"journal_row_missing", row, false, "t", receipt},
		{"journal_tenant_unknown", jrow{record: "r", op: "create"}, true, "t", receipt},
		{"journal_tenant_mismatch", row, true, "other", receipt},
		{"record_mismatch", jrow{tenant: "t", record: "other", op: "create"}, true, "t", receipt},
		{"action_mismatch", jrow{tenant: "t", record: "r", op: "update"}, true, "t", receipt},
		{"topic_mismatch", row, true, "t", frameReceipt{RecordID: "r", Action: "create", Topic: "other"}},
	} {
		if got := receiptMismatch(tc.row, tc.known, tc.tenant, tc.frame); got != tc.name {
			t.Fatalf("mismatch reason %q, want %q", got, tc.name)
		}
	}
	if len(subscriberIntegrityFailures(subReport{ReceiptMismatches: 1})) == 0 {
		t.Fatal("unresolved receipt mismatch accepted")
	}
}

func TestFaultlabAttemptHistoryRetainsFailedConnects(t *testing.T) {
	s := &driveSub{cursor: "123_j.rt.anchor"}
	for i, status := range []int{http.StatusOK, http.StatusServiceUnavailable, http.StatusOK} {
		s.mu.Lock()
		ok := s.beginAttemptLocked(s.cursor)
		s.mu.Unlock()
		if !ok {
			t.Fatal("bounded fixture rejected")
		}
		connection := int64(0)
		if status == http.StatusOK {
			connection = int64(i + 1)
		}
		s.finishAttempt(status, connection, false)
	}
	if len(s.attempts) != 3 || s.attempts[1].HTTPStatus != http.StatusServiceUnavailable ||
		!s.attempts[1].Finished || s.attempts[1].Connection != 0 || s.attempts[2].Number != 3 {
		t.Fatalf("intervening failure was lost: %+v", s.attempts)
	}
	s.attempts = make([]driveAttempt, maxDriveAttempts)
	if s.beginAttemptLocked(s.cursor) || !s.attemptOverflow {
		t.Fatal("attempt cap did not fail closed")
	}
}

func TestFaultlabBaselineRejectsInvalidInventory(t *testing.T) {
	for _, body := range []string{
		`{}`,
		`{"items":[{"id":"b","tenant_id":"t"}]}`,
		`{"items":[{"id":"a","tenant_id":"t","seq":1}]}`,
		`{"items":[{"id":"b","tenant_id":"other","seq":1}]}`,
		`{"items":[{"id":"b","tenant_id":"t","seq":1},{"id":"b","tenant_id":"t","seq":2}]}`,
	} {
		if _, err := validatedBaselinePage([]byte(body), "a", "t", 2); err == nil {
			t.Fatalf("invalid baseline accepted: %s", body)
		}
	}
	if items, err := validatedBaselinePage([]byte(`{"items":[{"id":"b","tenant_id":"t","seq":2}]}`), "a", "t", 2); err != nil || len(items) != 1 || *items[0].Seq != 2 {
		t.Fatalf("valid baseline rejected: %+v %v", items, err)
	}
}

func TestFaultlabUnbackedMarkerSurvivesLaterReceipt(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	d := &drive{cfg: driveCfg{base: server.URL}, client: server.Client()}
	s := &driveSub{user: journeys.SyntheticUser{TenantID: "t"}, state: map[string]float64{}, tomb: map[string]bool{}, frames: map[string]int{}}
	cs := &connState{connection: 1}
	const marker = "123_j.missing.gap"
	if !d.applyFrame(s, collection, marker, `{"action":"create","record":{"id":"r","tenant_id":"t","seq":1}}`, cs) ||
		!d.applyFrame(s, collection, "124_j.rt.next", `{"action":"update","record":{"id":"r","tenant_id":"t","seq":2}}`, cs) {
		t.Fatal("valid fixture rejected")
	}
	if cs.marker != marker || len(s.receipts["missing.gap"]) != 1 || s.receipts["missing.gap"][0].Applied {
		t.Fatal("capture failure erased or prematurely committed")
	}
	cs.pending = cs.marker
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	d.bind(ctx, cancel, s, cs, "client", false)
	if s.cursor != marker || ctx.Err() == nil || !s.receipts["missing.gap"][0].Applied || s.state["r"] != 2 {
		t.Fatal("bound capture failure did not retain marker and force reconnect")
	}
}
