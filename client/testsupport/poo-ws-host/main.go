package main

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/sdougbrown/poo/ui/viewhost"
	"github.com/sdougbrown/poo/wire"
	"github.com/sdougbrown/poo/wire/protocol"
	"github.com/sdougbrown/poo/wire/websocket"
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

func run(ctx context.Context, root, header, value string) error {
	c := &control{alive: make(map[int]*socketTap), report: report{Attaches: make(map[int][]int64), Prompts: make(map[int]int), Clients: make(map[int]json.RawMessage)}}
	factory, closeModel, err := fixture(ctx, root, c)
	if err != nil {
		return err
	}
	defer closeModel()
	hub := wire.NewHub()
	defer hub.Close()
	token := rand.Text()
	endpoint, err := websocket.New(ctx, websocket.Options{
		Wire: wire.Options{Factory: factory, Hub: hub, View: viewhost.New(viewhost.Options{}),
			Build: protocol.Build{Name: "poo-ws-host", Version: "0.0.1", PooVersion: "v0.27.1"}},
		Authenticator: func(ctx context.Context, scheme string, credentials json.RawMessage) bool {
			var supplied string
			return ctx.Err() == nil && scheme == "token" && json.Unmarshal(credentials, &supplied) == nil &&
				subtle.ConstantTimeCompare([]byte(token), []byte(supplied)) == 1
		},
		IdleTimeout: 500 * time.Millisecond,
		ReadLimit:   maxText,
	})
	if err != nil {
		return err
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /status", c.serve)
	mux.HandleFunc("POST /hold", c.serve)
	mux.HandleFunc("GET /held", func(w http.ResponseWriter, r *http.Request) { c.awaitHeld(ctx, w, r) })
	mux.HandleFunc("POST /release", c.serve)
	mux.HandleFunc("POST /drop", c.serve)
	mux.HandleFunc("GET /ws", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(header) != value {
			c.mu.Lock()
			c.Refused++
			c.mu.Unlock()
			http.Error(w, "test owner required", http.StatusForbidden)
			return
		}
		// derbyd would bridge a successful tailnet WhoIs this way until poo
		// grows a request authenticator. Never forward a caller-supplied token.
		r.Header.Set("Authorization", "Bearer "+token)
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
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer ln.Close()
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	stop := context.AfterFunc(ctx, func() { _ = srv.Close() })
	defer stop()
	if _, err := fmt.Println(ln.Addr().String()); err != nil {
		return err
	}
	err = srv.Serve(ln)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func main() {
	root := flag.String("root", "", "disposable directory for the SQLite store and fixture")
	require := flag.String("require-header", "X-Test-Owner:fixture", "require X-Test-Owner:<value> for upgrades")
	lifetime := flag.Duration("lifetime", time.Minute, "maximum host lifetime")
	flag.Parse()
	header, value, ok := strings.Cut(*require, ":")
	if *root == "" || *lifetime <= 0 || !ok || !strings.EqualFold(header, "X-Test-Owner") || value == "" {
		flag.Usage()
		os.Exit(2)
	}
	ctx, cancel := context.WithTimeout(context.Background(), *lifetime)
	defer cancel()
	if err := run(ctx, *root, header, value); err != nil {
		log.Fatal(fmt.Errorf("test host: %w", err))
	}
}
