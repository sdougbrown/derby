package main

import (
	"errors"

	"github.com/sdougbrown/derby/bridge/internal/api"
	"github.com/sdougbrown/derby/bridge/internal/config"
	"github.com/sdougbrown/derby/bridge/internal/ledger"
	"github.com/sdougbrown/derby/bridge/internal/store"
	pooconfig "github.com/sdougbrown/poo/config"
	"github.com/sdougbrown/poo/config/profile"
	"github.com/sdougbrown/poo/config/profile/base"
	"github.com/sdougbrown/poo/config/profile/code"
	"github.com/sdougbrown/poo/config/profile/search"
	"github.com/sdougbrown/poo/core"
	"github.com/sdougbrown/poo/server"
	"github.com/sdougbrown/poo/tool/grep"
	"github.com/sdougbrown/poo/tool/read"
)

func openV2(cfg config.Config, open func() error) (*store.StateRootLock, error) {
	root := cfg.Roots.StateRoot
	if err := store.ValidateRootPath(root, "state root"); err != nil {
		return nil, err
	}
	lock, err := store.AcquireStateRootLock(root)
	if err != nil {
		return nil, err
	}
	if err := store.PrepareV2Root(root); err != nil {
		return nil, errors.Join(err, lock.Close())
	}
	if err := open(); err != nil {
		return nil, errors.Join(err, lock.Close())
	}
	return lock, nil
}

func openV2Catalog(cfg config.Config, version string, validateProjects bool) (*api.CatalogService, error) {
	catalog, err := api.NewCatalogService(api.CatalogOptions{Config: cfg, Version: version, V2: true})
	if err != nil {
		return nil, err
	}
	if err := catalog.RecoverPendingCatalogTransaction(); err != nil {
		return nil, err
	}
	if _, err := ledger.RecoverAudit(cfg.Roots.StateRoot); err != nil {
		return nil, err
	}
	if validateProjects {
		if err := catalog.ValidateProjectState(); err != nil {
			return nil, err
		}
	}
	return catalog, nil
}

func baseServerOptions(settings *pooconfig.Settings, root, version string) server.Options {
	readonly := base.Profile()
	readonly.Tools = []string{"read", "grep"}
	return server.Options{
		Settings:       settings,
		WorkingDir:     root,
		DefaultProfile: code.Name,
		Profiles:       []profile.Profile{readonly, code.Profile(), search.Profile()},
		Tools: map[string]pooconfig.ToolFactory{
			"read": func(opts pooconfig.ToolOptions) core.Tool { return read.New(read.WithInputs(opts.Inputs...)) },
			"grep": func(pooconfig.ToolOptions) core.Tool { return grep.New() },
		},
		Build: core.BuildInfo{Name: "derbyd", Version: version},
	}
}
