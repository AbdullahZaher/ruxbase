package main

import (
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
)

// pgProxy forwards TCP to PostgreSQL. Modes: pass; blackhole (pause both directions without
// dropping bytes, like a partition that later heals); reset (close every connection and refuse new ones).
type pgProxy struct {
	target string
	mode   atomic.Value
	mu     sync.Mutex
	cond   *sync.Cond
	conns  map[net.Conn]struct{}
}

func runPGProxy(args []string) error {
	fs := flag.NewFlagSet("pgproxy", flag.ExitOnError)
	listen := fs.String("listen", "0.0.0.0:15432", "listen address")
	admin := fs.String("admin", "127.0.0.1:15433", "admin address")
	target := fs.String("target", "", "PostgreSQL host:port")
	_ = fs.Parse(args)
	if *target == "" {
		return fmt.Errorf("-target is required")
	}
	p := &pgProxy{target: *target, conns: map[net.Conn]struct{}{}}
	p.cond = sync.NewCond(&p.mu)
	p.mode.Store("pass")
	mux := http.NewServeMux()
	mux.HandleFunc("/mode", func(w http.ResponseWriter, r *http.Request) {
		m := r.URL.Query().Get("m")
		if m != "pass" && m != "blackhole" && m != "reset" {
			http.Error(w, "mode must be pass, blackhole or reset", 400)
			return
		}
		p.mu.Lock()
		p.mode.Store(m)
		if m == "reset" {
			for c := range p.conns {
				_ = c.Close()
			}
		}
		p.cond.Broadcast()
		p.mu.Unlock()
		log.Printf("mode %s", m)
		fmt.Fprintln(w, "ok")
	})
	go func() { log.Fatal(http.ListenAndServe(*admin, mux)) }()
	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		return err
	}
	log.Printf("faultlab pgproxy %s -> %s (admin %s)", *listen, *target, *admin)
	for {
		c, err := ln.Accept()
		if err != nil {
			return err
		}
		go p.serve(c)
	}
}

func (p *pgProxy) serve(client net.Conn) {
	if p.mode.Load() == "reset" {
		_ = client.Close()
		return
	}
	up, err := net.Dial("tcp", p.target)
	if err != nil {
		_ = client.Close()
		return
	}
	p.mu.Lock()
	p.conns[client], p.conns[up] = struct{}{}, struct{}{}
	p.mu.Unlock()
	done := func() {
		_ = client.Close()
		_ = up.Close()
		p.mu.Lock()
		delete(p.conns, client)
		delete(p.conns, up)
		p.mu.Unlock()
	}
	go func() { p.pipe(up, client); done() }()
	p.pipe(client, up)
	done()
}

func (p *pgProxy) pipe(dst, src net.Conn) {
	buf := make([]byte, 32<<10)
	for {
		n, err := src.Read(buf)
		if n > 0 {
			p.mu.Lock()
			for p.mode.Load() == "blackhole" {
				p.cond.Wait()
			}
			p.mu.Unlock()
			if _, werr := dst.Write(buf[:n]); werr != nil {
				return
			}
		}
		if err != nil {
			return
		}
	}
}
