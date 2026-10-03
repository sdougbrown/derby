package runtime

import (
	"context"
	"errors"
	"sync"

	"github.com/sdougbrown/derby/bridge/internal/runconfig"
)

// RoutedRuntime selects the backend implementation for each request by the
// backend kind already resolved in the run configuration. It keeps the single
// AgentRuntime boundary the supervisor consumes while allowing mixed backends
// in one deployment.
type RoutedRuntime struct {
	byBackend map[runconfig.BackendKind]AgentRuntime
}

func NewRoutedRuntime(backends map[runconfig.BackendKind]AgentRuntime) *RoutedRuntime {
	routed := make(map[runconfig.BackendKind]AgentRuntime, len(backends))
	for kind, backend := range backends {
		if backend != nil {
			routed[kind] = backend
		}
	}
	return &RoutedRuntime{byBackend: routed}
}

func (r *RoutedRuntime) route(kind runconfig.BackendKind) (AgentRuntime, error) {
	backend, ok := r.byBackend[kind]
	if !ok {
		return nil, LaunchError{Code: LaunchCodeBackendUnavailable, Message: "no runtime is registered for backend " + string(kind)}
	}
	return backend, nil
}

func (r *RoutedRuntime) ValidateConfig(config runconfig.ResolvedRunConfig) error {
	backend, err := r.route(config.BackendKind)
	if err != nil {
		return err
	}
	return backend.ValidateConfig(config)
}

func (r *RoutedRuntime) Launch(ctx context.Context, request LaunchRequest, persist PersistOwnership) (Run, error) {
	backend, err := r.route(request.ResolvedConfig.BackendKind)
	if err != nil {
		return nil, err
	}
	return backend.Launch(ctx, request, persist)
}

func (r *RoutedRuntime) Reconcile(ctx context.Context, ownership ProcessOwnership) (ReconcileResult, error) {
	backend, err := r.route(ownership.BackendKind)
	if err != nil {
		return ReconcileResult{}, err
	}
	return backend.Reconcile(ctx, ownership)
}

func (r *RoutedRuntime) Shutdown(ctx context.Context) error {
	var (
		mu     sync.Mutex
		joined []error
		wg     sync.WaitGroup
	)
	for _, backend := range r.byBackend {
		wg.Add(1)
		go func(backend AgentRuntime) {
			defer wg.Done()
			if err := backend.Shutdown(ctx); err != nil {
				mu.Lock()
				joined = append(joined, err)
				mu.Unlock()
			}
		}(backend)
	}
	wg.Wait()
	return errors.Join(joined...)
}

var _ AgentRuntime = (*RoutedRuntime)(nil)
