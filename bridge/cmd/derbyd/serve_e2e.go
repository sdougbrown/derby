//go:build derby_e2e

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/config"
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
	serveFixtureFlags = func(fs *flag.FlagSet, cfg config.Config) func(context.Context, *serveOptions, *tailnetConfig) (context.Context, func(), error) {
		testOwner := fs.String("loopback-test-owner", "", "test only: required X-Test-Owner header value")
		dir := fs.String("e2e-fixture-dir", "", "enable the integration fixture in this disposable directory")
		live := fs.Bool("e2e-live-tailnet", false, "test only: enroll an ephemeral node")
		logout := fs.Bool("e2e-logout-on-close", false, "test only: remove the ephemeral node at shutdown")
		return func(ctx context.Context, opts *serveOptions, node *tailnetConfig) (context.Context, func(), error) {
			if *live {
				if os.Getenv("DERBY_LIVE_TAILNET") != "1" || *testOwner != "" || *dir == "" {
					return nil, nil, fmt.Errorf("live fixture requires DERBY_LIVE_TAILNET=1 and cannot use loopback auth")
				}
				node.ephemeral, node.logoutOnClose = true, *logout
			}
			if *testOwner != "" {
				addr := cfg.Network.BindAddr
				if *dir != "" {
					addr = "127.0.0.1:0"
				}
				opts.listen = func(context.Context) (ingress, error) {
					return loopbackIngress(addr, loopbackTestOwnerCheck{value: *testOwner})
				}
			}
			if *dir == "" || (*testOwner == "" && !*live) {
				return ctx, func() {}, nil
			}
			ctx, cancel := context.WithTimeout(ctx, 8*time.Minute)
			if *live {
				// The web harness supplies its own scripted model and session store.
				settings := opts.settingsPath
				closeModel := func() {}
				if os.Getenv("DERBY_LIVE_TAILNET_WEB") != "1" || settings == "" {
					path, close, err := liveFixtureModel(*dir)
					if err != nil {
						cancel()
						return nil, nil, err
					}
					settings, closeModel = path, close
				}
				stopServer, err := startExternalPooServer(ctx, *dir, settings, filepath.Join(*dir, "p.sock"))
				if err != nil {
					closeModel()
					cancel()
					return nil, nil, err
				}
				return ctx, func() { cancel(); stopServer(); closeModel() }, nil
			}
			c := &control{alive: make(map[int]*socketTap), report: report{Attaches: make(map[int][]int64), Prompts: make(map[int]int), Clients: make(map[int]json.RawMessage)}}
			path, closeModel, err := fixtureModel(ctx, *dir, c)
			if err != nil {
				cancel()
				return nil, nil, err
			}
			stopServer, err := startExternalPooServer(ctx, *dir, path, filepath.Join(*dir, "p.sock"))
			if err != nil {
				closeModel()
				cancel()
				return nil, nil, err
			}
			opts.settingsPath = path
			// Short enough that a run sees server pings, long enough that a
			// pong delayed by a loaded host is not mistaken for a dead peer.
			opts.idleTimeout = 2 * time.Second
			opts.checkOwner = func(owner OwnerCheck) OwnerCheck { return observedOwner{OwnerCheck: owner, control: c} }
			opts.mount = func(mux *http.ServeMux, endpoint http.Handler, owner OwnerCheck) { c.mount(ctx, mux, endpoint, owner) }
			return ctx, func() { cancel(); stopServer(); closeModel() }, nil
		}
	}
}

type loopbackTestOwnerCheck struct{ value string }

func loopbackIngress(addr string, owner OwnerCheck) (ingress, error) {
	peer, err := netip.ParseAddrPort(addr)
	if err != nil || !peer.Addr().Is4() || !peer.Addr().IsLoopback() {
		return ingress{}, fmt.Errorf("test fixture requires an IPv4 loopback listen address")
	}
	ln, err := net.Listen("tcp4", addr)
	if err != nil {
		return ingress{}, err
	}
	return ingress{Listener: ln, owner: owner, url: ln.Addr().String(), closeNode: func() error { return nil }}, nil
}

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

func (c *control) mount(ctx context.Context, mux *http.ServeMux, endpoint http.Handler, _ OwnerCheck) {
	mux.HandleFunc("GET /status", c.serve)
	mux.HandleFunc("POST /hold", c.serve)
	mux.HandleFunc("GET /held", func(w http.ResponseWriter, r *http.Request) { c.awaitHeld(ctx, w, r) })
	mux.HandleFunc("POST /release", c.serve)
	mux.HandleFunc("POST /drop", c.serve)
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

func liveFixtureModel(dir string) (string, func(), error) {
	path := filepath.Join(dir, "live-poo.json")
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		return "", nil, os.ErrExist
	}
	model := newScriptedModel(scriptedAnswer{Text: "tailnet turn complete"})
	if err := scriptedModelSettings(path, model.URL(), filepath.Join(dir, "poo"), false, ""); err != nil {
		model.Close()
		return "", nil, err
	}
	return path, model.Close, nil
}

func fixtureModel(ctx context.Context, dir string, c *control) (string, func(), error) {
	model := newScriptedModel(
		scriptedAnswer{ToolCalls: []scriptedToolCall{{Name: "write", Arguments: map[string]any{"path": "mark.txt", "content": "marked"}}}},
		scriptedAnswer{Text: "permission turn complete"},
		scriptedAnswer{Text: "held turn complete"},
	)
	target, err := url.Parse(model.URL())
	if err != nil {
		model.Close()
		return "", nil, err
	}
	proxy := httputil.NewSingleHostReverseProxy(target)
	gate := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c.mu.Lock()
		var release chan struct{}
		if c.armed {
			c.Held, c.armed = true, false
			release = c.release
			close(c.heldSignal)
		}
		c.mu.Unlock()
		if release != nil {
			select {
			case <-release:
			case <-ctx.Done():
				return
			case <-r.Context().Done():
				return
			}
		}
		// The proxy can flush SSE while its transport is still reading the POST
		// body. Keep the HTTP/1 server from draining and closing it on that flush.
		if err := http.NewResponseController(w).EnableFullDuplex(); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		proxy.ServeHTTP(w, r)
	}))
	closeModel := func() { gate.Close(); model.Close() }
	path := filepath.Join(dir, "e2e-poo.json")
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		closeModel()
		return "", nil, os.ErrExist
	}
	imageInput := os.Getenv("DERBY_E2E_IMAGE_INPUT") == "1"
	if err := scriptedModelSettings(path, gate.URL, filepath.Join(dir, "poo"), imageInput, "fixture"); err != nil {
		closeModel()
		return "", nil, err
	}
	return path, closeModel, nil
}

func startExternalPooServer(ctx context.Context, dir, settings, socket string) (func(), error) {
	binary, err := e2ePooBinary()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(binary, "server", "--listen", socket, "--settings", settings)
	cmd.Dir = dir
	cmd.Env = os.Environ()
	configureExternalPooProcess(cmd)
	stderr := &syncBuffer{}
	cmd.Stdout = io.Discard
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	var once sync.Once
	stop := func() {
		once.Do(func() {
			_ = cmd.Process.Signal(os.Interrupt)
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				_ = cmd.Process.Kill()
				<-done
			}
		})
	}
	deadline := time.Now().Add(20 * time.Second)
	for {
		if _, err := pooServerInfo(ctx, socket, "e2e-fixture"); err == nil {
			previous, had := os.LookupEnv("POO_SERVER")
			if err := os.Setenv("POO_SERVER", socket); err != nil {
				stop()
				return nil, err
			}
			return func() {
				stop()
				if had {
					_ = os.Setenv("POO_SERVER", previous)
				} else {
					_ = os.Unsetenv("POO_SERVER")
				}
			}, nil
		}
		select {
		case err := <-done:
			return nil, fmt.Errorf("e2e poo server exited before listening: %v: %s", err, stderr.String())
		default:
		}
		if time.Now().After(deadline) {
			stop()
			return nil, fmt.Errorf("e2e poo server did not listen on %s: %s", socket, stderr.String())
		}
		select {
		case <-ctx.Done():
			stop()
			return nil, ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}
