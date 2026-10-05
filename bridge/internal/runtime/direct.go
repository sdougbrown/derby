package runtime

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/runconfig"
)

// ChatClient is the model boundary for the direct backend. Implementations own
// provider authentication; the runtime never sees credentials.
type ChatClient interface {
	Complete(ctx context.Context, request DirectChatRequest) (string, error)
}

// DirectChatRequest is the sanitized, per-turn model input. Only the prompt and
// resolved model choice cross this boundary.
type DirectChatRequest struct {
	Model  string
	Prompt string
	// Images are data URLs inlined at the bridge-provider boundary; the
	// frozen wire contract still carries staged attachment references only.
	Images []string
}

// directEventBuffer holds the maximum number of events one bounded answer can
// produce (1 MiB answer / 4 KiB chunks) plus the session-start event, so a
// large answer never overflows the buffer while the supervisor prepares the
// journal.
const directEventBuffer = 260

// DirectRuntime answers chat and explore turns with a single model call. It
// launches no process, owns no process group, and never persists process
// ownership: an interrupted direct turn is simply recovered by the scheduler.
type DirectRuntime struct {
	client ChatClient
	now    func() time.Time

	mu   sync.Mutex
	runs map[string]*directRun
}

func NewDirectRuntime(client ChatClient) *DirectRuntime {
	return &DirectRuntime{client: client, now: func() time.Time { return time.Now().UTC() }, runs: make(map[string]*directRun)}
}

func (d *DirectRuntime) ValidateConfig(config runconfig.ResolvedRunConfig) error {
	if err := config.Validate(); err != nil {
		return err
	}
	if config.WorkflowKind == runconfig.WorkflowExecute {
		return LaunchError{Code: LaunchCodeBackendUnavailable, Message: "direct backend supports only chat and explore workflows"}
	}
	if config.PermissionMode == "approval_required" {
		return LaunchError{Code: LaunchCodeBackendUnavailable, Message: "direct backend cannot request approvals"}
	}
	if config.ReasoningLevel != nil {
		return LaunchError{Code: LaunchCodeCapabilityStale, Message: "direct backend does not expose reasoning-level control"}
	}
	if config.AgentProfile != nil {
		return LaunchError{Code: LaunchCodeProfileUnavailable, Message: "direct backend does not support agent profiles"}
	}
	return nil
}

func (d *DirectRuntime) Launch(ctx context.Context, request LaunchRequest, persist PersistOwnership) (Run, error) {
	if d.client == nil {
		return nil, LaunchError{Code: LaunchCodeBackendUnavailable, Message: "direct backend has no model client"}
	}
	if err := request.Validate(); err != nil {
		return nil, err
	}
	images, err := directAttachmentImages(request.AttachmentPaths)
	if err != nil {
		return nil, LaunchError{Code: LaunchCodeBackendUnavailable, Message: err.Error(), Err: err}
	}
	if request.ResumeSessionID != "" {
		return nil, LaunchError{Code: LaunchCodeBackendUnavailable, Message: "direct backend does not support session resume"}
	}
	d.mu.Lock()
	if _, exists := d.runs[request.JobID]; exists {
		d.mu.Unlock()
		return nil, LaunchError{Code: LaunchCodeOwnershipConflict, Message: "job already launched"}
	}
	runCtx, cancel := context.WithCancel(context.Background())
	run := &directRun{request: request, images: images, events: make(chan Event, directEventBuffer), done: make(chan struct{}), cancel: cancel, owner: d}
	d.runs[request.JobID] = run
	d.mu.Unlock()
	go run.serve(runCtx, d.client)
	return run, nil
}

func (d *DirectRuntime) Reconcile(context.Context, ProcessOwnership) (ReconcileResult, error) {
	// Direct turns never persist ownership, so there is never anything to
	// reconcile; report gone in case a stale record ever names this backend.
	return ReconcileResult{State: ReconcileGone}, nil
}

func (d *DirectRuntime) Shutdown(ctx context.Context) error {
	d.mu.Lock()
	runs := make([]*directRun, 0, len(d.runs))
	for _, run := range d.runs {
		runs = append(runs, run)
	}
	d.mu.Unlock()
	for _, run := range runs {
		select {
		case <-run.done:
		default:
			_ = run.Cancel(ctx, 0)
		}
	}
	return nil
}

func (d *DirectRuntime) remove(jobID string) {
	d.mu.Lock()
	delete(d.runs, jobID)
	d.mu.Unlock()
}

type directRun struct {
	request LaunchRequest
	images  []string
	owner   *DirectRuntime
	events  chan Event
	done    chan struct{}

	mu     sync.Mutex
	result Result
	closed bool
	cancel context.CancelFunc
}

func (r *directRun) Ownership() ProcessOwnership { return ProcessOwnership{} }

func (r *directRun) Events() <-chan Event { return r.events }

func (r *directRun) Wait(ctx context.Context) Result {
	select {
	case <-ctx.Done():
		return Result{Reason: FinishFailed, FailureCode: "wait_cancelled", Err: ctx.Err()}
	case <-r.done:
		r.mu.Lock()
		defer r.mu.Unlock()
		return r.result
	}
}

func (r *directRun) Cancel(context.Context, time.Duration) error {
	r.cancel()
	return nil
}

func (r *directRun) finish(result Result) {
	result.ProcessExited = true
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return
	}
	r.result = result
	r.closed = true
	close(r.events)
	close(r.done)
	r.mu.Unlock()
	r.owner.remove(r.request.JobID)
}

func (r *directRun) serve(ctx context.Context, client ChatClient) {
	sessionID := directSessionID(r.request.JobID)
	if !r.emit(Event{Kind: EventSessionStarted, SessionID: sessionID}) {
		return
	}
	model := "runtime-default"
	if r.request.ResolvedConfig.Model != nil && *r.request.ResolvedConfig.Model != "" {
		model = *r.request.ResolvedConfig.Model
	}
	text, err := client.Complete(ctx, DirectChatRequest{Model: model, Prompt: r.request.Prompt, Images: r.images})
	if ctx.Err() != nil {
		r.finish(Result{Reason: FinishCancelled, StopReason: "cancelled", Err: ctx.Err()})
		return
	}
	if err != nil {
		r.finish(Result{Reason: FinishFailed, FailureCode: "model_error", Err: err})
		return
	}
	for _, chunk := range directChunks(text) {
		if !r.emit(Event{Kind: EventAnswerDelta, SessionID: sessionID, Text: chunk}) {
			return
		}
	}
	r.finish(Result{Reason: FinishEndTurn, StopReason: "end_turn", SessionID: sessionID})
}

func (r *directRun) emit(event Event) bool {
	select {
	case r.events <- event:
		return true
	default:
		// The bounded event buffer is only drained after Launch returns; a
		// direct run that overflows it before anyone reads is a programming
		// error. Drop the remainder and fail the turn.
		r.finish(Result{Reason: FinishFailed, FailureCode: "event_overflow", Err: errDirectEventOverflow})
		return false
	}
}

// directAttachmentImages reads staged attachment files and encodes supported
// image types as data URLs for the model call. Non-image attachments are a
// hard error rather than a silent drop.
func directAttachmentImages(paths []string) ([]string, error) {
	if len(paths) == 0 {
		return nil, nil
	}
	images := make([]string, 0, len(paths))
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("read attachment %s: %w", filepath.Base(path), err)
		}
		mimeType := sniffImageMIME(data)
		if mimeType == "" {
			return nil, fmt.Errorf("attachment %s is not a supported image type", filepath.Base(path))
		}
		images = append(images, fmt.Sprintf("data:%s;base64,%s", mimeType, base64.StdEncoding.EncodeToString(data)))
	}
	return images, nil
}

func sniffImageMIME(data []byte) string {
	switch {
	case len(data) >= 3 && data[0] == 0xFF && data[1] == 0xD8 && data[2] == 0xFF:
		return "image/jpeg"
	case len(data) >= 8 && string(data[:8]) == "\x89PNG\r\n\x1a\n":
		return "image/png"
	case len(data) >= 6 && (string(data[:6]) == "GIF87a" || string(data[:6]) == "GIF89a"):
		return "image/gif"
	case len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP":
		return "image/webp"
	default:
		return ""
	}
}

func directSessionID(jobID string) string {
	sum := sha256.Sum256([]byte(jobID))
	return "dir_" + hex.EncodeToString(sum[:8])
}

// directChunks splits an answer into bounded deltas so journaling and SSE
// projection see the same event shapes an Avenor run produces.
func directChunks(text string) []string {
	const chunkSize = 4096
	if len(text) <= chunkSize {
		if text == "" {
			return nil
		}
		return []string{text}
	}
	var chunks []string
	for len(text) > chunkSize {
		chunks = append(chunks, text[:chunkSize])
		text = text[chunkSize:]
	}
	if text != "" {
		chunks = append(chunks, text)
	}
	return chunks
}

var errDirectEventOverflow = errors.New("direct runtime event buffer overflowed")
