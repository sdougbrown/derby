//go:build derby_e2e

package main

import (
	"context"
	"encoding/json"
	"flag"
	"net/http"
	"net/netip"
	"strconv"
	"sync"
	"time"
)

const maxText = 16 << 20

type report struct {
	Accepted int                     `json:"accepted"`
	Refused  int                     `json:"refused"`
	Held     bool                    `json:"held"`
	Attaches map[int][]int64         `json:"attaches"`
	Prompts  map[int]int             `json:"prompts"`
	Clients  map[int]json.RawMessage `json:"clients"`
}

type control struct {
	mu sync.Mutex
	report
	alive      map[int]*socketTap
	release    chan struct{}
	heldSignal chan struct{}
	armed      bool
}

func (c *control) serve(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/drop" {
		id, _ := strconv.Atoi(r.URL.Query().Get("id"))
		c.mu.Lock()
		conn := c.alive[id]
		c.mu.Unlock()
		if conn == nil {
			http.NotFound(w, r)
			return
		}
		_ = conn.Close()
		w.WriteHeader(http.StatusNoContent)
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	switch r.URL.Path {
	case "/status":
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(c.report)
		return
	case "/hold":
		if c.release != nil {
			http.Error(w, "gate occupied", 409)
			return
		}
		c.release, c.heldSignal, c.armed = make(chan struct{}), make(chan struct{}), true
	case "/release":
		if !c.Held || c.release == nil {
			http.Error(w, "not held", 409)
			return
		}
		close(c.release)
		c.Held, c.release = false, nil
	default:
		http.NotFound(w, r)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (c *control) awaitHeld(ctx context.Context, w http.ResponseWriter, r *http.Request) {
	c.mu.Lock()
	held := c.heldSignal
	primary := c.alive[1]
	c.mu.Unlock()
	if held == nil || primary == nil {
		http.Error(w, "gate not armed or primary not connected", http.StatusConflict)
		return
	}
	select {
	case <-held:
	case <-ctx.Done():
		return
	case <-r.Context().Done():
		return
	}
	// Prove the primary answers a real poo ping before /drop can cut it off.
	select {
	case <-primary.pong:
		w.WriteHeader(http.StatusNoContent)
	case <-primary.done:
		http.Error(w, "primary disconnected before the pong barrier", http.StatusBadGateway)
	case <-ctx.Done():
	case <-r.Context().Done():
	}
}

func (c *control) observe(id int, text []byte) {
	var req struct {
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
	}
	if json.Unmarshal(text, &req) != nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	switch req.Method {
	case "poo/initialize":
		c.Clients[id] = req.Params
	case "session/attach":
		var p struct {
			After *int64 `json:"after_seq"`
		}
		if json.Unmarshal(req.Params, &p) == nil && p.After != nil {
			c.Attaches[id] = append(c.Attaches[id], *p.After)
		}
	case "run/prompt":
		c.Prompts[id]++
	}
}

func init() {
	serveFixtureFlags = func(fs *flag.FlagSet) func(context.Context, *serveOptions) (context.Context, func(), error) {
		testOwner := fs.String("loopback-test-owner", "", "test only: required X-Test-Owner header value")
		dir := fs.String("e2e-fixture-dir", "", "enable the integration fixture in this disposable directory")
		return func(ctx context.Context, opts *serveOptions) (context.Context, func(), error) {
			if *testOwner != "" {
				opts.owner = loopbackTestOwnerCheck{value: *testOwner}
			}
			if *dir == "" || opts.owner == nil {
				return ctx, func() {}, nil
			}
			ctx, cancel := context.WithTimeout(ctx, 8*time.Minute)
			c := &control{alive: make(map[int]*socketTap), report: report{Attaches: make(map[int][]int64), Prompts: make(map[int]int), Clients: make(map[int]json.RawMessage)}}
			path, closeModel, err := fixtureModel(ctx, *dir, c)
			if err != nil {
				cancel()
				return nil, nil, err
			}
			opts.addr = "127.0.0.1:0"
			// Short enough that a run sees server pings, long enough that a
			// pong delayed by a loaded host is not mistaken for a dead peer.
			opts.idleTimeout = 2 * time.Second
			opts.settingsPath = path
			opts.decorate = fixtureProfile
			opts.checkOwner = func(owner OwnerCheck) OwnerCheck { return observedOwner{OwnerCheck: owner, control: c} }
			opts.mount = func(mux *http.ServeMux, endpoint http.Handler, owner OwnerCheck) { c.mount(ctx, mux, endpoint, owner) }
			return ctx, func() { cancel(); closeModel() }, nil
		}
	}
}

type loopbackTestOwnerCheck struct{ value string }

func (a loopbackTestOwnerCheck) IsOwner(ctx context.Context, r *http.Request) bool {
	peer, err := netip.ParseAddrPort(r.RemoteAddr)
	values := r.Header.Values("X-Test-Owner")
	return ctx.Err() == nil && err == nil && peer.Addr().IsLoopback() && a.value != "" && len(values) == 1 && values[0] == a.value
}

type observedOwner struct {
	OwnerCheck
	control *control
}

func (o observedOwner) IsOwner(ctx context.Context, r *http.Request) bool {
	if o.OwnerCheck.IsOwner(ctx, r) {
		return true
	}
	o.control.mu.Lock()
	o.control.Refused++
	o.control.mu.Unlock()
	return false
}

func (c *control) mount(ctx context.Context, mux *http.ServeMux, endpoint http.Handler, owner OwnerCheck) {
	protect := func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if !owner.IsOwner(r.Context(), r) {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
			next(w, r)
		}
	}
	mux.HandleFunc("GET /status", protect(c.serve))
	mux.HandleFunc("POST /hold", protect(c.serve))
	mux.HandleFunc("GET /held", protect(func(w http.ResponseWriter, r *http.Request) { c.awaitHeld(ctx, w, r) }))
	mux.HandleFunc("POST /release", protect(c.serve))
	mux.HandleFunc("POST /drop", protect(c.serve))
	mux.HandleFunc("GET /ws", func(w http.ResponseWriter, r *http.Request) {
		u := &upgrade{ResponseWriter: w, control: c, done: make(chan struct{})}
		defer func() {
			close(u.done)
			if u.id != 0 {
				c.mu.Lock()
				delete(c.alive, u.id)
				c.mu.Unlock()
			}
		}()
		endpoint.ServeHTTP(u, r)
	})
}
