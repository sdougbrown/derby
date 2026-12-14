package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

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
	"github.com/sdougbrown/poo/session"
	"github.com/sdougbrown/poo/session/sqlite"
	"github.com/sdougbrown/poo/tool/grep"
	"github.com/sdougbrown/poo/tool/read"
)

const sqliteBackend = "sqlite"

var errInvalidSQLitePath = errors.New("invalid_sqlite_path: SQLite paths must not contain '?' or '#'")

func validateSQLitePath(path string) error {
	if strings.ContainsAny(path, "?#") {
		return fmt.Errorf("%w: %q", errInvalidSQLitePath, path)
	}
	return nil
}

func init() {
	if err := pooconfig.RegisterStoreBackend(sqliteBackend, openSQLiteStore); err != nil {
		panic(err)
	}
}

func openSQLiteStore(dir string, settings pooconfig.DurableSettings, build core.BuildInfo) (session.Store, error) {
	if err := validateSQLitePath(dir); err != nil {
		return nil, err
	}
	return sqlite.New(filepath.Join(dir, "sessions.db"), sqlite.WithBuild(build),
		sqlite.WithLeaseOptions(sqlite.LeaseOptions{TTL: settings.LeaseTTL}),
		sqlite.WithDurableOptions(session.DurableOptions{MaxResumptions: settings.MaxResumptions}))
}

func openV2(cfg config.Config, open func(sessionDir string) error) (*store.StateRootLock, error) {
	root := cfg.Roots.StateRoot
	if err := validateSQLitePath(root); err != nil {
		return nil, err
	}
	if err := store.ValidateRootPath(root, "state root"); err != nil {
		return nil, err
	}
	lock, err := store.AcquireStateRootLock(root)
	if err != nil {
		return nil, err
	}
	if err := prepareV2(root, open); err != nil {
		return nil, errors.Join(err, lock.Close())
	}
	return lock, nil
}

func prepareV2(root string, open func(string) error) error {
	if err := store.PrepareV2Root(root); err != nil {
		return err
	}
	dir := filepath.Join(root, "sessions")
	if err := store.EnsurePrivateDirectory(dir); err != nil {
		return err
	}
	return open(dir)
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

func baseServerOptions(settings *pooconfig.Settings, root, sessionDir, version string) server.Options {
	readonly := base.Profile()
	readonly.Tools = []string{"read", "grep"}
	settings.Session.Durable.Store = new(sqliteBackend)
	return server.Options{
		Settings:       settings,
		WorkingDir:     root,
		DefaultProfile: code.Name,
		Overrides:      pooconfig.Overrides{SessionDir: sessionDir, SessionMode: string(session.ModeDurable)},
		Profiles:       []profile.Profile{readonly, code.Profile(), search.Profile()},
		Tools: map[string]pooconfig.ToolFactory{
			"read": func(opts pooconfig.ToolOptions) core.Tool { return read.New(read.WithInputs(opts.Inputs...)) },
			"grep": func(pooconfig.ToolOptions) core.Tool { return grep.New() },
		},
		// No executors are linked: feeds and commands must not start before governed writes.
		Executors: nil,
		Build:     core.BuildInfo{Name: "derbyd", Version: version},
	}
}

func openSessionDatabase(dir string, settings *pooconfig.Settings, build core.BuildInfo) error {
	for _, suffix := range []string{"", "-wal", "-shm"} {
		path := filepath.Join(dir, "sessions.db"+suffix)
		if info, err := os.Lstat(path); err == nil && !info.Mode().IsRegular() {
			return &session.Error{Code: session.CodeStoreError, Message: "not a regular file: " + path}
		} else if err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	db, err := openSQLiteStore(dir, settings.DurableSettings(), build)
	if err != nil {
		return err
	}
	return db.Close()
}
