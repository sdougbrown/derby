package runtime

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/runconfig"
)

// FakeRuntime is deterministic test support for the durable job supervisor.
// It never starts OS processes.
type FakeRuntime struct {
	mu            sync.Mutex
	launches      []*FakeRun
	attempts      []LaunchRequest
	byJob         map[string]*FakeRun
	pending       map[string]bool
	ValidateError error
	LaunchError   error
	AfterPersist  func(LaunchRequest)
	Now           func() time.Time
}

func NewFakeRuntime() *FakeRuntime {
	return &FakeRuntime{byJob: make(map[string]*FakeRun), pending: make(map[string]bool), Now: func() time.Time { return time.Now().UTC() }}
}

func (f *FakeRuntime) ValidateConfig(config runconfig.ResolvedRunConfig) error {
	if f.ValidateError != nil {
		return f.ValidateError
	}
	return config.Validate()
}

func (f *FakeRuntime) Launch(_ context.Context, request LaunchRequest, persist PersistOwnership) (Run, error) {
	f.mu.Lock()
	f.attempts = append(f.attempts, request)
	f.mu.Unlock()
	if err := request.Validate(); err != nil {
		return nil, err
	}
	f.mu.Lock()
	if f.LaunchError != nil {
		err := f.LaunchError
		f.mu.Unlock()
		return nil, err
	}
	if _, exists := f.byJob[request.JobID]; exists || f.pending[request.JobID] {
		f.mu.Unlock()
		return nil, LaunchError{Code: LaunchCodeOwnershipConflict, Message: "job already launched"}
	}
	f.pending[request.JobID] = true
	index := len(f.launches) + len(f.pending)
	nonce := fmt.Sprintf("nonce_%032x", index)
	controlSocket := filepath.Join(filepath.Dir(request.ControlSocket), strings.TrimPrefix(nonce, "nonce_")+".sock")
	ownership := ProcessOwnership{
		SchemaVersion: OwnershipSchemaVersion,
		JobID:         request.JobID, ConversationID: request.ConversationID,
		BackendKind: request.ResolvedConfig.BackendKind,
		RunNonce:    nonce, PID: 1000 + index, PGID: 1000 + index,
		Executable: "/test/bin/avenor", ExecutableSHA256: fmt.Sprintf("%064x", index),
		CommandSHA256: HashCommand("/test/bin/avenor", []string{request.JobID}),
		StartedAt:     f.Now().Format(time.RFC3339), ControlSocket: controlSocket,
		SupervisorRunID: fmt.Sprintf("%016x", index), HandshakeAt: f.Now().Format(time.RFC3339),
	}
	run := &FakeRun{request: request, ownership: ownership, events: make(chan Event, 64), done: make(chan struct{})}
	f.mu.Unlock()
	if err := persist(ownership); err != nil {
		run.Finish(Result{Reason: FinishFailed, FailureCode: "ownership_persist_failed", Err: err})
		f.mu.Lock()
		delete(f.pending, request.JobID)
		f.mu.Unlock()
		return nil, LaunchError{Code: LaunchCodeLaunchFailed, Message: "persist process ownership", Err: err}
	}
	f.mu.Lock()
	afterPersist := f.AfterPersist
	f.mu.Unlock()
	if afterPersist != nil {
		afterPersist(request)
	}
	f.mu.Lock()
	delete(f.pending, request.JobID)
	f.launches = append(f.launches, run)
	f.byJob[request.JobID] = run
	f.mu.Unlock()
	return run, nil
}

func (f *FakeRuntime) Reconcile(_ context.Context, ownership ProcessOwnership) (ReconcileResult, error) {
	if err := ownership.Validate(); err != nil {
		return ReconcileResult{State: ReconcileUnverified}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if run, ok := f.byJob[ownership.JobID]; ok && run.ownership.RunNonce == ownership.RunNonce {
		run.Finish(Result{Reason: FinishRecovered, StopReason: "bridge_restart"})
		return ReconcileResult{State: ReconcileTerminated}, nil
	}
	return ReconcileResult{State: ReconcileGone}, nil
}

func (f *FakeRuntime) Shutdown(ctx context.Context) error {
	f.mu.Lock()
	runs := append([]*FakeRun(nil), f.launches...)
	f.mu.Unlock()
	for _, run := range runs {
		select {
		case <-run.done:
		default:
			if err := run.Cancel(ctx, 0); err != nil {
				return err
			}
		}
	}
	return nil
}

func (f *FakeRuntime) Attempts() []LaunchRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]LaunchRequest(nil), f.attempts...)
}

func (f *FakeRuntime) Launches() []*FakeRun {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]*FakeRun(nil), f.launches...)
}

func (f *FakeRuntime) Run(jobID string) (*FakeRun, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	run, ok := f.byJob[jobID]
	return run, ok
}

type FakeRun struct {
	mu        sync.Mutex
	request   LaunchRequest
	ownership ProcessOwnership
	events    chan Event
	done      chan struct{}
	result    Result
	cancelled bool
}

func (r *FakeRun) Request() LaunchRequest      { return r.request }
func (r *FakeRun) Ownership() ProcessOwnership { return r.ownership }
func (r *FakeRun) Events() <-chan Event        { return r.events }

func (r *FakeRun) Emit(event Event) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	select {
	case <-r.done:
		return fmt.Errorf("run is finished")
	default:
	}
	select {
	case r.events <- event:
		return nil
	default:
		return fmt.Errorf("fake runtime event buffer is full")
	}
}

func (r *FakeRun) Finish(result Result) {
	result.ProcessExited = true
	r.mu.Lock()
	defer r.mu.Unlock()
	select {
	case <-r.done:
		return
	default:
		r.result = result
		close(r.events)
		close(r.done)
	}
}

func (r *FakeRun) Wait(ctx context.Context) Result {
	select {
	case <-ctx.Done():
		return Result{Reason: FinishFailed, FailureCode: "wait_cancelled", Err: ctx.Err()}
	case <-r.done:
		r.mu.Lock()
		defer r.mu.Unlock()
		return r.result
	}
}

func (r *FakeRun) Cancel(ctx context.Context, _ time.Duration) error {
	r.mu.Lock()
	select {
	case <-r.done:
		r.mu.Unlock()
		return nil
	default:
		r.cancelled = true
		r.result = Result{Reason: FinishCancelled, StopReason: "cancelled", ProcessExited: true}
		close(r.events)
		close(r.done)
		r.mu.Unlock()
		return nil
	}
}

func (r *FakeRun) Cancelled() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.cancelled
}

var _ AgentRuntime = (*FakeRuntime)(nil)
var _ Run = (*FakeRun)(nil)
