package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/coder/websocket"
	"github.com/sdougbrown/derby/bridge/internal/harness"
)

const (
	defaultProxyReadLimit   = 16 << 20
	defaultProxyIdleTimeout = 30 * time.Second
	proxyWriteStall         = 10 * time.Second
	proxyQueueMessages      = 10000
	proxyQueueBytes         = 16 << 20
	proxyLocalConcurrency   = 64
	internalIDRetention     = 2 * time.Minute
	dataBusy                = "busy"
)

type upstream interface {
	Dial(ctx context.Context) (upstreamConn, error)
}

type upstreamConn interface {
	WriteLine(ctx context.Context, line []byte) error
	ReadLine(ctx context.Context) ([]byte, error)
	Close() error
}

type unixUpstream struct {
	path      string
	readLimit int64
	peerUID   func(*net.UnixConn) (uint32, error)
}

var errPooSocketForeign = errors.New("poo server socket is owned by another user")

func unixConnPeerUID(conn *net.UnixConn) (uint32, error) {
	raw, err := conn.SyscallConn()
	if err != nil {
		return 0, err
	}
	var (
		uid    uint32
		uidErr error
	)
	if err := raw.Control(func(fd uintptr) {
		uid, uidErr = peerUID(int(fd))
	}); err != nil {
		return 0, err
	}
	if uidErr != nil {
		return 0, uidErr
	}
	return uid, nil
}

func (u unixUpstream) Dial(ctx context.Context) (upstreamConn, error) {
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "unix", u.path)
	if err != nil {
		return nil, err
	}
	unixPeer, ok := conn.(*net.UnixConn)
	if !ok {
		_ = conn.Close()
		return nil, fmt.Errorf("poo server socket %s is not a Unix socket", u.path)
	}
	check := u.peerUID
	if check == nil {
		check = unixConnPeerUID
	}
	uid, err := check(unixPeer)
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("verify poo server socket %s peer: %w", u.path, err)
	}
	if uid != uint32(os.Geteuid()) {
		_ = conn.Close()
		return nil, errPooSocketForeign
	}
	return &unixConn{conn: conn, reader: bufio.NewReader(conn), readLimit: u.lineLimit()}, nil
}

func (u unixUpstream) lineLimit() int64 {
	if u.readLimit > 0 {
		return u.readLimit
	}
	return defaultProxyReadLimit
}

type unixConn struct {
	conn      net.Conn
	reader    *bufio.Reader
	readLimit int64
	writeMu   sync.Mutex
}

func (c *unixConn) ReadLine(ctx context.Context) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if deadline, ok := ctx.Deadline(); ok {
		_ = c.conn.SetReadDeadline(deadline)
	} else {
		_ = c.conn.SetReadDeadline(time.Time{})
	}
	stop := context.AfterFunc(ctx, func() { _ = c.conn.SetReadDeadline(time.Now()) })
	defer stop()
	var line []byte
	for {
		chunk, err := c.reader.ReadSlice('\n')
		if int64(len(line)+len(chunk)) > c.readLimit {
			return nil, fmt.Errorf("upstream line exceeds %d bytes", c.readLimit)
		}
		line = append(line, chunk...)
		if err == nil {
			return bytes.TrimRight(line, "\r\n"), nil
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, err
	}
}

func (c *unixConn) WriteLine(ctx context.Context, line []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if deadline, ok := ctx.Deadline(); ok {
		_ = c.conn.SetWriteDeadline(deadline)
	} else {
		_ = c.conn.SetWriteDeadline(time.Time{})
	}
	stop := context.AfterFunc(ctx, func() { _ = c.conn.SetWriteDeadline(time.Now()) })
	defer stop()
	payload := make([]byte, 0, len(line)+1)
	payload = append(payload, line...)
	payload = append(payload, '\n')
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	_, err := c.conn.Write(payload)
	return err
}

func (c *unixConn) Close() error { return c.conn.Close() }

type byteQueue struct {
	ch       chan []byte
	maxBytes int64
	mu       sync.Mutex
	bytes    int64
	closed   bool
}

func newByteQueue(messages int, maxBytes int64) *byteQueue {
	return &byteQueue{ch: make(chan []byte, messages), maxBytes: maxBytes}
}

func (q *byteQueue) push(line []byte) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed || q.bytes+int64(len(line)) > q.maxBytes {
		return false
	}
	select {
	case q.ch <- line:
		q.bytes += int64(len(line))
		return true
	default:
		return false
	}
}

func (q *byteQueue) pop(ctx context.Context) ([]byte, bool) {
	select {
	case line, ok := <-q.ch:
		if !ok {
			return nil, false
		}
		q.mu.Lock()
		q.bytes -= int64(len(line))
		q.mu.Unlock()
		return line, true
	case <-ctx.Done():
		return nil, false
	}
}

func (q *byteQueue) close() {
	q.mu.Lock()
	if !q.closed {
		q.closed = true
		close(q.ch)
	}
	q.mu.Unlock()
}

type routeKind int

const (
	routeLocal routeKind = iota
	routePoo
	routeAvenor
)

func route(method string, params json.RawMessage) routeKind {
	switch method {
	case "derby/harness.create", "derby/session.caps":
		return routeAvenor
	case "derby/harness.models", "derby/harness.usage":
		return routeLocal
	}
	if strings.HasPrefix(method, "derby/") {
		return routeLocal
	}
	if sessionIDStartsAV(params) {
		return routeAvenor
	}
	return routePoo
}

func sessionIDStartsAV(params json.RawMessage) bool {
	if len(params) == 0 || isJSONNull(params) {
		return false
	}
	var p struct {
		SessionID string `json:"session_id"`
	}
	if json.Unmarshal(params, &p) != nil {
		return false
	}
	return strings.HasPrefix(p.SessionID, "av-")
}

type proxyExtension interface {
	Dispatch(method string, raw json.RawMessage, notify notifier) (any, *rpcError)
	Capabilities() map[string]any
}

type proxy struct {
	upstream    upstream
	extension   proxyExtension
	uploads     uploadBackend
	gate        *sessionGate
	avenor      *avenorRouter
	version     string
	ReadLimit   int64
	IdleTimeout time.Duration

	connections atomic.Uint64
}

func newProxy(up upstream, extension proxyExtension, version string) *proxy {
	return &proxy{upstream: up, extension: extension, version: version}
}

func (p *proxy) readLimit() int64 {
	if p.ReadLimit > 0 {
		return p.ReadLimit
	}
	return defaultProxyReadLimit
}

func (p *proxy) idleTimeout() time.Duration {
	if p.IdleTimeout > 0 {
		return p.IdleTimeout
	}
	return defaultProxyIdleTimeout
}

func (p *proxy) dialUpstream(ctx context.Context) (upstreamConn, error) {
	if u, ok := p.upstream.(unixUpstream); ok && u.readLimit <= 0 {
		u.readLimit = p.readLimit()
		return u.Dial(ctx)
	}
	return p.upstream.Dial(ctx)
}

type rpcEnvelope struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
	Result  json.RawMessage `json:"result"`
	Error   json.RawMessage `json:"error"`
}

type interceptEntry struct {
	ch          chan []byte
	holdSession bool
}

type heldFrame struct {
	line      []byte
	serverKey string
}

type heldSessionQueue struct {
	frames []heldFrame
	bytes  int
}

type proxyConn struct {
	p        *proxy
	id       uint64
	ctx      context.Context
	cancel   context.CancelFunc
	ws       *websocket.Conn
	upstream upstreamConn
	ext      proxyExtension
	outbound *byteQueue
	stopOnce sync.Once

	localSlots chan struct{}

	initMu            sync.Mutex
	initialized       bool
	initPending       int
	initWait          chan struct{}
	initRequests      map[string]bool
	permissionAnswers bool
	nativeFork        bool

	localReqMu      sync.Mutex
	nextLocalServer uint64
	localServerReqs map[string]func(harness.EngineResponse)

	idsMu          sync.Mutex
	nextServerID   uint64
	serverRequests map[string]json.RawMessage
	nextClientID   uint64
	clientRequests map[string]json.RawMessage
	clientAttempts map[string]clientUploadAttempt

	internalMu       sync.Mutex
	nextInternalID   uint64
	internalRequests map[string]chan []byte
	internalIDs      map[string]time.Time

	interceptMu sync.Mutex
	intercepts  map[string]interceptEntry

	holdMu     sync.Mutex
	heldEvents map[string]*heldSessionQueue

	localWG sync.WaitGroup
}

func (p *proxy) serveConn(ctx context.Context, ws *websocket.Conn) error {
	connID := p.connections.Add(1)
	ws.SetReadLimit(p.readLimit())
	connCtx, cancel := context.WithCancel(ctx)
	uconn, err := p.dialUpstream(connCtx)
	if err != nil {
		cancel()
		_ = ws.Close(websocket.StatusInternalError, "poo server unavailable")
		return err
	}
	c := newProxyConn(p, connID, connCtx, cancel, ws, uconn, newByteQueue(proxyQueueMessages, proxyQueueBytes))
	var pumps sync.WaitGroup
	defer func() {
		c.stop()
		pumps.Wait()
		c.localWG.Wait()
		c.closeClient()
	}()
	pumps.Add(3)
	go func() { defer pumps.Done(); c.keepalive() }()
	go func() { defer pumps.Done(); c.writePump() }()
	go func() { defer pumps.Done(); c.upstreamPump() }()
	return c.readPump()
}

func newProxyConn(p *proxy, id uint64, ctx context.Context, cancel context.CancelFunc, ws *websocket.Conn, uconn upstreamConn, outbound *byteQueue) *proxyConn {
	return &proxyConn{
		p:                p,
		id:               id,
		ctx:              ctx,
		cancel:           cancel,
		ws:               ws,
		upstream:         uconn,
		ext:              p.extension,
		outbound:         outbound,
		localSlots:       make(chan struct{}, proxyLocalConcurrency),
		initRequests:     map[string]bool{},
		localServerReqs:  map[string]func(harness.EngineResponse){},
		serverRequests:   map[string]json.RawMessage{},
		clientRequests:   map[string]json.RawMessage{},
		clientAttempts:   map[string]clientUploadAttempt{},
		internalRequests: map[string]chan []byte{},
		internalIDs:      map[string]time.Time{},
		intercepts:       map[string]interceptEntry{},
		heldEvents:       map[string]*heldSessionQueue{},
	}
}

func (c *proxyConn) stop() {
	c.stopOnce.Do(func() {
		c.cancel()
		if closer, ok := c.ext.(interface{ closeConn(notifier) }); ok {
			closer.closeConn(c)
		}
		_ = c.upstream.Close()
		if c.ws != nil {
			_ = c.ws.CloseNow()
		}
		c.outbound.close()
	})
}

func (c *proxyConn) keepalive() {
	interval := max(time.Nanosecond, c.p.idleTimeout()/2)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-c.ctx.Done():
			return
		case <-ticker.C:
			pingCtx, cancel := context.WithTimeout(c.ctx, interval)
			err := c.ws.Ping(pingCtx)
			cancel()
			if err != nil {
				c.stop()
				return
			}
		}
	}
}

func (c *proxyConn) writePump() {
	for {
		line, ok := c.outbound.pop(c.ctx)
		if !ok {
			return
		}
		writeCtx, cancel := context.WithTimeout(c.ctx, proxyWriteStall)
		err := c.ws.Write(writeCtx, websocket.MessageText, line)
		cancel()
		if err != nil {
			c.stop()
			return
		}
	}
}

func (c *proxyConn) upstreamPump() {
	for {
		line, err := c.upstream.ReadLine(c.ctx)
		if err != nil {
			if c.ctx.Err() == nil {
				slog.Debug("proxy: upstream read failed", "error", err)
			}
			c.stop()
			return
		}
		line = bytes.TrimRight(line, "\r\n")
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		if err := c.routeUpstreamLine(line); err != nil {
			slog.Debug("proxy: upstream dispatch failed", "error", err)
			c.stop()
			return
		}
	}
}

func (c *proxyConn) routeUpstreamLine(line []byte) error {
	var env rpcEnvelope
	if err := json.Unmarshal(line, &env); err != nil {
		return c.sendLine(line)
	}
	if len(env.ID) > 0 && env.Method == "" {
		if c.deliverInternalResponse(env.ID, line) {
			return nil
		}
		if key, original, ok := c.takeClientRequest(env.ID); ok {
			attempt, hasAttempt := c.takeClientUploadAttempt(key)
			mapped, err := replaceID(line, original)
			if err != nil {
				return err
			}
			if hasAttempt {
				c.settleUploadAttempt(attempt, env)
			}
			if asks, ok := c.takeInitRequest(env.ID); ok {
				if len(env.Error) > 0 && !isJSONNull(env.Error) {
					c.finishInitialize(false, false)
					return c.sendLine(mapped)
				}
				c.recordNativeCapabilities(env.Result)
				c.finishInitialize(true, asks)
				if merged, ok := c.mergeInitializeResult(mapped, env); ok {
					return c.sendLine(merged)
				}
				return c.sendLine(mapped)
			}
			if c.deliverIntercept(key, mapped, env) {
				return nil
			}
			return c.sendLine(mapped)
		}
	}
	switch {
	case len(env.ID) > 0 && env.Method != "":
		serverKey, mintedRaw := c.mintServerRequest(env.ID)
		rewritten, err := replaceID(line, mintedRaw)
		if err != nil {
			return err
		}
		return c.sendOrHoldSessionLine(env.Params, rewritten, serverKey)
	case env.Method != "":
		return c.sendOrHoldSessionLine(env.Params, line, "")
	default:
		return c.sendLine(line)
	}
}

func (c *proxyConn) readPump() error {
	for {
		kind, msg, err := c.ws.Read(c.ctx)
		if err != nil {
			if c.ctx.Err() != nil {
				return c.ctx.Err()
			}
			switch websocket.CloseStatus(err) {
			case websocket.StatusNormalClosure, websocket.StatusGoingAway:
				return nil
			}
			return err
		}
		if kind != websocket.MessageText || !utf8.Valid(msg) {
			return errors.New("proxy: expected a UTF-8 text message")
		}
		if err := c.handleClientFrame(msg); err != nil {
			return err
		}
	}
}

func (c *proxyConn) handleClientFrame(msg []byte) error {
	if !json.Valid(msg) {
		var value any
		err := json.Unmarshal(msg, &value)
		return c.sendError(json.RawMessage("null"), rpcErrorf(codeParseError, dataParseError, "the line is not JSON: %v", err))
	}
	trimmed := bytes.TrimSpace(msg)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		if len(trimmed) > 0 && trimmed[0] == '[' {
			return c.sendError(json.RawMessage("null"), rpcErrorf(codeInvalidRequest, dataInvalidRequest, "the line is a batch; JSON-RPC batches are not supported"))
		}
		return c.sendError(json.RawMessage("null"), rpcErrorf(codeInvalidRequest, dataInvalidRequest, "the line is neither a request nor an answer"))
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, msg); err != nil {
		return c.sendError(json.RawMessage("null"), rpcErrorf(codeParseError, dataParseError, "the line is not JSON: %v", err))
	}
	line := compact.Bytes()
	var env rpcEnvelope
	if err := json.Unmarshal(line, &env); err != nil {
		return c.sendError(json.RawMessage("null"), rpcErrorf(codeParseError, dataParseError, "the line is not JSON: %v", err))
	}
	if env.Method != "" && env.JSONRPC != "2.0" {
		id := env.ID
		if len(id) == 0 {
			id = json.RawMessage("null")
		}
		return c.sendError(id, rpcErrorf(codeInvalidRequest, dataInvalidRequest, "the request's jsonrpc must be \"2.0\", not %q", env.JSONRPC))
	}
	if env.Method == "" {
		if len(env.ID) == 0 {
			return c.sendError(json.RawMessage("null"), rpcErrorf(codeInvalidRequest, dataInvalidRequest, "the line is neither a request nor an answer"))
		}
		return c.handleClientResponse(env.ID, line)
	}
	switch route(env.Method, env.Params) {
	case routeLocal:
		return c.dispatchLocal(env)
	case routeAvenor:
		return c.dispatchAvenor(env)
	default:
		if isSubmissionMethod(env.Method) && attachmentsContainBlobRef(env.Params) {
			return c.dispatchUpload(env, line)
		}
		if c.p.gate != nil && c.p.gate.handles(env.Method) {
			return c.dispatchGated(env, line)
		}
		if env.Method == "poo/initialize" {
			return c.forwardInitialize(env.ID, line)
		}
		return c.forwardClientRequest(env.ID, line)
	}
}

func (c *proxyConn) handleClientResponse(id json.RawMessage, line []byte) error {
	var key string
	if err := json.Unmarshal(id, &key); err != nil {
		slog.Debug("proxy: dropping response with non-string id", "id", string(id))
		return nil
	}
	if done, ok := c.takeLocalRequest(key); ok {
		var env struct {
			Result json.RawMessage `json:"result"`
			Error  json.RawMessage `json:"error"`
		}
		if err := json.Unmarshal(line, &env); err != nil {
			return nil
		}
		done(harness.EngineResponse{Result: env.Result, Error: env.Error})
		return nil
	}
	c.idsMu.Lock()
	original, ok := c.serverRequests[key]
	if ok {
		delete(c.serverRequests, key)
	}
	c.idsMu.Unlock()
	if !ok {
		slog.Debug("proxy: dropping response with unknown id", "id", key)
		return nil
	}
	rewritten, err := replaceID(line, original)
	if err != nil {
		return err
	}
	return c.writeUpstream(c.ctx, rewritten)
}

func (c *proxyConn) dispatchLocal(env rpcEnvelope) error {
	id := append(json.RawMessage(nil), env.ID...)
	method := env.Method
	params := append(json.RawMessage(nil), env.Params...)
	c.initMu.Lock()
	initialized := c.initialized
	initPending := c.initPending > 0
	c.initMu.Unlock()
	if !initialized && !initPending {
		if len(id) > 0 {
			if err := c.sendError(id, rpcErrorf(codeNotInitialized, dataNotInitialized, "the client must call poo/initialize first")); err != nil {
				c.stop()
				return err
			}
		}
		return nil
	}
	release, ok := c.acquireLocalSlot(id)
	if !ok {
		return nil
	}
	c.localWG.Add(1)
	go func() {
		defer c.localWG.Done()
		defer release()
		if !initialized && !c.waitInitialized() {
			if len(id) > 0 {
				if err := c.sendError(id, rpcErrorf(codeNotInitialized, dataNotInitialized, "the client must call poo/initialize first")); err != nil {
					c.stop()
				}
			}
			return
		}
		result, rerr := c.ext.Dispatch(method, params, c)
		if len(id) == 0 {

			return
		}
		if rerr != nil {
			if err := c.sendError(id, rerr); err != nil {
				c.stop()
			}

			return
		}
		if err := c.sendResult(id, result); err != nil {
			c.stop()
		}

	}()
	return nil
}

func (c *proxyConn) dispatchAvenor(env rpcEnvelope) error {
	id := append(json.RawMessage(nil), env.ID...)
	method := env.Method
	params := append(json.RawMessage(nil), env.Params...)
	c.initMu.Lock()
	initialized := c.initialized
	initPending := c.initPending > 0
	c.initMu.Unlock()
	if !initialized && !initPending {
		if len(id) > 0 {
			if err := c.sendError(id, rpcErrorf(codeNotInitialized, dataNotInitialized, "the client must call poo/initialize first")); err != nil {
				c.stop()
				return err
			}
		}
		return nil
	}
	release, ok := c.acquireLocalSlot(id)
	if !ok {
		return nil
	}
	c.localWG.Add(1)
	go func() {
		defer c.localWG.Done()
		defer release()
		if !initialized && !c.waitInitialized() {
			if len(id) > 0 {
				if err := c.sendError(id, rpcErrorf(codeNotInitialized, dataNotInitialized, "the client must call poo/initialize first")); err != nil {
					c.stop()
				}
			}

			return
		}
		request := &proxyRequest{proxyConn: c}
		defer request.runAfterReply()
		var result any
		var rerr *rpcError
		if method == "derby/session.caps" {
			result, rerr = c.sessionCaps(params)
		} else if c.p.avenor != nil {
			result, rerr = c.p.avenor.Dispatch(method, params, request)
		} else {
			rerr = rpcErrorf(codeServerError, "unavailable", "avenor session engine is unavailable")
		}
		if len(id) == 0 {

			return
		}
		if rerr != nil {
			if err := c.sendError(id, rerr); err != nil {
				c.stop()
			}

			return
		}
		if err := c.sendResult(id, result); err != nil {
			c.stop()
		}

	}()
	return nil
}

func (c *proxyConn) sessionCaps(params json.RawMessage) (any, *rpcError) {
	var p struct {
		SessionID *string `json:"session_id"`
	}
	if err := decodeParams(params, &p); err != nil {
		return nil, paramsError(err)
	}
	if p.SessionID == nil || *p.SessionID == "" {
		return nil, rpcErrorf(codeInvalidParams, dataInvalidParams, "session_id is required")
	}
	if strings.HasPrefix(*p.SessionID, "av-") {
		if c.p.avenor == nil {
			return nil, rpcErrorf(codeServerError, "unavailable", "avenor session engine is unavailable")
		}
		return c.p.avenor.Caps(*p.SessionID)
	}
	return struct {
		Steer          bool `json:"steer"`
		Interrupt      bool `json:"interrupt"`
		Fork           bool `json:"fork"`
		Attachments    bool `json:"attachments"`
		ConfigureModel bool `json:"configure_model"`
		Subthreads     bool `json:"subthreads"`
	}{
		Steer:          true,
		Interrupt:      true,
		Fork:           c.nativeForkCapable(),
		Attachments:    true,
		ConfigureModel: true,
		Subthreads:     false,
	}, nil
}

func (c *proxyConn) acquireLocalSlot(id json.RawMessage) (func(), bool) {
	select {
	case c.localSlots <- struct{}{}:
		return func() { <-c.localSlots }, true
	default:
		if len(id) > 0 {
			if err := c.sendError(id, rpcErrorf(codeServerError, dataBusy, "too many concurrent local dispatches")); err != nil {
				c.stop()
			}
		}
		return nil, false
	}
}

func (c *proxyConn) dispatchGated(env rpcEnvelope, line []byte) error {
	id := append(json.RawMessage(nil), env.ID...)
	method := env.Method
	params := append(json.RawMessage(nil), env.Params...)
	original := append([]byte(nil), line...)
	release, ok := c.acquireLocalSlot(id)
	if !ok {
		return nil
	}
	c.localWG.Add(1)
	go func() {
		defer c.localWG.Done()
		defer release()
		c.p.gate.dispatch(c, id, method, params, original)
	}()
	return nil
}

func (c *proxyConn) Notify(method string, params any) error {
	if method == "" {
		return errors.New("proxy: extension notification has an empty method")
	}
	encoded, err := json.Marshal(params)
	if err != nil {
		return err
	}
	line, err := json.Marshal(struct {
		JSONRPC string          `json:"jsonrpc"`
		Method  string          `json:"method"`
		Params  json.RawMessage `json:"params"`
	}{
		JSONRPC: "2.0",
		Method:  method,
		Params:  encoded,
	})
	if err != nil {
		return err
	}
	if !c.outbound.push(line) {
		go c.stop()
		return errors.New("proxy: connection closed or queue full")
	}
	return nil
}

// PermissionAnswers reports whether this connection negotiated
// permission_answers in poo/initialize.
func (c *proxyConn) PermissionAnswers() bool {
	c.initMu.Lock()
	defer c.initMu.Unlock()
	return c.permissionAnswers
}

func (c *proxyConn) nativeForkCapable() bool {
	c.initMu.Lock()
	defer c.initMu.Unlock()
	return c.nativeFork
}

func (c *proxyConn) setNativeFork(value bool) {
	c.initMu.Lock()
	c.nativeFork = value
	c.initMu.Unlock()
}

type proxyRequest struct {
	*proxyConn
	afterReply []func()
}

func (r *proxyRequest) ClientTarget() harness.Target { return r.proxyConn }
func (r *proxyRequest) AfterReply(fn func())         { r.afterReply = append(r.afterReply, fn) }
func (r *proxyRequest) runAfterReply() {
	for _, fn := range r.afterReply {
		fn()
	}
	r.afterReply = nil
}
func (c *proxyConn) closeClient() {
	if r := c.p.avenor; r != nil && r.engine != nil {
		r.engine.CloseClient(c)
	}
	c.localReqMu.Lock()
	clear(c.localServerReqs)
	c.localReqMu.Unlock()
}

// Request sends a server-initiated JSON-RPC request to the client and routes
// its response back to done.
func (c *proxyConn) Request(method string, params any, done func(harness.EngineResponse)) error {
	if method == "" {
		return errors.New("proxy: request has an empty method")
	}
	encoded, err := json.Marshal(params)
	if err != nil {
		return err
	}
	c.localReqMu.Lock()
	c.nextLocalServer++
	id := fmt.Sprintf("l%d-%d", c.id, c.nextLocalServer)
	c.localServerReqs[id] = done
	c.localReqMu.Unlock()
	line, err := json.Marshal(struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      string          `json:"id"`
		Method  string          `json:"method"`
		Params  json.RawMessage `json:"params"`
	}{
		JSONRPC: "2.0",
		ID:      id,
		Method:  method,
		Params:  encoded,
	})
	if err != nil {
		c.localReqMu.Lock()
		delete(c.localServerReqs, id)
		c.localReqMu.Unlock()
		return err
	}
	if !c.outbound.push(line) {
		c.localReqMu.Lock()
		delete(c.localServerReqs, id)
		c.localReqMu.Unlock()
		go c.stop()
		return errors.New("proxy: connection closed or queue full")
	}
	return nil
}

func (c *proxyConn) takeLocalRequest(id string) (func(harness.EngineResponse), bool) {
	c.localReqMu.Lock()
	defer c.localReqMu.Unlock()
	done, ok := c.localServerReqs[id]
	if ok {
		delete(c.localServerReqs, id)
	}
	return done, ok
}

func (c *proxyConn) beginInitialize(id json.RawMessage, asks bool) {
	if len(id) == 0 {
		return
	}
	c.initMu.Lock()
	if !c.initialized && c.initPending == 0 {
		c.initWait = make(chan struct{})
	}
	c.initPending++
	c.initRequests[string(id)] = asks
	c.initMu.Unlock()
}

func (c *proxyConn) takeInitRequest(id json.RawMessage) (bool, bool) {
	c.initMu.Lock()
	defer c.initMu.Unlock()
	key := string(id)
	asks, ok := c.initRequests[key]
	delete(c.initRequests, key)
	return asks, ok
}
func (c *proxyConn) markInitialized() { c.finishInitialize(true, false) }
func (c *proxyConn) finishInitialize(success, asks bool) {
	c.initMu.Lock()
	if success {
		c.initialized = true
		c.permissionAnswers = asks
	}
	c.completeInitializeLocked()
	c.initMu.Unlock()
}
func (c *proxyConn) completeInitializeLocked() {
	if c.initPending > 0 {
		c.initPending--
	}
	if (c.initialized || c.initPending == 0) && c.initWait != nil {
		close(c.initWait)
		c.initWait = nil
	}
}

func (c *proxyConn) waitInitialized() bool {
	for {
		c.initMu.Lock()
		if c.initialized {
			c.initMu.Unlock()
			return true
		}
		if c.initPending == 0 || c.initWait == nil {
			c.initMu.Unlock()
			return false
		}
		wait := c.initWait
		c.initMu.Unlock()
		select {
		case <-wait:
		case <-c.ctx.Done():
			return false
		}
	}
}

func (c *proxyConn) mergeInitializeResult(line []byte, env rpcEnvelope) ([]byte, bool) {
	if len(env.Result) == 0 || isJSONNull(env.Result) {
		return nil, false
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(env.Result, &fields); err != nil || fields == nil {
		return nil, false
	}
	capabilities := map[string]json.RawMessage{}
	if raw, ok := fields["capabilities"]; ok {
		if err := json.Unmarshal(raw, &capabilities); err != nil {
			capabilities = map[string]json.RawMessage{}
		}
	}
	for key, value := range c.ext.Capabilities() {
		encoded, err := json.Marshal(value)
		if err != nil {
			continue
		}
		capabilities[key] = encoded
	}
	capabilities["attachment_refs"] = json.RawMessage("true")
	capabilitiesEncoded, err := json.Marshal(capabilities)
	if err != nil {
		return nil, false
	}
	fields["capabilities"] = capabilitiesEncoded

	build := map[string]json.RawMessage{}
	if raw, ok := fields["build"]; ok {
		if err := json.Unmarshal(raw, &build); err != nil {
			build = map[string]json.RawMessage{}
		}
	}
	name, err := json.Marshal("derbyd")
	if err != nil {
		return nil, false
	}
	version, err := json.Marshal(c.p.version)
	if err != nil {
		return nil, false
	}
	build["name"] = name
	build["version"] = version
	buildEncoded, err := json.Marshal(build)
	if err != nil {
		return nil, false
	}
	fields["build"] = buildEncoded

	mergedResult, err := json.Marshal(fields)
	if err != nil {
		return nil, false
	}
	response := map[string]json.RawMessage{}
	if err := json.Unmarshal(line, &response); err != nil {
		return nil, false
	}
	response["result"] = mergedResult
	out, err := json.Marshal(response)
	if err != nil {
		return nil, false
	}
	return out, true
}

func (c *proxyConn) mintServerRequest(original json.RawMessage) (string, json.RawMessage) {
	c.idsMu.Lock()
	c.nextServerID++
	minted := fmt.Sprintf("u%d-%d", c.id, c.nextServerID)
	c.serverRequests[minted] = append(json.RawMessage(nil), original...)
	c.idsMu.Unlock()
	encoded, _ := json.Marshal(minted)
	return minted, encoded
}

func (c *proxyConn) writeUpstream(ctx context.Context, line []byte) error {
	writeCtx, cancel := context.WithTimeout(ctx, proxyWriteStall)
	defer cancel()
	if err := c.upstream.WriteLine(writeCtx, line); err != nil {
		c.stop()
		return err
	}
	return nil
}

func (c *proxyConn) mintClientID(original json.RawMessage) (string, json.RawMessage) {
	c.idsMu.Lock()
	defer c.idsMu.Unlock()
	c.nextClientID++
	minted := fmt.Sprintf("c%d-%d", c.id, c.nextClientID)
	c.clientRequests[minted] = append(json.RawMessage(nil), original...)
	encoded, _ := json.Marshal(minted)
	return minted, encoded
}

func (c *proxyConn) dropClientRequest(key string) {
	c.idsMu.Lock()
	delete(c.clientRequests, key)
	c.idsMu.Unlock()
}

func (c *proxyConn) setClientUploadAttempt(key string, attempt clientUploadAttempt) {
	c.idsMu.Lock()
	c.clientAttempts[key] = attempt
	c.idsMu.Unlock()
}

func (c *proxyConn) takeClientUploadAttempt(key string) (clientUploadAttempt, bool) {
	c.idsMu.Lock()
	attempt, ok := c.clientAttempts[key]
	if ok {
		delete(c.clientAttempts, key)
	}
	c.idsMu.Unlock()
	return attempt, ok
}

func (c *proxyConn) takeClientRequest(id json.RawMessage) (string, json.RawMessage, bool) {
	var key string
	if err := json.Unmarshal(id, &key); err != nil {
		return "", nil, false
	}
	c.idsMu.Lock()
	original, ok := c.clientRequests[key]
	if ok {
		delete(c.clientRequests, key)
	}
	c.idsMu.Unlock()
	if !ok {
		return "", nil, false
	}
	return key, original, true
}

func (c *proxyConn) forwardClientRequest(id json.RawMessage, line []byte) error {
	if len(id) == 0 {
		return c.writeUpstream(c.ctx, line)
	}
	key, mintedRaw := c.mintClientID(id)
	rewritten, err := replaceID(line, mintedRaw)
	if err != nil {
		c.dropClientRequest(key)
		return err
	}
	if err := c.writeUpstream(c.ctx, rewritten); err != nil {
		c.dropClientRequest(key)
		return err
	}
	return nil
}

func (c *proxyConn) forwardInitialize(id json.RawMessage, line []byte) error {
	var frame rpcEnvelope
	_ = json.Unmarshal(line, &frame)
	if len(id) == 0 {
		return c.writeUpstream(c.ctx, line)
	}
	key, mintedRaw := c.mintClientID(id)
	rewritten, err := replaceID(line, mintedRaw)
	if err != nil {
		c.dropClientRequest(key)
		return err
	}
	c.beginInitialize(mintedRaw, requestsPermissionAnswers(frame.Params))
	if err := c.writeUpstream(c.ctx, rewritten); err != nil {
		c.finishInitialize(false, false)
		c.dropClientRequest(key)
		return err
	}
	return nil
}

func requestsPermissionAnswers(params json.RawMessage) bool {
	var p struct {
		Client struct {
			Capabilities struct {
				PermissionAnswers bool `json:"permission_answers"`
				LiveState         bool `json:"live_state"`
			} `json:"capabilities"`
		} `json:"client"`
	}
	return json.Unmarshal(params, &p) == nil && p.Client.Capabilities.PermissionAnswers
}

func (c *proxyConn) recordNativeCapabilities(result json.RawMessage) {
	var fields struct {
		Capabilities map[string]json.RawMessage `json:"capabilities"`
	}
	if len(result) == 0 || json.Unmarshal(result, &fields) != nil {
		return
	}
	var fork bool
	if raw, ok := fields.Capabilities["fork"]; ok {
		_ = json.Unmarshal(raw, &fork)
	}
	c.setNativeFork(fork)
}

func (c *proxyConn) mintInternalIDLocked() string {
	now := time.Now()
	for key, expires := range c.internalIDs {
		if !expires.IsZero() && !now.Before(expires) {
			delete(c.internalIDs, key)
		}
	}
	for {
		c.nextInternalID++
		key := fmt.Sprintf("d%d-%d", c.id, c.nextInternalID)
		if _, ok := c.internalRequests[key]; ok {
			continue
		}
		if _, ok := c.internalIDs[key]; ok {
			continue
		}
		return key
	}
}

func encodeRPCRequest(id json.RawMessage, method string, params json.RawMessage) ([]byte, error) {
	methodRaw, err := json.Marshal(method)
	if err != nil {
		return nil, err
	}
	fields := map[string]json.RawMessage{
		"jsonrpc": json.RawMessage(`"2.0"`),
		"id":      id,
		"method":  methodRaw,
	}
	if len(params) > 0 {
		fields["params"] = params
	}
	return json.Marshal(fields)
}

func (c *proxyConn) internalCall(ctx context.Context, method string, params json.RawMessage) ([]byte, error) {
	c.internalMu.Lock()
	key := c.mintInternalIDLocked()
	ch := make(chan []byte, 1)
	c.internalRequests[key] = ch
	c.internalIDs[key] = time.Time{}
	c.internalMu.Unlock()
	cleanup := func() {
		c.internalMu.Lock()
		delete(c.internalRequests, key)
		if _, ok := c.internalIDs[key]; ok {
			c.internalIDs[key] = time.Now().Add(internalIDRetention)
		}
		c.internalMu.Unlock()
	}
	idRaw, err := json.Marshal(key)
	if err != nil {
		cleanup()
		return nil, err
	}
	line, err := encodeRPCRequest(idRaw, method, params)
	if err != nil {
		cleanup()
		return nil, err
	}
	if err := c.writeUpstream(ctx, line); err != nil {
		cleanup()
		return nil, err
	}
	return c.awaitResponse(ctx, ch, cleanup)
}

func (c *proxyConn) clientCall(ctx context.Context, id json.RawMessage, method string, params json.RawMessage) ([]byte, error) {
	return c.clientCallWithOptions(ctx, id, method, params, false)
}

func (c *proxyConn) clientCallHoldingSession(id json.RawMessage, method string, params json.RawMessage) ([]byte, error) {
	return c.clientCallWithOptions(c.ctx, id, method, params, true)
}

func (c *proxyConn) clientCallWithOptions(ctx context.Context, id json.RawMessage, method string, params json.RawMessage, holdSession bool) ([]byte, error) {
	if len(id) == 0 {
		return c.internalCall(ctx, method, params)
	}
	key, mintedRaw := c.mintClientID(id)
	ch := make(chan []byte, 1)
	c.interceptMu.Lock()
	c.intercepts[key] = interceptEntry{ch: ch, holdSession: holdSession}
	c.interceptMu.Unlock()
	cleanup := func() {
		c.interceptMu.Lock()
		deleted := false
		if entry, ok := c.intercepts[key]; ok && entry.ch == ch {
			delete(c.intercepts, key)
			deleted = true
		}
		c.interceptMu.Unlock()
		c.dropClientRequest(key)
		if holdSession && !deleted {
			select {
			case line := <-ch:
				var env rpcEnvelope
				if json.Unmarshal(line, &env) == nil && (len(env.Error) == 0 || isJSONNull(env.Error)) {
					if sessionID, ok := gateSessionID(env.Result); ok && sessionID != "" {
						c.dropHeldSessionEvents(sessionID)
					}
				}
			default:
			}
		}
	}
	line, err := encodeRPCRequest(mintedRaw, method, params)
	if err != nil {
		cleanup()
		return nil, err
	}
	if err := c.writeUpstream(ctx, line); err != nil {
		cleanup()
		return nil, err
	}
	return c.awaitResponse(ctx, ch, cleanup)
}

func (c *proxyConn) awaitResponse(ctx context.Context, ch <-chan []byte, cleanup func()) ([]byte, error) {
	select {
	case line := <-ch:
		return line, nil
	case <-ctx.Done():
		cleanup()
		return nil, ctx.Err()
	case <-c.ctx.Done():
		cleanup()
		return nil, c.ctx.Err()
	}
}

func (c *proxyConn) deliverInternalResponse(id json.RawMessage, line []byte) bool {
	var key string
	if err := json.Unmarshal(id, &key); err != nil {
		return false
	}
	c.internalMu.Lock()
	ch, ok := c.internalRequests[key]
	if ok {
		delete(c.internalRequests, key)
	}
	_, known := c.internalIDs[key]
	if known {
		delete(c.internalIDs, key)
	}
	c.internalMu.Unlock()
	if !known {
		return false
	}
	if ok {
		select {
		case ch <- append([]byte(nil), line...):
		default:
		}
	}
	return true
}

func (c *proxyConn) deliverIntercept(key string, line []byte, env rpcEnvelope) bool {
	c.interceptMu.Lock()
	entry, ok := c.intercepts[key]
	if !ok {
		c.interceptMu.Unlock()
		return false
	}
	delete(c.intercepts, key)
	if entry.holdSession && (len(env.Error) == 0 || isJSONNull(env.Error)) {
		if sessionID, ok := gateSessionID(env.Result); ok && sessionID != "" {
			c.holdMu.Lock()
			if _, exists := c.heldEvents[sessionID]; !exists {
				c.heldEvents[sessionID] = &heldSessionQueue{}
			}
			c.holdMu.Unlock()
		}
	}
	select {
	case entry.ch <- append([]byte(nil), line...):
	default:
	}
	c.interceptMu.Unlock()
	return true
}

func (c *proxyConn) sendOrHoldSessionLine(params json.RawMessage, line []byte, serverKey string) error {
	c.holdMu.Lock()
	if len(c.heldEvents) == 0 {
		c.holdMu.Unlock()
		return c.sendLine(line)
	}
	c.holdMu.Unlock()

	if sessionID, ok := gateSessionID(params); ok && sessionID != "" {
		c.holdMu.Lock()
		if q, waiting := c.heldEvents[sessionID]; waiting {
			if len(q.frames)+1 > proxyQueueMessages || q.bytes+len(line) > proxyQueueBytes {
				c.holdMu.Unlock()
				return errors.New("proxy: held session event queue full")
			}
			q.frames = append(q.frames, heldFrame{
				line:      append([]byte(nil), line...),
				serverKey: serverKey,
			})
			q.bytes += len(line)
			c.holdMu.Unlock()
			return nil
		}
		c.holdMu.Unlock()
	}
	return c.sendLine(line)
}

func (c *proxyConn) publishHeldSessionResult(id json.RawMessage, sessionID string, result json.RawMessage) {
	c.holdMu.Lock()
	q, waiting := c.heldEvents[sessionID]
	if waiting {
		delete(c.heldEvents, sessionID)
	}
	err := c.gateRawResult(id, result)
	if err == nil && q != nil {
		for _, frame := range q.frames {
			if err = c.sendLine(frame.line); err != nil {
				break
			}
		}
	}
	c.holdMu.Unlock()
	if err != nil {
		c.stop()
	}
}

func (c *proxyConn) dropHeldSessionEvents(sessionID string) {
	if sessionID == "" {
		return
	}
	c.holdMu.Lock()
	q := c.heldEvents[sessionID]
	delete(c.heldEvents, sessionID)
	c.holdMu.Unlock()
	if q == nil {
		return
	}
	var keys []string
	for _, frame := range q.frames {
		if frame.serverKey != "" {
			keys = append(keys, frame.serverKey)
		}
	}
	if len(keys) == 0 {
		return
	}
	c.idsMu.Lock()
	for _, key := range keys {
		delete(c.serverRequests, key)
	}
	c.idsMu.Unlock()
}

func (c *proxyConn) sendLine(line []byte) error {
	if !c.outbound.push(append([]byte(nil), line...)) {
		return errors.New("proxy: outbound queue closed or full")
	}
	return nil
}

func (c *proxyConn) sendError(id json.RawMessage, rerr *rpcError) error {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	line, err := json.Marshal(struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Error   *rpcError       `json:"error"`
	}{
		JSONRPC: "2.0",
		ID:      id,
		Error:   rerr,
	})
	if err != nil {
		return err
	}
	return c.sendLine(line)
}

func (c *proxyConn) sendResult(id json.RawMessage, result any) error {
	encoded, err := json.Marshal(result)
	if err != nil {
		return c.sendError(id, rpcErrorf(codeInternalError, "internal_error", "the result could not be encoded: %v", err))
	}
	line, err := json.Marshal(struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Result  json.RawMessage `json:"result"`
	}{
		JSONRPC: "2.0",
		ID:      id,
		Result:  encoded,
	})
	if err != nil {
		return c.sendError(id, rpcErrorf(codeInternalError, "internal_error", "the result could not be encoded: %v", err))
	}
	return c.sendLine(line)
}

func replaceID(line []byte, id json.RawMessage) ([]byte, error) {
	dec := json.NewDecoder(bytes.NewReader(line))
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	if delim, ok := tok.(json.Delim); !ok || delim != '{' {
		return nil, errors.New("proxy: the RPC line is not an object")
	}
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		key, ok := keyTok.(string)
		if !ok {
			return nil, errors.New("proxy: the RPC object has a non-string field name")
		}
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			return nil, err
		}
		if key != "id" {
			continue
		}
		end := dec.InputOffset()
		start := end - int64(len(value))
		out := make([]byte, 0, len(line)-len(value)+len(id))
		out = append(out, line[:start]...)
		out = append(out, id...)
		out = append(out, line[end:]...)
		return out, nil
	}
	return nil, errors.New("proxy: the RPC line has no id")
}
