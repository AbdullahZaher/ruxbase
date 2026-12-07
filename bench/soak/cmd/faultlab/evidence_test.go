package main

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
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
