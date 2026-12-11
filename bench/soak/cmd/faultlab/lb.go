package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type lbBackend struct {
	name      string
	addr      string
	cut       atomic.Bool  // the client-to-node link is partitioned
	downUntil atomic.Int64 // unix nanos: skip after a failed dial
}

type lbStream struct {
	backend int
	sse     bool
	cancel  context.CancelFunc
}

// lbArm kills a container when a matching request is routed to a backend (one shot).
type lbArm struct {
	match     string // substring of the request path
	method    string // empty: any method
	resume    bool   // only a realtime request that carries Last-Event-ID
	backend   int
	after     int // fire on the Nth matching request
	delay     time.Duration
	container string
	pre       string // URL requested when the arm fires, before the delay (for example to pause a node's database link)
	seen      atomic.Int32
	fired     atomic.Bool
}

type lbServer struct {
	backends []*lbBackend
	rr       atomic.Uint64
	mode     atomic.Value // pass | hold | blackhole
	client   *http.Client

	mu      sync.Mutex
	streams map[uint64]*lbStream
	nextID  uint64
	arms    []*lbArm
	logMu   sync.Mutex
	logOut  io.Writer
}

var errDial = errors.New("dial failed")

func (s *lbServer) logf(ev string, kv map[string]any) {
	if kv == nil {
		kv = map[string]any{}
	}
	kv["t"], kv["ev"] = time.Now().UTC().Format(time.RFC3339Nano), ev
	raw, _ := json.Marshal(kv)
	s.logMu.Lock()
	_, _ = s.logOut.Write(append(raw, '\n'))
	s.logMu.Unlock()
}

func runLB(args []string) error {
	fs := flag.NewFlagSet("lb", flag.ExitOnError)
	listen := fs.String("listen", "127.0.0.1:18090", "client listen address")
	admin := fs.String("admin", "127.0.0.1:18091", "admin listen address")
	backends := fs.String("backends", "", "name=host:port,...")
	logPath := fs.String("log", "", "JSON-lines event log (default stdout)")
	_ = fs.Parse(args)
	s := &lbServer{streams: map[uint64]*lbStream{}, logOut: os.Stdout}
	s.mode.Store("pass")
	if *logPath != "" {
		f, err := os.OpenFile(*logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			return err
		}
		s.logOut = f
	}
	for _, b := range strings.Split(*backends, ",") {
		name, addr, ok := strings.Cut(strings.TrimSpace(b), "=")
		if !ok || name == "" || addr == "" {
			return fmt.Errorf("invalid backend %q", b)
		}
		s.backends = append(s.backends, &lbBackend{name: name, addr: addr})
	}
	if len(s.backends) == 0 {
		return errors.New("no backends")
	}
	s.client = &http.Client{Transport: &http.Transport{
		DialContext:        (&net.Dialer{Timeout: time.Second}).DialContext,
		DisableKeepAlives:  true, // a killed node must never leave a reusable dead connection
		DisableCompression: true,
	}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

	adminMux := http.NewServeMux()
	adminMux.HandleFunc("/mode", func(w http.ResponseWriter, r *http.Request) {
		m := r.URL.Query().Get("m")
		if m != "pass" && m != "hold" && m != "blackhole" {
			http.Error(w, "mode must be pass, hold or blackhole", 400)
			return
		}
		s.mode.Store(m)
		if m == "blackhole" {
			s.cancelStreams(func(*lbStream) bool { return true })
		}
		s.logf("mode", map[string]any{"mode": m})
		fmt.Fprintln(w, "ok")
	})
	adminMux.HandleFunc("/cut", func(w http.ResponseWriter, r *http.Request) {
		i, _ := strconv.Atoi(r.URL.Query().Get("i"))
		if i < 0 || i >= len(s.backends) {
			http.Error(w, "bad backend", 400)
			return
		}
		on := r.URL.Query().Get("on") == "1"
		s.backends[i].cut.Store(on)
		if on {
			s.cancelStreams(func(st *lbStream) bool { return st.backend == i })
		}
		s.logf("cut", map[string]any{"backend": s.backends[i].name, "on": on})
		fmt.Fprintln(w, "ok")
	})
	adminMux.HandleFunc("/reset", func(w http.ResponseWriter, r *http.Request) {
		n := s.cancelStreams(func(st *lbStream) bool { return st.sse })
		s.logf("reset", map[string]any{"streams": n})
		fmt.Fprintln(w, n)
	})
	adminMux.HandleFunc("/arm", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		i, _ := strconv.Atoi(q.Get("backend"))
		after, _ := strconv.Atoi(q.Get("after"))
		delay, _ := time.ParseDuration(q.Get("delay"))
		if q.Get("match") == "" || q.Get("kill") == "" || i < 0 || i >= len(s.backends) || after < 1 {
			http.Error(w, "match, kill, backend and after>=1 are required", 400)
			return
		}
		s.mu.Lock()
		s.arms = append(s.arms, &lbArm{match: q.Get("match"), method: q.Get("method"), resume: q.Get("resume") == "1", backend: i, after: after, delay: delay, container: q.Get("kill"), pre: q.Get("pre")})
		s.mu.Unlock()
		s.logf("armed", map[string]any{"match": q.Get("match"), "resume": q.Get("resume") == "1", "backend": s.backends[i].name, "after": after, "delay": delay.String(), "kill": q.Get("kill")})
		fmt.Fprintln(w, "ok")
	})
	adminMux.HandleFunc("/state", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		n := len(s.streams)
		s.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"mode": s.mode.Load(), "streams": n})
	})
	go func() { log.Fatal(http.ListenAndServe(*admin, adminMux)) }()
	log.Printf("faultlab lb on %s (admin %s)", *listen, *admin)
	return (&http.Server{Addr: *listen, Handler: s, ReadHeaderTimeout: 10 * time.Second}).ListenAndServe()
}

func (s *lbServer) cancelStreams(match func(*lbStream) bool) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, st := range s.streams {
		if match(st) {
			st.cancel()
			n++
		}
	}
	return n
}

func (s *lbServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	// A partition delays traffic and heals later; a request that arrives during it waits (like TCP retransmission).
	for s.mode.Load() == "blackhole" {
		select {
		case <-r.Context().Done():
			return
		case <-time.After(20 * time.Millisecond):
		}
	}
	if path == "/api/realtime" && r.Method == http.MethodGet {
		for s.mode.Load() == "hold" {
			select {
			case <-r.Context().Done():
				return
			case <-time.After(20 * time.Millisecond):
			}
		}
	}
	if strings.HasPrefix(path, "/api/realtime/qualification/connections/") {
		s.observation(w, r)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, (8<<20)+1))
	if err != nil {
		http.Error(w, "bad request body", 400)
		return
	}
	if len(body) > 8<<20 {
		http.Error(w, "request body exceeds fault-lab limit", http.StatusRequestEntityTooLarge)
		return
	}
	start := int(s.rr.Add(1))
	for attempt := range s.backends {
		i := (start + attempt) % len(s.backends)
		b := s.backends[i]
		if b.cut.Load() || time.Now().UnixNano() < b.downUntil.Load() {
			continue
		}
		s.armCheck(r, i)
		if err := s.forward(w, r, i, body); errors.Is(err, errDial) {
			b.downUntil.Store(time.Now().Add(500 * time.Millisecond).UnixNano())
			s.logf("dialfail", map[string]any{"backend": b.name, "path": path})
			continue
		}
		return
	}
	http.Error(w, "no backend available", http.StatusBadGateway)
}

func (s *lbServer) armCheck(r *http.Request, backend int) {
	s.mu.Lock()
	arms := append([]*lbArm(nil), s.arms...)
	s.mu.Unlock()
	for _, a := range arms {
		if a.backend != backend || !strings.Contains(r.URL.Path, a.match) || (a.method != "" && a.method != r.Method) || (a.resume && r.Header.Get("Last-Event-ID") == "") {
			continue
		}
		if int(a.seen.Add(1)) >= a.after && a.fired.CompareAndSwap(false, true) {
			go func() {
				if a.pre != "" {
					if resp, err := s.client.Get(a.pre); err == nil {
						_ = resp.Body.Close()
					}
				}
				time.Sleep(a.delay)
				out, err := exec.Command("docker", "kill", a.container).CombinedOutput()
				s.logf("killed", map[string]any{"container": a.container, "match": a.match, "err": fmt.Sprint(err), "out": strings.TrimSpace(string(out))})
			}()
		}
	}
}

// observation asks every reachable node: only the node that owns the connection answers it.
func (s *lbServer) observation(w http.ResponseWriter, r *http.Request) {
	status, body := http.StatusNotFound, []byte(`{"message":"observation unavailable (the owning node is unreachable)"}`)
	for _, b := range s.backends {
		if b.cut.Load() {
			continue
		}
		req, _ := http.NewRequestWithContext(r.Context(), http.MethodGet, "http://"+b.addr+r.URL.RequestURI(), nil)
		req.Header.Set("Authorization", r.Header.Get("Authorization"))
		resp, err := s.client.Do(req)
		if err != nil {
			continue
		}
		raw, readErr := io.ReadAll(io.LimitReader(resp.Body, (16<<20)+1))
		_ = resp.Body.Close()
		if readErr != nil || len(raw) > 16<<20 {
			continue // incomplete observations cannot earn provenance credit
		}
		if resp.StatusCode == http.StatusOK {
			status, body = resp.StatusCode, raw
			break
		}
		if resp.StatusCode == http.StatusUnauthorized {
			status, body = resp.StatusCode, raw
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

func (s *lbServer) forward(w http.ResponseWriter, r *http.Request, i int, body []byte) error {
	b := s.backends[i]
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, r.Method, "http://"+b.addr+r.URL.RequestURI(), bytes.NewReader(body))
	if err != nil {
		http.Error(w, "bad request", 400)
		return nil
	}
	for k, vs := range r.Header {
		if k == "Connection" || k == "Keep-Alive" || k == "Transfer-Encoding" || k == "Upgrade" {
			continue
		}
		for _, v := range vs {
			req.Header.Add(k, v)
		}
	}
	req.Header.Set("X-Forwarded-For", "127.0.0.1")
	sse := r.URL.Path == "/api/realtime" && r.Method == http.MethodGet
	s.mu.Lock()
	s.nextID++
	id := s.nextID
	s.streams[id] = &lbStream{backend: i, sse: sse, cancel: cancel}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.streams, id)
		s.mu.Unlock()
	}()
	opened := time.Now()
	resp, err := s.client.Do(req)
	if err != nil {
		var op *net.OpError
		if errors.As(err, &op) && op.Op == "dial" {
			return errDial
		}
		if r.URL.Path == "/api/realtime" && r.Method == http.MethodPost {
			s.logf("bind", map[string]any{"backend": b.name, "err": err.Error(), "ms": time.Since(opened).Milliseconds()})
		}
		// A non-dial transport error on a synthetic CRUD mutation is not an
		// authoritative rejection: the backend may have committed before its
		// response was lost. Preserve the transport failure, rather than
		// manufacture a 502 that the ledger treats as a server rejection.
		// Actual upstream HTTP responses and definite dial failures are unchanged.
		prefix := "/api/collections/" + collection + "/records"
		if (r.URL.Path == prefix || strings.HasPrefix(r.URL.Path, prefix+"/")) &&
			(r.Method == http.MethodPost || r.Method == http.MethodPatch || r.Method == http.MethodDelete) {
			s.logf("upstream_mutation_interrupted", map[string]any{"backend": b.name})
			panic(http.ErrAbortHandler)
		}
		http.Error(w, "upstream error", http.StatusBadGateway)
		return nil
	}
	defer resp.Body.Close()
	resume := r.Header.Get("Last-Event-ID") != ""
	if r.URL.Path == "/api/realtime" && r.Method == http.MethodPost {
		defer func() {
			s.logf("bind", map[string]any{"backend": b.name, "status": resp.StatusCode, "ms": time.Since(opened).Milliseconds()})
		}()
	}
	if sse {
		s.logf("open", map[string]any{"backend": b.name, "resume": resume})
	}
	for k, vs := range resp.Header {
		for _, v := range vs {
			w.Header().Add(k, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	fl, _ := w.(http.Flusher)
	buf := make([]byte, 16<<10)
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				break
			}
			if fl != nil {
				fl.Flush()
			}
		}
		if rerr != nil {
			if !errors.Is(rerr, io.EOF) {
				// Headers may already be committed. Returning normally would
				// turn a truncated chunked body into a successful EOF, hiding
				// a transport interruption (including on binary downloads).
				s.logf("upstream_read_interrupted", map[string]any{"backend": b.name, "sse": sse})
				panic(http.ErrAbortHandler)
			}
			break
		}
	}
	if sse {
		s.logf("close", map[string]any{"backend": b.name, "resume": resume, "ms": time.Since(opened).Milliseconds()})
	}
	return nil
}
