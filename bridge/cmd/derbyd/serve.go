package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/api"
	"github.com/sdougbrown/derby/bridge/internal/avenor"
	"github.com/sdougbrown/derby/bridge/internal/config"
	derbygit "github.com/sdougbrown/derby/bridge/internal/git"
	"github.com/sdougbrown/derby/bridge/internal/harness"
	"github.com/sdougbrown/derby/bridge/internal/node"
	"github.com/sdougbrown/derby/bridge/internal/platform"
	"github.com/sdougbrown/derby/bridge/internal/room"
	"github.com/sdougbrown/derby/bridge/internal/store"
)

type OwnerCheck interface {
	IsOwner(context.Context, *http.Request) bool
}

var (
	errDraining           = errors.New("derbyd is draining")
	errHubTeardownPending = errors.New("live session teardown did not complete; retaining the root lock until process exit")
)

// Keep descriptors reachable even if a GC runs before main exits.
var retainedRootLocks struct {
	sync.Mutex
	locks []*store.StateRootLock
}

// admissions lets a write outlive the initiating socket without outliving
// the process's root lock. Each admitted operation owns its own entry.
type admissions struct {
	mu     sync.Mutex
	sealed bool
	active sync.WaitGroup
}

func (a *admissions) begin() (func(), bool) {
	if a == nil {
		return func() {}, true
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.sealed {
		return nil, false
	}
	a.active.Add(1)
	return sync.OnceFunc(a.active.Done), true
}

func (a *admissions) seal() {
	a.mu.Lock()
	a.sealed = true
	a.mu.Unlock()
}

func (a *admissions) wait() { a.active.Wait() }

type closingHub interface {
	Close() error
	Wait(context.Context) error
}

type serveShutdown struct {
	stop        func() error
	drain       func()
	hub         closingHub
	stopSockets func() error
	maintain    func() error
	unlock      func() error
}

func (s serveShutdown) run() error {
	stopErr := s.stop()
	s.drain()
	_ = s.hub.Close() // Wait, not Close, owns the final result.
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	waitErr := s.hub.Wait(ctx)
	completed := ctx.Err() == nil || !errors.Is(waitErr, ctx.Err())
	cancel()
	if waitErr != nil {
		waitErr = fmt.Errorf("closing live sessions: %w", waitErr)
	}
	socketErr := s.stopSockets()
	if !completed {
		return errors.Join(stopErr, waitErr, socketErr, errHubTeardownPending)
	}
	return errors.Join(stopErr, waitErr, socketErr, s.maintain(), s.unlock())
}

type serveOptions struct {
	settingsPath string
	idleTimeout  time.Duration
	localMode    bool
	lookupEnv    platform.LookupEnv
	listen       func(context.Context) (ingress, error)
	avenor       config.AvenorConfig
	mount        func(*http.ServeMux, http.Handler, OwnerCheck)
	checkOwner   func(OwnerCheck) OwnerCheck
}

type ingress struct {
	net.Listener
	owner       OwnerCheck
	web         http.Handler
	connContext func(context.Context, net.Conn) context.Context
	url         string
	closeNode   func() error
}

var serveFixtureFlags = func(*flag.FlagSet, config.Config) func(context.Context, *serveOptions, *tailnetConfig) (context.Context, func(), error) {
	return func(ctx context.Context, _ *serveOptions, _ *tailnetConfig) (context.Context, func(), error) {
		return ctx, func() {}, nil
	}
}

type serveRuntime struct {
	proxy       *proxy
	catalog     *api.CatalogService
	requests    *admissions
	bindings    *store.Bindings
	room        *room.Manager
	sessionDirs *sessionDirResolver
}

var pooSocketGuard func(string) error

func serveV2(ctx context.Context, cfg config.Config, version string, options serveOptions, stdout io.Writer) (err error) {
	options.avenor = cfg.Avenor
	configuredSocket := ""
	if cfg.Service != nil {
		configuredSocket = cfg.Service.PooSocket
	}
	lookupEnv := options.lookupEnv
	if lookupEnv == nil {
		lookupEnv = func(string) (string, bool) { return "", false }
	}
	socket, err := config.DefaultPooSocket(lookupEnv, configuredSocket)
	if err == nil && pooSocketGuard != nil {
		err = pooSocketGuard(socket)
	}
	if err != nil {
		return err
	}
	var catalog *api.CatalogService
	var runtime serveRuntime
	var engine *harness.Manager
	var roomManager *room.Manager
	lock, err := openV2(cfg, func() error {
		opened, err := openV2Catalog(cfg, true)
		if err != nil {
			return err
		}
		if err := opened.ReconcileInterruptedUploads(); err != nil {
			return fmt.Errorf("recover uploads: %w", err)
		}
		bindings, err := store.OpenBindings(filepath.Join(cfg.Roots.StateRoot, "bindings.json"))
		if err != nil {
			return err
		}
		reads, err := openReadState(filepath.Join(cfg.Roots.StateRoot, "read-state.json"))
		if err != nil {
			return err
		}
		requests := new(admissions)
		gate, err := newSessionGate(bindings, opened.RegisteredProjects, cfg.Roots.StateRoot, cfg.Sessions.Profile, requests)
		if err != nil {
			return err
		}
		if runner, runnerErr := derbygit.NewReadRunner(cfg.Validation.Project.ForbiddenPathSegments, cfg.Validation.Project.ForbiddenPathPrefixes); runnerErr == nil {
			gate.worktrees = runner
		}
		gate.cachedWorktree = opened.CachedWorktreePath
		policyPath, policyExplicit := nodePolicyPath(cfg.Avenor)
		supervisor := &avenor.Supervisor{
			StateRoot:      cfg.Roots.StateRoot,
			LogRoot:        cfg.Roots.LogRoot,
			PolicyPath:     policyPath,
			PolicyExplicit: policyExplicit,
			ExtraEnv:       cfg.Avenor.SupervisorEnv,
		}
		engine, err = harness.NewManager(ctx, harness.Options{
			StateRoot:  cfg.Roots.StateRoot,
			Supervisor: supervisor,
		})
		if err != nil {
			slog.Warn("avenor session engine did not start", "error", err)
			engine = nil
		} else {
			gate.engine = engine
		}
		var roomErr error
		roomManager, roomErr = room.NewManager(ctx, room.Options{
			StateRoot: cfg.Roots.StateRoot,
			Driver: newCompositeHeadDriver(
				&pooHeadDriver{socket: socket, version: version, bindings: bindings},
				&avenorHeadDriver{engine: engine, bindings: bindings},
			),
		})
		if roomErr != nil {
			slog.Warn("room engine did not start", "error", roomErr)
			roomManager = nil
		}
		var roomSurfaceValue *roomSurface
		if roomManager != nil {
			roomSurfaceValue = newRoomSurface(roomManager, gate)
		}
		recordedPolicy := func() (node.PolicyRecord, bool) {
			binding, ok := supervisor.RecordedPolicy()
			return node.PolicyRecord{Path: binding.Path, SHA256: binding.SHA256}, ok
		}
		sessionDirs := newSessionDirResolver(bindings, pooSessionDirectoryLookup(socket, version))
		sessionDirs.listAll = pooListSessionDirs(socket, version)
		gate.sessionDirs = sessionDirs
		gate.reads = reads
		p := newProxy(unixUpstream{path: socket}, derbyExtension{
			reads:             reads,
			bindings:          bindings,
			requests:          requests,
			catalog:           opened,
			sessionDir:        sessionDirs.Lookup,
			avenor:            newAvenorSurface(options.avenor),
			node:              newNodeSurface(nodeOptionsWithPolicy(cfg, version, policyPath, policyExplicit, recordedPolicy), roomErr),
			engine:            engine,
			room:              roomSurfaceValue,
			catalogSurface:    newHarnessCatalogSurface(cfg.Avenor.SupervisorEnv),
			sessionExists:     pooSessionExistsLookup(socket, version),
			liveSessionsInDir: liveSessionCountInDir(engine, socket, version, gate.claimedCountInDir),
			lockSessionCreation: func() func() {
				gate.publication.Lock()
				return gate.publication.Unlock
			},
		}, version)
		p.gate = gate
		p.avenor = &avenorRouter{engine: engine, gate: gate, bindings: bindings, requests: requests}
		p.uploads = opened
		p.IdleTimeout = options.idleTimeout
		catalog = opened
		runtime = serveRuntime{proxy: p, catalog: opened, requests: requests, bindings: bindings, room: roomManager, sessionDirs: sessionDirs}
		return nil
	})
	if err != nil {
		if roomManager != nil {
			_ = roomManager.Close()
		}
		if engine != nil {
			_ = engine.Close()
		}
		return err
	}
	defer func() {
		if roomManager != nil {
			err = errors.Join(err, roomManager.Close())
		}
		if engine != nil {
			err = errors.Join(err, engine.Close())
		}
		if errors.Is(err, errHubTeardownPending) {
			retainedRootLocks.Lock()
			retainedRootLocks.locks = append(retainedRootLocks.locks, lock)
			retainedRootLocks.Unlock()
		} else if lock != nil {
			err = errors.Join(err, lock.Close())
		}
	}()
	lookup := pooSubmissionLookup(socket, version)
	reconcile := func(ctx context.Context) error {
		if err := catalog.ReconcileSubmissions(ctx, lookup); err != nil {
			slog.Error("could not reconcile upload reservations", "error", err)
			return err
		}
		return nil
	}
	catalog.StartUploadMaintenance(reconcile)
	defer catalog.StopUploadMaintenance(context.Background())
	flush := func() error {
		return catalog.StopUploadMaintenance(context.Background())
	}
	settings := effectivePooSettings(cfg, options.settingsPath)
	spawned, err := ensurePooServer(ctx, cfg, socket, version, options.localMode, settings, lookupEnv)
	if err != nil {
		if ctx.Err() != nil {
			return flush()
		}
		return errors.Join(err, flush())
	}
	if ctx.Err() != nil {
		return flush()
	}
	if !spawned && settings != "" {
		field := "service.poo_settings"
		if options.settingsPath != "" && (cfg.Service == nil || cfg.Service.PooSettings == "") {
			field = "--poo-settings"
		}
		slog.Warn(field+" is ignored because the running poo server owns its settings", "path", settings)
	}
	entry, err := options.listen(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return flush()
		}
		return errors.Join(err, flush())
	}
	return serveHTTP(ctx, options, stdout, entry, runtime, flush, func() error {
		err := lock.Close()
		lock = nil
		return err
	})
}

func serveHTTP(ctx context.Context, opts serveOptions, stdout io.Writer, entry ingress, runtime serveRuntime, flush, unlock func() error) error {
	owner := entry.owner
	wsOwner := owner
	if opts.checkOwner != nil {
		wsOwner = opts.checkOwner(owner)
	}
	if opts.idleTimeout > 0 {
		runtime.proxy.IdleTimeout = opts.idleTimeout
	}
	proxyConns := newProxyConnections()
	endpoint := newWebSocketEndpoint(runtime.proxy, wsOwner, proxyConns)
	mux := http.NewServeMux()
	if entry.web != nil {
		mux.Handle("/", entry.web)
	}
	if opts.mount == nil {
		mux.Handle("GET /ws", endpoint)
	} else {
		opts.mount(mux, endpoint, owner)
	}
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	if runtime.catalog != nil {
		sessionDirs := runtime.sessionDirs
		if sessionDirs == nil {
			var b gateBindings
			if runtime.bindings != nil {
				b = runtime.bindings
			}
			sessionDirs = newSessionDirResolver(b, nil)
		}
		transfers := http.NewServeMux()
		runtime.catalog.BindUploadRoutes(transfers)
		runtime.catalog.BindPastedFiles(transfers, sessionDirs.Resolve)
		runtime.catalog.BindArtifactRoute(transfers)
		mux.Handle("/api/v1/", runtime.catalog.BoundTransfers(transfers))
	}
	forbidTransfer := api.WithRequestID(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		api.WriteError(w, r, &api.APIError{Status: http.StatusForbidden, Code: "unauthenticated", Message: "forbidden"})
	}))
	var connections admissions
	httpServer := &http.Server{ConnContext: entry.connContext, ReadHeaderTimeout: 5 * time.Second, DisableGeneralOptionsHandler: true, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		done, ok := connections.begin()
		if !ok {
			http.Error(w, "draining", http.StatusServiceUnavailable)
			return
		}
		defer done()
		// Poo admits upgrades; the mux must not dispatch any other request
		// before checking its owner, including misses and redirects.
		if !wsUpgrade(r) && !owner.IsOwner(r.Context(), r) {
			if strings.HasPrefix(r.URL.Path, "/api/v1/") {
				forbidTransfer.ServeHTTP(w, r)
				return
			}
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		// Refuse dot segments before ServeMux redirects to a cleaned path.
		if entry.web != nil && strings.Contains("/"+r.URL.Path+"/", "/../") {
			http.NotFound(w, r)
			return
		}
		mux.ServeHTTP(w, r)
	})}
	var done chan error
	var serveErr error
	if ctx.Err() == nil {
		serving := make(chan error, 1)
		done = serving
		go func() { serving <- httpServer.Serve(entry.Listener) }()
		_, serveErr = fmt.Fprintf(stdout, "listening on %s\n", entry.url)
		if serveErr == nil {
			select {
			case <-ctx.Done():
			case serveErr = <-done:
				done = nil
			}
		}
	}
	shutdown := serveShutdown{
		stop: func() error {
			connections.seal()
			err := entry.Close()
			if done != nil {
				if err := <-done; !errors.Is(err, net.ErrClosed) && !errors.Is(err, http.ErrServerClosed) {
					serveErr = errors.Join(serveErr, err)
				}
			}
			if errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		},
		drain: func() {
			if runtime.requests == nil {
				return
			}
			runtime.requests.seal()
			_ = proxyConns.Close()
			runtime.requests.wait()
		},
		hub: proxyConns,
		stopSockets: func() error {
			err := httpServer.Close()
			connections.wait()
			return errors.Join(err, entry.closeNode())
		},
		maintain: flush,
		unlock: func() error {
			var roomErr error
			if runtime.room != nil {
				roomErr = runtime.room.Close()
			}
			if r := runtime.proxy.avenor; r != nil && r.engine != nil {
				return errors.Join(roomErr, r.engine.Close(), unlock())
			}
			return errors.Join(roomErr, unlock())
		},
	}
	shutdownErr := shutdown.run()
	if errors.Is(serveErr, net.ErrClosed) || errors.Is(serveErr, http.ErrServerClosed) {
		serveErr = nil
	}
	return errors.Join(serveErr, shutdownErr)
}

func wsUpgrade(r *http.Request) bool {
	return r.Method == http.MethodGet && r.URL.EscapedPath() == "/ws"
}
