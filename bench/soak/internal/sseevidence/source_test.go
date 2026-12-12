package sseevidence

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestObservationRejectsWrongIdentityOrVersion(t *testing.T) {
	for _, tc := range []struct {
		id      string
		version int
		valid   bool
	}{
		{"expected", 1, true},
		{"other", 1, false},
		{"expected", 0, false},
		{"expected", 2, false},
	} {
		t.Run(fmt.Sprintf("%s-%d", tc.id, tc.version), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = fmt.Fprintf(w, `{"clientId":%q,"version":%d,"closed":true}`, tc.id, tc.version)
			}))
			defer server.Close()
			source := &Source{baseURL: server.URL, superToken: func() string { return "fixture" }, client: server.Client()}
			obs, err := source.fetchObservation(context.Background(), "expected")
			if (err == nil) != tc.valid || (tc.valid && !obs.Closed) {
				t.Fatalf("unexpected observation result: %+v, %v", obs, err)
			}
		})
	}
}

func TestObservationDoesNotFollowRedirect(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirected" {
			t.Error("observation request followed a redirect")
			_, _ = fmt.Fprint(w, `{"clientId":"expected","version":1,"closed":true}`)
			return
		}
		http.Redirect(w, r, "/redirected", http.StatusFound)
	}))
	defer server.Close()
	source := &Source{baseURL: server.URL, superToken: func() string { return "fixture" }, client: server.Client()}
	if _, err := source.fetchObservation(context.Background(), "expected"); err == nil {
		t.Fatal("redirected observation accepted")
	}
}
