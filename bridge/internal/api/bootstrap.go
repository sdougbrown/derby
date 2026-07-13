package api

import (
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/auth"
	"github.com/sdougbrown/derby/bridge/internal/config"
	"github.com/sdougbrown/derby/bridge/internal/store"
)

type CatalogServerOptions struct {
	Config  config.Config
	Version string
	Token   string
	Logger  *slog.Logger
	Now     func() time.Time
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
	service, err := NewCatalogService(CatalogOptions{Config: opts.Config, Version: opts.Version, Now: opts.Now})
	if err != nil {
		_ = lock.Close()
		return nil, nil, err
	}
	if err := service.RecoverPendingCatalogTransaction(); err != nil {
		_ = lock.Close()
		return nil, nil, fmt.Errorf("validate startup catalogs: %w", err)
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
	server, err := NewServer(ServerOptions{Config: opts.Config, Version: opts.Version, Bearer: bearer, Logger: opts.Logger, Health: service.Health, BindRoutes: service.BindRoutes, StateLock: lock})
	if err != nil {
		_ = lock.Close()
		return nil, nil, err
	}
	return server, service, nil
}
