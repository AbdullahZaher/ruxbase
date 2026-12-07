package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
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
