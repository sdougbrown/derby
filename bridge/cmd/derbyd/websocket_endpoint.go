package main

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

const wsAuthTimeout = 5 * time.Second

type proxyConnections struct {
	ctx    context.Context
	cancel context.CancelFunc
	mu     sync.Mutex
	closed bool
	active sync.WaitGroup
}

func newProxyConnections() *proxyConnections {
	ctx, cancel := context.WithCancel(context.Background())
	return &proxyConnections{ctx: ctx, cancel: cancel}
}

func (c *proxyConnections) begin() (context.Context, func(), bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil, nil, false
	}
	c.active.Add(1)
	return c.ctx, c.active.Done, true
}

func (c *proxyConnections) Close() error {
	c.mu.Lock()
	c.closed = true
	c.mu.Unlock()
	c.cancel()
	return nil
}

func (c *proxyConnections) Wait(ctx context.Context) error {
	done := make(chan struct{})
	go func() {
		c.active.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

type wsEndpoint struct {
	proxy       *proxy
	owner       OwnerCheck
	connections *proxyConnections
}

func newWebSocketEndpoint(p *proxy, owner OwnerCheck, connections *proxyConnections) http.Handler {
	return &wsEndpoint{proxy: p, owner: owner, connections: connections}
}

func (e *wsEndpoint) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ctx := e.connections.ctx
	if ctx.Err() != nil {
		http.Error(w, "the endpoint is shutting down", http.StatusServiceUnavailable)
		return
	}
	ok := e.authorize(ctx, r)
	if ctx.Err() != nil {
		http.Error(w, "the endpoint is shutting down", http.StatusServiceUnavailable)
		return
	}
	if !ok {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_ = json.NewEncoder(w).Encode(struct {
			JSONRPC string          `json:"jsonrpc"`
			ID      json.RawMessage `json:"id,omitempty"`
			Error   *rpcError       `json:"error,omitempty"`
		}{
			JSONRPC: "2.0",
			ID:      json.RawMessage("null"),
			Error:   rpcErrorf(codeServerError, "unauthenticated", "authentication required"),
		})
		return
	}
	c, err := websocket.Accept(w, r, &websocket.AcceptOptions{})
	if err != nil {
		return
	}
	defer func() { _ = c.CloseNow() }()
	if ctx.Err() != nil {
		return
	}
	connCtx, done, admitted := e.connections.begin()
	if !admitted {
		return
	}
	defer done()
	c.SetReadLimit(defaultProxyReadLimit)
	_ = e.proxy.serveConn(connCtx, c)
}

func (e *wsEndpoint) authorize(ctx context.Context, r *http.Request) bool {
	authCtx, cancel := context.WithTimeout(r.Context(), wsAuthTimeout)
	defer cancel()
	stop := context.AfterFunc(ctx, cancel)
	defer stop()
	request := r.Clone(authCtx)
	for name := range request.Header {
		if strings.EqualFold(name, "Authorization") {
			delete(request.Header, name)
		}
	}
	return e.owner.IsOwner(authCtx, request) && authCtx.Err() == nil
}
