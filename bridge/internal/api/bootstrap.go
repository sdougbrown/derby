package api

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/auth"
	"github.com/sdougbrown/derby/bridge/internal/config"
	"github.com/sdougbrown/derby/bridge/internal/ledger"
	"github.com/sdougbrown/derby/bridge/internal/lifecycle"
	"github.com/sdougbrown/derby/bridge/internal/store"
)

type CatalogServerOptions struct {
	Config                 config.Config
	Version                string
	Token                  string
	UsePersistedCredential bool
	Logger                 *slog.Logger
	Now                    func() time.Time
	Runtime                RuntimeOptions
	OpenCodeBinary         string
	SSEKeepalive           time.Duration
	EventHubMaxSubscribers int
	EventSubscriberQueue   int
}

func NewCatalogServer(opts CatalogServerOptions) (*Server, *CatalogService, error) {
	var bearer *auth.Bearer
	var err error
	if opts.Token != "" {
		bearer, err = auth.NewBearerWithMinimumBits(opts.Token, opts.Config.Validation.Auth.MinimumTokenBits)
		if err != nil {
			return nil, nil, err
		}
	}
	stateRoot := strings.TrimSpace(opts.Config.Roots.StateRoot)
	if stateRoot == "" {
		return nil, nil, fmt.Errorf("config roots.state_root is required")
	}
	if err := store.ValidateRootPath(stateRoot, "state root"); err != nil {
		return nil, nil, err
	}
	if err := os.MkdirAll(stateRoot, 0o700); err != nil {
		return nil, nil, err
	}
	if err := store.ValidateRootPath(stateRoot, "state root"); err != nil {
		return nil, nil, err
	}
	lock, err := store.AcquireStateRootLock(stateRoot)
	if err != nil {
		return nil, nil, err
	}
	report, err := store.InspectPermissions(stateRoot)
	if err != nil {
		_ = lock.Close()
		return nil, nil, err
	}
	if report.HasChanges() {
		_ = lock.Close()
		return nil, nil, fmt.Errorf("state root permissions are insecure; run `derbyd repair-permissions --dry-run` then `derbyd repair-permissions --apply` before restarting the catalog server")
	}
	service, err := NewCatalogService(CatalogOptions{Config: opts.Config, Version: opts.Version, Now: opts.Now, SSEKeepalive: opts.SSEKeepalive, EventHubMaxSubscribers: opts.EventHubMaxSubscribers, EventSubscriberQueue: opts.EventSubscriberQueue})
	if err != nil {
		_ = lock.Close()
		return nil, nil, err
	}
	if err := service.RecoverPendingCatalogTransaction(); err != nil {
		_ = lock.Close()
		return nil, nil, fmt.Errorf("validate startup catalogs: %w", err)
	}
	if _, err := ledger.RecoverAudit(stateRoot); err != nil {
		_ = lock.Close()
		return nil, nil, fmt.Errorf("recover project audit: %w", err)
	}
	paths := service.Paths()
	if err := store.ValidateStartupCatalogs(store.StartupCatalogPaths{
		Version: paths.Version, Backends: paths.Backends, RunPresets: paths.RunPresets,
		Conversations: paths.Conversations, Work: paths.Work, Projects: paths.Projects,
		Tasks: paths.Tasks, Automations: paths.Automations, Approvals: paths.Approvals,
	}); err != nil {
		_ = lock.Close()
		return nil, nil, fmt.Errorf("validate startup catalogs: %w", err)
	}
	if err := service.ValidateProjectState(); err != nil {
		_ = lock.Close()
		return nil, nil, fmt.Errorf("validate project ledger: %w", err)
	}
	if opts.Token != "" {
		if err := service.ReconcileOwnerCredential(opts.Token); err != nil {
			_ = lock.Close()
			return nil, nil, fmt.Errorf("reconcile owner credential: %w", err)
		}
	} else if opts.UsePersistedCredential {
		digest, digestErr := service.OwnerCredentialDigest()
		if digestErr != nil {
			_ = lock.Close()
			return nil, nil, fmt.Errorf("load persisted owner credential: %w", digestErr)
		}
		bearer, digestErr = auth.NewBearerFromSHA256(digest)
		if digestErr != nil {
			_ = lock.Close()
			return nil, nil, fmt.Errorf("load persisted owner credential: %w", digestErr)
		}
	}
	if err := service.ReconcileApprovals(); err != nil {
		_ = lock.Close()
		return nil, nil, fmt.Errorf("reconcile approvals: %w", err)
	}
	if err := service.ReconcileInterruptedUploads(); err != nil {
		_ = lock.Close()
		return nil, nil, fmt.Errorf("reconcile uploads: %w", err)
	}
	if err := service.SweepExpiredUploads(); err != nil {
		_ = lock.Close()
		return nil, nil, fmt.Errorf("sweep expired uploads: %w", err)
	}
	if err := service.initializeArtifactStore(); err != nil {
		_ = lock.Close()
		return nil, nil, fmt.Errorf("recover artifacts: %w", err)
	}
	if opts.Runtime.Agent != nil && opts.Runtime.Instances == nil && opts.OpenCodeBinary != "" {
		instances, instanceErr := lifecycle.NewInstanceManager(lifecycle.InstanceManagerOptions{
			StateRoot: stateRoot, OpenCodeBinary: opts.OpenCodeBinary,
			MaxInstances:   opts.Config.Limits.Jobs.MaxConcurrentJobs,
			MaxStdoutBytes: opts.Config.Limits.Events.MaxStdoutBytes,
			MaxStderrBytes: opts.Config.Limits.Events.MaxStderrBytes,
			Now:            opts.Now,
		})
		if instanceErr != nil {
			_ = lock.Close()
			return nil, nil, fmt.Errorf("open managed OpenCode instances: %w", instanceErr)
		}
		opts.Runtime.Instances = instances
	}
	if opts.Runtime.Agent != nil && opts.Runtime.Segments == nil {
		segments, segmentErr := lifecycle.NewSegmentStore(stateRoot, opts.Now)
		if segmentErr != nil {
			_ = lock.Close()
			return nil, nil, fmt.Errorf("open Pi segment store: %w", segmentErr)
		}
		opts.Runtime.Segments = segments
	}
	if err := service.StartRuntime(opts.Runtime); err != nil {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if opts.Runtime.Agent != nil {
			_ = opts.Runtime.Agent.Shutdown(shutdownCtx)
		}
		if opts.Runtime.Instances != nil {
			_ = opts.Runtime.Instances.ShutdownAll(shutdownCtx)
		}
		_ = lock.Close()
		return nil, nil, fmt.Errorf("start durable runtime: %w", err)
	}
	service.StartUploadMaintenance()
	server, err := NewServer(ServerOptions{Config: opts.Config, Version: opts.Version, Bearer: bearer, Logger: opts.Logger, Health: service.Health, BindRoutes: service.BindRoutes, StateLock: lock, BeforeDrain: service.closeEventStreams, BeforeShutdown: service.StopRuntime})
	if err != nil {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = service.StopRuntime(shutdownCtx)
		_ = lock.Close()
		return nil, nil, err
	}
	return server, service, nil
}
