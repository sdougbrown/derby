package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/config"
	"github.com/sdougbrown/derby/bridge/internal/store"
	pooconfig "github.com/sdougbrown/poo/config"
	"github.com/sdougbrown/poo/core"
	"github.com/sdougbrown/poo/server"
	"github.com/sdougbrown/poo/session"
	"github.com/sdougbrown/poo/wire"
	"github.com/sdougbrown/poo/wire/conformance"
	"github.com/sdougbrown/poo/wire/protocol"
)

func testFactory(t *testing.T) (*sessionFactory, *server.Server, string, string) {
	t.Helper()
	root := privateTestRoot(t)
	settingsDir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load("", t.TempDir(), func(key string) (string, bool) {
		switch key {
		case "DERBY_STATE_ROOT":
			return root, true
		case "DERBY_WORKSPACE_ROOT":
			return settingsDir, true
		default:
			return "", false
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	model := conformance.NewFakeEndpoint()
	t.Cleanup(model.Close)
	path := filepath.Join(settingsDir, "poo.json")
	if err := model.WriteSettings(path, "fixture", 32768, map[string]any{"profile": "base"}); err != nil {
		t.Fatal(err)
	}
	settings, err := pooconfig.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	var srv *server.Server
	var f *sessionFactory
	project := filepath.Join(settingsDir, "checkout")
	if err := os.Mkdir(project, 0700); err != nil {
		t.Fatal(err)
	}
	lock, err := openV2(cfg, func(dir string) error {
		catalog, err := openV2Catalog(cfg, "test", true)
		if err != nil {
			return err
		}
		if _, err := catalog.RegisterProject("demo", project, "Demo"); err != nil {
			return err
		}
		srv, err = server.New(baseServerOptions(settings, root, dir, "test"))
		if err != nil {
			return err
		}
		f, err = newSessionFactory(srv, srv, catalog.RegisteredProjects, root, dir)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = lock.Close() })
	return f, srv, root, project
}

func TestCreateResolvesRegisteredAndIsolatedSelectors(t *testing.T) {
	f, _, root, project := testFactory(t)
	ctx := t.Context()
	id := createSession(t, f, "demo")
	one := createSession(t, f, "-")
	two := createSession(t, f, "-")
	page, err := f.ListSessions(ctx, protocol.ListParams{Limit: 10})
	if err != nil || len(page.Sessions) != 3 {
		t.Fatalf("list: %+v, %v", page, err)
	}
	dirs := map[string]string{}
	for _, row := range page.Sessions {
		dirs[row.SessionID] = row.WorkingDir
	}
	if dirs[id] != project || filepath.Dir(dirs[one]) != filepath.Join(root, "workspaces") || filepath.Dir(dirs[two]) != filepath.Join(root, "workspaces") || dirs[one] == dirs[two] {
		t.Fatalf("working dirs: %v", dirs)
	}
	for _, tc := range []struct {
		p    protocol.CreateParams
		code string
	}{
		{protocol.CreateParams{WorkingDir: project}, "path_not_allowed"},
		{protocol.CreateParams{WorkingDir: "unregistered"}, "not_found"},
		{protocol.CreateParams{WorkingDir: "-", SessionDir: filepath.Join(root, "elsewhere")}, "invalid_params"},
	} {
		_, _, err := f.Create(ctx, tc.p, wire.FactoryEnv{})
		if code, _ := session.CodeOf(err); code != tc.code {
			t.Errorf("create %+v: %v, want %s", tc.p, err, tc.code)
		}
	}
}

func TestCreatePersistsBindingBeforeVisibility(t *testing.T) {
	f, srv, root, _ := testFactory(t)
	staged := make(chan string, 1)
	publish := make(chan struct{})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	f.Factory = createHook{Factory: srv, after: func(id string) {
		staged <- id
		select {
		case <-publish:
		case <-ctx.Done():
		}
	}}
	done := make(chan error, 1)
	go func() {
		sess, info, err := f.Create(ctx, protocol.CreateParams{WorkingDir: "demo"}, wire.FactoryEnv{})
		if err == nil {
			err = errors.Join(sess.Close(), info.Release())
		}
		done <- err
	}()
	var id string
	select {
	case id = <-staged:
	case <-ctx.Done():
		t.Fatal("native create never reached publication barrier")
	}
	page, err := f.ListSessions(ctx, protocol.ListParams{Limit: 10})
	if err != nil || len(page.Sessions) != 0 {
		t.Fatalf("native record without a binding was visible: %+v, %v", page, err)
	}
	close(publish)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("create did not finish")
	}
	reopened, err := store.OpenBindings(filepath.Join(root, "sessions", "bindings.json"))
	if err != nil {
		t.Fatal(err)
	}
	if row, ok := reopened.Lookup(id); !ok || row.ProjectID != "demo" {
		t.Fatalf("create binding isn't durable: %+v, %v", row, ok)
	}
	page, err = f.ListSessions(ctx, protocol.ListParams{Limit: 10})
	if err != nil || len(page.Sessions) != 1 || page.Sessions[0].SessionID != id {
		t.Fatalf("bound record not visible: %+v, %v", page, err)
	}
}

func TestRestartDoesNotExposeUnboundNativeRecord(t *testing.T) {
	f, srv, root, project := testFactory(t)
	// Durably stop at the intermediate state of an interrupted create: native row, no binding.
	sess, info, err := srv.Create(t.Context(), protocol.CreateParams{WorkingDir: project}, wire.FactoryEnv{})
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(sess.Close(), info.Release()); err != nil {
		t.Fatal(err)
	}
	reopened, err := newSessionFactory(srv, srv, f.projects, root, filepath.Join(root, "sessions"))
	if err != nil {
		t.Fatal(err)
	}
	page, err := reopened.ListSessions(t.Context(), protocol.ListParams{Limit: 10})
	if err != nil || len(page.Sessions) != 0 {
		t.Fatalf("restart exposed unbound session: %+v, %v", page, err)
	}
	_, _, err = reopened.Load(t.Context(), protocol.LoadParams{SessionID: sess.ID()}, wire.FactoryEnv{})
	if !errors.Is(err, session.ErrSessionNotFound) {
		t.Fatalf("reopened unbound session by ID: %v", err)
	}
}

func TestForkInheritsSourceBinding(t *testing.T) {
	f, srv, _, project := testFactory(t)
	if _, ok := any(f).(wire.Forker); ok {
		t.Fatal("SQLite advertised fork without native support")
	}
	id := createSession(t, f, "demo")
	forker := forkFactory{sessionFactory: f, delegate: forkFunc(func(ctx context.Context, p protocol.ForkParams, env wire.FactoryEnv) (*core.Session, *wire.Info, error) {
		if p.SessionID != id {
			t.Errorf("fork delegated the wrong source: %s", p.SessionID)
		}
		return srv.Create(ctx, protocol.CreateParams{WorkingDir: project}, env)
	})}
	sess, info, err := forker.Fork(t.Context(), protocol.ForkParams{SessionID: id}, wire.FactoryEnv{})
	if err != nil {
		t.Fatal(err)
	}
	defer info.Release()
	defer sess.Close()
	if row, ok := f.bindings.Lookup(sess.ID()); !ok || row.ProjectID != "demo" {
		t.Fatalf("fork didn't inherit binding: %+v, %v", row, ok)
	}
}

func createSession(t *testing.T, f wire.Factory, selector string) string {
	t.Helper()
	sess, info, err := f.Create(t.Context(), protocol.CreateParams{WorkingDir: selector}, wire.FactoryEnv{})
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(sess.Close(), info.Release()); err != nil {
		t.Fatal(err)
	}
	return sess.ID()
}

type createHook struct {
	wire.Factory
	after func(string)
}

func (h createHook) Create(ctx context.Context, p protocol.CreateParams, env wire.FactoryEnv) (*core.Session, *wire.Info, error) {
	sess, info, err := h.Factory.Create(ctx, p, env)
	if err == nil {
		h.after(sess.ID())
	}
	return sess, info, err
}

type forkFunc func(context.Context, protocol.ForkParams, wire.FactoryEnv) (*core.Session, *wire.Info, error)

func (f forkFunc) Fork(ctx context.Context, p protocol.ForkParams, env wire.FactoryEnv) (*core.Session, *wire.Info, error) {
	return f(ctx, p, env)
}
