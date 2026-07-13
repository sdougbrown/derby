package avenor

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

const maxRPCResponseBytes = 1 << 20

type rpcClient struct {
	conn   net.Conn
	reader *bufio.Reader
	mu     sync.Mutex
	nextID atomic.Int64
}

func newRPCClient(ctx context.Context, socketPath string) (*rpcClient, error) {
	dialer := net.Dialer{}
	conn, err := dialer.DialContext(ctx, "unix", socketPath)
	if err != nil {
		return nil, fmt.Errorf("dial control socket: %w", err)
	}
	return &rpcClient{conn: conn, reader: bufio.NewReaderSize(conn, 32*1024)}, nil
}

func (c *rpcClient) Call(ctx context.Context, method string, params any, result any) error {
	if method == "" {
		return fmt.Errorf("JSON-RPC method is required")
	}
	id := c.nextID.Add(1)
	request, err := json.Marshal(rpcRequest{JSONRPC: "2.0", Method: method, Params: params, ID: id})
	if err != nil {
		return fmt.Errorf("marshal JSON-RPC request: %w", err)
	}
	deadline, hasDeadline := ctx.Deadline()
	c.mu.Lock()
	defer c.mu.Unlock()
	if hasDeadline {
		if err := c.conn.SetDeadline(deadline); err != nil {
			return err
		}
	} else {
		if err := c.conn.SetDeadline(noDeadline); err != nil {
			return err
		}
	}
	if _, err := c.conn.Write(append(request, '\n')); err != nil {
		return fmt.Errorf("write JSON-RPC request: %w", err)
	}
	line, err := readRPCLine(c.reader)
	if err != nil {
		return fmt.Errorf("read JSON-RPC response: %w", err)
	}
	var response rpcResponse
	if err := json.Unmarshal(line, &response); err != nil {
		return fmt.Errorf("decode JSON-RPC response: %w", err)
	}
	if response.JSONRPC != "2.0" || response.ID != id {
		return fmt.Errorf("mismatched JSON-RPC response")
	}
	if response.Error != nil {
		return rpcError{Code: response.Error.Code, Message: response.Error.Message}
	}
	if result != nil {
		if len(response.Result) == 0 {
			return fmt.Errorf("JSON-RPC result is missing")
		}
		if err := json.Unmarshal(response.Result, result); err != nil {
			return fmt.Errorf("decode JSON-RPC result: %w", err)
		}
	}
	return nil
}
func (c *rpcClient) Close() error { return c.conn.Close() }

func readRPCLine(reader *bufio.Reader) ([]byte, error) {
	line := make([]byte, 0, 32*1024)
	for {
		fragment, err := reader.ReadSlice('\n')
		line = append(line, fragment...)
		if len(line) > maxRPCResponseBytes {
			for err == bufio.ErrBufferFull {
				_, err = reader.ReadSlice('\n')
			}
			return nil, fmt.Errorf("JSON-RPC response exceeds %d bytes", maxRPCResponseBytes)
		}
		if err == nil {
			return line, nil
		}
		if err != bufio.ErrBufferFull {
			return nil, err
		}
	}
}

var noDeadline = func() (zero time.Time) { return }()

type rpcRequest struct {
	JSONRPC string `json:"jsonrpc"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
	ID      int64  `json:"id"`
}
type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcErrorInfo   `json:"error,omitempty"`
	ID      int64           `json:"id"`
}
type rpcErrorInfo struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}
type rpcError struct {
	Code    int
	Message string
}

func (e rpcError) Error() string { return fmt.Sprintf("json-rpc error %d: %s", e.Code, e.Message) }
