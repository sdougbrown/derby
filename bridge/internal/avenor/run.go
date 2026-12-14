package avenor

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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
	host          *sessionHost
	events        chan derbyruntime.Event
	pump          chan sessionEvent
	terminal      chan terminalSignal
	resultMu      sync.Mutex
	result        derbyruntime.Result
	resultDone    chan struct{}
	finishOnce    sync.Once
	cancelOnce    sync.Once
	cancelRequest chan cancelSpec
	context       context.Context
	cancelContext context.CancelFunc
	pumpDone      chan struct{}
}

func newAgentRun(adapter *Adapter, request derbyruntime.LaunchRequest, ownership derbyruntime.ProcessOwnership, host *sessionHost) *agentRun {
	ctx, cancel := context.WithCancel(context.Background())
	return &agentRun{
		adapter:       adapter,
		request:       request,
		ownership:     ownership,
		host:          host,
		events:        make(chan derbyruntime.Event, 128),
		pump:          make(chan sessionEvent),
		terminal:      make(chan terminalSignal, 2),
		resultDone:    make(chan struct{}),
		cancelRequest: make(chan cancelSpec, 1),
		context:       ctx,
		cancelContext: cancel,
		pumpDone:      make(chan struct{}),
	}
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

func (r *agentRun) pumpEvents() {
	defer close(r.pumpDone)
	for {
		select {
		case ev, ok := <-r.pump:
			if !ok {
				return
			}
			if ev.event != nil {
				select {
				case r.events <- *ev.event:
				case <-r.context.Done():
					return
				}
				continue
			}
			if ev.signal == nil {
				continue
			}
			select {
			case r.terminal <- *ev.signal:
			case <-r.context.Done():
			}
			return
		case <-r.context.Done():
			return
		}
	}
}

func (r *agentRun) monitor() {
	ticker := time.NewTicker(r.adapter.pollInterval)
	defer ticker.Stop()
	var timeout <-chan time.Time
	if seconds := r.request.ResolvedConfig.TimeoutSeconds; seconds > 0 {
		timer := time.NewTimer(time.Duration(seconds) * time.Second)
		defer timer.Stop()
		timeout = timer.C
	}
	missingPolls := 0
	pollErrors := 0
	for {
		select {
		case spec := <-r.cancelRequest:
			r.cancelTurn(spec.grace)
			return
		case signal := <-r.terminal:
			r.finishTurn(signal.result)
			return
		case <-timeout:
			r.failTurn(derbyruntime.Result{Reason: derbyruntime.FinishTimeout, StopReason: "timeout", FailureCode: "runtime_timeout"})
			return
		case <-ticker.C:
			found, status, err := r.pollRuntime()
			if err != nil {
				pollErrors++
				if pollErrors >= 3 {
					r.failTurn(derbyruntime.Result{Reason: derbyruntime.FinishFailed, FailureCode: "control_socket_unavailable", Err: err})
					return
				}
				continue
			}
			pollErrors = 0
			if !found {
				missingPolls++
				if missingPolls >= 3 {
					r.failTurn(derbyruntime.Result{Reason: derbyruntime.FinishFailed, FailureCode: "runtime_disappeared"})
					return
				}
			} else {
				missingPolls = 0
				switch status {
				case "failed", "error":
					r.failTurn(derbyruntime.Result{Reason: derbyruntime.FinishFailed, FailureCode: "runtime_failed"})
					return
				case "cancelled":
					r.failTurn(derbyruntime.Result{Reason: derbyruntime.FinishCancelled, StopReason: "cancelled"})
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
	if err := r.host.client.Call(ctx, "list", nil, &listed); err != nil {
		return false, "", err
	}
	for _, item := range listed {
		if item.RuntimeID == r.host.runtimeID {
			return true, item.Status, nil
		}
	}
	return false, "", nil
}

// finishTurn ends a turn whose terminal signal arrived. Successful turns keep
// the session parked for the conversation's next prompt; every other outcome
// tears the session down.
func (r *agentRun) finishTurn(result derbyruntime.Result) {
	if result.Reason == derbyruntime.FinishEndTurn {
		r.host.unbind()
		r.finish(result)
		return
	}
	r.failTurn(result)
}

func (r *agentRun) failTurn(result derbyruntime.Result) {
	r.host.teardown()
	result.ProcessExited = true
	if err := r.host.exitError(); err != nil && result.Err == nil {
		result.Err = err
	}
	r.finish(result)
}

func (r *agentRun) cancelTurn(grace time.Duration) {
	if grace <= 0 {
		grace = 100 * time.Millisecond
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	var ignored json.RawMessage
	_ = r.host.client.Call(ctx, "cancel", map[string]string{"runtime_id": r.host.runtimeID}, &ignored)
	cancel()
	r.host.teardown()
	r.finish(derbyruntime.Result{Reason: derbyruntime.FinishCancelled, StopReason: "cancelled", ProcessExited: true})
}

func (r *agentRun) finish(result derbyruntime.Result) {
	r.finishOnce.Do(func() {
		r.cancelContext()
		select {
		case <-r.pumpDone:
		case <-time.After(time.Second):
		}
		close(r.events)
		// Leave the adapter before announcing the result, so a Shutdown that
		// follows Wait never cancels a run that has already finished.
		r.adapter.mu.Lock()
		delete(r.adapter.runs, r.request.JobID)
		r.adapter.mu.Unlock()
		r.resultMu.Lock()
		r.result = result
		r.resultMu.Unlock()
		close(r.resultDone)
	})
}

// tailRawEvents translates the raw event stream into ordered session items on
// a single channel: splitting events and terminal signals across channels
// would let a select reorder a turn's terminal ahead of its own events.
func tailRawEvents(ctx context.Context, source io.Reader, expectedRuntimeID string, requestedModel *string, maxBytes int64, output chan<- sessionEvent, fail chan<- error) {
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
			if event == nil && signal == nil {
				if readErr != nil {
					if readErr == context.Canceled || readErr == context.DeadlineExceeded {
						return
					}
					fail <- readErr
					return
				}
				continue
			}
			item := sessionEvent{event: event, signal: signal}
			select {
			case output <- item:
			case <-ctx.Done():
				return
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
