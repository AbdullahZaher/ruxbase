package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestFaultlabProxyPreservesAmbiguousMutation(t *testing.T) {
	for _, method := range []string{http.MethodPost, http.MethodPatch, http.MethodDelete, http.MethodGet} {
		for _, interrupted := range []bool{false, true} {
			name := method + "/explicit_502"
			if interrupted {
				name = method + "/interrupted"
			}
			t.Run(name, func(t *testing.T) {
				var calls atomic.Int32
				backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					_, _ = io.Copy(io.Discard, r.Body)
					calls.Add(1)
					if interrupted {
						// Request reached the backend, but no HTTP response was delivered.
						panic(http.ErrAbortHandler)
					}
					http.Error(w, "explicit upstream rejection", http.StatusBadGateway)
				}))
				defer backend.Close()
				var retries atomic.Int32
				other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					retries.Add(1)
					w.WriteHeader(http.StatusNoContent)
				}))
				defer other.Close()
				s := &lbServer{
					backends: []*lbBackend{
						{name: "other", addr: strings.TrimPrefix(other.URL, "http://")},
						{name: "test", addr: strings.TrimPrefix(backend.URL, "http://")},
					},
					client: backend.Client(), streams: map[uint64]*lbStream{}, logOut: io.Discard,
				}
				s.mode.Store("pass")
				proxy := httptest.NewServer(s)
				defer proxy.Close()
				path := "/api/collections/" + collection + "/records"
				if method != http.MethodPost {
					path += "/fixture"
				}
				req, err := http.NewRequest(method, proxy.URL+path, nil)
				if err != nil {
					t.Fatal(err)
				}
				resp, err := proxy.Client().Do(req)
				if resp != nil {
					defer resp.Body.Close()
				}
				if interrupted && method != http.MethodGet {
					if err == nil || resp != nil {
						t.Fatalf("ambiguous mutation became an HTTP response: %v, %v", resp, err)
					}
				} else if err != nil || resp == nil || resp.StatusCode != http.StatusBadGateway {
					t.Fatalf("expected unchanged HTTP 502: %v, %v", resp, err)
				}
				if calls.Load() != 1 || retries.Load() != 0 {
					t.Fatalf("request not forwarded exactly once: backend=%d retries=%d", calls.Load(), retries.Load())
				}
			})
		}
	}
}
