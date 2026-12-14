package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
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
	model := conformance.NewFakeEndpoint(conformance.ScriptedAnswer{Text: "fixture answer"})
	t.Cleanup(model.Close)
	path := filepath.Join(settingsDir, "poo.json")
	if err := model.WriteSettings(path, "fixture", 32768, map[string]any{"profile": "base", "session": map[string]string{"dir": filepath.Join(settingsDir, "poo")}}); err != nil {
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
	lock, err := openV2(cfg, func() error {
		catalog, err := openV2Catalog(cfg, "test", true)
		if err != nil {
			return err
		}
		if _, err := catalog.RegisterProject("demo", project, "Demo"); err != nil {
			return err
		}
		srv, err = server.New(pooServerOptions(settings, pooconfig.Overrides{}, root, "test"))
		if err != nil {
			return err
		}
		f, err = newSessionFactory(srv, srv, catalog.RegisteredProjects, root, "")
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
	close(publish)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("create did not finish")
	}
	reopened, err := store.OpenBindings(filepath.Join(root, "bindings.json"))
	if err != nil {
		t.Fatal(err)
	}
	if row, ok := reopened.Lookup(id); !ok || row.ProjectID != "demo" {
		t.Fatalf("create binding isn't durable: %+v, %v", row, ok)
	}
	page, err := f.ListSessions(ctx, protocol.ListParams{Limit: 10})
	if err != nil || len(page.Sessions) != 1 || page.Sessions[0].SessionID != id {
		t.Fatalf("bound record not visible: %+v, %v", page, err)
	}
}

func TestRestartListsAndLoadsUnboundNativeRecord(t *testing.T) {
	f, srv, root, project := testFactory(t)
	id := createSession(t, srv, project)
	reopened, err := newSessionFactory(srv, srv, f.projects, root, "")
	if err != nil {
		t.Fatal(err)
	}
	page, err := reopened.ListSessions(t.Context(), protocol.ListParams{Limit: 10})
	if err != nil || len(page.Sessions) != 1 || page.Sessions[0].SessionID != id {
		t.Fatalf("restart did not list poo's session: %+v, %v", page, err)
	}
	opened, info, err := reopened.Load(t.Context(), protocol.LoadParams{SessionID: id}, wire.FactoryEnv{})
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(opened.Close(), info.Release()); err != nil {
		t.Fatal(err)
	}
	if _, bound := reopened.bindings.Lookup(id); bound {
		t.Fatal("loading a poo session created a Derby binding")
	}
}

func TestForkInheritsSourceBinding(t *testing.T) {
	f, _, _, _ := testFactory(t)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	source, opening, err := f.Create(ctx, protocol.CreateParams{WorkingDir: "demo"}, wire.FactoryEnv{})
	if err != nil {
		t.Fatal(err)
	}
	defer opening.Release()
	defer source.Close()
	run, err := source.Prompt(ctx, "make a branch point")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := source.WaitRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	id := source.ID()
	sess, info, err := f.Fork(t.Context(), protocol.ForkParams{SessionID: id}, wire.FactoryEnv{})
	if err != nil {
		t.Fatal(err)
	}
	defer info.Release()
	defer sess.Close()
	if row, ok := f.bindings.Lookup(sess.ID()); !ok || row.ProjectID != "demo" {
		t.Fatalf("fork didn't inherit binding: %+v, %v", row, ok)
	}
}

func TestLoadRefusesSessionHeldByAnotherProcess(t *testing.T) {
	const lockPath = "DERBY_TEST_POO_LOCK"
	if path := os.Getenv(lockPath); path != "" {
		owner, err := session.Acquire(path)
		if err != nil {
			t.Fatal(err)
		}
		defer owner.Release()
		fmt.Println("held")
		if _, err := io.Copy(io.Discard, os.Stdin); err != nil {
			t.Fatal(err)
		}
		return
	}
	f, srv, _, project := testFactory(t)
	sess, info, err := srv.Create(t.Context(), protocol.CreateParams{WorkingDir: project}, wire.FactoryEnv{})
	if err != nil {
		t.Fatal(err)
	}
	id, path := sess.ID(), session.LockPath(info.SessionDir, sess.ID())
	if err := errors.Join(sess.Close(), info.Release()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestLoadRefusesSessionHeldByAnotherProcess$")
	cmd.Env = append(os.Environ(), lockPath+"="+path)
	cmd.Stderr = os.Stderr
	input, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = input.Close()
		_, _ = io.Copy(io.Discard, output)
		if err := cmd.Wait(); err != nil {
			t.Errorf("flock holder: %v", err)
		}
	}()
	reader := bufio.NewReader(output)
	if line, err := reader.ReadString('\n'); line != "held\n" || err != nil {
		t.Fatalf("flock holder did not signal: %q %v", line, err)
	}
	_, _, err = f.Load(ctx, protocol.LoadParams{SessionID: id}, wire.FactoryEnv{})
	if code, _ := session.CodeOf(err); code != session.CodeSessionLocked {
		t.Fatalf("Derby load returned %v, want session_locked", err)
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
