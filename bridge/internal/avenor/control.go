package avenor

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"sync"
	"syscall"
	"time"
)

// ErrNoSupervisor reports that no Avenor supervisor socket is listening.
var ErrNoSupervisor = errors.New("avenor supervisor not available")

// ErrNotFound reports that a runtime is absent from the supervisor tree.
var ErrNotFound = errors.New("not_found")

const (
	defaultCallTimeout  = 3 * time.Second
	maxControlLineBytes = 4 << 20
	subscribeBufferSize = 256
)

// RPCError is a JSON-RPC error returned by an Avenor control socket.
type RPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *RPCError) Error() string {
	return fmt.Sprintf("avenor rpc error %d: %s", e.Code, e.Message)
}

// HistoryPage is the bounded event window returned by the history method.
type HistoryPage struct {
	RuntimeID string           `json:"runtime_id"`
	Events    []map[string]any `json:"events"`
	LatestSeq int64            `json:"latest_seq"`
}

type wireMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
	Result  json.RawMessage `json:"result"`
	Error   *RPCError       `json:"error"`
}

type rpcResponse struct {
	Result json.RawMessage
	Err    error
}

// Control is a minimal NDJSON JSON-RPC 2.0 client over one Avenor supervisor
// Unix socket.
type Control struct {
	conn net.Conn

	writeMu  sync.Mutex
	mu       sync.Mutex
	nextID   int64
	pending  map[int64]chan rpcResponse
	subs     map[chan map[string]any]struct{}
	closed   bool
	closeErr error

	shutdownOnce sync.Once
	readerDone   chan struct{}
}

// Dial connects to a supervisor control socket. Missing and refused sockets
// are reported as ErrNoSupervisor, wrapping the underlying dial error.
func Dial(ctx context.Context, path string) (*Control, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := withDefaultDeadline(ctx)
	defer cancel()

	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.ENOTDIR) {
			return nil, fmt.Errorf("%w: %w", ErrNoSupervisor, err)
		}
		return nil, err
	}
	c := &Control{
		conn:       conn,
		pending:    make(map[int64]chan rpcResponse),
		subs:       make(map[chan map[string]any]struct{}),
		readerDone: make(chan struct{}),
	}
	go c.readLoop()
	return c, nil
}

func withDefaultDeadline(ctx context.Context) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	if _, ok := ctx.Deadline(); ok {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, defaultCallTimeout)
}

// Close closes the connection and fails any pending calls.
func (c *Control) Close() error {
	c.shutdown(errors.New("avenor control connection closed"))
	<-c.readerDone
	return nil
}

func (c *Control) shutdown(err error) {
	if err == nil {
		err = errors.New("avenor control connection closed")
	}
	c.shutdownOnce.Do(func() {
		c.mu.Lock()
		c.closed = true
		c.closeErr = err
		for id, ch := range c.pending {
			ch <- rpcResponse{Err: err}
			delete(c.pending, id)
		}
		for sub := range c.subs {
			close(sub)
			delete(c.subs, sub)
		}
		c.mu.Unlock()
		_ = c.conn.Close()
	})
}

func (c *Control) readLoop() {
	defer close(c.readerDone)
	scanner := bufio.NewScanner(c.conn)
	scanner.Buffer(make([]byte, 64*1024), maxControlLineBytes)
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		var msg wireMessage
		if err := json.Unmarshal(line, &msg); err != nil {
			c.shutdown(fmt.Errorf("avenor control: invalid json line: %w", err))
			return
		}
		notification := len(msg.ID) == 0 || string(msg.ID) == "null"
		if msg.Method == "event" && notification {
			var params map[string]any
			if len(msg.Params) > 0 && string(msg.Params) != "null" {
				if err := json.Unmarshal(msg.Params, &params); err != nil {
					continue
				}
			}
			if params == nil {
				params = map[string]any{}
			}
			c.deliverNotification(params)
			continue
		}
		if msg.Method != "" && notification {
			continue
		}
		if len(msg.ID) == 0 || string(msg.ID) == "null" {
			continue
		}
		id, ok := decodeRequestID(msg.ID)
		if !ok {
			continue
		}
		resp := rpcResponse{Result: msg.Result}
		if msg.Error != nil {
			resp.Err = msg.Error
		}
		c.mu.Lock()
		ch, found := c.pending[id]
		if found {
			delete(c.pending, id)
		}
		c.mu.Unlock()
		if found {
			ch <- resp
		}
	}
	err := scanner.Err()
	if err == nil {
		err = io.EOF
	}
	c.shutdown(fmt.Errorf("avenor control connection closed: %w", err))
}

func decodeRequestID(raw json.RawMessage) (int64, bool) {
	var id int64
	if err := json.Unmarshal(raw, &id); err == nil {
		return id, true
	}
	var text string
	if err := json.Unmarshal(raw, &text); err != nil {
		return 0, false
	}
	parsed, err := strconv.ParseInt(text, 10, 64)
	if err != nil {
		return 0, false
	}
	return parsed, true
}

func (c *Control) deliverNotification(params map[string]any) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return
	}
	for sub := range c.subs {
		select {
		case sub <- params:
		default:
			select {
			case <-sub:
			default:
			}
			select {
			case sub <- params:
			default:
			}
		}
	}
}

func (c *Control) nextRequestID() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.nextID++
	return c.nextID
}

func (c *Control) removePending(id int64) {
	c.mu.Lock()
	delete(c.pending, id)
	c.mu.Unlock()
}

func (c *Control) call(ctx context.Context, method string, params any, out any) error {
	ctx, cancel := withDefaultDeadline(ctx)
	defer cancel()

	id := c.nextRequestID()
	respCh := make(chan rpcResponse, 1)
	c.mu.Lock()
	if c.closed {
		err := c.closeErr
		c.mu.Unlock()
		if err == nil {
			err = errors.New("avenor control connection closed")
		}
		return err
	}
	c.pending[id] = respCh
	c.mu.Unlock()

	req := map[string]any{"jsonrpc": "2.0", "id": id, "method": method}
	if params != nil {
		req["params"] = params
	}
	data, err := json.Marshal(req)
	if err != nil {
		c.removePending(id)
		return err
	}
	data = append(data, '\n')

	c.writeMu.Lock()
	_, err = c.conn.Write(data)
	c.writeMu.Unlock()
	if err != nil {
		c.removePending(id)
		c.shutdown(fmt.Errorf("avenor control write failed: %w", err))
		return err
	}

	select {
	case resp := <-respCh:
		if resp.Err != nil {
			return resp.Err
		}
		if out != nil && len(resp.Result) > 0 {
			if err := json.Unmarshal(resp.Result, out); err != nil {
				return fmt.Errorf("avenor control %s: decode result: %w", method, err)
			}
		}
		return nil
	case <-ctx.Done():
		c.removePending(id)
		return ctx.Err()
	}
}

// List returns the supervisor's runtime rows.
func (c *Control) List(ctx context.Context) ([]map[string]any, error) {
	var rows []map[string]any
	if err := c.call(ctx, "list", map[string]any{}, &rows); err != nil {
		return nil, err
	}
	if rows == nil {
		rows = []map[string]any{}
	}
	return rows, nil
}

// History returns a bounded window of one runtime's events.
func (c *Control) History(ctx context.Context, runtimeID string, afterSeq int64, limit int) (HistoryPage, error) {
	params := map[string]any{"runtime_id": runtimeID}
	if afterSeq > 0 {
		params["after_seq"] = afterSeq
	}
	if limit > 0 {
		params["limit"] = limit
	}
	var page HistoryPage
	if err := c.call(ctx, "history", params, &page); err != nil {
		return HistoryPage{}, err
	}
	if page.Events == nil {
		page.Events = []map[string]any{}
	}
	if page.RuntimeID == "" {
		page.RuntimeID = runtimeID
	}
	return page, nil
}

// Result returns the lossless terminal result for a runtime.
func (c *Control) Result(ctx context.Context, runtimeID string) (map[string]any, error) {
	params := map[string]any{}
	if runtimeID != "" {
		params["runtime_id"] = runtimeID
	}
	var out map[string]any
	if err := c.call(ctx, "result", params, &out); err != nil {
		return nil, err
	}
	if out == nil {
		out = map[string]any{}
	}
	return out, nil
}

// Subscribe starts an unfiltered live event subscription. The returned
// channel closes when the connection closes.
func (c *Control) Subscribe(ctx context.Context) (<-chan map[string]any, error) {
	ch := make(chan map[string]any, subscribeBufferSize)
	c.mu.Lock()
	if c.closed {
		err := c.closeErr
		c.mu.Unlock()
		if err == nil {
			err = errors.New("avenor control connection closed")
		}
		return nil, err
	}
	c.subs[ch] = struct{}{}
	c.mu.Unlock()

	if err := c.call(ctx, "subscribe", map[string]any{}, nil); err != nil {
		c.removeSub(ch)
		return nil, err
	}
	return ch, nil
}

func (c *Control) removeSub(ch chan map[string]any) {
	c.mu.Lock()
	if _, ok := c.subs[ch]; ok {
		delete(c.subs, ch)
		close(ch)
	}
	c.mu.Unlock()
}
