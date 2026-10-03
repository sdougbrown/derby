package avenor

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"sync"
	"time"

	derbyruntime "github.com/sdougbrown/derby/bridge/internal/runtime"
)

// sessionHost owns one live Avenor supervisor and its parked runtime between
// turns of a single conversation. The supervisor process, its control client,
// the private event pipe, and the raw event stream state all live here so a
// follow-up turn can resume the same backend session with a control `prompt`
// instead of a fresh spawn. The host outlives individual runs; it is torn down
// on turn failure, cancellation, Derby-side idle TTL, or adapter shutdown.
type sessionHost struct {
	adapter        *Adapter
	conversationID string
	cmd            *exec.Cmd
	client         *rpcClient
	runtimeID      string
	sessionID      string
	reader         *os.File
	eventPath      string
	processDone    <-chan error
	drains         <-chan error
	stream         *rawEventStream
	model          *string

	ctx       context.Context
	cancelCtx context.CancelFunc

	mu         sync.Mutex
	subscriber chan sessionEvent
	closed     bool
	lastUsed   time.Time
	exitErr    error

	once      sync.Once
	tornDown  chan struct{}
	drainOnce sync.Once
}

// sessionEvent is one translated item from the persistent raw event stream:
// either a sanitized runtime event or the turn-terminal signal.
type sessionEvent struct {
	event  *derbyruntime.Event
	signal *terminalSignal
}

func newSessionHost(adapter *Adapter, conversationID string, cmd *exec.Cmd, client *rpcClient, reader *os.File, eventPath string, processDone <-chan error, drains <-chan error, model *string) *sessionHost {
	ctx, cancel := context.WithCancel(context.Background())
	return &sessionHost{
		adapter:        adapter,
		conversationID: conversationID,
		cmd:            cmd,
		client:         client,
		reader:         reader,
		eventPath:      eventPath,
		processDone:    processDone,
		drains:         drains,
		model:          model,
		stream:         &rawEventStream{},
		ctx:            ctx,
		cancelCtx:      cancel,
		tornDown:       make(chan struct{}),
	}
}

// serve tails the raw event stream for the life of the session and routes
// translated items to the active run. While the session is parked with no
// active run, a terminal signal means the runtime is no longer promptable and
// the session is torn down.
func (h *sessionHost) serve() {
	output := make(chan sessionEvent, 128)
	tailError := make(chan error, 1)
	go func() {
		defer close(output)
		defer close(tailError)
		tailRawEvents(h.ctx, h.reader, h.runtimeID, h.model, h.adapter.rawEventLimit, output, tailError)
	}()
	for {
		select {
		case item := <-output:
			h.dispatch(item.event, item.signal)
		case err := <-tailError:
			if err == nil {
				return
			}
			h.failStream(err)
			return
		case <-h.tornDown:
			return
		}
	}
}

// watch reacts to the supervisor process exiting on its own. Teardown owns the
// normal shutdown path; this only covers the supervisor dying unexpectedly.
func (h *sessionHost) watch() {
	select {
	case err := <-h.processDone:
		h.mu.Lock()
		already := h.closed
		h.closed = true
		sub := h.subscriber
		h.subscriber = nil
		h.mu.Unlock()
		if already {
			return
		}
		h.mu.Lock()
		h.exitErr = err
		h.mu.Unlock()
		h.cancelCtx()
		h.cleanup()
		if sub != nil {
			result := derbyruntime.Result{Reason: derbyruntime.FinishFailed, FailureCode: "runtime_exit", ProcessExited: true}
			if err != nil {
				result.Err = err
			}
			sub <- sessionEvent{signal: &terminalSignal{result: result}}
		}
	case <-h.tornDown:
	}
}

// dispatch routes a translated item to the active run.
func (h *sessionHost) dispatch(event *derbyruntime.Event, signal *terminalSignal) {
	h.mu.Lock()
	sub := h.subscriber
	h.mu.Unlock()
	if sub == nil {
		if signal != nil {
			h.teardown()
		}
		return
	}
	if event != nil {
		select {
		case sub <- sessionEvent{event: event}:
		case <-h.tornDown:
			return
		}
	}
	if signal != nil {
		select {
		case sub <- sessionEvent{signal: signal}:
		case <-h.tornDown:
		}
	}
}

// failStream reports an unreadable or hostile event stream: the active run
// fails, or an idle session is torn down.
func (h *sessionHost) failStream(err error) {
	h.mu.Lock()
	sub := h.subscriber
	h.mu.Unlock()
	if sub == nil {
		h.teardown()
		return
	}
	select {
	case sub <- sessionEvent{signal: &terminalSignal{result: derbyruntime.Result{Reason: derbyruntime.FinishFailed, FailureCode: "invalid_runtime_event", Err: err}}}:
	case <-h.tornDown:
	}
}

func (h *sessionHost) bind(sub chan sessionEvent) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed || h.subscriber != nil {
		return false
	}
	h.subscriber = sub
	h.lastUsed = h.adapter.now()
	return true
}

func (h *sessionHost) unbind() {
	h.mu.Lock()
	h.subscriber = nil
	h.lastUsed = h.adapter.now()
	h.mu.Unlock()
}

func (h *sessionHost) idle() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return !h.closed && h.subscriber == nil
}

// prompt queues a follow-up turn on the parked runtime.
func (h *sessionHost) prompt(ctx context.Context, text string) error {
	callCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var result map[string]any
	return h.client.Call(callCtx, "prompt", map[string]any{"runtime_id": h.runtimeID, "text": text}, &result)
}

// teardown stops the supervisor, reaps the process group, releases the event
// pipe, and deregisters the session. Safe to call more than once.
func (h *sessionHost) teardown() {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return
	}
	h.closed = true
	h.subscriber = nil
	h.mu.Unlock()
	h.once.Do(h.teardownOnce)
}

func (h *sessionHost) teardownOnce() {
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	var ignored json.RawMessage
	_ = h.client.Call(shutdownCtx, "shutdown", nil, &ignored)
	cancel()
	_ = h.client.Close()
	h.cancelCtx()
	select {
	case err := <-h.processDone:
		h.setExitErr(err)
	case <-time.After(2 * time.Second):
		_ = terminateProcessGroup(h.cmd.Process.Pid)
		select {
		case err := <-h.processDone:
			h.setExitErr(err)
		case <-time.After(2 * time.Second):
			_ = killProcessGroup(h.cmd.Process.Pid)
			select {
			case err := <-h.processDone:
				h.setExitErr(err)
			case <-time.After(2 * time.Second):
				h.setExitErr(fmt.Errorf("Avenor process did not exit after SIGKILL"))
			}
		}
	}
	h.cleanup()
	close(h.tornDown)
}

func (h *sessionHost) setExitErr(err error) {
	h.mu.Lock()
	h.exitErr = err
	h.mu.Unlock()
}

func (h *sessionHost) exitError() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.exitErr
}

// cleanup releases session-owned resources after the process is gone.
func (h *sessionHost) cleanup() {
	h.drainOnce.Do(func() {
		for i := 0; i < 2; i++ {
			select {
			case err := <-h.drains:
				if err != nil {
					h.mu.Lock()
					if h.exitErr == nil {
						h.exitErr = err
					}
					h.mu.Unlock()
				}
			case <-time.After(time.Second):
			}
		}
	})
	_ = h.reader.Close()
	_ = os.Remove(h.eventPath)
	h.adapter.removeSession(h.conversationID, h)
}
