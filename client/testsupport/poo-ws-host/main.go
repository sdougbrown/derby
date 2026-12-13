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
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/sdougbrown/poo/ui/viewhost"
	"github.com/sdougbrown/poo/wire"
	"github.com/sdougbrown/poo/wire/protocol"
)

const maxText = 16 << 20

type report struct {
	Accepted int                     `json:"accepted"`
	Refused  int                     `json:"refused"`
	Held     bool                    `json:"held"`
	Alive    map[int]*websocket.Conn `json:"-"`
	Attaches map[int][]int64         `json:"attaches"`
	Prompts  map[int]int             `json:"prompts"`
	Clients  map[int]json.RawMessage `json:"clients"`
}

type control struct {
	mu sync.Mutex
	report
	release    chan struct{}
	heldSignal chan struct{}
	armed      bool
}

func (c *control) serve(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/drop" {
		id, _ := strconv.Atoi(r.URL.Query().Get("id"))
		c.mu.Lock()
		conn := c.Alive[id]
		c.mu.Unlock()
		if conn == nil {
			http.NotFound(w, r)
			return
		}
		_ = conn.CloseNow()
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
	c.mu.Unlock()
	if held == nil {
		http.Error(w, "gate not armed", http.StatusConflict)
		return
	}
	select {
	case <-held:
		w.WriteHeader(http.StatusNoContent)
	case <-ctx.Done():
	case <-r.Context().Done():
	}
}

type frames struct {
	ctx     context.Context
	conn    *websocket.Conn
	observe func([]byte)
	in      bytes.Reader
	out     []byte
}

func (f *frames) Read(p []byte) (int, error) {
	if f.in.Len() == 0 {
		kind, text, err := f.conn.Read(f.ctx)
		if err != nil {
			return 0, io.EOF
		}
		if kind != websocket.MessageText || bytes.IndexByte(text, '\n') >= 0 {
			_ = f.conn.Close(websocket.StatusUnsupportedData, "expected one JSON-RPC line")
			return 0, io.EOF
		}
		f.observe(text)
		f.in.Reset(append(text, '\n'))
	}
	return f.in.Read(p)
}

func (f *frames) Write(p []byte) (int, error) {
	for offset := 0; offset < len(p); {
		line, rest, complete := bytes.Cut(p[offset:], []byte{'\n'})
		if len(f.out)+len(line) > maxText {
			return offset, errors.New("output frame too large")
		}
		f.out = append(f.out, line...)
		if !complete {
			break
		}
		if err := f.conn.Write(f.ctx, websocket.MessageText, f.out); err != nil {
			return offset, err
		}
		f.out = f.out[:0]
		offset = len(p) - len(rest)
	}
	return len(p), nil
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
	c := &control{report: report{Alive: make(map[int]*websocket.Conn), Attaches: make(map[int][]int64), Prompts: make(map[int]int), Clients: make(map[int]json.RawMessage)}}
	factory, closeModel, err := fixture(ctx, root, c)
	if err != nil {
		return err
	}
	defer closeModel()
	hub := wire.NewHub()
	defer hub.Close()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /status", c.serve)
	mux.HandleFunc("POST /hold", c.serve)
	mux.HandleFunc("GET /held", func(w http.ResponseWriter, r *http.Request) { c.awaitHeld(ctx, w, r) })
	mux.HandleFunc("POST /release", c.serve)
	mux.HandleFunc("POST /drop", c.serve)
	mux.HandleFunc("GET /ws", func(w http.ResponseWriter, r *http.Request) {
		if header != "" && r.Header.Get(header) != value {
			c.mu.Lock()
			c.Refused++
			c.mu.Unlock()
			http.Error(w, "test owner required", http.StatusForbidden)
			return
		}
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()
		conn.SetReadLimit(maxText)
		c.mu.Lock()
		c.Accepted++
		id := c.Accepted
		c.Alive[id] = conn
		c.mu.Unlock()
		defer func() { c.mu.Lock(); delete(c.Alive, id); c.mu.Unlock() }()
		f := &frames{ctx: ctx, conn: conn, observe: func(text []byte) { c.observe(id, text) }}
		_ = wire.Serve(wire.Options{In: f, Out: f, Factory: factory, Hub: hub, View: viewhost.New(viewhost.Options{}),
			Build: protocol.Build{Name: "poo-ws-host", Version: "0.0.1", PooVersion: "v0.27.0"}})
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
	require := flag.String("require-header", "", "require X-Test-Owner:<value> for upgrades")
	lifetime := flag.Duration("lifetime", time.Minute, "maximum host lifetime")
	flag.Parse()
	header, value, ok := strings.Cut(*require, ":")
	if *root == "" || *lifetime <= 0 || (*require != "" && (!ok || !strings.EqualFold(header, "X-Test-Owner") || value == "")) {
		flag.Usage()
		os.Exit(2)
	}
	ctx, cancel := context.WithTimeout(context.Background(), *lifetime)
	defer cancel()
	if err := run(ctx, *root, header, value); err != nil {
		log.Fatal(fmt.Errorf("test host: %w", err))
	}
}
