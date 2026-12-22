package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"reflect"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/api"
	"github.com/sdougbrown/derby/bridge/internal/config"
	"github.com/sdougbrown/derby/bridge/internal/domain"
	"github.com/sdougbrown/derby/bridge/internal/store"
	"github.com/sdougbrown/derby/bridge/internal/uploads"
	pooconfig "github.com/sdougbrown/poo/config"
	"github.com/sdougbrown/poo/server"
	"github.com/sdougbrown/poo/ui/viewhost"
	"github.com/sdougbrown/poo/wire"
	"github.com/sdougbrown/poo/wire/protocol"
	"github.com/sdougbrown/poo/wire/websocket"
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
	listen       func(context.Context) (ingress, error)
	overrides    pooconfig.Overrides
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

func linkedPooVersion() string {
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, dep := range info.Deps {
			if dep.Path == "github.com/sdougbrown/poo" {
				if dep.Replace != nil {
					return dep.Replace.Version
				}
				return dep.Version
			}
		}
	}
	return ""
}

func serveV2(ctx context.Context, cfg config.Config, version string, options serveOptions, stdout io.Writer) (err error) {
	settings, err := loadPooSettings(options.settingsPath)
	if err != nil {
		return err
	}
	opts := pooServerOptions(settings, options.overrides, cfg.Roots.StateRoot, version)
	if name := cfg.Sessions.Profile; name != "" {
		// Check the name without building the profile's runtime at startup.
		build := opts.BuildOptions()
		build.Overrides.Profile = name
		if _, err := pooconfig.ResolveProfileName(build); err != nil {
			return domain.ValidationError{Field: "sessions.profile", Code: "invalid_value", Message: fmt.Sprintf("unknown poo profile %q", name)}
		}
	}
	var factory *sessionFactory
	var catalog *api.CatalogService
	lock, err := openV2(cfg, func() error {
		native, err := server.New(opts)
		if err != nil {
			return err
		}
		catalog, err = openV2Catalog(cfg, true)
		if err != nil {
			return err
		}
		if err := catalog.ReconcileInterruptedUploads(); err != nil {
			return fmt.Errorf("recover uploads: %w", err)
		}
		factory, err = newSessionFactory(native, native, catalog.RegisteredProjects, cfg.Roots.StateRoot, cfg.Sessions.Profile)
		return err
	})
	if err != nil {
		return err
	}
	defer func() {
		if errors.Is(err, errHubTeardownPending) {
			retainedRootLocks.Lock()
			retainedRootLocks.locks = append(retainedRootLocks.locks, lock)
			retainedRootLocks.Unlock()
		} else if lock != nil {
			err = errors.Join(err, lock.Close())
		}
	}()
	factory.requests = new(admissions)
	catalog.StartUploadMaintenance()
	defer catalog.StopUploadMaintenance(context.Background())
	flush := func() error {
		return catalog.StopUploadMaintenance(context.Background())
	}
	if ctx.Err() != nil {
		return flush()
	}
	options.avenor = cfg.Avenor
	entry, err := options.listen(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return flush()
		}
		return errors.Join(err, flush())
	}
	return serveHTTP(ctx, options, stdout, entry, factory, catalog, version, flush, func() error {
		err := lock.Close()
		lock = nil
		return err
	})
}

func loadPooSettings(explicit string) (*pooconfig.Settings, error) {
	path, err := pooconfig.FindSettings(explicit, "")
	if err != nil {
		return nil, err
	}
	if path == "" {
		return pooconfig.LoadDefaults()
	}
	return pooconfig.Load(path)
}

func serveHTTP(ctx context.Context, opts serveOptions, stdout io.Writer, entry ingress, factory *sessionFactory, catalog *api.CatalogService, version string, flush, unlock func() error) error {
	owner := entry.owner
	hub := wire.NewHub()
	sockets, cancelSockets := context.WithCancel(context.WithoutCancel(ctx))
	defer cancelSockets()
	wsOwner := owner
	if opts.checkOwner != nil {
		wsOwner = opts.checkOwner(owner)
	}
	wireOptions := wire.Options{
		Factory:   factory,
		Hub:       hub,
		View:      viewhost.New(viewhost.Options{}),
		Extension: newPooExtensionAdapter(derbyExtension{bindings: factory.bindings, requests: factory.requests, catalog: catalog, avenor: newAvenorSurface(opts.avenor)}),
		Build:     protocol.Build{Name: "derbyd", Version: version, PooVersion: linkedPooVersion()},
	}
	if catalog != nil {
		wireOptions.ResolveAttachments = catalog.ResolveAttachments
		wireOptions.OnSubmissionAccepted = func(receipt wire.SubmissionAcceptance) {
			if err := catalog.RetainUploads(receipt.BlobIDs, uploads.Retention{
				SessionID: receipt.SessionID, SubmissionID: receipt.SubmissionID,
				RunID: receipt.RunID, InputID: receipt.InputID,
			}); err != nil {
				slog.Error("could not retain uploads after native acceptance")
			}
		}
	}
	endpoint, err := websocket.New(sockets, websocket.Options{
		Wire:                 wireOptions,
		RequestAuthenticator: wsOwner.IsOwner,
		IdleTimeout:          opts.idleTimeout,
	})
	if err != nil {
		return errors.Join(err, entry.Close(), entry.closeNode(), flush())
	}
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
	if catalog != nil {
		transfers := http.NewServeMux()
		catalog.BindUploadRoutes(transfers)
		catalog.BindPastedFiles(transfers, factory.sessionDirectory)
		catalog.BindArtifactRoute(transfers)
		mux.Handle("/api/v1/", catalog.BoundTransfers(transfers))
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
			factory.requests.seal()
			factory.requests.wait()
		},
		hub: hub,
		stopSockets: func() error {
			cancelSockets()
			err := httpServer.Close()
			connections.wait()
			// A create/load may have returned from the factory just before
			// the hub closed; wire rejects its registration and releases it.
			factory.openings.Wait()
			return errors.Join(err, entry.closeNode())
		},
		maintain: flush,
		unlock:   unlock,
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

type pooExtensionAdapter struct {
	extension derbyExtension
	mu        sync.Mutex
	notifiers map[wire.Notifier]notifier
}

func newPooExtensionAdapter(extension derbyExtension) *pooExtensionAdapter {
	return &pooExtensionAdapter{
		extension: extension,
		notifiers: map[wire.Notifier]notifier{},
	}
}

func (a *pooExtensionAdapter) Methods() []string { return a.extension.Methods() }

func (a *pooExtensionAdapter) Capabilities() map[string]any { return a.extension.Capabilities() }

func (a *pooExtensionAdapter) Dispatch(method string, params json.RawMessage, notify wire.Notifier) (any, *protocol.Error) {
	result, err := a.extension.Dispatch(method, params, a.localNotifier(notify))
	if err == nil {
		return result, nil
	}
	return result, toPooError(err)
}

func (a *pooExtensionAdapter) localNotifier(notify wire.Notifier) notifier {
	if notify == nil {
		return nil
	}
	if !reflect.TypeOf(notify).Comparable() {
		return notify.Notify
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if existing, ok := a.notifiers[notify]; ok {
		return existing
	}
	local := notify.Notify
	a.notifiers[notify] = local
	return local
}

func toPooError(err *rpcError) *protocol.Error {
	out := &protocol.Error{Code: err.Code, Message: err.Message}
	if len(err.Data) > 0 {
		var data protocol.ErrorData
		if json.Unmarshal(err.Data, &data) == nil {
			out.Data = &data
		}
	}
	return out
}
