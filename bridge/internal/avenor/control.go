package avenor

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"syscall"
	"time"
)

// ErrNoSupervisor reports that no Avenor supervisor socket is listening.
var ErrNoSupervisor = errors.New("avenor supervisor not available")

// ErrNotFound reports that a runtime is absent from the supervisor tree.
var ErrNotFound = errors.New("not_found")

// Owner record and authentication errors mirror Avenor's client contract.
var (
	ErrOwnerRecordMissing   = errors.New("owner record missing")
	ErrStaleOwnerRecord     = errors.New("stale owner record")
	ErrOwnerUnauthenticated = errors.New("owner unauthenticated")
	ErrUnsupportedOwnerAuth = errors.New("unsupported owner authentication")
	ErrOwnerAuthTimeout     = errors.New("owner authentication timed out")
	ErrLagged               = errors.New("avenor subscription lagged")
)

const (
	defaultCallTimeout  = 3 * time.Second
	maxControlLineBytes = 4 << 20
	subscribeBufferSize = 256

	ownerRecordVersion  = 1
	ownerRecordMaxBytes = 64 << 10
	OwnerAuthVersion    = 1

	CodePermissionDenied     = -32010
	CodeOwnerUnauthenticated = -32011
	CodeUnsupportedOwnerAuth = -32012
	CodeOwnerAuthTimeout     = -32013
)

// OwnerAttachTimeout bounds a whole owner attach: record load, dial, peer check
// and the authentication handshake, matching Avenor's client.
const OwnerAttachTimeout = 5 * time.Second

// RPCError is a JSON-RPC error returned by an Avenor control socket.
type RPCError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *RPCError) Error() string {
	return fmt.Sprintf("avenor rpc error %d: %s", e.Code, e.Message)
}

// OwnerRecord is the credential record Avenor publishes beside a control
// socket as <socket>.owner.json.
type OwnerRecord struct {
	Version        int            `json:"version"`
	Socket         string         `json:"socket"`
	SocketIdentity SocketIdentity `json:"socket_identity"`
	CapabilityID   string         `json:"capability_id"`
	Secret         string         `json:"secret"`
	OwnerPID       int            `json:"owner_pid"`
}

// SocketIdentity is a device/inode pair encoded as decimal strings so it
// survives JSON readers that truncate integers.
type SocketIdentity struct {
	Dev string `json:"dev"`
	Ino string `json:"ino"`
}

// OwnerAuthRequest and OwnerAuthResult are the authenticate_owner wire shapes.
type OwnerAuthRequest struct {
	Version      int    `json:"version"`
	CapabilityID string `json:"capability_id"`
	Secret       string `json:"secret"`
}

type OwnerAuthResult struct {
	Version       int    `json:"version"`
	Authenticated bool   `json:"authenticated"`
	CapabilityID  string `json:"capability_id"`
}

// OwnerAuthError reports a rejection from authenticate_owner. Unwrap returns
// ErrOwnerUnauthenticated, ErrUnsupportedOwnerAuth or ErrOwnerAuthTimeout.
type OwnerAuthError struct {
	Code   int
	Reason string
	kind   error
}

func (e *OwnerAuthError) Error() string {
	if e.Reason != "" {
		return fmt.Sprintf("avenor owner authentication: %s (%s)", e.kind, e.Reason)
	}
	return fmt.Sprintf("avenor owner authentication: %s", e.kind)
}

func (e *OwnerAuthError) Unwrap() error { return e.kind }

// ForeignPeerError reports that a control socket is served by another uid.
type ForeignPeerError struct {
	SocketPath string
	PeerUID    uint32
	EUID       uint32
}

func (e *ForeignPeerError) Error() string {
	return fmt.Sprintf("control socket %s peer uid %d does not match euid %d", e.SocketPath, e.PeerUID, e.EUID)
}

// ownerCapability is the credential loaded from an owner record.
type ownerCapability struct {
	ID     string
	Secret string
}

// Seams the owner attach tests replace. Production leaves them at their
// defaults.
var (
	peerUIDFunc           = peerUID
	beforeOwnerAttachDial = func() {}
)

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

	writeLock chan struct{}
	mu        sync.Mutex
	nextID    int64
	pending   map[int64]chan rpcResponse
	subs      map[*Subscription]struct{}
	closed    bool
	closeErr  error

	capabilityID string

	shutdownOnce sync.Once
	readerDone   chan struct{}
}

// OwnerRecordPath is the record published beside socketPath.
func OwnerRecordPath(socketPath string) string { return socketPath + ".owner.json" }

// LoadOwnerRecord validates and decodes the owner record published beside
// socketPath using Avenor's publication rules.
func LoadOwnerRecord(socketPath string) (OwnerRecord, error) {
	path := OwnerRecordPath(socketPath)
	if err := rejectSymlinkedParent(path); err != nil {
		return OwnerRecord{}, fmt.Errorf("%w: %v", ErrStaleOwnerRecord, err)
	}
	inspected, err := inspectOwnerRecord(path)
	if err != nil {
		return OwnerRecord{}, err
	}
	file, err := os.Open(path)
	if err != nil {
		return OwnerRecord{}, fmt.Errorf("%w: open %s: %v", ErrStaleOwnerRecord, path, err)
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil {
		return OwnerRecord{}, fmt.Errorf("%w: stat %s: %v", ErrStaleOwnerRecord, path, err)
	}
	if !os.SameFile(inspected, opened) {
		return OwnerRecord{}, fmt.Errorf("%w: %s changed while reading", ErrStaleOwnerRecord, path)
	}

	decoder := json.NewDecoder(io.LimitReader(file, ownerRecordMaxBytes))
	decoder.DisallowUnknownFields()
	var record OwnerRecord
	if err := decoder.Decode(&record); err != nil {
		return OwnerRecord{}, fmt.Errorf("%w: decode %s: %v", ErrStaleOwnerRecord, path, err)
	}
	if record.Version != ownerRecordVersion {
		return OwnerRecord{}, fmt.Errorf("%w: %s has version %d", ErrStaleOwnerRecord, path, record.Version)
	}
	if record.Socket != socketPath {
		return OwnerRecord{}, fmt.Errorf("%w: %s names socket %s", ErrStaleOwnerRecord, path, record.Socket)
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return OwnerRecord{}, fmt.Errorf("%w: %s has trailing data", ErrStaleOwnerRecord, path)
	}
	return record, nil
}

func rejectSymlinkedParent(path string) error {
	parent := filepath.Dir(path)
	info, err := os.Lstat(parent)
	if err != nil {
		return fmt.Errorf("stat %s: %w", parent, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("owner record path %s has a symlinked parent %s", path, parent)
	}
	return nil
}

func inspectOwnerRecord(path string) (os.FileInfo, error) {
	info, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("%w: %s", ErrOwnerRecordMissing, path)
		}
		return nil, fmt.Errorf("%w: stat %s: %v", ErrStaleOwnerRecord, path, err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: %s is not a regular file", ErrStaleOwnerRecord, path)
	}
	if info.Mode().Perm() != 0o600 {
		return nil, fmt.Errorf("%w: %s has mode %04o, want 0600", ErrStaleOwnerRecord, path, info.Mode().Perm())
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || st.Uid != uint32(os.Geteuid()) {
		return nil, fmt.Errorf("%w: %s is not owned by uid %d", ErrStaleOwnerRecord, path, os.Geteuid())
	}
	if info.Size() > ownerRecordMaxBytes {
		return nil, fmt.Errorf("%w: %s is too large", ErrStaleOwnerRecord, path)
	}
	return info, nil
}

// ValidateOwnerRecord requires socketPath to be the socket the record names.
func ValidateOwnerRecord(socketPath string, record OwnerRecord) error {
	info, err := os.Lstat(socketPath)
	if err != nil {
		return fmt.Errorf("%w: stat %s: %v", ErrStaleOwnerRecord, socketPath, err)
	}
	if info.Mode()&os.ModeSocket == 0 {
		return fmt.Errorf("%w: %s is not a socket", ErrStaleOwnerRecord, socketPath)
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("%w: stat %s: unsupported stat type", ErrStaleOwnerRecord, socketPath)
	}
	live := SocketIdentity{
		Dev: strconv.FormatUint(uint64(st.Dev), 10),
		Ino: strconv.FormatUint(st.Ino, 10),
	}
	if live != record.SocketIdentity {
		return fmt.Errorf("%w: %s does not match the published record", ErrStaleOwnerRecord, socketPath)
	}
	return nil
}

// DialOwner loads and validates the owner record beside socketPath, dials the
// socket, verifies the peer uid and socket identity, and authenticates as the
// owner. The whole attach is bounded by OwnerAttachTimeout.
func DialOwner(ctx context.Context, socketPath string) (*Control, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	deadline := time.Now().Add(OwnerAttachTimeout)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		deadline = ctxDeadline
	}
	ctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()

	record, err := LoadOwnerRecord(socketPath)
	if err != nil {
		return nil, err
	}
	if err := ValidateOwnerRecord(socketPath, record); err != nil {
		return nil, err
	}
	beforeOwnerAttachDial()

	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", socketPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.ENOTDIR) {
			return nil, fmt.Errorf("%w: %w", ErrNoSupervisor, err)
		}
		return nil, err
	}
	unixConn, ok := conn.(*net.UnixConn)
	if !ok {
		_ = conn.Close()
		return nil, fmt.Errorf("dial control socket %s: not a unix socket", socketPath)
	}
	uid, err := peerUIDFunc(unixConn)
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("read peer credentials for control socket %s: %w", socketPath, err)
	}
	if euid := uint32(os.Geteuid()); uid != euid {
		_ = conn.Close()
		return nil, &ForeignPeerError{SocketPath: socketPath, PeerUID: uid, EUID: euid}
	}
	// The path can be rebound between the pre-dial check and the dial, so the
	// connected socket must still be the record's before any credential is
	// presented.
	if err := ValidateOwnerRecord(socketPath, record); err != nil {
		_ = conn.Close()
		return nil, err
	}

	c := newControl(conn)
	go c.readLoop()
	if err := c.authenticateOwner(ctx, ownerCapability{ID: record.CapabilityID, Secret: record.Secret}); err != nil {
		_ = c.Close()
		return nil, err
	}
	c.setCapabilityID(record.CapabilityID)
	return c, nil
}

func newControl(conn net.Conn) *Control {
	return &Control{
		conn:       conn,
		writeLock:  make(chan struct{}, 1),
		pending:    make(map[int64]chan rpcResponse),
		subs:       make(map[*Subscription]struct{}),
		readerDone: make(chan struct{}),
	}
}

// CapabilityID reports the owner capability generation this connection
// authenticated with. A plain Dial has no capability id.
func (c *Control) CapabilityID() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.capabilityID
}

func (c *Control) setCapabilityID(id string) {
	c.mu.Lock()
	c.capabilityID = id
	c.mu.Unlock()
}

func (c *Control) authenticateOwner(ctx context.Context, cap ownerCapability) error {
	var res OwnerAuthResult
	params := OwnerAuthRequest{Version: OwnerAuthVersion, CapabilityID: cap.ID, Secret: cap.Secret}
	if err := c.call(ctx, "authenticate_owner", params, &res); err != nil {
		return classifyOwnerAuthError(err)
	}
	if !res.Authenticated || res.Version != OwnerAuthVersion || res.CapabilityID != cap.ID {
		return &OwnerAuthError{kind: ErrUnsupportedOwnerAuth, Reason: "unexpected-result"}
	}
	return nil
}

func classifyOwnerAuthError(err error) error {
	var rpcErr *RPCError
	if !errors.As(err, &rpcErr) {
		if errors.Is(err, context.DeadlineExceeded) {
			return &OwnerAuthError{kind: ErrOwnerAuthTimeout}
		}
		return err
	}
	reason := ""
	if len(rpcErr.Data) > 0 {
		var data struct {
			Reason string `json:"reason"`
		}
		if json.Unmarshal(rpcErr.Data, &data) == nil {
			reason = data.Reason
		}
	}
	switch rpcErr.Code {
	case CodeOwnerUnauthenticated:
		return &OwnerAuthError{Code: rpcErr.Code, Reason: reason, kind: ErrOwnerUnauthenticated}
	case CodeUnsupportedOwnerAuth:
		return &OwnerAuthError{Code: rpcErr.Code, Reason: reason, kind: ErrUnsupportedOwnerAuth}
	case CodeOwnerAuthTimeout:
		return &OwnerAuthError{Code: rpcErr.Code, Reason: reason, kind: ErrOwnerAuthTimeout}
	default:
		return &OwnerAuthError{Code: rpcErr.Code, Reason: reason, kind: ErrUnsupportedOwnerAuth}
	}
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
	c := newControl(conn)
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
			delete(c.subs, sub)
			sub.close(err)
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

// Subscription is one bounded live event subscription. Its channel closes when
// the subscription ends; Err reports why, including ErrLagged when events were
// dropped.
type Subscription struct {
	c         *Control
	runtimeID string
	ch        chan map[string]any
	done      chan struct{}

	mu     sync.Mutex
	err    error
	closed bool
}

func newSubscription(c *Control, runtimeID string) *Subscription {
	return &Subscription{
		c:         c,
		runtimeID: runtimeID,
		ch:        make(chan map[string]any, subscribeBufferSize),
		done:      make(chan struct{}),
	}
}

// Events returns the subscription's delivery channel.
func (s *Subscription) Events() <-chan map[string]any { return s.ch }

// Done closes when the subscription has closed, even while buffered events
// remain unread on Events.
func (s *Subscription) Done() <-chan struct{} { return s.done }

// Err reports why the subscription closed: ErrLagged on overflow or a
// subscriber.lagged notification, the control connection error on disconnect,
// or nil after Close.
func (s *Subscription) Err() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.err
}

// Close ends the subscription.
func (s *Subscription) Close() error {
	if s.c != nil {
		s.c.removeSub(s)
	}
	return nil
}

func (s *Subscription) matches(params map[string]any) bool {
	if s.runtimeID == "" {
		return true
	}
	runtimeID, _ := params["runtime_id"].(string)
	return runtimeID == "" || runtimeID == s.runtimeID
}

func (s *Subscription) offer(params map[string]any) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false
	}
	select {
	case s.ch <- params:
		return true
	default:
		s.closed = true
		s.err = ErrLagged
		close(s.done)
		close(s.ch)
		return false
	}
}

func (s *Subscription) close(err error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	s.err = err
	close(s.done)
	close(s.ch)
	s.mu.Unlock()
}

func (c *Control) deliverNotification(params map[string]any) {
	name, _ := params["event"].(string)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return
	}
	if name == "subscriber.lagged" {
		runtimeID, _ := params["runtime_id"].(string)
		for sub := range c.subs {
			if runtimeID == "" || sub.runtimeID == "" || sub.runtimeID == runtimeID {
				delete(c.subs, sub)
				sub.close(ErrLagged)
			}
		}
		return
	}
	for sub := range c.subs {
		if !sub.matches(params) {
			continue
		}
		if !sub.offer(params) {
			delete(c.subs, sub)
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

	if err := c.writeFrame(ctx, id, data); err != nil {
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

func (c *Control) writeFrame(ctx context.Context, id int64, data []byte) error {
	select {
	case c.writeLock <- struct{}{}:
	case <-ctx.Done():
		c.removePending(id)
		return ctx.Err()
	}
	defer func() { <-c.writeLock }()

	if err := ctx.Err(); err != nil {
		c.removePending(id)
		return err
	}
	if deadline, ok := ctx.Deadline(); ok {
		if err := c.conn.SetWriteDeadline(deadline); err != nil {
			c.removePending(id)
			c.shutdown(fmt.Errorf("avenor control write deadline failed: %w", err))
			return err
		}
	}
	cancelDone := make(chan struct{})
	stopCancel := context.AfterFunc(ctx, func() {
		_ = c.conn.SetWriteDeadline(time.Now())
		close(cancelDone)
	})
	_, err := c.conn.Write(data)
	if !stopCancel() {
		<-cancelDone
	}
	if err != nil {
		c.removePending(id)
		c.shutdown(fmt.Errorf("avenor control write failed: %w", err))
		return err
	}
	_ = c.conn.SetWriteDeadline(time.Time{})
	return nil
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

// SpawnParams are the control spawn request fields Derby uses, with Avenor's
// JSON names.
type SpawnParams struct {
	Backend        string `json:"backend,omitempty"`
	Prompt         string `json:"prompt,omitempty"`
	Dir            string `json:"dir"`
	Model          string `json:"model,omitempty"`
	Thinking       string `json:"thinking,omitempty"`
	SessionID      string `json:"session_id,omitempty"`
	Label          string `json:"label,omitempty"`
	IdempotencyKey string `json:"idempotency_key,omitempty"`
	AutoApprove    bool   `json:"auto_approve,omitempty"`
	OnEvent        string `json:"on_event,omitempty"`
}

// SpawnMCPParams is SpawnParams plus the placement selected for spawn_mcp.
type SpawnMCPParams struct {
	SpawnParams
	Placement string `json:"placement,omitempty"`
}

// SpawnResult is the control spawn result for one runtime.
type SpawnResult struct {
	RuntimeID        string `json:"runtime_id"`
	SessionID        string `json:"session_id"`
	OnEvent          string `json:"on_event"`
	SentinelFile     string `json:"sentinel_file"`
	BrokerURL        string `json:"broker_url,omitempty"`
	ParentWarning    string `json:"parent_warning,omitempty"`
	AnswerToken      string `json:"answer_token,omitempty"`
	CancelToken      string `json:"cancel_token,omitempty"`
	PromptToken      string `json:"prompt_token,omitempty"`
	Agent            string `json:"agent,omitempty"`
	AgentProfile     string `json:"agent_profile,omitempty"`
	Model            string `json:"model,omitempty"`
	Backend          string `json:"backend,omitempty"`
	EffectiveAgent   string `json:"effective_agent,omitempty"`
	EffectiveModel   string `json:"effective_model,omitempty"`
	EffectiveBackend string `json:"effective_backend,omitempty"`
}

// Spawn starts one runtime on an owner-authenticated supervisor.
func (c *Control) Spawn(ctx context.Context, params SpawnParams) (SpawnResult, error) {
	var result SpawnResult
	if err := c.call(ctx, "spawn", params, &result); err != nil {
		return SpawnResult{}, err
	}
	return result, nil
}

// SpawnMCP starts one runtime through spawn_mcp with a placement.
func (c *Control) SpawnMCP(ctx context.Context, params SpawnMCPParams) (SpawnResult, error) {
	var result SpawnResult
	if err := c.call(ctx, "spawn_mcp", params, &result); err != nil {
		return SpawnResult{}, err
	}
	return result, nil
}

// Prompt dispatches one prompt to a runtime.
func (c *Control) Prompt(ctx context.Context, runtimeID, text, mode, requestID string) error {
	params := struct {
		RuntimeID string `json:"runtime_id"`
		Text      string `json:"text"`
		Mode      string `json:"mode,omitempty"`
		RequestID string `json:"request_id,omitempty"`
	}{RuntimeID: runtimeID, Text: text, Mode: mode, RequestID: requestID}
	var result struct {
		Accepted bool `json:"accepted"`
	}
	if err := c.call(ctx, "prompt", params, &result); err != nil {
		return err
	}
	if !result.Accepted {
		return errors.New("avenor prompt: not accepted")
	}
	return nil
}

// Cancel cancels one runtime.
func (c *Control) Cancel(ctx context.Context, runtimeID string) error {
	var result struct {
		OK bool `json:"ok"`
	}
	if err := c.call(ctx, "cancel", map[string]any{"runtime_id": runtimeID}, &result); err != nil {
		return err
	}
	if !result.OK {
		return errors.New("avenor cancel: not acknowledged")
	}
	return nil
}

// AnswerPermission answers a pending permission request on one runtime.
func (c *Control) AnswerPermission(ctx context.Context, runtimeID, requestID, optionID string) error {
	return c.AnswerPermissionWithMessage(ctx, runtimeID, requestID, optionID, "")
}

// AnswerPermissionWithMessage answers a pending permission request with an
// optional note for the model.
func (c *Control) AnswerPermissionWithMessage(ctx context.Context, runtimeID, requestID, optionID, message string) error {
	params := struct {
		RuntimeID string `json:"runtime_id"`
		RequestID string `json:"request_id"`
		OptionID  string `json:"option_id"`
		Message   string `json:"message,omitempty"`
	}{RuntimeID: runtimeID, RequestID: requestID, OptionID: optionID, Message: message}
	var result struct {
		Accepted bool `json:"accepted"`
	}
	if err := c.call(ctx, "answer_permission", params, &result); err != nil {
		return err
	}
	if !result.Accepted {
		return errors.New("avenor answer_permission: not accepted")
	}
	return nil
}

// Status returns one runtime's status, or the supervisor snapshot when
// runtimeID is empty.
func (c *Control) Status(ctx context.Context, runtimeID string) (map[string]any, error) {
	params := map[string]any{}
	if runtimeID != "" {
		params["runtime_id"] = runtimeID
	}
	var out map[string]any
	if err := c.call(ctx, "status", params, &out); err != nil {
		return nil, err
	}
	if out == nil {
		out = map[string]any{}
	}
	return out, nil
}

type subscribeParams struct {
	RuntimeID string `json:"runtime_id"`
	Replay    bool   `json:"replay,omitempty"`
	Limit     int    `json:"limit,omitempty"`
	AfterSeq  int64  `json:"after_seq,omitempty"`
}

// Subscribe starts a live event subscription, optionally for one runtime and
// with replay after a sequence number.
func (c *Control) Subscribe(ctx context.Context, runtimeID string, replay bool, limit int, afterSeq int64) (*Subscription, error) {
	if runtimeID == "" && (replay || afterSeq > 0) {
		return nil, errors.New("subscribe: runtime_id is required with replay or after_seq")
	}
	sub := newSubscription(c, runtimeID)
	c.mu.Lock()
	if c.closed {
		err := c.closeErr
		c.mu.Unlock()
		if err == nil {
			err = errors.New("avenor control connection closed")
		}
		return nil, err
	}
	c.subs[sub] = struct{}{}
	c.mu.Unlock()

	params := subscribeParams{RuntimeID: runtimeID, Replay: replay, Limit: limit, AfterSeq: afterSeq}
	if err := c.call(ctx, "subscribe", params, nil); err != nil {
		c.removeSub(sub)
		return nil, err
	}
	return sub, nil
}

func (c *Control) removeSub(sub *Subscription) {
	c.mu.Lock()
	if _, ok := c.subs[sub]; ok {
		delete(c.subs, sub)
		sub.close(nil)
	}
	c.mu.Unlock()
}
