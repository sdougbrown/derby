package api

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/config"
	"github.com/sdougbrown/derby/bridge/internal/events"
	"github.com/sdougbrown/derby/bridge/internal/jobs"
	derbyruntime "github.com/sdougbrown/derby/bridge/internal/runtime"
)

func TestJobEventsInitialSnapshotLiveUpdateAndTerminalClose(t *testing.T) {
	root := seedCatalogState(t, seedOptions{})
	fake := derbyruntime.NewFakeRuntime()
	server, service := newRuntimeCatalogServer(t, root, fake, 1)
	conversation := createConversationForTest(t, server, "preset_20260712aa01c001", nil, "idem-events-conversation-0001")
	jobID := createJobForTest(t, server, conversation, "idem-events-job-0000000001")
	run := waitFakeRun(t, fake, jobID)
	if _, err := service.currentJobSnapshot(jobID, nil); err != nil {
		t.Fatal(err)
	}
	journal, err := service.openJobJournal(jobID)
	if err != nil {
		t.Fatal(err)
	}
	if err := service.ensureJournalBaseline(jobID, journal); err != nil {
		t.Fatal(err)
	}
	if _, _, err := journal.Replay(nil); err != nil {
		t.Fatal(err)
	}
	listener, client, runServer := serveTestServer(t, server)
	defer listener.Close()
	go func() { _ = runServer() }()

	unauthReq, err := http.NewRequest(http.MethodGet, "http://"+listener.Addr().String()+"/api/v1/jobs/"+jobID+"/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	unauthResp, err := client.Do(unauthReq)
	if err != nil {
		t.Fatal(err)
	}
	if unauthResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status = %d", unauthResp.StatusCode)
	}
	_ = unauthResp.Body.Close()

	stream := openEventStream(t, client, listener.Addr().String(), jobID, "")
	first := readStreamEvent(t, stream)
	if first.Type != events.EventTypeJobSnapshot || first.Payload.Job.State != jobs.StateWorking {
		t.Fatalf("first event = %+v", first)
	}
	if err := run.Emit(derbyruntime.Event{Kind: derbyruntime.EventAnswerDelta, Text: "hello"}); err != nil {
		t.Fatal(err)
	}
	second := waitStreamEventType(t, stream, events.EventTypeAnswerStart)
	third := waitStreamEventType(t, stream, events.EventTypeAnswerDelta)
	if second.Type != events.EventTypeAnswerStart || third.Type != events.EventTypeAnswerDelta {
		t.Fatalf("events = %+v %+v", second, third)
	}
	run.Finish(derbyruntime.Result{Reason: derbyruntime.FinishEndTurn})
	terminal := waitTerminalStreamEvent(t, stream)
	if terminal.Payload.Job.State != jobs.StateCompleted || terminal.Payload.Job.AnswerText != "hello" {
		t.Fatalf("terminal = %+v", terminal)
	}
	if _, err := readEnvelopeFromStream(stream); err != io.EOF {
		t.Fatalf("expected terminal close, got %v", err)
	}
}

func TestJobEventsReplayAndResetFromLastEventID(t *testing.T) {
	root := seedCatalogState(t, seedOptions{})
	fake := derbyruntime.NewFakeRuntime()
	server, _ := newRuntimeCatalogServer(t, root, fake, 1)
	conversation := createConversationForTest(t, server, "preset_20260712aa01c001", nil, "idem-replay-conversation-0001")
	jobID := createJobForTest(t, server, conversation, "idem-replay-job-0000000001")
	run := waitFakeRun(t, fake, jobID)
	listener, client, runServer := serveTestServer(t, server)
	defer listener.Close()
	go func() { _ = runServer() }()

	stream := openEventStream(t, client, listener.Addr().String(), jobID, "")
	snapshot := readStreamEvent(t, stream)
	if err := run.Emit(derbyruntime.Event{Kind: derbyruntime.EventAnswerDelta, Text: "hello"}); err != nil {
		t.Fatal(err)
	}
	delta := waitStreamEventType(t, stream, events.EventTypeAnswerDelta)
	_ = stream.Close()
	if delta.Type != events.EventTypeAnswerDelta {
		t.Fatalf("delta = %+v", delta)
	}
	if err := run.Emit(derbyruntime.Event{Kind: derbyruntime.EventAnswerDelta, Text: " world"}); err != nil {
		t.Fatal(err)
	}
	run.Finish(derbyruntime.Result{Reason: derbyruntime.FinishEndTurn})

	replay := openEventStream(t, client, listener.Addr().String(), jobID, delta.ID)
	replayed := readStreamEvent(t, replay)
	if replayed.Type != events.EventTypeJobSnapshot || replayed.Payload.Job.State != jobs.StateWorking {
		t.Fatalf("replayed = %+v", replayed)
	}
	cursor, err := events.ParseCursor(delta.ID)
	if err != nil {
		t.Fatal(err)
	}
	if replayed.PayloadEnvelope.StreamID != cursor.StreamID || replayed.PayloadEnvelope.EventID > cursor.EventID {
		t.Fatalf("replay cursor mismatch: %+v cursor=%+v", replayed.PayloadEnvelope, cursor)
	}
	_ = waitTerminalStreamEvent(t, replay)
	_ = replay.Close()

	startCursor, err := events.ParseCursor(snapshot.ID)
	if err != nil {
		t.Fatal(err)
	}
	reset := openEventStream(t, client, listener.Addr().String(), jobID, events.EventCursor{StreamID: startCursor.StreamID, EventID: 999}.String())
	resetEvent := readStreamEvent(t, reset)
	if resetEvent.Type != events.EventTypeJobSnapshot || resetEvent.Payload.Job.State != jobs.StateCompleted {
		t.Fatalf("reset = %+v", resetEvent)
	}
	_ = reset.Close()

	malformed := openEventStream(t, client, listener.Addr().String(), jobID, "not-a-cursor")
	malformedEvent := readStreamEvent(t, malformed)
	if malformedEvent.Type != events.EventTypeJobSnapshot {
		t.Fatalf("malformed reset = %+v", malformedEvent)
	}
	_ = malformed.Close()
}

func TestJobEventsKeepaliveAndWriteTimeoutExemption(t *testing.T) {
	root := seedCatalogState(t, seedOptions{})
	fake := derbyruntime.NewFakeRuntime()
	server, _ := newRuntimeCatalogServerWithOptions(t, root, fake, nil, 1, runtimeServerOptions{
		keepalive: 1200 * time.Millisecond,
		mutateConfig: func(cfg *config.Config) {
			cfg.Limits.HTTP.WriteTimeoutSeconds = 1
		},
	})
	conversation := createConversationForTest(t, server, "preset_20260712aa01c001", nil, "idem-keepalive-conversation")
	jobID := createJobForTest(t, server, conversation, "idem-keepalive-job-0000001")
	listener, client, runServer := serveTestServer(t, server)
	defer listener.Close()
	client.Timeout = 0
	go func() { _ = runServer() }()
	stream := openEventStream(t, client, listener.Addr().String(), jobID, "")
	_ = readStreamEvent(t, stream)
	comment, err := readCommentFromStream(stream)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(comment, "keepalive") {
		t.Fatalf("comment = %q", comment)
	}
	_ = stream.Close()
}

func TestJobEventsQueuedCancellationPersistsTerminalSnapshot(t *testing.T) {
	root := seedCatalogState(t, seedOptions{})
	fake := derbyruntime.NewFakeRuntime()
	server, _ := newRuntimeCatalogServer(t, root, fake, 1)
	conversation := createConversationForTest(t, server, "preset_20260712aa01c001", nil, "idem-queued-cancel-conversation")
	activeJobID := createJobForTest(t, server, conversation, "idem-queued-cancel-active-job")
	_ = waitFakeRun(t, fake, activeJobID)
	queuedJobID := createJobForTest(t, server, conversation, "idem-queued-cancel-waiting-job")
	listener, client, runServer := serveTestServer(t, server)
	defer listener.Close()
	go func() { _ = runServer() }()
	stream := openEventStream(t, client, listener.Addr().String(), queuedJobID, "")
	initial := readStreamEvent(t, stream)
	if initial.Type != events.EventTypeJobSnapshot || initial.Payload.Job.State != jobs.StateQueued {
		t.Fatalf("initial = %+v", initial)
	}
	cancelResp := authedJSONRequest(t, server, http.MethodPost, "/api/v1/jobs/"+queuedJobID+"/cancel", nil, map[string]string{"Idempotency-Key": "idem-queued-cancel-request"})
	if cancelResp.Code != http.StatusAccepted {
		t.Fatalf("cancel status = %d body=%s", cancelResp.Code, cancelResp.Body.String())
	}
	terminal := waitTerminalStreamEvent(t, stream)
	if terminal.Payload.Job.State != jobs.StateCancelled {
		t.Fatalf("terminal = %+v", terminal)
	}
	_ = stream.Close()
}

func TestJobEventsSubscriberLimitLeavesPollingCapacity(t *testing.T) {
	root := seedCatalogState(t, seedOptions{})
	fake := derbyruntime.NewFakeRuntime()
	server, _ := newRuntimeCatalogServerWithOptions(t, root, fake, nil, 1, runtimeServerOptions{hubMax: 1})
	conversation := createConversationForTest(t, server, "preset_20260712aa01c001", nil, "idem-stream-limit-conversation")
	jobID := createJobForTest(t, server, conversation, "idem-stream-limit-job-00001")
	_ = waitFakeRun(t, fake, jobID)
	listener, client, runServer := serveTestServer(t, server)
	defer listener.Close()
	go func() { _ = runServer() }()
	stream := openEventStream(t, client, listener.Addr().String(), jobID, "")
	_ = readStreamEvent(t, stream)

	req, err := http.NewRequest(http.MethodGet, "http://"+listener.Addr().String()+"/api/v1/jobs/"+jobID+"/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+testToken)
	response, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("second stream status = %d", response.StatusCode)
	}
	_ = response.Body.Close()
	poll := authedJSONRequest(t, server, http.MethodGet, "/api/v1/jobs/"+jobID, nil, nil)
	if poll.Code != http.StatusOK {
		t.Fatalf("poll status = %d body=%s", poll.Code, poll.Body.String())
	}
	_ = stream.Close()
}

func TestServerShutdownClosesActiveEventStreams(t *testing.T) {
	root := seedCatalogState(t, seedOptions{})
	fake := derbyruntime.NewFakeRuntime()
	server, _ := newRuntimeCatalogServer(t, root, fake, 1)
	conversation := createConversationForTest(t, server, "preset_20260712aa01c001", nil, "idem-stream-shutdown-conversation")
	jobID := createJobForTest(t, server, conversation, "idem-stream-shutdown-job-001")
	_ = waitFakeRun(t, fake, jobID)
	listener, client, runServer := serveTestServer(t, server)
	go func() { _ = runServer() }()
	stream := openEventStream(t, client, listener.Addr().String(), jobID, "")
	_ = readStreamEvent(t, stream)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := server.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := readEnvelopeFromStream(stream); err != io.EOF {
		t.Fatalf("stream remained open after shutdown: %v", err)
	}
	_ = stream.Close()
	_ = listener.Close()
}

func TestJobEventsCancellationConverges(t *testing.T) {
	root := seedCatalogState(t, seedOptions{})
	fake := derbyruntime.NewFakeRuntime()
	server, service := newRuntimeCatalogServer(t, root, fake, 1)
	conversation := createConversationForTest(t, server, "preset_20260712aa01c001", nil, "idem-cancel-stream-conversation")
	jobID := createJobForTest(t, server, conversation, "idem-cancel-stream-job-0001")
	_ = waitFakeRun(t, fake, jobID)
	journal, err := service.openJobJournal(jobID)
	if err != nil {
		t.Fatal(err)
	}
	if err := service.ensureJournalBaseline(jobID, journal); err != nil {
		t.Fatal(err)
	}
	listener, client, runServer := serveTestServer(t, server)
	defer listener.Close()
	go func() { _ = runServer() }()
	stream := openEventStream(t, client, listener.Addr().String(), jobID, "")
	_ = readStreamEvent(t, stream)
	cancelResp := authedJSONRequest(t, server, http.MethodPost, "/api/v1/jobs/"+jobID+"/cancel", nil, map[string]string{"Idempotency-Key": "idem-cancel-stream-request"})
	if cancelResp.Code != http.StatusAccepted {
		t.Fatalf("cancel status = %d body=%s", cancelResp.Code, cancelResp.Body.String())
	}
	terminal := waitTerminalStreamEvent(t, stream)
	if terminal.Payload.Job.State != jobs.StateCancelled {
		t.Fatalf("terminal = %+v", terminal)
	}
	_ = stream.Close()
}

type streamEnvelope struct {
	ID              string
	Type            events.EventType
	Payload         events.JobSnapshotPayload
	PayloadEnvelope events.Envelope
}

func openEventStream(t *testing.T, client *http.Client, addr, jobID, lastEventID string) io.ReadCloser {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		req, err := http.NewRequest(http.MethodGet, "http://"+addr+"/api/v1/jobs/"+jobID+"/events", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+testToken)
		if lastEventID != "" {
			req.Header.Set("Last-Event-ID", lastEventID)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode == http.StatusOK {
			return eventStream{Reader: bufio.NewReader(resp.Body), Closer: resp.Body}
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusServiceUnavailable {
			t.Fatalf("stream status = %d body=%s", resp.StatusCode, body)
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("stream never became ready")
	return nil
}

func readStreamEvent(t *testing.T, body io.Reader) streamEnvelope {
	t.Helper()
	env, err := readEnvelopeFromStream(body)
	if err != nil {
		t.Fatal(err)
	}
	return env
}

func waitStreamEventType(t *testing.T, body io.Reader, want events.EventType) streamEnvelope {
	t.Helper()
	for {
		env, err := readEnvelopeFromStream(body)
		if err != nil {
			t.Fatal(err)
		}
		if env.Type == want {
			return env
		}
	}
}

func waitTerminalStreamEvent(t *testing.T, body io.Reader) streamEnvelope {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		env, err := readEnvelopeFromStream(body)
		if err != nil {
			t.Fatal(err)
		}
		if env.Type == events.EventTypeJobSnapshot && env.Payload.Job.State.Terminal() {
			return env
		}
	}
	t.Fatal("terminal snapshot not received")
	return streamEnvelope{}
}

// eventStream buffers a stream once for its whole life. A reader made per
// call would keep bytes it read ahead, losing an event that arrived in the
// same packet as the one returned.
type eventStream struct {
	*bufio.Reader
	io.Closer
}

// streamReader reuses a stream's buffer when it has one.
func streamReader(body io.Reader) *bufio.Reader {
	if stream, ok := body.(eventStream); ok {
		return stream.Reader
	}
	return bufio.NewReader(body)
}

func readEnvelopeFromStream(body io.Reader) (streamEnvelope, error) {
	reader := streamReader(body)
	for {
		var id string
		var data strings.Builder
		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				return streamEnvelope{}, err
			}
			line = strings.TrimRight(line, "\r\n")
			if line == "" {
				break
			}
			if strings.HasPrefix(line, ":") {
				continue
			}
			field, value, ok := strings.Cut(line, ":")
			if !ok {
				continue
			}
			value = strings.TrimPrefix(value, " ")
			switch field {
			case "id":
				id = value
			case "data":
				data.WriteString(value)
			}
		}
		if data.Len() == 0 {
			continue
		}
		var envelope events.Envelope
		if err := json.Unmarshal([]byte(data.String()), &envelope); err != nil {
			return streamEnvelope{}, err
		}
		result := streamEnvelope{ID: id, Type: envelope.Type, PayloadEnvelope: envelope}
		if envelope.Type == events.EventTypeJobSnapshot {
			if err := json.Unmarshal(envelope.Payload, &result.Payload); err != nil {
				return streamEnvelope{}, err
			}
		}
		return result, nil
	}
}

func readCommentFromStream(body io.Reader) (string, error) {
	reader := streamReader(body)
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return "", err
		}
		line = strings.TrimRight(line, "\r\n")
		if strings.HasPrefix(line, ":") {
			return strings.TrimPrefix(line, ": "), nil
		}
	}
}
