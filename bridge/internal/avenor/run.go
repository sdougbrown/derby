package avenor

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"

	derbyruntime "github.com/sdougbrown/derby/bridge/internal/runtime"
)

type cancelSpec struct{ grace time.Duration }
type terminalSignal struct{ result derbyruntime.Result }

type agentRun struct {
	adapter       *Adapter
	request       derbyruntime.LaunchRequest
	ownership     derbyruntime.ProcessOwnership
	cmd           *exec.Cmd
	client        *rpcClient
	runtimeID     string
	events        chan derbyruntime.Event
	resultMu      sync.Mutex
	result        derbyruntime.Result
	resultDone    chan struct{}
	finishOnce    sync.Once
	cancelOnce    sync.Once
	cancelRequest chan cancelSpec
	processDone   <-chan error
	drains        <-chan error
	eventPipe     *os.File
	eventPath     string
	context       context.Context
	cancelContext context.CancelFunc
}

func (r *agentRun) Ownership() derbyruntime.ProcessOwnership { return r.ownership }
func (r *agentRun) Events() <-chan derbyruntime.Event        { return r.events }
func (r *agentRun) Wait(ctx context.Context) derbyruntime.Result {
	select {
	case <-ctx.Done():
		return derbyruntime.Result{Reason: derbyruntime.FinishFailed, FailureCode: "wait_cancelled", Err: ctx.Err()}
	case <-r.resultDone:
		r.resultMu.Lock()
		defer r.resultMu.Unlock()
		return r.result
	}
}
func (r *agentRun) Cancel(ctx context.Context, grace time.Duration) error {
	if grace < 0 {
		grace = 0
	}
	r.cancelOnce.Do(func() { r.cancelRequest <- cancelSpec{grace: grace} })
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-r.resultDone:
		r.resultMu.Lock()
		defer r.resultMu.Unlock()
		if !r.result.ProcessExited {
			if r.result.Err != nil {
				return r.result.Err
			}
			return fmt.Errorf("Avenor process was not reaped")
		}
		return nil
	}
}

func (r *agentRun) monitor() {
	terminal := make(chan terminalSignal, 2)
	tailError := make(chan error, 1)
	tailDone := make(chan struct{})
	go func() {
		defer close(tailDone)
		tailRawEvents(r.context, r.eventPipe, r.runtimeID, r.request.ResolvedConfig.Model, r.adapter.rawEventLimit, r.events, terminal, tailError)
	}()
	ticker := time.NewTicker(r.adapter.pollInterval)
	defer ticker.Stop()
	missingPolls := 0
	pollErrors := 0
	for {
		select {
		case spec := <-r.cancelRequest:
			r.stopAndFinish(derbyruntime.Result{Reason: derbyruntime.FinishCancelled, StopReason: "cancelled"}, spec.grace, true, tailDone)
			return
		case signal := <-terminal:
			r.stopAndFinish(signal.result, time.Second, false, tailDone)
			return
		case err := <-tailError:
			r.stopAndFinish(derbyruntime.Result{Reason: derbyruntime.FinishFailed, FailureCode: "invalid_runtime_event", Err: err}, time.Second, true, tailDone)
			return
		case err := <-r.processDone:
			select {
			case signal := <-terminal:
				signal.result.ProcessExited = true
				r.finishWithoutProcess(signal.result, tailDone)
			case tailErr := <-tailError:
				r.finishWithoutProcess(derbyruntime.Result{Reason: derbyruntime.FinishFailed, FailureCode: "invalid_runtime_event", ProcessExited: true, Err: tailErr}, tailDone)
			case <-time.After(2 * time.Second):
				r.finishWithoutProcess(derbyruntime.Result{Reason: derbyruntime.FinishFailed, FailureCode: "runtime_exit", ProcessExited: true, Err: err}, tailDone)
			}
			return
		case <-ticker.C:
			found, status, err := r.pollRuntime()
			if err != nil {
				pollErrors++
				if pollErrors >= 3 {
					r.stopAndFinish(derbyruntime.Result{Reason: derbyruntime.FinishFailed, FailureCode: "control_socket_unavailable", Err: err}, time.Second, true, tailDone)
					return
				}
				continue
			}
			pollErrors = 0
			if !found {
				missingPolls++
				if missingPolls >= 3 {
					r.stopAndFinish(derbyruntime.Result{Reason: derbyruntime.FinishFailed, FailureCode: "runtime_disappeared"}, time.Second, false, tailDone)
					return
				}
			} else {
				missingPolls = 0
				switch status {
				case "failed", "error":
					r.stopAndFinish(derbyruntime.Result{Reason: derbyruntime.FinishFailed, FailureCode: "runtime_failed"}, time.Second, false, tailDone)
					return
				case "cancelled":
					r.stopAndFinish(derbyruntime.Result{Reason: derbyruntime.FinishCancelled, StopReason: "cancelled"}, time.Second, false, tailDone)
					return
				}
			}
		}
	}
}

func (r *agentRun) pollRuntime() (bool, string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var listed []listedRuntime
	if err := r.client.Call(ctx, "list", nil, &listed); err != nil {
		return false, "", err
	}
	for _, item := range listed {
		if item.RuntimeID == r.runtimeID {
			return true, item.Status, nil
		}
	}
	return false, "", nil
}

func (r *agentRun) stopAndFinish(result derbyruntime.Result, grace time.Duration, cancelRuntime bool, tailDone <-chan struct{}) {
	if cancelRuntime {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		var ignored json.RawMessage
		_ = r.client.Call(ctx, "cancel", map[string]string{"runtime_id": r.runtimeID}, &ignored)
		cancel()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	var ignored json.RawMessage
	_ = r.client.Call(ctx, "shutdown", nil, &ignored)
	cancel()
	_ = r.client.Close()
	if grace <= 0 {
		grace = 100 * time.Millisecond
	}
	select {
	case err := <-r.processDone:
		result.ProcessExited = true
		if result.Err == nil && err != nil && result.Reason == derbyruntime.FinishEndTurn {
			result.Err = err
			result.Reason = derbyruntime.FinishFailed
			result.FailureCode = "runtime_exit"
		}
		r.finishWithoutProcess(result, tailDone)
		return
	case <-time.After(grace):
	}
	_ = terminateProcessGroup(r.ownership.PGID)
	select {
	case <-r.processDone:
		result.ProcessExited = true
		r.finishWithoutProcess(result, tailDone)
		return
	case <-time.After(grace):
	}
	_ = killProcessGroup(r.ownership.PGID)
	select {
	case <-r.processDone:
		result.ProcessExited = true
	case <-time.After(2 * time.Second):
		result.Reason = derbyruntime.FinishFailed
		result.FailureCode = "process_reap_timeout"
		result.Err = fmt.Errorf("Avenor process did not exit after SIGKILL")
	}
	r.finishWithoutProcess(result, tailDone)
}

func (r *agentRun) finishWithoutProcess(result derbyruntime.Result, tailDone <-chan struct{}) {
	r.finishOnce.Do(func() {
		r.cancelContext()
		_ = r.eventPipe.Close()
		select {
		case <-tailDone:
		case <-time.After(time.Second):
			if result.Err == nil {
				result.Err = fmt.Errorf("runtime event drain did not stop")
				result.Reason = derbyruntime.FinishFailed
				result.FailureCode = "event_drain_timeout"
			}
		}
		for i := 0; i < 2; i++ {
			select {
			case err := <-r.drains:
				if err != nil && result.Err == nil {
					result.Err = err
					result.Reason = derbyruntime.FinishFailed
					result.FailureCode = "output_drain_failed"
				}
			case <-time.After(time.Second):
				if result.Err == nil {
					result.Err = fmt.Errorf("runtime output drain did not stop")
					result.Reason = derbyruntime.FinishFailed
					result.FailureCode = "output_drain_timeout"
				}
			}
		}
		_ = os.Remove(r.eventPath)
		close(r.events)
		r.resultMu.Lock()
		r.result = result
		r.resultMu.Unlock()
		r.adapter.mu.Lock()
		delete(r.adapter.runs, r.request.JobID)
		r.adapter.mu.Unlock()
		close(r.resultDone)
	})
}

func tailRawEvents(ctx context.Context, source io.Reader, expectedRuntimeID string, requestedModel *string, maxBytes int64, output chan<- derbyruntime.Event, terminal chan<- terminalSignal, fail chan<- error) {
	reader := bufio.NewReaderSize(source, 64*1024)
	stream := rawEventStream{expectedRuntimeID: expectedRuntimeID}
	var total int64
	for {
		line, readErr := readFollowLine(ctx, reader)
		if len(line) > 0 {
			total += int64(len(line)) + 1
			if total > maxBytes {
				fail <- fmt.Errorf("raw event stream exceeds %d bytes", maxBytes)
				return
			}
			event, signal, parseErr := stream.translate(line, requestedModel)
			if parseErr != nil {
				fail <- parseErr
				return
			}
			if event != nil {
				select {
				case output <- *event:
				case <-ctx.Done():
					return
				}
			}
			if signal != nil {
				select {
				case terminal <- *signal:
				case <-ctx.Done():
					return
				}
			}
		}
		if readErr != nil {
			if readErr == context.Canceled || readErr == context.DeadlineExceeded {
				return
			}
			fail <- readErr
			return
		}
	}
}

func readFollowLine(ctx context.Context, reader *bufio.Reader) ([]byte, error) {
	var line []byte
	for {
		fragment, err := reader.ReadSlice('\n')
		line = append(line, fragment...)
		if len(line) > 1<<20 {
			return nil, fmt.Errorf("Avenor event line exceeds 1048576 bytes")
		}
		if err == nil {
			return bytes.TrimSuffix(bytes.TrimSuffix(line, []byte{'\n'}), []byte{'\r'}), nil
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		if err == io.EOF || errors.Is(err, syscall.EAGAIN) || errors.Is(err, syscall.EWOULDBLOCK) {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(20 * time.Millisecond):
				continue
			}
		}
		return nil, err
	}
}

type rawEnvelope struct {
	Event                 string          `json:"event"`
	SessionID             string          `json:"session_id"`
	RuntimeID             string          `json:"runtime_id"`
	Seq                   *int64          `json:"seq"`
	Timestamp             *int64          `json:"ts"`
	Phase                 string          `json:"phase"`
	StopReason            string          `json:"stop_reason"`
	Content               json.RawMessage `json:"content"`
	AssistantMessageEvent json.RawMessage `json:"assistantMessageEvent"`
	Message               json.RawMessage `json:"message"`
	Delta                 json.RawMessage `json:"delta"`
}

type rawEventStream struct {
	expectedRuntimeID string
	canonical         bool
	latestSeq         int64
}

func (s *rawEventStream) translate(line []byte, requestedModel *string) (*derbyruntime.Event, *terminalSignal, error) {
	raw, err := decodeRawEvent(line)
	if err != nil {
		return nil, nil, err
	}
	skip, err := s.accept(raw)
	if err != nil || skip {
		return nil, nil, err
	}
	if s.canonical && compatibilityAlias(raw.Event) {
		return nil, nil, nil
	}
	return translateRawEnvelope(raw, requestedModel)
}

func (s *rawEventStream) accept(raw rawEnvelope) (bool, error) {
	if raw.RuntimeID != "" && s.expectedRuntimeID != "" && raw.RuntimeID != s.expectedRuntimeID {
		return false, fmt.Errorf("Avenor event runtime identity mismatch")
	}
	if raw.Seq == nil {
		if s.canonical {
			return false, fmt.Errorf("canonical Avenor event sequence is missing")
		}
		return false, nil
	}
	if *raw.Seq <= 0 {
		return false, fmt.Errorf("Avenor event sequence must be positive")
	}
	if s.expectedRuntimeID != "" && raw.RuntimeID == "" {
		return false, fmt.Errorf("canonical Avenor event runtime identity is missing")
	}
	if !s.canonical {
		s.canonical = true
		s.latestSeq = *raw.Seq
		return false, nil
	}
	if *raw.Seq <= s.latestSeq {
		return true, nil
	}
	s.latestSeq = *raw.Seq
	return false, nil
}

func compatibilityAlias(event string) bool {
	switch event {
	case "avenor.message.delta", "avenor.message.update", "avenor.tool.start", "avenor.tool.update", "avenor.tool.end":
		return true
	default:
		return false
	}
}

func decodeRawEvent(line []byte) (rawEnvelope, error) {
	if !utf8.Valid(line) {
		return rawEnvelope{}, fmt.Errorf("Avenor event is not UTF-8")
	}
	var raw rawEnvelope
	if err := json.Unmarshal(line, &raw); err != nil {
		return rawEnvelope{}, fmt.Errorf("decode Avenor event: %w", err)
	}
	if raw.Event == "" {
		return rawEnvelope{}, fmt.Errorf("Avenor event type is missing")
	}
	if len(raw.SessionID) > 256 {
		return rawEnvelope{}, fmt.Errorf("Avenor session identity is too long")
	}
	return raw, nil
}

func translateRawEvent(line []byte, requestedModel *string) (*derbyruntime.Event, *terminalSignal, error) {
	raw, err := decodeRawEvent(line)
	if err != nil {
		return nil, nil, err
	}
	return translateRawEnvelope(raw, requestedModel)
}

func translateRawEnvelope(raw rawEnvelope, requestedModel *string) (*derbyruntime.Event, *terminalSignal, error) {
	switch raw.Event {
	case "session.start":
		return &derbyruntime.Event{Kind: derbyruntime.EventSessionStarted, SessionID: raw.SessionID}, nil, nil
	case "agent.status":
		return &derbyruntime.Event{Kind: derbyruntime.EventStatus, SessionID: raw.SessionID, Phase: bounded(raw.Phase, 64)}, nil, nil
	case "agent.message_chunk":
		if len(raw.Content) == 0 || string(raw.Content) == "null" {
			var delta string
			if len(raw.Delta) == 0 || json.Unmarshal(raw.Delta, &delta) != nil {
				return nil, nil, fmt.Errorf("answer chunk text is missing")
			}
			if !utf8.ValidString(delta) {
				return nil, nil, fmt.Errorf("answer chunk is not UTF-8")
			}
			return &derbyruntime.Event{Kind: derbyruntime.EventAnswerDelta, SessionID: raw.SessionID, Text: delta}, nil, nil
		}
		var content struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if err := json.Unmarshal(raw.Content, &content); err != nil {
			return nil, nil, fmt.Errorf("decode answer chunk: %w", err)
		}
		if content.Type != "text" {
			return nil, nil, nil
		}
		if !utf8.ValidString(content.Text) {
			return nil, nil, fmt.Errorf("answer chunk is not UTF-8")
		}
		return &derbyruntime.Event{Kind: derbyruntime.EventAnswerDelta, SessionID: raw.SessionID, Text: content.Text}, nil, nil
	case "avenor.message.update":
		if err := verifyEventModel(raw.Message, requestedModel); err != nil {
			return nil, nil, err
		}
		var update struct {
			Type  string `json:"type"`
			Delta string `json:"delta"`
			Text  string `json:"text"`
		}
		if len(raw.AssistantMessageEvent) == 0 || json.Unmarshal(raw.AssistantMessageEvent, &update) != nil || update.Type != "text_delta" {
			return nil, nil, nil
		}
		text := update.Delta
		if text == "" {
			text = update.Text
		}
		if !utf8.ValidString(text) {
			return nil, nil, fmt.Errorf("answer delta is not UTF-8")
		}
		return &derbyruntime.Event{Kind: derbyruntime.EventAnswerDelta, SessionID: raw.SessionID, Text: text}, nil, nil
	case "session.end":
		if raw.StopReason == "" {
			return nil, nil, nil
		}
		result := resultForStopReason(raw.StopReason)
		result.SessionID = raw.SessionID
		return nil, &terminalSignal{result: result}, nil
	case "avenor.extension.error":
		return nil, &terminalSignal{result: derbyruntime.Result{Reason: derbyruntime.FinishFailed, SessionID: raw.SessionID, StopReason: "extension_error", FailureCode: "backend_extension_error"}}, nil
	default:
		return nil, nil, nil
	}
}
func verifyEventModel(message json.RawMessage, requested *string) error {
	if requested == nil || *requested == "" || *requested == "runtime-default" || len(message) == 0 {
		return nil
	}
	var value struct {
		Model    string `json:"model"`
		Provider string `json:"provider"`
	}
	if json.Unmarshal(message, &value) != nil || value.Model == "" {
		return nil
	}
	want := *requested
	if slash := strings.LastIndex(want, "/"); slash >= 0 {
		want = want[slash+1:]
	}
	if value.Model != want {
		return derbyruntime.LaunchError{Code: derbyruntime.LaunchCodeModelUnsupported, Message: "runtime reported a model different from the immutable selection"}
	}
	return nil
}
func resultForStopReason(reason string) derbyruntime.Result {
	switch reason {
	case "end_turn", "completed", "stop":
		return derbyruntime.Result{Reason: derbyruntime.FinishEndTurn, StopReason: reason}
	case "cancelled", "canceled":
		return derbyruntime.Result{Reason: derbyruntime.FinishCancelled, StopReason: reason}
	case "timeout":
		return derbyruntime.Result{Reason: derbyruntime.FinishTimeout, StopReason: reason, FailureCode: "runtime_timeout"}
	default:
		return derbyruntime.Result{Reason: derbyruntime.FinishFailed, StopReason: bounded(reason, 128), FailureCode: "runtime_failed"}
	}
}
func bounded(value string, limit int) string {
	if len(value) <= limit {
		return value
	}
	return value[:limit]
}

var _ derbyruntime.Run = (*agentRun)(nil)
