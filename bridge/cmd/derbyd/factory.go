package main

import (
	"context"
	"errors"
	"math"
	"os"
	"path/filepath"
	"sync"

	"github.com/sdougbrown/derby/bridge/internal/domain"
	"github.com/sdougbrown/derby/bridge/internal/ledger"
	"github.com/sdougbrown/derby/bridge/internal/projects"
	"github.com/sdougbrown/derby/bridge/internal/store"
	"github.com/sdougbrown/poo/core"
	"github.com/sdougbrown/poo/session"
	"github.com/sdougbrown/poo/wire"
	"github.com/sdougbrown/poo/wire/protocol"
)

type sessionFactory struct {
	wire.Factory // Preserve native capabilities and behavior we don't override.
	lister       wire.SessionLister
	projects     func() ([]projects.ProjectRecord, error)
	workspaces   string
	bindings     *store.Bindings
	requests     *admissions
	openings     sync.WaitGroup
}

func newSessionFactory(factory wire.Factory, lister wire.SessionLister, projects func() ([]projects.ProjectRecord, error), root, sessionDir string) (*sessionFactory, error) {
	workspaces := filepath.Join(root, "workspaces")
	if err := store.EnsurePrivateDirectory(workspaces); err != nil {
		return nil, err
	}
	bindings, err := store.OpenBindings(filepath.Join(sessionDir, "bindings.json"))
	if err != nil {
		return nil, err
	}
	return &sessionFactory{Factory: factory, lister: lister, projects: projects, workspaces: workspaces, bindings: bindings}, nil
}

func (f *sessionFactory) Capabilities() protocol.Capabilities {
	caps := f.Factory.Capabilities()
	caps.Persistence = []string{string(session.ModeDurable)}
	return caps
}

func (f *sessionFactory) Create(ctx context.Context, p protocol.CreateParams, env wire.FactoryEnv) (*core.Session, *wire.Info, error) {
	done, ok := f.requests.begin()
	if !ok {
		return nil, nil, unavailable(errDraining)
	}
	defer done()
	if p.SessionDir != "" {
		return nil, nil, sessionDirOverride
	}
	if p.Mode != "" && p.Mode != string(session.ModeDurable) {
		return nil, nil, &session.Error{Code: protocol.DataUnsupportedMode, Message: "Derby sessions must be durable"}
	}
	var projectID string
	if p.WorkingDir == "-" {
		workspace, err := os.MkdirTemp(f.workspaces, "session-")
		if err != nil {
			return nil, nil, unavailable(err)
		}
		p.WorkingDir = workspace
	} else {
		projectID = p.WorkingDir
		root, err := f.projectRoot(projectID)
		if err != nil {
			return nil, nil, err
		}
		p.WorkingDir = root
	}
	sess, info, err := f.Factory.Create(ctx, p, env)
	if err != nil {
		if projectID == "" {
			// The workspace is new and was never published. Remove it only if empty.
			_ = os.Remove(p.WorkingDir)
		}
		return nil, nil, err
	}
	return f.publish(sess, info, projectID)
}

var sessionDirOverride = &session.Error{Code: protocol.DataInvalidParams, Message: "session_dir overrides are not allowed"}

func unavailable(err error) error { return &session.Error{Code: "service_unavailable", Err: err} }

func (f *sessionFactory) projectRoot(id string) (string, error) {
	if err := domain.ValidateProjectID("project_id", id); err != nil {
		return "", &session.Error{Code: "path_not_allowed", Message: "working_dir must be a registered project slug or -"}
	}
	rows, err := f.projects()
	if err != nil {
		return "", unavailable(err)
	}
	for _, project := range rows {
		if project.ProjectID != id {
			continue
		}
		root, err := ledger.CanonicalRoot(project.RootPath)
		if err != nil || root != project.RootPath || ledger.RootHash(root) != project.RootHash {
			return "", &session.Error{Code: "service_unavailable", Message: "registered project root no longer matches", Err: err}
		}
		return root, nil
	}
	return "", &session.Error{Code: "not_found", Message: "project not found"}
}

func (f *sessionFactory) publish(sess *core.Session, info *wire.Info, projectID string) (*core.Session, *wire.Info, error) {
	if err := f.bindings.Publish(sess.ID(), projectID); err != nil {
		return nil, nil, unavailable(errors.Join(err, sess.Close(), info.Release()))
	}
	f.trackOpening(info)
	return sess, info, nil
}

func (f *sessionFactory) trackOpening(info *wire.Info) {
	f.openings.Add(1)
	release := info.Release
	info.Release = sync.OnceValue(func() error {
		defer f.openings.Done()
		return release()
	})
}

func (f *sessionFactory) Load(ctx context.Context, p protocol.LoadParams, env wire.FactoryEnv) (*core.Session, *wire.Info, error) {
	done, ok := f.requests.begin()
	if !ok {
		return nil, nil, unavailable(errDraining)
	}
	defer done()
	if p.SessionDir != "" {
		return nil, nil, sessionDirOverride
	}
	if err := session.ValidateID(p.SessionID); err != nil {
		return nil, nil, err
	}
	if _, ok := f.bindings.Lookup(p.SessionID); !ok {
		return nil, nil, session.ErrSessionNotFound
	}
	sess, info, err := f.Factory.Load(ctx, p, env)
	if err == nil {
		f.trackOpening(info)
	}
	return sess, info, err
}

func (f *sessionFactory) ListSessions(ctx context.Context, p protocol.ListParams) (protocol.ListResult, error) {
	done, ok := f.requests.begin()
	if !ok {
		return protocol.ListResult{}, unavailable(errDraining)
	}
	defer done()
	lookup := f.bindings.View()
	// The native lister already reads and sorts the store once. Apply
	// visibility to that range before taking the caller's page.
	result, err := f.lister.ListSessions(ctx, protocol.ListParams{Before: p.Before, Limit: math.MaxInt})
	if err != nil {
		return protocol.ListResult{}, err
	}
	visible := result.Sessions[:0]
	for _, row := range result.Sessions {
		if b, ok := lookup(row.SessionID); !ok || b.Deleted {
			continue
		}
		if len(visible) == p.Limit {
			return protocol.ListResult{Sessions: visible, HasMore: true}, nil
		}
		visible = append(visible, row)
	}
	return protocol.ListResult{Sessions: visible}, nil
}

// forkFactory is used only with a verified native forker. Poo v0.27.2's
// public forker copies JSONL, not SQLite; the SQLite host exposes sessionFactory.
type forkFactory struct {
	*sessionFactory
	delegate wire.Forker
}

func (f forkFactory) Fork(ctx context.Context, p protocol.ForkParams, env wire.FactoryEnv) (*core.Session, *wire.Info, error) {
	done, admitted := f.requests.begin()
	if !admitted {
		return nil, nil, unavailable(errDraining)
	}
	defer done()
	if p.SessionDir != "" {
		return nil, nil, sessionDirOverride
	}
	b, ok := f.bindings.Lookup(p.SessionID)
	if !ok {
		return nil, nil, session.ErrSessionNotFound
	}
	sess, info, err := f.delegate.Fork(ctx, p, env)
	if err != nil {
		return nil, nil, err
	}
	return f.publish(sess, info, b.ProjectID)
}
